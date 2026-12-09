package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/PerpetualSoftware/pad/internal/models"
)

// chatCursorVersion is the file format. A file with another version is
// treated as absent, so the session seeds a fresh one.
const chatCursorVersion = 1

// maxChatCursorBytes bounds what a load reads. A cursor holds a short entry
// per conversation, so a file past this is not one this code wrote.
const maxChatCursorBytes = 1 << 20

// ChatCursorEntry is one conversation's delivery position for a session: the
// highest sequence this session has handled, with the conversation's id so a
// reused number is not mistaken for the same conversation.
type ChatCursorEntry struct {
	ID  string `json:"id"`
	Seq int64  `json:"seq"`
}

// ChatCursor is one session's own delivery position per conversation, kept in
// ~/.pad/chat-cursor/<worker id>.json. It is tagged with the server and
// account it was written for. It holds ids and sequence numbers only, never
// message text.
type ChatCursor struct {
	Version       int                     `json:"version"`
	BaseURL       string                  `json:"base_url"`
	UserID        string                  `json:"user_id"`
	Conversations map[int]ChatCursorEntry `json:"conversations"`
}

// NewChatCursor returns an empty cursor for one server and account.
func NewChatCursor(baseURL, userID string) *ChatCursor {
	return &ChatCursor{Version: chatCursorVersion, BaseURL: baseURL, UserID: userID, Conversations: map[int]ChatCursorEntry{}}
}

// chatCursorDirPath is ~/.pad/chat-cursor, without creating it.
func chatCursorDirPath() (string, error) {
	homeDir, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("get home directory: %w", err)
	}
	return filepath.Join(homeDir, ".pad", "chat-cursor"), nil
}

// ChatCursorPath is the cursor file for one worker id. The id is validated
// before it is joined into a path, so it cannot name anything outside the
// directory.
func ChatCursorPath(worker string) (string, error) {
	if !models.ValidWorkerID(worker) {
		return "", fmt.Errorf("chat cursor: %q is not a worker id", worker)
	}
	dir, err := chatCursorDirPath()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, worker+".json"), nil
}

// Matches reports whether the cursor was written for this server and account.
func (c *ChatCursor) Matches(baseURL, userID string) bool {
	return c != nil && c.BaseURL == baseURL && c.UserID == userID
}

// LoadChatCursor reads a worker's cursor. A missing file, and a file that is
// not a usable cursor (unparseable, another version, untagged, not a regular
// file), return nil with no error: the caller seeds a new one. Any other
// read failure is returned.
func LoadChatCursor(worker string) (*ChatCursor, error) {
	path, err := ChatCursorPath(worker)
	if err != nil {
		return nil, err
	}
	return readChatCursor(path)
}

func readChatCursor(path string) (*ChatCursor, error) {
	f, err := openRegistryFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil
	}
	data, err := io.ReadAll(io.LimitReader(f, maxChatCursorBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxChatCursorBytes {
		return nil, nil
	}
	var cur ChatCursor
	if json.Unmarshal(data, &cur) != nil || cur.Version != chatCursorVersion || cur.BaseURL == "" || cur.UserID == "" {
		return nil, nil
	}
	if cur.Conversations == nil {
		cur.Conversations = map[int]ChatCursorEntry{}
	}
	return &cur, nil
}

// Save writes the cursor, merging it with what is already on disk under the
// sessions-directory lock: for a conversation both know by the same id the
// higher sequence wins, a conversation only the file knows is kept, and for
// a different id this cursor's entry wins. A file written for another server
// or account is replaced, not merged. The merged view is adopted by c, so a
// later save cannot lower a sequence another process on the same worker
// advanced. The write is atomic, the file mode 0600 in a 0700 directory.
func (c *ChatCursor) Save(worker string) error {
	path, err := ChatCursorPath(worker)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if info, err := os.Lstat(dir); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("chat cursor directory %s is a symlink", dir)
	}
	if err := ensurePrivateDir(dir); err != nil {
		return fmt.Errorf("create chat cursor directory: %w", err)
	}
	sessions, err := SessionsDir()
	if err != nil {
		return err
	}
	unlock, err := lockSessionsDir(sessions)
	if err != nil {
		return fmt.Errorf("lock sessions directory: %w", err)
	}
	defer unlock()
	if c.Conversations == nil {
		c.Conversations = map[int]ChatCursorEntry{}
	}
	disk, err := readChatCursor(path)
	if err != nil {
		return err
	}
	if disk.Matches(c.BaseURL, c.UserID) {
		for n, d := range disk.Conversations {
			mine, ok := c.Conversations[n]
			switch {
			case !ok:
				c.Conversations[n] = d
			case mine.ID == d.ID && d.Seq > mine.Seq:
				c.Conversations[n] = d
			}
		}
	}
	c.Version = chatCursorVersion
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal chat cursor: %w", err)
	}
	if err := atomicWriteFile(path, data, 0600); err != nil {
		return fmt.Errorf("write chat cursor: %w", err)
	}
	return nil
}

// RemoveChatCursor deletes a worker's cursor file. A missing file is not an
// error. It takes no lock: prune calls it with the sessions-directory lock
// already held.
func RemoveChatCursor(worker string) error {
	path, err := ChatCursorPath(worker)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// registeredWorkerID is the worker id stored in the registry record at path,
// "" when the record has none or cannot be read.
func registeredWorkerID(path string) string {
	data, err := readRegistryBytes(path)
	if err != nil {
		return ""
	}
	var reg struct {
		WorkerID string `json:"worker_id"`
	}
	if json.Unmarshal(data, &reg) != nil || !models.ValidWorkerID(reg.WorkerID) {
		return ""
	}
	return reg.WorkerID
}
