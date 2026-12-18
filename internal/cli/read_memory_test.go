package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

const readServer = "https://example.test"

func readMemoryTestPath(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	isolateHome(t, home)
	return filepath.Join(home, ".pad", "read-memory", cursorWorkerA+".json")
}

func recordTestRead(t *testing.T, worker, id string, seq int64, body string) {
	t.Helper()
	if err := RecordRead(worker, readServer, id, seq, body); err != nil {
		t.Fatal(err)
	}
}

func TestReadMemoryWorkersIsolated(t *testing.T) {
	readMemoryTestPath(t)
	id := uuid.NewString()
	recordTestRead(t, cursorWorkerA, id, 41, "A")
	recordTestRead(t, cursorWorkerB, id, 50, "B")
	for worker, want := range map[string]int64{cursorWorkerA: 41, cursorWorkerB: 50} {
		if entry, ok, err := LookupRead(worker, readServer, id); err != nil || !ok || entry.Seq != want {
			t.Errorf("lookup %s = %+v, %v, %v", worker, entry, ok, err)
		}
	}
}

func TestReadMemoryMergeHigherSeqWins(t *testing.T) {
	readMemoryTestPath(t)
	id, other := uuid.NewString(), uuid.NewString()
	recordTestRead(t, cursorWorkerA, id, 41, "A")
	recordTestRead(t, cursorWorkerA, other, 10, "other")
	recordTestRead(t, cursorWorkerA, id, 50, "B")
	recordTestRead(t, cursorWorkerA, id, 50, "C")
	recordTestRead(t, cursorWorkerA, id, 44, "late")
	entry, ok, err := LookupRead(cursorWorkerA, readServer, id)
	if err != nil || !ok || entry.Seq != 50 || entry.ContentSHA256 != ContentHash("C") || entry.RecordedAt.IsZero() {
		t.Fatalf("merged entry = %+v, %v, %v", entry, ok, err)
	}
	if entry, ok, err := LookupRead(cursorWorkerA, readServer, other); err != nil || !ok || entry.Seq != 10 {
		t.Fatalf("lost other entry: %+v, %v, %v", entry, ok, err)
	}
}

func TestReadMemoryPerms(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires Unix permissions")
	}
	path := readMemoryTestPath(t)
	recordTestRead(t, cursorWorkerA, uuid.NewString(), 41, "A")
	for name, mode := range map[string]os.FileMode{filepath.Dir(path): 0700, path: 0600} {
		info, err := os.Stat(name)
		if err != nil || info.Mode().Perm() != mode {
			t.Errorf("want %s mode %o, got %v, %v", name, mode, info, err)
		}
	}
}

func TestReadMemorySymlinkDirRefused(t *testing.T) {
	dir := filepath.Dir(readMemoryTestPath(t))
	if err := os.MkdirAll(filepath.Dir(dir), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), dir); err != nil {
		t.Fatal(err)
	}
	id := uuid.NewString()
	if err := RecordRead(cursorWorkerA, readServer, id, 41, "A"); err == nil {
		t.Error("record followed symlink")
	}
	if _, _, err := LookupRead(cursorWorkerA, readServer, id); err == nil {
		t.Error("lookup accepted symlink")
	}
	if err := RemoveReadMemory(cursorWorkerA); err == nil {
		t.Error("remove accepted symlink")
	}
}

func TestReadMemoryCapEvictsOldestFirst(t *testing.T) {
	path := readMemoryTestPath(t)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	m := ReadMemory{Version: 1, BaseURL: readServer, Items: make(map[string]ReadMemoryEntry)}
	oldest, lower, higher := uuid.NewString(), uuid.NewString(), uuid.NewString()
	add := func(id string, seq, seconds int64) {
		m.Items[id] = ReadMemoryEntry{Seq: seq, RecordedAt: time.Unix(seconds, 0).UTC(), ContentSHA256: ContentHash("A")}
	}
	add(oldest, 90, 1)
	add(lower, 10, 2)
	add(higher, 20, 2)
	for len(m.Items) < 1000 {
		add(uuid.NewString(), 1, 3)
	}
	data, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	for _, evicted := range []string{oldest, lower} {
		id := uuid.NewString()
		recordTestRead(t, cursorWorkerA, id, 1, "new")
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var got ReadMemory
		if err := json.Unmarshal(data, &got); err != nil {
			t.Fatal(err)
		}
		if _, ok := got.Items[evicted]; ok || len(got.Items) != 1000 || got.Items[id].Seq != 1 || got.Items[higher].Seq != 20 {
			t.Fatalf("wrong eviction, expected to drop %s and retain 1000 entries", evicted)
		}
	}
}

func TestReadMemoryBaseURLMismatchNotFound(t *testing.T) {
	readMemoryTestPath(t)
	id := uuid.NewString()
	recordTestRead(t, cursorWorkerA, id, 41, "A")
	const other = "https://other.test"
	if _, ok, err := LookupRead(cursorWorkerA, other, id); err != nil || ok {
		t.Fatalf("cross-server lookup: found %v, err %v", ok, err)
	}
	if err := RecordRead(cursorWorkerA, other, id, 1, "B"); err != nil {
		t.Fatal(err)
	}
	if entry, ok, err := LookupRead(cursorWorkerA, other, id); err != nil || !ok || entry.Seq != 1 {
		t.Fatalf("replacement entry = %+v, %v, %v", entry, ok, err)
	}
}

func TestReadMemoryOversizeRefused(t *testing.T) {
	path := readMemoryTestPath(t)
	id := uuid.NewString()
	recordTestRead(t, cursorWorkerA, id, 41, "A")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// Trailing whitespace keeps the JSON valid.
	if err := os.WriteFile(path, append(data, strings.Repeat(" ", (1<<20)+1-len(data))...), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := LookupRead(cursorWorkerA, readServer, id); err == nil {
		t.Fatal("accepted oversized memory")
	}
	// The next read replaces the damaged file instead of merging into it.
	if err := RecordRead(cursorWorkerA, readServer, id, 42, "B"); err != nil {
		t.Fatalf("record over oversized memory: %v", err)
	}
	entry, ok, err := LookupRead(cursorWorkerA, readServer, id)
	if err != nil || !ok || entry.Seq != 42 || entry.ContentSHA256 != ContentHash("B") {
		t.Fatalf("after replace: entry=%+v ok=%v err=%v", entry, ok, err)
	}
}

func TestReadMemoryCorruptFileReplacedOnRecord(t *testing.T) {
	path := readMemoryTestPath(t)
	id := uuid.NewString()
	recordTestRead(t, cursorWorkerA, id, 41, "A")
	if err := os.WriteFile(path, []byte("{not json"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := LookupRead(cursorWorkerA, readServer, id); err == nil {
		t.Fatal("accepted corrupt memory")
	}
	if err := RecordRead(cursorWorkerA, readServer, id, 43, "C"); err != nil {
		t.Fatalf("record over corrupt memory: %v", err)
	}
	entry, ok, err := LookupRead(cursorWorkerA, readServer, id)
	if err != nil || !ok || entry.Seq != 43 {
		t.Fatalf("after replace: entry=%+v ok=%v err=%v", entry, ok, err)
	}
}

func TestReadMemoryInvalidWorkerRefused(t *testing.T) {
	readMemoryTestPath(t)
	for _, bad := range []string{"", "../" + cursorWorkerA, strings.ToUpper(cursorWorkerA)} {
		id := uuid.NewString()
		if err := RecordRead(bad, readServer, id, 41, "A"); err == nil {
			t.Errorf("record accepted %q", bad)
		}
		if _, _, err := LookupRead(bad, readServer, id); err == nil {
			t.Errorf("lookup accepted %q", bad)
		}
		if err := RemoveReadMemory(bad); err == nil {
			t.Errorf("remove accepted %q", bad)
		}
	}
}

func TestReadMemoryStoresNoContent(t *testing.T) {
	path := readMemoryTestPath(t)
	const body = "private body text"
	id := uuid.NewString()
	recordTestRead(t, cursorWorkerA, id, 41, body)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), body) || !strings.Contains(string(data), ContentHash(body)) {
		t.Fatal("expected a hash only")
	}
}

func TestReadMemoryLookupLockTimeout(t *testing.T) {
	dir := registryEnv(t)
	id := uuid.NewString()
	recordTestRead(t, cursorWorkerA, id, 41, "A")
	unlock, err := lockSessionsDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	previous := credentialsLockWait
	credentialsLockWait = 0
	t.Cleanup(func() { credentialsLockWait = previous })
	if _, _, err := LookupRead(cursorWorkerA, readServer, id); err == nil || !strings.Contains(err.Error(), "lock") {
		t.Fatalf("want lock timeout, got %v", err)
	}
}

// A held sessions lock must not hang pad item show: the record gives up after
// the bounded wait and leaves the stored entry as it was.
func TestReadMemoryRecordLockTimeout(t *testing.T) {
	dir := registryEnv(t)
	id := uuid.NewString()
	recordTestRead(t, cursorWorkerA, id, 41, "A")
	unlock, err := lockSessionsDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	previous := credentialsLockWait
	credentialsLockWait = 0
	t.Cleanup(func() { credentialsLockWait = previous })
	done := make(chan error, 1)
	go func() { done <- RecordRead(cursorWorkerA, readServer, id, 42, "B") }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("recorded while the sessions lock was held")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("RecordRead blocked on a held sessions lock")
	}
	unlock()
	entry, ok, err := LookupRead(cursorWorkerA, readServer, id)
	if err != nil || !ok || entry.Seq != 41 {
		t.Fatalf("entry changed: entry=%+v ok=%v err=%v", entry, ok, err)
	}
}
