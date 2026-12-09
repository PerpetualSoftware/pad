package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/PerpetualSoftware/pad/internal/artifact"
	"github.com/PerpetualSoftware/pad/internal/cmdhelp"
	"github.com/PerpetualSoftware/pad/internal/models"
	padserver "github.com/PerpetualSoftware/pad/internal/server"
	"github.com/PerpetualSoftware/pad/internal/store"
	"github.com/PerpetualSoftware/pad/internal/store/storetest"
)

// jsonContractEnv is a real server over a real store with two seeded tasks,
// one webhook and a spare API token.
type jsonContractEnv struct {
	url          string
	refA         string
	refB         string
	webhookID    string
	spareTokenID string
}

func newJSONContractEnv(t *testing.T, open func(*testing.T) *store.Store) *jsonContractEnv {
	t.Helper()
	s := open(t)
	// One loopback client runs dozens of commands; the per-IP limits are
	// not under test here.
	t.Setenv("PAD_DISABLE_RATE_LIMITS", "1")
	api := padserver.New(s)
	t.Cleanup(api.Stop)
	u, err := s.CreateUser(models.UserCreate{Email: "owner@example.com", Name: "Owner", Password: "correct-horse-battery-staple"})
	if err != nil {
		t.Fatal(err)
	}
	ws, err := s.CreateWorkspace(models.WorkspaceCreate{Name: "Demo", Slug: "demo", OwnerID: u.ID})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.AddWorkspaceMember(ws.ID, u.ID, "owner"); err != nil {
		t.Fatal(err)
	}
	if err := s.SeedCollectionsFromTemplate(ws.ID, "startup"); err != nil {
		t.Fatal(err)
	}
	tasks, err := s.GetCollectionBySlug(ws.ID, "tasks")
	if err != nil || tasks == nil {
		t.Fatalf("tasks collection: %v", err)
	}
	ref := func(title string) string {
		it, err := s.CreateItem(ws.ID, tasks.ID, models.ItemCreate{Title: title, Fields: `{"status":"open","priority":"high"}`})
		if err != nil {
			t.Fatal(err)
		}
		if it.ItemNumber == nil {
			t.Fatalf("%s has no item number", title)
		}
		return fmt.Sprintf("%s-%d", tasks.Prefix, *it.ItemNumber)
	}
	env := &jsonContractEnv{refA: ref("Task A"), refB: ref("Task B")}
	hook, err := s.CreateWebhook(ws.ID, models.WebhookCreate{URL: "https://hooks.example.com/pad"})
	if err != nil {
		t.Fatal(err)
	}
	env.webhookID = hook.ID
	srv := setupFormatRoutingTest(t, api)
	tok, err := s.CreateAPIToken(u.ID, models.APITokenCreate{Name: "contract"}, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PAD_TOKEN", tok.Token)
	// A second token for the owner, for token revoke. It is never the one
	// PAD_TOKEN carries: revoking that would fail every later command.
	spare, err := s.CreateAPIToken(u.ID, models.APITokenCreate{Name: "spare"}, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	env.spareTokenID = spare.ID
	env.url = srv.URL + "/"
	return env
}

// run executes one pad command line against the env with --format json and
// returns what it printed on stdout and stderr.
func (e *jsonContractEnv) run(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	root := newRootCmd()
	root.SilenceUsage, root.SilenceErrors = true, true
	root.SetArgs(append(append([]string{}, args...), "--workspace", "demo", "--url", e.url, "--format", "json"))
	var err error
	var stdout string
	stderr := captureStderr(t, func() {
		stdout = captureStdoutDraining(t, func() { err = root.Execute() })
	})
	return stdout, stderr, err
}

// An item with no reminders lists them as an empty array, not null.
func TestJSONShapes_EmptyRemindersIsEmptyArray(t *testing.T) {
	env := newJSONContractEnv(t, storetest.NewSQLite)
	out, errOut, err := env.run(t, "item", "reminders", env.refA)
	if err != nil {
		t.Fatalf("item reminders: %v (stderr %q)", err, errOut)
	}
	if out != "[]\n" {
		t.Fatalf("item reminders with none printed %q, want %q", out, "[]\n")
	}
}

// jsonRegistryPath is the command path a registry key uses.
func jsonRegistryPath(c *cobra.Command) string {
	return strings.TrimPrefix(c.CommandPath(), "pad ")
}

// Every runnable, visible leaf of the real tree declares its JSON shape;
// every registry key is a real command; every variant names a real flag.
func TestJSONShapes_EveryLeafRegistered(t *testing.T) {
	root := newRootCmd()
	var missing []string
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		subs := 0
		for _, sub := range c.Commands() {
			if sub.Hidden || sub.Name() == "help" {
				continue
			}
			subs++
			walk(sub)
		}
		if subs == 0 && c.HasParent() && !c.Hidden && c.Runnable() {
			if _, ok := cliJSONShapes[jsonRegistryPath(c)]; !ok {
				missing = append(missing, jsonRegistryPath(c))
			}
		}
	}
	walk(root)
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Errorf("register the --format json shape of these commands in cmd/pad/json_shapes.go:\n  %s", strings.Join(missing, "\n  "))
	}

	for path, shape := range cliJSONShapes {
		cmd, rest, err := root.Find(strings.Fields(path))
		if err != nil || len(rest) > 0 || cmd == root || jsonRegistryPath(cmd) != path {
			t.Errorf("registry key %q does not name a command (found %q, rest %v, err %v)", path, cmd.CommandPath(), rest, err)
			continue
		}
		if !cmd.Runnable() || cmd.Hidden {
			t.Errorf("registry key %q names a command that is hidden or not runnable", path)
		}
		checkShape := func(where string, s jsonShape) {
			switch s.Kind {
			case jsonObject, jsonText:
				if s.Rows != "" || s.Row != "" {
					t.Errorf("%s: a %s shape declares rows", where, s.Kind)
				}
			case jsonArray:
				if s.Rows != "" || s.Row == "" {
					t.Errorf("%s: an array declares what a row is and no rows key", where)
				}
			case jsonEnvelope:
				if s.Rows == "" || s.Row == "" {
					t.Errorf("%s: an envelope declares its rows key and what a row is", where)
				}
			default:
				t.Errorf("%s: unknown kind %q", where, s.Kind)
			}
		}
		checkShape(path, shape)
		for flag, v := range shape.Variants {
			if cmd.Flags().Lookup(flag) == nil {
				t.Errorf("registry key %q: variant --%s is not a flag of that command", path, flag)
			}
			if len(v.Variants) > 0 {
				t.Errorf("registry key %q: variant --%s nests variants", path, flag)
			}
			if shape.Kind == jsonText || v.Kind == jsonText {
				t.Errorf("registry key %q: a text command has no JSON variants", path)
			}
			checkShape(path+" --"+flag, v)
		}
	}
}

// `pad help --format json` points each JSON-printing command at a schema
// fragment that the same document carries, and the document still validates.
func TestJSONShapes_CmdhelpCarriesSchemaRefs(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := newRootCmd()
	var buf bytes.Buffer
	if err := emitCmdhelpJSON(root, -1, true, &buf); err != nil {
		t.Fatal(err)
	}
	var doc cmdhelp.Document
	if err := json.Unmarshal(buf.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	list := doc.Commands["item list"].Stdout
	if list == nil || list.JSONSchemaRef != "#/schemas/item.list" {
		t.Fatalf("item list stdout = %+v, want json_schema_ref #/schemas/item.list", list)
	}
	var frag map[string]any
	if err := json.Unmarshal(doc.Schemas["item.list"], &frag); err != nil || frag["type"] != "array" {
		t.Fatalf("schemas[item.list] = %s (err %v), want an array schema", doc.Schemas["item.list"], err)
	}
	if v, _ := frag["x-pad-variants"].(map[string]any); v["--full"] == nil {
		t.Fatalf("schemas[item.list] lacks the --full variant: %s", doc.Schemas["item.list"])
	}
	var search map[string]any
	if err := json.Unmarshal(doc.Schemas["item.search"], &search); err != nil {
		t.Fatal(err)
	}
	if req, _ := search["required"].([]any); len(req) != 1 || req[0] != "results" {
		t.Fatalf("schemas[item.search] = %s, want results required", doc.Schemas["item.search"])
	}
	if s := doc.Commands["item open"].Stdout; s != nil {
		t.Fatalf("a text-only command advertises a JSON schema: %+v", s)
	}
	// TASK-5078: item move prints the moved item, so it carries a schema.
	if s := doc.Commands["item move"].Stdout; s == nil || s.JSONSchemaRef != "#/schemas/item.move" {
		t.Fatalf("item move stdout = %+v, want json_schema_ref #/schemas/item.move", s)
	}
	for path, c := range doc.Commands {
		if c.Stdout == nil {
			continue
		}
		key := strings.TrimPrefix(c.Stdout.JSONSchemaRef, "#/schemas/")
		if _, ok := doc.Schemas[key]; !ok {
			t.Errorf("%s: json_schema_ref %q has no schema", path, c.Stdout.JSONSchemaRef)
		}
	}

	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	schema, err := cmdhelp.FindAndCompileSchema(cwd)
	if err != nil {
		t.Fatal(err)
	}
	var raw any
	if err := json.Unmarshal(buf.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	if err := schema.Validate(raw); err != nil {
		t.Fatalf("help output with schemas does not validate: %v", err)
	}
}

const (
	cliJSONDocPath  = "../../docs/cli-json.md"
	cliJSONDocBegin = "<!-- BEGIN GENERATED: cli-json-shapes -->\n"
	cliJSONDocEnd   = "<!-- END GENERATED: cli-json-shapes -->"
)

// docs/cli-json.md carries the registry as a generated table.
// PAD_UPDATE_CLI_JSON_DOC=1 rewrites it.
func TestJSONShapes_DocInSync(t *testing.T) {
	b, err := os.ReadFile(cliJSONDocPath)
	if err != nil {
		t.Fatal(err)
	}
	doc := string(b)
	i := strings.Index(doc, cliJSONDocBegin)
	j := strings.Index(doc, cliJSONDocEnd)
	if i < 0 || j < i {
		t.Fatalf("%s lacks the generated-table markers", cliJSONDocPath)
	}
	want := renderCLIJSONShapesTable()
	got := doc[i+len(cliJSONDocBegin) : j]
	if got == want {
		return
	}
	if os.Getenv("PAD_UPDATE_CLI_JSON_DOC") == "1" {
		updated := doc[:i+len(cliJSONDocBegin)] + want + doc[j:]
		if err := os.WriteFile(filepath.Clean(cliJSONDocPath), []byte(updated), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	t.Fatalf("%s is out of date with cmd/pad/json_shapes.go; regenerate with PAD_UPDATE_CLI_JSON_DOC=1 go test ./cmd/pad/ -run TestJSONShapes_DocInSync", cliJSONDocPath)
}

// assertOneJSONValue decodes stdout as exactly one JSON value.
func assertOneJSONValue(t *testing.T, label, out string) any {
	t.Helper()
	dec := json.NewDecoder(strings.NewReader(out))
	var v any
	if err := dec.Decode(&v); err != nil {
		t.Fatalf("%s: stdout is not JSON: %v\n%.400s", label, err, out)
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		t.Fatalf("%s: stdout holds more than one JSON value (%v)\n%.400s", label, err, out)
	}
	return v
}

// activeJSONShape is the registry shape a command line selects.
func activeJSONShape(t *testing.T, path string, args []string) jsonShape {
	t.Helper()
	shape, ok := cliJSONShapes[path]
	if !ok {
		t.Fatalf("%q is not registered", path)
	}
	for _, a := range args {
		name := strings.SplitN(strings.TrimPrefix(a, "--"), "=", 2)[0]
		if v, ok := shape.Variants[name]; ok && strings.HasPrefix(a, "--") {
			return v
		}
	}
	return shape
}

// assertJSONShape checks a decoded value against a declared shape. Empty
// rows must be [], never null.
func assertJSONShape(t *testing.T, label string, v any, s jsonShape) {
	t.Helper()
	switch s.Kind {
	case jsonArray:
		if _, ok := v.([]any); !ok {
			t.Errorf("%s: declared array, printed %T", label, v)
		}
	case jsonObject:
		if _, ok := v.(map[string]any); !ok {
			t.Errorf("%s: declared object, printed %T", label, v)
		}
	case jsonEnvelope:
		m, ok := v.(map[string]any)
		if !ok {
			t.Errorf("%s: declared envelope, printed %T", label, v)
			return
		}
		if _, ok := m[s.Rows].([]any); !ok {
			t.Errorf("%s: envelope key %q is %T (%v), want an array", label, s.Rows, m[s.Rows], m[s.Rows])
		}
	default:
		t.Errorf("%s: declared %s, but printed JSON", label, s.Kind)
	}
}

// jsonContractExempt are the array and envelope commands the contract test
// does not run, each with the reason.
var jsonContractExempt = map[string]string{
	"attachment delete":   "needs an uploaded attachment",
	"attachment restore":  "needs a deleted attachment",
	"chat show":           "needs a conversation",
	"item verifications":  "needs recorded verifications",
	"needs not-mine":      "needs a routed attention row",
	"needs restore":       "needs a dismissed attention row",
	"session list":        "reads local session files, not the server",
	"workspace audit-log": "needs an interactive admin session, not an API token",
	"workspace list":      "merges local workspace links with the server list",
	"remind agenda":       "same constructor as item remind agenda, which runs",
	"remind gate list":    "same constructor as item remind gate list, which runs",
	"remind link list":    "same constructor as item remind link list, which runs",
}

// The commands print what the registry declares, against a real server.
func TestJSONShapes_ContractAgainstRealServer(t *testing.T) {
	backends := []struct {
		name string
		open func(*testing.T) *store.Store
	}{
		{"SQLite", storetest.NewSQLite},
		{"Postgres", storetest.NewPostgres}, // skips unless PAD_TEST_POSTGRES_URL is set
	}
	for _, b := range backends {
		t.Run(b.name, func(t *testing.T) {
			env := newJSONContractEnv(t, b.open)
			a, bb := env.refA, env.refB
			importArtifactPath := writeConventionArtifact(t)
			cases := [][]string{
				// writes first, so the reads below see a comment, a star,
				// a dependency and a role.
				{"item", "comment", a, "first comment"},
				{"item", "star", a},
				{"item", "blocked-by", bb, a},
				{"role", "create", "builder"},
				{"item", "create", "tasks", "Task C"},
				{"item", "update", a, "--priority", "medium"},

				{"item", "list"},
				{"item", "list", "tasks", "--full"},
				{"item", "show", a},
				{"item", "show", a, "--agent"},
				{"item", "show", a, "--lines", "1-2"},
				{"item", "comments", a},
				{"item", "search", "Task"},
				{"item", "deps", bb},
				{"item", "backlinks", a},
				{"item", "history", a},
				{"item", "history", a, "--full"},
				{"item", "reminders", a},
				{"item", "starred"},
				{"item", "related", a},
				{"item", "implemented-by", a},
				{"item", "bulk-update", "--priority", "low", bb},
				{"item", "remind", "agenda"},
				{"item", "remind", "gate", "list", a},
				{"item", "remind", "link", "list", a},
				{"collection", "list"},
				{"collection", "archived"},
				{"project", "next"},
				{"project", "next", "--role", "builder"},
				{"project", "ready"},
				{"project", "ready", "--role", "builder"},
				{"project", "stale"},
				{"project", "dashboard"},
				{"project", "activity"},
				{"project", "activity", "--actor", "nobody"},
				{"item", "search", "no-such-words"},
				{"item", "list", "--status", "no-such-status"},
				{"item", "comments", bb},
				{"item", "history", bb, "--limit", "1"},
				{"project", "changelog"},
				{"project", "reconcile"},
				{"tag", "list"},
				{"role", "list"},
				{"playbook", "list"},
				{"github", "status"},
				{"github", "link", a, "--pr-number", "7", "--pr-url", "https://github.com/example/repo/pull/7"},
				{"github", "status", a},
				{"attachment", "list"},
				{"chat", "list"},
				{"chat", "inbox"},
				{"needs", "list"},
				{"token", "list"},
				{"webhook", "list"},
				{"watch", "list"},
				{"workspace", "members"},
				{"workspace", "invitations"},
				{"workspace", "deleted"},

				// TASK-5078: write results that were text. These run last
				// because each changes what the reads above would see.
				{"collection", "create", "Scratchpad", "--fields", "note:text"},
				{"collection", "delete", "scratchpad"},
				{"item", "import", importArtifactPath},
				{"workspace", "invite", "invitee@example.com", "--role", "viewer"},
				{"role", "create", "scratch-role"},
				{"role", "delete", "scratch-role"},
				{"item", "move", bb, "ideas", "--field", "status=new"},

				// TASK-5080. The env server has no webhook dispatcher, so the
				// test delivery goes nowhere. accept, join and decline need an
				// invitation addressed to a second account; init, link and
				// switch write .pad.toml into the working directory; import
				// needs an export file. Those seven are pinned against stubs in
				// task5080_admin_writes_json_test.go.
				{"watch", a},
				{"watch", "remove", a},
				{"webhook", "test", env.webhookID},
				{"webhook", "delete", env.webhookID},

				// TASK-5083. Last, and the spare token, so no later command
				// loses its credentials.
				{"token", "revoke", env.spareTokenID},
			}
			ran := map[string]bool{}
			for _, args := range cases {
				root := newRootCmd()
				cmd, _, err := root.Find(args)
				if err != nil {
					t.Fatalf("%v: %v", args, err)
				}
				path := jsonRegistryPath(cmd)
				label := strings.Join(args, " ")
				out, errOut, err := env.run(t, args...)
				if err != nil {
					t.Errorf("pad %s: %v (stderr %q)", label, err, errOut)
					continue
				}
				v := assertOneJSONValue(t, "pad "+label, out)
				assertJSONShape(t, "pad "+label, v, activeJSONShape(t, path, args))
				ran[path] = true
			}

			// The five write results that were text (TASK-5078) must each have
			// run above, as an object.
			for _, path := range []string{"collection delete", "item import", "item move", "role delete", "workspace invite",
				// TASK-5080
				"watch remove", "webhook test", "webhook delete",
				// TASK-5083
				"token revoke"} {
				if !ran[path] {
					t.Errorf("%s: the contract test never ran it", path)
				}
				if got := cliJSONShapes[path].Kind; got != jsonObject {
					t.Errorf("%s is declared %q, want %q", path, got, jsonObject)
				}
			}

			for path, shape := range cliJSONShapes {
				if shape.Kind != jsonArray && shape.Kind != jsonEnvelope {
					continue
				}
				if !ran[path] && jsonContractExempt[path] == "" {
					t.Errorf("%s prints an %s but the contract test neither runs it nor exempts it", path, shape.Kind)
				}
				if ran[path] && jsonContractExempt[path] != "" {
					t.Errorf("%s is both run and exempt; drop the exemption", path)
				}
			}
		})
	}
}

// writeConventionArtifact writes a small convention artifact to a temp file
// and returns its path, for `pad item import`.
func writeConventionArtifact(t *testing.T) string {
	t.Helper()
	data, err := artifact.Encode(artifact.Artifact{
		Kind:          artifact.KindConvention,
		FormatVersion: artifact.FormatVersion,
		Title:         "Contract convention",
		Fields:        map[string]any{"status": "active"},
		Body:          "Imported by the JSON contract test.\n",
	})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "contract.pad.md")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}
