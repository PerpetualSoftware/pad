package main

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/cli"
	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/fatih/color"
	"github.com/spf13/cobra"
)

func groupByTestCommand(t *testing.T, items []models.Item, check func(*http.Request)) *cobra.Command {
	t.Helper()
	srv := setupFormatRoutingTest(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if check != nil {
			check(r)
		}
		_ = json.NewEncoder(w).Encode(items)
	}))
	client := cli.NewClientFromURLWithAgentName(srv.URL, "")
	client.SetHTTPClient(srv.Client())
	oldColor := color.NoColor
	color.NoColor = true
	t.Cleanup(func() { color.NoColor = oldColor })
	cmd := listCmdWithClient(func() *cli.Client { return client })
	cmd.Flags().StringVar(&formatFlag, "format", "table", "output format")
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	return cmd
}

func runGroupByTestCommand(t *testing.T, cmd *cobra.Command, args ...string) string {
	t.Helper()
	cmd.SetArgs(args)
	var err error
	out := captureStdout(t, func() { err = cmd.Execute() })
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func assertGroupByOrder(t *testing.T, out string, parts ...string) {
	t.Helper()
	pos := 0
	for _, part := range parts {
		next := strings.Index(out[pos:], part)
		if next < 0 {
			t.Fatalf("missing or out-of-order %q:\n%s", part, out)
		}
		pos += next + len(part)
	}
}

func TestItemListGroupByField(t *testing.T) {
	for _, tc := range []struct{ format, key, first, second string }{
		{"markdown", "status", "open", "done"},
		{"table", "priority", "high", "low"},
		{"markdown", "estimate", "3", "1"},
	} {
		t.Run(tc.format+"_"+tc.key, func(t *testing.T) {
			items := []models.Item{
				{Title: "first", Fields: `{"` + tc.key + `":"` + tc.first + `"}`},
				{Title: "second", Fields: `{"` + tc.key + `":"` + tc.second + `"}`},
				{Title: "third", Fields: `{"` + tc.key + `":"` + tc.first + `"}`},
				{Title: "missing", Fields: `{}`},
			}
			cmd := groupByTestCommand(t, items, nil)
			out := runGroupByTestCommand(t, cmd, "--group-by", " "+tc.key+" ", "--format", tc.format)
			prefix := "\n"
			if tc.format == "markdown" {
				prefix = "## "
			}
			assertGroupByOrder(t, out, prefix+tc.first+" (2)", "first", "third", prefix+tc.second+" (1)", "second", prefix+"(none) (1)", "missing")
		})
	}
}

func TestItemListGroupByRoleMissingLast(t *testing.T) {
	items := []models.Item{
		{Title: "unassigned", Fields: `{"role":"wrong"}`},
		{Title: "builder one", AgentRoleSlug: "builder", Fields: `{"role":"wrong"}`},
		{Title: "tester", AgentRoleSlug: "tester"},
		{Title: "builder two", AgentRoleSlug: "builder"},
	}
	cmd := groupByTestCommand(t, items, nil)
	out := runGroupByTestCommand(t, cmd, "--group-by", "role", "--format", "markdown")
	assertGroupByOrder(t, out, "## builder (2)", "builder one", "builder two", "## tester (1)", "tester", "## (none) (1)", "unassigned")
	if strings.Contains(out, "## wrong") {
		t.Fatal(out)
	}
}

func TestItemListGroupByCollectionScoped(t *testing.T) {
	items := routingTestItems()[:1]
	for _, format := range []string{"table", "markdown"} {
		t.Run(format, func(t *testing.T) {
			cmd := groupByTestCommand(t, items, nil)
			out := runGroupByTestCommand(t, cmd, "tasks", "--group-by", "collection", "--format", format)
			var want string
			if format == "markdown" {
				var b strings.Builder
				renderItemsGroupedByCollectionMarkdown(&b, items)
				want = b.String()
			} else {
				want = captureStdout(t, func() { printItemsGroupedByCollection(items) })
			}
			if out != want {
				t.Fatalf("got %q, want existing collection output %q", out, want)
			}
		})
	}
}

func TestItemListGroupBySanitizesHeading(t *testing.T) {
	for _, format := range []string{"table", "markdown"} {
		t.Run(format, func(t *testing.T) {
			cmd := groupByTestCommand(t, []models.Item{{Title: "safe title", Fields: `{"team":"alpha\n## injected\u001b[31mred\u001b[0m"}`}}, nil)
			out := runGroupByTestCommand(t, cmd, "--group-by", "team", "--format", format)
			if !strings.Contains(out, "alpha ## injectedred (1)\n") || strings.Contains(out, "\n## injected") || strings.Contains(out, "\x1b") {
				t.Fatalf("unsafe or missing heading: %q", out)
			}
		})
	}
}

func TestItemListGroupByJSONRefusedBeforeRequest(t *testing.T) {
	cmd := groupByTestCommand(t, nil, func(r *http.Request) { t.Errorf("unexpected request: %s", r.URL) })
	cmd.SetArgs([]string{"--group-by", "status", "--format", "json", "--assign", "someone"})
	var err error
	captureStdout(t, func() { err = cmd.Execute() })
	const want = "--group-by applies to table and markdown output; --format json returns a flat list"
	if err == nil || err.Error() != want {
		t.Fatalf("error = %v; want %q", err, want)
	}
}

func TestItemListGroupByNotSentToServer(t *testing.T) {
	var requests atomic.Int32
	cmd := groupByTestCommand(t, routingTestItems(), func(r *http.Request) {
		requests.Add(1)
		if r.URL.Query().Has("group_by") {
			t.Errorf("group_by sent: %s", r.URL.RawQuery)
		}
		if r.URL.Query().Get("sort") != "priority:desc" {
			t.Errorf("sort lost: %s", r.URL.RawQuery)
		}
	})
	runGroupByTestCommand(t, cmd, "--group-by", "status", "--sort", "priority:desc")
	if requests.Load() != 1 {
		t.Fatalf("requests = %d; want 1", requests.Load())
	}
}

func TestItemListGroupByDefaultUnchanged(t *testing.T) {
	for _, format := range []string{"table", "markdown", "json"} {
		for _, scoped := range []bool{false, true} {
			t.Run(format+map[bool]string{false: "_all", true: "_scoped"}[scoped], func(t *testing.T) {
				items := routingTestItems()
				cmd := groupByTestCommand(t, items, nil)
				args := []string{"--format", format}
				if scoped {
					args = append(args, "tasks")
				}
				out := runGroupByTestCommand(t, cmd, args...)
				var want string
				if format == "json" {
					want = captureStdout(t, func() { _ = cli.PrintJSON(cli.ToItemSummaries(items)) })
				} else if format == "markdown" {
					var b strings.Builder
					if scoped {
						cli.RenderItemMarkdown(&b, items)
					} else {
						renderItemsGroupedByCollectionMarkdown(&b, items)
					}
					want = b.String()
				} else {
					want = captureStdout(t, func() {
						if scoped {
							cli.PrintItemTable(items)
						} else {
							printItemsGroupedByCollection(items)
						}
					})
				}
				if out != want {
					t.Fatalf("output changed: got %q, want %q", out, want)
				}
				cmd = groupByTestCommand(t, items, nil)
				out = runGroupByTestCommand(t, cmd, append(args, "--group-by", "   ")...)
				if out != want {
					t.Fatalf("blank group-by differs: got %q, want %q", out, want)
				}
			})
		}
	}
}

func TestItemListGroupByEmpty(t *testing.T) {
	for _, format := range []string{"table", "markdown"} {
		t.Run(format, func(t *testing.T) {
			cmd := groupByTestCommand(t, nil, nil)
			if out := runGroupByTestCommand(t, cmd, "--group-by", "status", "--format", format); out != "No items found.\n" {
				t.Fatalf("got %q", out)
			}
		})
	}
}

// Non-string JSON values group by their exact value: numbers keep their
// fraction, null counts as missing, and lists label as compact JSON.
func TestItemListGroupByNonStringValues(t *testing.T) {
	items := []models.Item{
		{Title: "a", Fields: `{"estimate":1.2,"tags":["x","y"],"flag":true}`},
		{Title: "b", Fields: `{"estimate":1.4,"tags":["x","y"],"flag":false}`},
		{Title: "c", Fields: `{"estimate":null,"tags":null,"flag":null}`},
		{Title: "d", Fields: `{"estimate":2,"tags":[],"flag":true}`},
	}
	cases := []struct {
		key   string
		parts []string
	}{
		{"estimate", []string{"## 1.2 (1)", "## 1.4 (1)", "## 2 (1)", "## (none) (1)"}},
		{"tags", []string{`## ["x","y"] (2)`, "## [] (1)", "## (none) (1)"}},
		{"flag", []string{"## true (2)", "## false (1)", "## (none) (1)"}},
	}
	for _, tc := range cases {
		t.Run(tc.key, func(t *testing.T) {
			cmd := groupByTestCommand(t, items, nil)
			out := runGroupByTestCommand(t, cmd, "--group-by", tc.key, "--format", "markdown")
			assertGroupByOrder(t, out, tc.parts...)
			if strings.Contains(out, "<nil>") {
				t.Fatalf("null labelled <nil>:\n%s", out)
			}
		})
	}
}
