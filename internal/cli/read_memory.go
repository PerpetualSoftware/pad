package cli

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
)

const (
	readMemoryVersion  = 1
	maxReadMemoryBytes = 1 << 20
	maxReadMemoryItems = 1000
)

// ReadMemory tracks the newest version shown or created for each item ID on one
// server.
type ReadMemory struct {
	Version int                        `json:"version"`
	BaseURL string                     `json:"base_url"`
	Items   map[string]ReadMemoryEntry `json:"items"`
}

type ReadMemoryEntry struct {
	Seq           int64     `json:"seq"`
	ContentSHA256 string    `json:"content_sha256"`
	RecordedAt    time.Time `json:"recorded_at"`
}

// ContentHash hashes the exact API body, including whitespace and line endings.
func ContentHash(content string) string {
	sum := sha256.Sum256([]byte(content))
	return hex.EncodeToString(sum[:])
}

func readMemoryPath(worker string) (string, error) {
	if !models.ValidWorkerID(worker) {
		return "", errors.New("invalid worker ID")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(home, ".pad", "read-memory")
	info, err := os.Lstat(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if err == nil && info.Mode()&os.ModeSymlink != 0 {
		return "", errors.New("read memory directory is a symlink")
	}
	return filepath.Join(dir, worker+".json"), nil
}

func loadReadMemory(path string) (ReadMemory, error) {
	f, err := openRegistryFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return ReadMemory{}, nil
	}
	if err != nil {
		return ReadMemory{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return ReadMemory{}, err
	}
	if !info.Mode().IsRegular() {
		return ReadMemory{}, errors.New("not a regular file")
	}
	data, err := io.ReadAll(io.LimitReader(f, maxReadMemoryBytes+1))
	if err != nil {
		return ReadMemory{}, err
	}
	if len(data) > maxReadMemoryBytes {
		return ReadMemory{}, errors.New("file exceeds 1 MiB")
	}
	var memory ReadMemory
	if json.Unmarshal(data, &memory) != nil || memory.Version != readMemoryVersion || memory.BaseURL == "" || memory.Items == nil {
		return ReadMemory{}, errors.New("invalid read memory file")
	}
	return memory, nil
}

// RecordRead merges a full item read, or a create whose body was stored as
// sent, under the same lock as session pruning, waiting for it only as long as
// the credentials lock does.
func RecordRead(worker, baseURL, itemID string, seq int64, content string) error {
	path, err := readMemoryPath(worker)
	if err != nil {
		return err
	}
	if err := ensurePrivateDir(filepath.Dir(path)); err != nil {
		return err
	}
	sessions, err := SessionsDir()
	if err != nil {
		return err
	}
	// Bounded, like LookupRead: recording is best effort, so a holder that
	// never lets go skips the record instead of hanging the command.
	unlock, err := lockCredentialsRetrying(filepath.Join(sessions, sessionsLockName), true)
	if err != nil {
		return err
	}
	defer unlock()

	// A damaged or oversized file is replaced, not kept: otherwise every later
	// read fails to record and the session's body writes stay unguarded.
	memory, err := loadReadMemory(path)
	if err != nil || memory.BaseURL != baseURL || memory.Items == nil {
		memory = ReadMemory{Version: readMemoryVersion, BaseURL: baseURL, Items: make(map[string]ReadMemoryEntry)}
	}
	if prev, ok := memory.Items[itemID]; ok && prev.Seq > seq {
		return nil
	}
	memory.Items[itemID] = ReadMemoryEntry{Seq: seq, ContentSHA256: ContentHash(content), RecordedAt: time.Now().UTC()}
	if excess := len(memory.Items) - maxReadMemoryItems; excess > 0 {
		ids := slices.SortedFunc(maps.Keys(memory.Items), func(a, b string) int {
			x, y := memory.Items[a], memory.Items[b]
			if order := x.RecordedAt.Compare(y.RecordedAt); order != 0 {
				return order
			}
			return cmp.Compare(x.Seq, y.Seq)
		})
		for _, id := range ids[:excess] {
			delete(memory.Items, id)
		}
	}
	data, err := json.Marshal(memory)
	if err != nil {
		return err
	}
	return atomicWriteFile(path, data, 0600)
}

// LookupRead returns the session's last read on this server. A missing file
// is normal, but an unreadable one needs a warning on an unguarded write.
func LookupRead(worker, baseURL, itemID string) (ReadMemoryEntry, bool, error) {
	path, err := readMemoryPath(worker)
	if err != nil {
		return ReadMemoryEntry{}, false, err
	}
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		return ReadMemoryEntry{}, false, nil
	} else if err != nil {
		return ReadMemoryEntry{}, false, err
	}
	sessions, err := SessionsDir()
	if err != nil {
		return ReadMemoryEntry{}, false, err
	}
	// Use the bounded shared lock on the sessions lock file so a stuck
	// writer cannot hold up an update indefinitely.
	unlock, err := lockCredentialsRetrying(filepath.Join(sessions, sessionsLockName), false)
	if errors.Is(err, errCredentialsLockBusy) {
		return ReadMemoryEntry{}, false, errors.New("session lock timed out")
	}
	if err != nil {
		return ReadMemoryEntry{}, false, err
	}
	defer unlock()
	memory, err := loadReadMemory(path)
	if err != nil || memory.BaseURL != baseURL {
		return ReadMemoryEntry{}, false, err
	}
	entry, ok := memory.Items[itemID]
	// JSON null decodes into a zero entry. Sending seq 0 would turn a
	// damaged local record into a rejected write.
	if ok && (entry.Seq < 1 || len(entry.ContentSHA256) != 2*sha256.Size || entry.RecordedAt.IsZero()) {
		return ReadMemoryEntry{}, false, errors.New("invalid read memory entry")
	}
	return entry, ok, nil
}

// RemoveReadMemory runs under the sessions lock already held by prune.
func RemoveReadMemory(worker string) error {
	path, err := readMemoryPath(worker)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
