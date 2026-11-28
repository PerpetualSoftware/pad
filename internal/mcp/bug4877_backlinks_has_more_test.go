package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
)

type backlinksRowsDispatcher struct {
	total       int
	args        [][]string
	results     []*CallToolResult
	firstJSON   []byte
	failProbe   bool
	probeResult *CallToolResult
	probeErr    error
}

func (d *backlinksRowsDispatcher) Dispatch(_ context.Context, _ []string, args []string) (*CallToolResult, error) {
	d.args = append(d.args, slices.Clone(args))
	if len(d.args) == 2 && d.failProbe {
		return d.probeResult, d.probeErr
	}
	limit, offset := 50, 0
	for i := 0; i+1 < len(args); i++ {
		switch args[i] {
		case "--limit":
			limit, _ = strconv.Atoi(args[i+1])
		case "--offset":
			offset, _ = strconv.Atoi(args[i+1])
		}
	}
	offset = max(offset, 0)
	rows := make([]map[string]any, 0)
	for i := offset; i < min(d.total, offset+limit); i++ {
		rows = append(rows, map[string]any{"source_ref": fmt.Sprintf("TASK-%d", i)})
	}
	b, _ := json.Marshal(rows)
	res := packageJSONResult(string(b))
	d.results = append(d.results, res)
	if len(d.results) == 1 {
		d.firstJSON, _ = json.Marshal(res)
	}
	return res, nil
}

func TestBUG4877_BacklinksHasMore(t *testing.T) {
	for _, tc := range []struct {
		name      string
		total     int
		limit     int
		offset    int
		wantLimit int
		wantMore  bool
	}{
		{"short", 3, 5, 0, 5, false},
		{"exact", 5, 5, 0, 5, false},
		{"more", 6, 5, 0, 5, true},
		{"offset_more", 30, 5, 20, 5, true},
		{"offset_exact", 25, 5, 20, 5, false},
		{"clamped", 301, 1000, 0, 300, true},
		{"default", 51, 0, 0, 50, true},
		{"negative_offset", 6, 5, -20, 5, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := &backlinksRowsDispatcher{total: tc.total}
			env := ActionEnv{Doc: liveCmdhelpDoc(t), Workspace: NewWorkspaceState("docapp"), Dispatcher: d}
			input := map[string]any{"ref": "TASK-5"}
			if tc.limit != 0 {
				input["limit"] = float64(tc.limit)
			}
			if tc.offset != 0 {
				input["offset"] = float64(tc.offset)
			}
			before, _ := json.Marshal(input)
			res, err := actionItemBacklinks(context.Background(), input, env)
			if err != nil || res == nil || res.IsError {
				t.Fatalf("actionItemBacklinks: %v %v", res, err)
			}
			after, _ := json.Marshal(input)
			if string(before) != string(after) {
				t.Fatalf("input mutated: %s -> %s", before, after)
			}
			offset := max(tc.offset, 0)
			wantRows := min(tc.total-offset, tc.wantLimit)
			wantCalls := 1
			if wantRows >= tc.wantLimit {
				wantCalls = 2
			}
			if len(d.args) != wantCalls {
				t.Fatalf("dispatch calls = %d, want %d: %v", len(d.args), wantCalls, d.args)
			}
			for i, args := range d.args {
				wantLimit, wantOffset := tc.wantLimit, tc.offset
				if i == 1 {
					wantLimit, wantOffset = 1, offset+tc.wantLimit
				}
				for flag, want := range map[string]int{"--limit": wantLimit, "--offset": wantOffset} {
					idx := slices.Index(args, flag)
					if flag == "--offset" && want == 0 && idx == -1 {
						continue
					}
					if idx < 0 || idx+1 >= len(args) || args[idx+1] != strconv.Itoa(want) {
						t.Errorf("call %d args %v: want %s %d", i+1, args, flag, want)
					}
				}
				if !slices.Contains(args, "TASK-5") || !slices.Contains(args, "docapp") {
					t.Errorf("call %d lost ref or workspace: %v", i+1, args)
				}
			}
			obj := res.StructuredContent.(map[string]any)
			if got := len(obj["items"].([]any)); got != wantRows {
				t.Errorf("rows = %d, want %d", got, wantRows)
			}
			originalJSON, _ := json.Marshal(d.results[0])
			if string(originalJSON) != string(d.firstJSON) {
				t.Fatal("original result was mutated")
			}
			if !tc.wantMore {
				if _, ok := obj["has_more"]; ok {
					t.Error("complete page has has_more")
				}
				if _, ok := obj["next_offset"]; ok {
					t.Error("complete page has next_offset")
				}
				if res != d.results[0] || len(res.Content) != 1 {
					t.Fatal("complete page must return original result unchanged")
				}
				return
			}
			next := offset + tc.wantLimit
			if obj["has_more"] != true || obj["next_offset"] != next {
				t.Errorf("pagination = %v / %v, want true / %d", obj["has_more"], obj["next_offset"], next)
			}
			if len(res.Content) != 2 || !reflect.DeepEqual(res.Content[:1], d.results[0].Content) {
				t.Fatalf("expected original content plus one note: %v", res.Content)
			}
			wantNote := fmt.Sprintf("More backlinks exist than this page shows (has_more). Fetch the next page with offset=%d.", next)
			if res.Content[1].(mcp.TextContent).Text != wantNote {
				t.Errorf("note = %v, want %q", res.Content[1], wantNote)
			}
		})
	}
}

func TestBUG4877_BacklinksProbeFailure(t *testing.T) {
	for _, tc := range []struct {
		name string
		res  *CallToolResult
		err  error
	}{
		{"error_result", errorResult("probe failed"), nil},
		{"dispatch_error", nil, errors.New("probe failed")},
		{"nil_result", nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := &backlinksRowsDispatcher{total: 6, failProbe: true, probeResult: tc.res, probeErr: tc.err}
			env := ActionEnv{Doc: liveCmdhelpDoc(t), Workspace: NewWorkspaceState("docapp"), Dispatcher: d}
			res, err := actionItemBacklinks(context.Background(), map[string]any{"ref": "TASK-5", "limit": float64(5)}, env)
			if len(d.args) != 2 || res != tc.res || err != tc.err {
				t.Fatalf("got %v, %v after %d calls; want probe result %v, %v", res, err, len(d.args), tc.res, tc.err)
			}
		})
	}
}

func TestBUG4877_BacklinksRefusesInvalidOffset(t *testing.T) {
	for _, offset := range []any{20.5, "not-a-number"} {
		t.Run(fmt.Sprint(offset), func(t *testing.T) {
			d := &backlinksRowsDispatcher{total: 30}
			env := ActionEnv{Doc: liveCmdhelpDoc(t), Workspace: NewWorkspaceState("docapp"), Dispatcher: d}
			res, err := actionItemBacklinks(context.Background(), map[string]any{"ref": "TASK-5", "offset": offset}, env)
			if err != nil || res == nil || !res.IsError || len(d.args) != 0 {
				t.Fatalf("got %v, %v after %d dispatches; want refusal before dispatch", res, err, len(d.args))
			}
		})
	}
}
