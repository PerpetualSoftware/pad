package cli

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

const (
	cursorWorkerA = "wk_0123456789abcdef0123456789abcdef"
	cursorWorkerB = "wk_fedcba9876543210fedcba9876543210"
)

func TestChatCursorPathRejectsInvalidWorker(t *testing.T) {
	home := t.TempDir()
	isolateHome(t, home)
	for _, bad := range []string{
		"", "wk_", "../../etc/passwd", "wk_/../" + strings.Repeat("a", 24),
		"wk_0123456789ABCDEF0123456789ABCDEF", "wk_0123456789abcdef0123456789abcde",
		"wk_0123456789abcdef0123456789abcdef0", cursorWorkerA + "/x", cursorWorkerA + ".json",
	} {
		if p, err := ChatCursorPath(bad); err == nil {
			t.Errorf("ChatCursorPath(%q) = %q, want an error", bad, p)
		}
		if _, err := LoadChatCursor(bad); err == nil {
			t.Errorf("LoadChatCursor(%q) must refuse", bad)
		}
		if err := NewChatCursor("u", "v").Save(bad); err == nil {
			t.Errorf("Save(%q) must refuse", bad)
		}
		if err := RemoveChatCursor(bad); err == nil {
			t.Errorf("RemoveChatCursor(%q) must refuse", bad)
		}
	}
	want := filepath.Join(home, ".pad", "chat-cursor", cursorWorkerA+".json")
	if p, err := ChatCursorPath(cursorWorkerA); err != nil || p != want {
		t.Fatalf("path = %q, %v; want %q", p, err, want)
	}
	if _, err := os.Stat(filepath.Join(home, ".pad", "chat-cursor")); !os.IsNotExist(err) {
		t.Fatalf("resolving a path must not create the directory: %v", err)
	}
}

func TestChatCursorSaveMergesMax(t *testing.T) {
	isolateHome(t, t.TempDir())
	a := NewChatCursor("http://h", "u1")
	a.Conversations[1] = ChatCursorEntry{ID: "c1", Seq: 5}
	a.Conversations[2] = ChatCursorEntry{ID: "c2", Seq: 3}
	if err := a.Save(cursorWorkerA); err != nil {
		t.Fatal(err)
	}
	// A second process on the same worker, behind on 1, replaced 2 (a reused
	// number with another id) and ahead on neither: only max survives.
	b := NewChatCursor("http://h", "u1")
	b.Conversations[1] = ChatCursorEntry{ID: "c1", Seq: 3}
	b.Conversations[2] = ChatCursorEntry{ID: "cX", Seq: 1}
	b.Conversations[3] = ChatCursorEntry{ID: "c3", Seq: 9}
	if err := b.Save(cursorWorkerA); err != nil {
		t.Fatal(err)
	}
	got, err := LoadChatCursor(cursorWorkerA)
	if err != nil || got == nil {
		t.Fatalf("load: %v %v", got, err)
	}
	want := map[int]ChatCursorEntry{1: {"c1", 5}, 2: {"cX", 1}, 3: {"c3", 9}}
	if len(got.Conversations) != len(want) {
		t.Fatalf("conversations = %v", got.Conversations)
	}
	for n, e := range want {
		if got.Conversations[n] != e {
			t.Fatalf("conversation %d = %v, want %v (all %v)", n, got.Conversations[n], e, got.Conversations)
		}
	}
	// The saver adopts the merged view, so its next save cannot lower a seq.
	if b.Conversations[1].Seq != 5 {
		t.Fatalf("saver's own view = %v", b.Conversations)
	}
	// A save for another user replaces the file instead of merging into it.
	c := NewChatCursor("http://h", "u2")
	c.Conversations[7] = ChatCursorEntry{ID: "c7", Seq: 2}
	if err := c.Save(cursorWorkerA); err != nil {
		t.Fatal(err)
	}
	got, _ = LoadChatCursor(cursorWorkerA)
	if got.UserID != "u2" || len(got.Conversations) != 1 || got.Conversations[7].Seq != 2 {
		t.Fatalf("identity change must replace: %+v", got)
	}
}

func TestChatCursorLoadAbsentAndMalformed(t *testing.T) {
	isolateHome(t, t.TempDir())
	if c, err := LoadChatCursor(cursorWorkerA); c != nil || err != nil {
		t.Fatalf("absent file = %v, %v", c, err)
	}
	p, _ := ChatCursorPath(cursorWorkerA)
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{"{not json", `{"version":99,"base_url":"h","user_id":"u"}`, `{"version":1}`} {
		if err := os.WriteFile(p, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		if c, err := LoadChatCursor(cursorWorkerA); c != nil || err != nil {
			t.Fatalf("unusable file %q = %v, %v; want nil, nil", body, c, err)
		}
	}
}

func TestChatCursorMode0600(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix modes")
	}
	home := t.TempDir()
	isolateHome(t, home)
	dir := filepath.Join(home, ".pad", "chat-cursor")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	c := NewChatCursor("http://h", "u1")
	c.Conversations[1] = ChatCursorEntry{ID: "c1", Seq: 1}
	if err := c.Save(cursorWorkerA); err != nil {
		t.Fatal(err)
	}
	p, _ := ChatCursorPath(cursorWorkerA)
	if info, err := os.Stat(p); err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("file mode = %v, %v", info, err)
	}
	if info, err := os.Stat(dir); err != nil || info.Mode().Perm() != 0700 {
		t.Fatalf("dir mode = %v, %v", info, err)
	}
}

func TestPruneSessionsRemovesChatCursor(t *testing.T) {
	dir := registryEnv(t)
	dead := exitedProcessPID(t)
	writeV2Record(t, dir, SessionRegistration{SessionOwner: SessionOwner{PID: dead, PIDSource: "CLAUDE_PID"}, Agent: "gone", WorkerID: cursorWorkerA, Cwd: "/b", RegisteredAt: "2026-08-01T00:00:00Z"})
	writeV2Record(t, dir, SessionRegistration{SessionOwner: SessionOwner{PID: os.Getpid(), PIDSource: "CLAUDE_PID"}, Agent: "live", WorkerID: cursorWorkerB, Cwd: "/a", RegisteredAt: "2026-08-01T00:00:00Z"})
	for _, w := range []string{cursorWorkerA, cursorWorkerB} {
		c := NewChatCursor("http://h", "u1")
		c.Conversations[1] = ChatCursorEntry{ID: "c1", Seq: 4}
		if err := c.Save(w); err != nil {
			t.Fatal(err)
		}
	}
	rep, err := PruneSessions(0, time.Now())
	if err != nil || rep.DeadRemoved != 1 {
		t.Fatalf("prune: %+v %v", rep, err)
	}
	pa, _ := ChatCursorPath(cursorWorkerA)
	pb, _ := ChatCursorPath(cursorWorkerB)
	if _, err := os.Stat(pa); !os.IsNotExist(err) {
		t.Fatalf("a dead session's cursor must go with its record: %v", err)
	}
	if _, err := os.Stat(pb); err != nil {
		t.Fatalf("a live session's cursor must stay: %v", err)
	}
}

func TestPruneSessionsRemovesActivityStamp(t *testing.T) {
	dir := registryEnv(t)
	dead := exitedProcessPID(t)
	writeV2Record(t, dir, SessionRegistration{SessionOwner: SessionOwner{PID: dead, PIDSource: "CLAUDE_PID"}, Agent: "gone", WorkerID: cursorWorkerA, Cwd: "/b", RegisteredAt: "2026-08-01T00:00:00Z"})
	writeV2Record(t, dir, SessionRegistration{SessionOwner: SessionOwner{PID: os.Getpid(), PIDSource: "CLAUDE_PID"}, Agent: "live", WorkerID: cursorWorkerB, Cwd: "/a", RegisteredAt: "2026-08-01T00:00:00Z"})
	for _, w := range []string{cursorWorkerA, cursorWorkerB} {
		if !ClaimActivityHeartbeat(w) {
			t.Fatalf("first heartbeat for %s must create its stamp", w)
		}
	}
	rep, err := PruneSessions(0, time.Now())
	if err != nil || rep.DeadRemoved != 1 {
		t.Fatalf("prune: %+v %v", rep, err)
	}
	sessions, _ := SessionsDir()
	if _, err := os.Stat(filepath.Join(sessions, "activity-"+cursorWorkerA+".stamp")); !os.IsNotExist(err) {
		t.Fatalf("a dead session's activity stamp must go with its record: %v", err)
	}
	if _, err := os.Stat(filepath.Join(sessions, "activity-"+cursorWorkerB+".stamp")); err != nil {
		t.Fatalf("a live session's activity stamp must stay: %v", err)
	}
}
