package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/PerpetualSoftware/pad/internal/cli"
	"github.com/PerpetualSoftware/pad/internal/models"
)

const readWorker = "wk_0123456789abcdef0123456789abcdef"

type readFixture struct {
	item    models.Item
	baseURL string
	path    string
	patches chan map[string]any
}

// The first GET returns the version shown. Subsequent requests see the
// current version, including any intervening field or body edits.
func newReadFixture(t *testing.T, body string, currentSeq int64, currentBody string) *readFixture {
	t.Helper()
	t.Setenv("PAD_WORKER_ID", readWorker)
	t.Setenv("PAD_TOKEN", "")
	number := 1
	item := models.Item{ID: uuid.NewString(), Slug: "doc", CollectionPrefix: "DOC", ItemNumber: &number, Seq: 41, Content: body}
	item.ComputeRef()
	f := &readFixture{item: item, patches: make(chan map[string]any, 2)}
	var reads atomic.Int32
	srv := setupFormatRoutingTest(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/backlinks") {
			fmt.Fprint(w, "[]")
			return
		}
		current := item
		current.Seq, current.Content = currentSeq, currentBody
		switch r.Method {
		case http.MethodGet:
			if reads.Add(1) == 1 {
				current = item
			}
		case http.MethodPatch:
			var patch map[string]any
			if err := json.NewDecoder(r.Body).Decode(&patch); err != nil {
				t.Error(err)
			}
			f.patches <- patch
			if currentBody != body {
				w.WriteHeader(http.StatusConflict)
				fmt.Fprintf(w, `{"error":{"code":"update_conflict","message":"Body changed","details":{"ref":%q,"expected_seq":41,"actual_seq":%d,"conflict_type":"seq","content_write":true}}}`, item.Ref, currentSeq)
				return
			}
		default:
			t.Errorf("unexpected method %s", r.Method)
		}
		_ = json.NewEncoder(w).Encode(current)
	}))
	// getClient builds a fresh client for each command. Route both through
	// the server's own transport so its cleanup only closes test connections.
	prev := http.DefaultTransport
	http.DefaultTransport = srv.Client().Transport
	t.Cleanup(func() { http.DefaultTransport = prev })
	// newRootCmd installs a process-wide zone resolver that prints a notice to
	// stderr. Drop one left by an earlier test, so stderr holds only the
	// command's own output.
	cli.SetDisplayLocationResolver(nil)
	t.Cleanup(func() { cli.SetDisplayLocationResolver(nil) })
	formatFlag = "table"
	f.baseURL = srv.URL
	f.path = filepath.Join(os.Getenv("HOME"), ".pad", "read-memory", readWorker+".json")
	return f
}

func runReadCommand(t *testing.T, cmd *cobra.Command, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	cmd.SilenceErrors, cmd.SilenceUsage = true, true
	cmd.SetArgs(args)
	stderr = captureStderr(t, func() {
		stdout = captureStdout(t, func() { err = cmd.Execute() })
	})
	return
}

func (f *readFixture) show(t *testing.T, args ...string) string {
	t.Helper()
	cmd := showCmd()
	cmd.Flags().StringVar(&formatFlag, "format", "table", "")
	out, stderr, err := runReadCommand(t, cmd, append([]string{f.item.Ref}, args...)...)
	if err != nil || stderr != "" {
		t.Fatalf("show: %v, stderr %q", err, stderr)
	}
	return out
}

func (f *readFixture) update(t *testing.T, wantSeq any, conflict bool, args ...string) string {
	t.Helper()
	defer feedStdin(t, "edited")()
	_, stderr, err := runReadCommand(t, updateCmd(), append([]string{f.item.Slug}, args...)...)
	if (err != nil) != conflict {
		t.Fatalf("update: %v, stderr %q", err, stderr)
	}
	select {
	case p := <-f.patches:
		if seq, present := p["expected_seq"]; seq != wantSeq || present != (wantSeq != nil) {
			t.Errorf("PATCH %v, want expected_seq %v", p, wantSeq)
		}
		for i, arg := range args {
			if arg == "--expected-updated-at" && p["expected_updated_at"] != args[i+1] {
				t.Errorf("missing explicit timestamp in PATCH %v", p)
			}
		}
	default:
		t.Fatal("missing PATCH")
	}
	return stderr
}

func TestUpdateAutoGuardFromShow(t *testing.T) {
	f := newReadFixture(t, "A", 41, "A")
	f.show(t)
	stderr := f.update(t, 41.0, false, "--stdin")
	if want := "note: guarded by this session's read of " + f.item.Ref + " (seq 41); pass --expected-seq to choose the version yourself, or --replace to overwrite.\n"; stderr != want {
		t.Fatalf("stderr = %q, want %q", stderr, want)
	}
}

func TestUpdateAutoGuardFromShowEveryFormat(t *testing.T) {
	for name, args := range map[string][]string{
		"table": nil, "json": {"--format", "json"}, "markdown": {"--format", "markdown"},
		"agent": {"--agent"}, "lines": {"--lines", "1-1"},
	} {
		t.Run(name, func(t *testing.T) {
			const body = "first\nsecond  \n\n"
			f := newReadFixture(t, body, 50, body)
			f.show(t, args...)
			entry, ok, err := cli.LookupRead(readWorker, f.baseURL, f.item.ID)
			if err != nil || !ok || entry.ContentSHA256 != cli.ContentHash(body) {
				t.Errorf("full body hash missing from read memory: %v", err)
			}
			f.update(t, 50.0, false, "--content", "edited")
		})
	}
}

func TestUpdateAutoGuardBodyChangedSendsReadSeq(t *testing.T) {
	f := newReadFixture(t, "A", 44, "B")
	f.show(t)
	stderr := f.update(t, 41.0, true, "--stdin")
	want := fmt.Sprintf("this write was guarded automatically by your session's read of %s at seq 41. Re-read with pad item show %s --agent and apply your edit to the current body; resending yours would undo the other change.\n", f.item.Ref, f.item.Ref)
	if !strings.HasPrefix(stderr, cli.StructuredErrorMarker) || !strings.Contains(stderr, "  actual seq:   44\n") || !strings.HasSuffix(stderr, want) {
		t.Fatalf("conflict output = %q", stderr)
	}
}

func TestUpdateAutoGuardFieldOnlyChangeAdvances(t *testing.T) {
	f := newReadFixture(t, "A", 50, "A")
	f.show(t)
	if stderr := f.update(t, 50.0, false, "--clear-content"); !strings.Contains(stderr, "(seq 50)") {
		t.Fatalf("expected the seq sent in the note, got %q", stderr)
	}
}

func TestUpdatePreWriteGetDoesNotRecord(t *testing.T) {
	f := newReadFixture(t, "A", 41, "A")
	for range 2 {
		stderr := f.update(t, nil, false, "--stdin")
		if !strings.Contains(stderr, "unguarded content write") || strings.Contains(stderr, "unavailable") || strings.Contains(stderr, "not registered") {
			t.Errorf("unexpected warning %q", stderr)
		}
		if _, err := os.Stat(f.path); !os.IsNotExist(err) {
			t.Fatalf("unexpected memory file: %v", err)
		}
	}
}

func TestUpdateReplaceSkipsMemory(t *testing.T) {
	f := newReadFixture(t, "A", 41, "A")
	f.show(t)
	if stderr := f.update(t, nil, false, "--stdin", "--replace"); stderr != "" {
		t.Fatal(stderr)
	}
}

func TestUpdateExplicitSeqWins(t *testing.T) {
	f := newReadFixture(t, "A", 41, "A")
	f.show(t)
	if stderr := f.update(t, 7.0, false, "--stdin", "--expected-seq", "7"); stderr != "" {
		t.Fatal(stderr)
	}
}

func TestUpdateExplicitUpdatedAtWins(t *testing.T) {
	f := newReadFixture(t, "A", 41, "A")
	f.show(t)
	if stderr := f.update(t, nil, false, "--stdin", "--expected-updated-at", "2026-01-01T00:00:00Z"); stderr != "" {
		t.Fatal(stderr)
	}
}

func TestUpdateFieldOnlyIgnoresMemory(t *testing.T) {
	f := newReadFixture(t, "A", 41, "A")
	f.show(t)
	if stderr := f.update(t, nil, false, "--status", "done"); stderr != "" {
		t.Fatal(stderr)
	}
}

func TestUpdateNoWorkerNoMemory(t *testing.T) {
	f := newReadFixture(t, "A", 41, "A")
	if err := os.Unsetenv("PAD_WORKER_ID"); err != nil {
		t.Fatal(err)
	}
	f.show(t)
	stderr := f.update(t, nil, false, "--stdin")
	if !strings.Contains(stderr, "unguarded content write") || !strings.Contains(stderr, "This session is not registered (pad session register), so pad cannot send the version you read.") {
		t.Fatalf("unexpected warning %q", stderr)
	}
	if _, err := os.Stat(filepath.Dir(f.path)); !os.IsNotExist(err) {
		t.Fatalf("unexpected memory directory: %v", err)
	}
}

func (f *readFixture) checkMemoryFallback(t *testing.T) {
	t.Helper()
	stderr := f.update(t, nil, false, "--stdin")
	if !strings.Contains(stderr, "unguarded content write") || !strings.Contains(stderr, "(read memory unavailable: ") {
		t.Fatalf("unexpected warning %q", stderr)
	}
}

func TestUpdateCorruptMemoryFallsBack(t *testing.T) {
	f := newReadFixture(t, "A", 41, "A")
	f.show(t)
	for _, data := range []string{
		"garbage",
		fmt.Sprintf(`{"version":1,"base_url":%q,"items":{%q:null}}`, f.baseURL, f.item.ID),
	} {
		if err := os.WriteFile(f.path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		f.checkMemoryFallback(t)
	}
}

func TestUpdateUnreadableMemoryFallsBack(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can read files with mode 0000")
	}
	f := newReadFixture(t, "A", 41, "A")
	f.show(t)
	if err := os.Chmod(f.path, 0000); err != nil {
		t.Fatal(err)
	}
	f.checkMemoryFallback(t)
}

func TestShowRecordFailureDoesNotAffectShow(t *testing.T) {
	f := newReadFixture(t, "A", 41, "A")
	dir := filepath.Dir(f.path)
	if err := os.MkdirAll(filepath.Dir(dir), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), dir); err != nil {
		t.Fatal(err)
	}
	if out := f.show(t, "--format", "markdown"); out != "A" {
		t.Fatalf("show output = %q", out)
	}
	if _, err := os.Stat(f.path); !os.IsNotExist(err) {
		t.Fatalf("unexpected write through symlink: %v", err)
	}
}

// When the body matched the session's read, the seq sent is the pre-write
// GET's; a conflict then names both, not the newer seq as the read.
func TestAutoGuardConflictLineNamesBothSeqs(t *testing.T) {
	same := autoGuardConflictLine("DOC-3", 41, 41)
	if !strings.Contains(same, "read of DOC-3 at seq 41.") || strings.Contains(same, "sent as") {
		t.Fatalf("unadvanced line: %q", same)
	}
	advanced := autoGuardConflictLine("DOC-3", 41, 50)
	if !strings.Contains(advanced, "read of DOC-3 at seq 41 (sent as seq 50, since only fields had changed after it).") {
		t.Fatalf("advanced line: %q", advanced)
	}
}
