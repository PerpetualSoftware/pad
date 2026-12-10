package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/PerpetualSoftware/pad/internal/cli"
)

// TASK-3964: `pad item verify` and `pad item verifications`.

type verify3964Server struct {
	mu       sync.Mutex
	posts    []map[string]any
	listBody string
	listPath string
	client   *cli.Client
}

func newVerify3964Server(t *testing.T, listBody string) *verify3964Server {
	t.Helper()
	s := &verify3964Server{listBody: listBody}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if !strings.HasSuffix(r.URL.Path, "/items/PLAN-3/verifications") {
			_, _ = w.Write([]byte("{}"))
			return
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if r.Method == http.MethodGet {
			s.listPath = r.URL.RequestURI()
			_, _ = w.Write([]byte(s.listBody))
			return
		}
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		s.posts = append(s.posts, body)
		runID, _ := body["run_id"].(string)
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{"ref": "PLAN-3", "run_id": runID, "verifications": []any{}})
	}))
	t.Cleanup(srv.Close)
	setTempHomeMain(t)
	s.client = cli.NewClientFromURLWithAgentName(srv.URL, "")
	s.client.SetHTTPClient(srv.Client())
	origWS, origFormat := workspaceFlag, formatFlag
	t.Cleanup(func() { workspaceFlag, formatFlag = origWS, origFormat })
	workspaceFlag, formatFlag = "ws", ""
	return s
}

func (s *verify3964Server) onlyPost(t *testing.T) map[string]any {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.posts) != 1 {
		t.Fatalf("POSTs = %d, want 1: %+v", len(s.posts), s.posts)
	}
	return s.posts[0]
}

func (s *verify3964Server) postCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.posts)
}

func (s *verify3964Server) clientFor() *cli.Client { return s.client }

func runVerify3964(t *testing.T, s *verify3964Server, stdin string, args ...string) (string, error) {
	t.Helper()
	cmd := verifyCmdWithClient(s.clientFor)
	cmd.SetArgs(append([]string{"PLAN-3"}, args...))
	cmd.SetIn(strings.NewReader(stdin))
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	var err error
	out := captureStdout(t, func() { err = cmd.Execute() })
	return out, err
}

func runVerifications3964(t *testing.T, s *verify3964Server, args ...string) (string, error) {
	t.Helper()
	cmd := verificationsCmdWithClient(s.clientFor)
	cmd.SetArgs(append([]string{"PLAN-3"}, args...))
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	var err error
	out := captureStdout(t, func() { err = cmd.Execute() })
	return out, err
}

// git3964 runs git in dir with no user or system config.
func git3964(t *testing.T, dir string, args ...string) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	c := exec.Command("git", args...)
	c.Dir = dir
	c.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// repo3964 makes a git repo with n commits of tracked.txt, chdirs into it
// and returns its dir and commits, oldest first.
func repo3964(t *testing.T, n int) (string, []string) {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	dir := t.TempDir()
	git3964(t, dir, "init", "-q")
	var shas []string
	for i := 0; i < n; i++ {
		if err := os.WriteFile(filepath.Join(dir, "tracked.txt"), []byte(strings.Repeat("x", i+1)), 0o644); err != nil {
			t.Fatal(err)
		}
		git3964(t, dir, "add", "tracked.txt")
		git3964(t, dir, "commit", "-q", "-m", "c")
		shas = append(shas, git3964(t, dir, "rev-parse", "HEAD"))
	}
	t.Chdir(dir)
	return dir, shas
}

// outsideGit3964 chdirs into a directory git will not search above.
func outsideGit3964(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(dir))
	t.Chdir(dir)
}

func TestTASK3964_VerifyParsesPairs(t *testing.T) {
	s := newVerify3964Server(t, "")
	outsideGit3964(t)
	out, err := runVerify3964(t, s, "", "AC-1=pass", "AC-2=fail", "AC-3=cant_tell",
		"--evidence", "TestList", "--evidence-url", "https://ci.example/1", "--via", "TASK-9")
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	body := s.onlyPost(t)
	results, _ := body["results"].([]any)
	if len(results) != 3 {
		t.Fatalf("results = %+v", body["results"])
	}
	for i, want := range [][2]string{{"AC-1", "pass"}, {"AC-2", "fail"}, {"AC-3", "cant_tell"}} {
		r := results[i].(map[string]any)
		if r["criterion"] != want[0] || r["verdict"] != want[1] || r["evidence"] != "TestList" || r["evidence_url"] != "https://ci.example/1" {
			t.Errorf("result %d = %+v", i, r)
		}
	}
	if body["via"] != "TASK-9" {
		t.Errorf("via = %v", body["via"])
	}
	runID, _ := body["run_id"].(string)
	if _, err := uuid.Parse(runID); err != nil {
		t.Errorf("run_id %q is not a UUID the CLI minted", runID)
	}
	if !strings.Contains(out, runID) {
		t.Errorf("the run id is not printed:\n%s", out)
	}
}

func TestTASK3964_VerifyRefusesBadPair(t *testing.T) {
	s := newVerify3964Server(t, "")
	outsideGit3964(t)
	for _, args := range [][]string{
		{"AC-1=yes"},
		{"AC-1"},
		{"=pass"},
		{"AC-1=pass", "AC-1=fail"},
		{},
	} {
		if _, err := runVerify3964(t, s, "", args...); err == nil {
			t.Errorf("verify %v was accepted", args)
		}
	}
	if n := s.postCount(); n != 0 {
		t.Errorf("a refused call reached the server %d times", n)
	}
}

func TestTASK3964_VerifyRefusesStdinWithPairs(t *testing.T) {
	s := newVerify3964Server(t, "")
	outsideGit3964(t)
	batch := `{"results":[{"criterion":"AC-1","verdict":"pass"}]}`
	for _, args := range [][]string{
		{"--stdin", "AC-1=pass"},
		{"--stdin", "--evidence", "x"},
		{"--stdin", "--evidence-url", "https://ci.example/1"},
	} {
		_, err := runVerify3964(t, s, batch, args...)
		if err == nil {
			t.Errorf("verify %v was accepted", args)
		}
	}
	if n := s.postCount(); n != 0 {
		t.Errorf("a refused call reached the server %d times", n)
	}
}

func TestTASK3964_VerifyRefusesDirtyUnderAuto(t *testing.T) {
	s := newVerify3964Server(t, "")
	dir, shas := repo3964(t, 1)

	// An untracked file is not dirt.
	if err := os.WriteFile(filepath.Join(dir, "untracked.txt"), []byte("u"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := runVerify3964(t, s, "", "AC-1=pass"); err != nil {
		t.Fatalf("an untracked file refused the verify: %v", err)
	}

	if err := os.WriteFile(filepath.Join(dir, "tracked.txt"), []byte("changed"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := runVerify3964(t, s, "", "AC-1=pass")
	if err == nil || !strings.Contains(err.Error(), "--allow-dirty") {
		t.Fatalf("a dirty tree under auto: err = %v", err)
	}
	if n := s.postCount(); n != 1 {
		t.Fatalf("the dirty refusal reached the server: %d POSTs", n)
	}

	if _, err := runVerify3964(t, s, "", "AC-1=pass", "--allow-dirty"); err != nil {
		t.Fatalf("--allow-dirty: %v", err)
	}
	s.mu.Lock()
	last := s.posts[len(s.posts)-1]
	s.mu.Unlock()
	if last["code_revision"] != shas[0] {
		t.Errorf("--allow-dirty sent code_revision %v, want HEAD %s", last["code_revision"], shas[0])
	}
}

func TestTASK3964_VerifyAutoSendsHead(t *testing.T) {
	s := newVerify3964Server(t, "")
	_, shas := repo3964(t, 2)
	if _, err := runVerify3964(t, s, "", "AC-1=pass"); err != nil {
		t.Fatal(err)
	}
	if got := s.onlyPost(t)["code_revision"]; got != shas[1] {
		t.Errorf("code_revision = %v, want HEAD %s", got, shas[1])
	}
}

func TestTASK3964_VerifyLiteralSHASentAsGiven(t *testing.T) {
	s := newVerify3964Server(t, "")
	outsideGit3964(t)
	sha := strings.Repeat("ef", 20)
	if _, err := runVerify3964(t, s, "", "AC-1=pass", "--code-rev", sha); err != nil {
		t.Fatal(err)
	}
	if got := s.onlyPost(t)["code_revision"]; got != sha {
		t.Errorf("code_revision = %v, want %s", got, sha)
	}
}

func TestTASK3964_VerifyNoneSendsNothing(t *testing.T) {
	s := newVerify3964Server(t, "")
	dir, _ := repo3964(t, 1)
	// Dirty, too: none never reads the tree.
	if err := os.WriteFile(filepath.Join(dir, "tracked.txt"), []byte("changed"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := runVerify3964(t, s, "", "AC-1=pass", "--code-rev", "none"); err != nil {
		t.Fatal(err)
	}
	if v, ok := s.onlyPost(t)["code_revision"]; ok {
		t.Errorf("--code-rev none sent code_revision %v", v)
	}
}

func TestTASK3964_VerifyOutsideGitSendsNothing(t *testing.T) {
	s := newVerify3964Server(t, "")
	outsideGit3964(t)
	if _, err := runVerify3964(t, s, "", "AC-1=pass"); err != nil {
		t.Fatal(err)
	}
	if v, ok := s.onlyPost(t)["code_revision"]; ok {
		t.Errorf("auto outside a git checkout sent code_revision %v", v)
	}
}

func TestTASK3964_VerifyStdinBatch(t *testing.T) {
	s := newVerify3964Server(t, "")
	_, shas := repo3964(t, 1)
	batch := `{"via":"TASK-9","results":[
	  {"criterion":"AC-1","verdict":"pass","evidence":"TestOne"},
	  {"criterion":"AC-2","verdict":"fail","evidence":"broken","evidence_url":"https://ci.example/2"}]}`
	if _, err := runVerify3964(t, s, batch, "--stdin"); err != nil {
		t.Fatal(err)
	}
	body := s.onlyPost(t)
	results, _ := body["results"].([]any)
	if len(results) != 2 {
		t.Fatalf("results = %+v", body["results"])
	}
	r0, r1 := results[0].(map[string]any), results[1].(map[string]any)
	if r0["evidence"] != "TestOne" || r1["evidence"] != "broken" || r1["evidence_url"] != "https://ci.example/2" || r1["verdict"] != "fail" {
		t.Errorf("per-criterion evidence lost: %+v", results)
	}
	if body["via"] != "TASK-9" || body["code_revision"] != shas[0] {
		t.Errorf("via %v, code_revision %v (want the flag-filled HEAD %s)", body["via"], body["code_revision"], shas[0])
	}
	if _, err := uuid.Parse(body["run_id"].(string)); err != nil {
		t.Errorf("run_id %v was not minted", body["run_id"])
	}

	// A flag that disagrees with the batch is refused; one that agrees is fine.
	if _, err := runVerify3964(t, s, batch, "--stdin", "--via", "TASK-10"); err == nil {
		t.Error("--via disagreeing with the batch was accepted")
	}
	if _, err := runVerify3964(t, s, batch, "--stdin", "--via", "TASK-9", "--code-rev", "none"); err != nil {
		t.Errorf("an agreeing --via was refused: %v", err)
	}
	if n := s.postCount(); n != 2 {
		t.Errorf("POSTs = %d, want 2", n)
	}
	// A batch's own run id is kept.
	rid := uuid.NewString()
	withRun := `{"run_id":"` + rid + `","results":[{"criterion":"AC-1","verdict":"pass"}]}`
	if _, err := runVerify3964(t, s, withRun, "--stdin", "--code-rev", "none"); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	last := s.posts[len(s.posts)-1]
	s.mu.Unlock()
	if last["run_id"] != rid {
		t.Errorf("run_id = %v, want the batch's %s", last["run_id"], rid)
	}
}

func TestTASK3964_VerificationsAnnotates(t *testing.T) {
	dir, shas := repo3964(t, 3)
	unknown := strings.Repeat("0f", 20)
	list := `{"ref":"PLAN-3","criteria":["AC-1","AC-2","AC-3"],"verifications":[
	  {"id":"v1","criterion":"AC-1","verdict":"pass","state":"current","code_revision":"` + shas[0] + `","created_by":"dave","agent_name":"rook","created_at":"2026-12-08T10:00:00Z","run_id":"r"},
	  {"id":"v2","criterion":"AC-2","verdict":"fail","state":"criterion_changed","code_revision":"` + unknown + `","created_by":"dave","created_at":"2026-12-08T10:00:00Z","run_id":"r",
	   "possibly_stale":{"via":"PR #7","merged_sha":"` + shas[2] + `"}},
	  {"id":"v3","criterion":"AC-3","verdict":"cant_tell","state":"current","created_by":"dave","created_at":"2026-12-08T10:00:00Z","run_id":"r"}]}`
	s := newVerify3964Server(t, list)
	t.Chdir(dir) // newVerify3964Server moved the cwd

	formatFlag = "json"
	out, err := runVerifications3964(t, s, "--all")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(s.listPath, "all=1") {
		t.Errorf("--all did not reach the server: %s", s.listPath)
	}
	var got struct {
		Ref           string           `json:"ref"`
		Criteria      []string         `json:"criteria"`
		Verifications []map[string]any `json:"verifications"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("decode: %v\n%s", err, out)
	}
	if got.Ref != "PLAN-3" || len(got.Criteria) != 3 || len(got.Verifications) != 3 {
		t.Fatalf("the server shape did not pass through: %s", out)
	}
	v1, v2, v3 := got.Verifications[0], got.Verifications[1], got.Verifications[2]
	if v1["code_behind"] != float64(2) || v1["unknown_revision"] != nil || v1["agent_name"] != "rook" {
		t.Errorf("AC-1 = %+v, want code_behind 2", v1)
	}
	if v2["unknown_revision"] != true || v2["code_behind"] != nil || v2["possibly_stale"] == nil {
		t.Errorf("AC-2 = %+v, want unknown_revision", v2)
	}
	if _, ok := v3["code_behind"]; ok {
		t.Errorf("AC-3 has no revision but carries code_behind: %+v", v3)
	}
	if _, ok := v3["unknown_revision"]; ok {
		t.Errorf("AC-3 has no revision but carries unknown_revision: %+v", v3)
	}

	formatFlag = ""
	out, err = runVerifications3964(t, s)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"AC-1", shas[0][:12], "rook", "2 behind", "AC-2", unknown[:12], "unknown revision", "PR #7", "criterion_changed", "cant_tell"} {
		if !strings.Contains(out, want) {
			t.Errorf("table is missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, shas[0][12:]) {
		t.Errorf("the table prints a full SHA:\n%s", out)
	}

	// Outside a git checkout nothing is annotated.
	outsideGit3964(t)
	formatFlag = "json"
	out, err = runVerifications3964(t, s)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "code_behind") || strings.Contains(out, "unknown_revision") {
		t.Errorf("annotated outside a git checkout:\n%s", out)
	}
}

// A recorded revision that is not in HEAD's history (ahead of HEAD, or on a
// sibling branch) is not "behind" by any count: rev..HEAD would read 0 for a
// revision ahead of HEAD.
func TestTASK3964_VerificationsNotAncestor(t *testing.T) {
	dir, shas := repo3964(t, 3)
	git3964(t, dir, "checkout", "-q", "--detach", shas[1])
	list := `{"ref":"PLAN-3","criteria":["AC-1","AC-2"],"verifications":[
	  {"id":"v1","criterion":"AC-1","verdict":"pass","state":"current","code_revision":"` + shas[2] + `","created_by":"agent","created_at":"2026-12-08T10:00:00Z","run_id":"r"},
	  {"id":"v2","criterion":"AC-2","verdict":"pass","state":"current","code_revision":"` + shas[1] + `","created_by":"agent","created_at":"2026-12-08T10:00:00Z","run_id":"r"}]}`
	s := newVerify3964Server(t, list)
	t.Chdir(dir)

	formatFlag = "json"
	out, err := runVerifications3964(t, s)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Verifications []map[string]any `json:"verifications"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("decode: %v\n%s", err, out)
	}
	ahead, atHead := got.Verifications[0], got.Verifications[1]
	if ahead["not_in_head_history"] != true || ahead["code_behind"] != nil {
		t.Errorf("a revision ahead of HEAD = %+v, want not_in_head_history and no code_behind", ahead)
	}
	if atHead["code_behind"] != float64(0) || atHead["not_in_head_history"] != nil {
		t.Errorf("HEAD's own revision = %+v, want code_behind 0", atHead)
	}

	formatFlag = ""
	out, err = runVerifications3964(t, s)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "not in HEAD's history") {
		t.Errorf("table does not flag the revision ahead of HEAD:\n%s", out)
	}
	if strings.Count(out, "at HEAD") != 1 {
		t.Errorf("want exactly one row at HEAD:\n%s", out)
	}
}
