package cli

// Per-server credentials store (TASK-1228 / IDEA-1226).
//
// `~/.pad/credentials.json` previously held a single login blob:
//
//   {"server_url": "...", "token": "padsess_...", "user_id": "...", ...}
//
// That works for one Pad instance per developer machine, but breaks the
// real workflow of one developer on multiple instances (apm/ → cloud,
// target/ → local, testing/ → staging). Switching among them with
// `pad init --url <other>` would clobber the single entry, so going back
// to a previously-authed server meant logging in again.
//
// v2 keys credentials by canonical server URL:
//
//   {
//     "version": 2,
//     "credentials": {
//       "https://app.getpad.dev":      {"token": "...", "user_id": "...", ...},
//       "http://127.0.0.1:7777":       {"token": "...", "user_id": "...", ...},
//       "https://pad-staging:7777":    {"token": "...", "user_id": "...", ...}
//     }
//   }
//
// Reads transparently migrate v1 → v2 in memory; the next Save writes v2.
// We deliberately do NOT save-on-read so reads stay side-effect free —
// the migration becomes durable on the first login/logout/setup.
//
// Single-server users see no behavior change: one entry, same shape per
// entry, identical UX.
//
// v3 adds named profiles (#879, TASK-5255), several logins per server, beside
// the v2 map rather than inside it:
//
//   {
//     "version": 3,
//     "credentials": {"https://app.getpad.dev": {"token": "...", ...}},
//     "profiles":    {"https://app.getpad.dev": {"bot": {"token": "...", ...}}}
//   }
//
// The default profile stays exactly where v2 has it, so an older pad on the
// same machine still reads the default login. Without a named profile the
// file is written as v2, byte for byte. Residual: an older pad that SAVES
// (login, logout, setup) does not know "profiles" and drops it. profile.go
// says how a command chooses its profile.
//
// No top-level `default` field. The configured server URL
// (cfg.BaseURL() from ~/.pad/config.toml or --url) is always the
// authoritative answer for "which server am I targeting" — a separate
// `default` would create a second source of truth and the split-brain
// bugs that follow. For the same reason the file stores no current profile.

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/user"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// credentialsVersion is what new saves write, and credentialsVersionProfiles
// what they write once a named profile is saved. Bump and add a migration
// branch in LoadStore when the on-disk shape changes.
const (
	credentialsVersion         = 2
	credentialsVersionProfiles = 3
)

// Credentials is the per-server login blob. The `server_url` JSON tag is
// kept (with omitempty) so v1 files still parse during the migration
// path; in v2 the URL is the map key and the field is redundant — Set
// mirrors the key into the field so consumers reading the value alone
// still see a consistent ServerURL.
type Credentials struct {
	ServerURL string `json:"server_url,omitempty"`
	Token     string `json:"token"`
	UserID    string `json:"user_id"`
	Email     string `json:"email"`
	Name      string `json:"name"`
}

// CredentialStore is the on-disk shape of `~/.pad/credentials.json` (v2, or
// v3 with named profiles). Keyed by canonical server URL (trailing slash +
// surrounding whitespace stripped — see normalizeServerURL).
type CredentialStore struct {
	Version int `json:"version"`
	// Credentials holds the default profile's login per server.
	Credentials map[string]*Credentials `json:"credentials"`
	// Profiles holds the named profiles' logins, by server URL then name.
	Profiles map[string]map[string]*Credentials `json:"profiles,omitempty"`
}

// CredentialsPath returns ~/.pad/credentials.json.
func CredentialsPath() (string, error) {
	homeDir, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("get home directory: %w", err)
	}
	return filepath.Join(homeDir, ".pad", "credentials.json"), nil
}

// credentialsPath is retained for internal call sites.
func credentialsPath() (string, error) {
	return CredentialsPath()
}

// LoadStore reads the credentials file and returns a usable
// CredentialStore. Returns an empty (but non-nil) store if the file
// doesn't exist — that's not an error, just "nothing logged in
// anywhere." Migrates v1 single-blob format to v2 in memory; v1 files
// stay v1 on disk until the first Save (which always writes v2).
//
// LoadStore is the only intended way to read credentials. Internal
// callers that need a single server's entry should call
// LoadStore().Get(url), which reads the active profile.
//
// It reads under a shared lock on credentials.json.lock (BUG-3649), so it
// never sees a save half-written: Save writes in place, as os.WriteFile
// did, under the exclusive side of the same lock.
func LoadStore() (*CredentialStore, error) {
	var store *CredentialStore
	err := withCredentialsLock(false, func(path string, locked bool) error {
		var err error
		if locked {
			store, err = loadStoreLocked(path)
		} else {
			store, err = loadStoreUnlocked(path)
		}
		return err
	})
	// A read is only a read: an empty file it could not tell from a save in
	// progress is answered as no credentials, as before (BUG-3828). The worst
	// case is a spurious "not logged in"; only UpdateStore must not act on it.
	if errors.Is(err, errNoCredentialsDir) || errors.Is(err, errCredentialsEmptyUnlocked) {
		return newEmptyStore(), nil
	}
	return store, err
}

// loadStoreLocked is LoadStore for a caller that holds the credentials lock.
//
// Holding the lock does not rule out a save in progress: a writer that waited
// out credentialsLockWait saves without it (BUG-3829), truncating in place
// before it writes. So an empty file is re-read with loadStoreUnlocked's
// bound before it is believed. One that stays empty is a genuinely empty
// file (a crash between a save's truncate and its write leaves one) and
// loads as an empty store, so login keeps working over it. Residual: an
// unlocked writer that stalls longer than the re-read bound (about 200ms)
// between its truncate and its write is still read as empty, and an
// UpdateStore landing there saves over it.
//
// A genuinely empty file pays the bound once per process, not once per load:
// emptyConfirmed remembers the file state it was confirmed for.
func loadStoreLocked(path string) (*CredentialStore, error) {
	for i := 0; ; i++ {
		data, err := readCredentialsFile(path)
		if err != nil {
			if os.IsNotExist(err) {
				return newEmptyStore(), nil
			}
			return nil, withForeignOwnerHint(path, fmt.Errorf("read credentials: %w", err))
		}
		if len(strings.TrimSpace(string(data))) != 0 {
			return parseStore(data)
		}
		fi, serr := os.Stat(path)
		if serr == nil && emptyConfirmed.matches(path, fi) {
			return newEmptyStore(), nil
		}
		if i >= credentialsEmptyRereads {
			// A stat that shows a body means a save wrote between the last read
			// and the stat: read once more rather than answer empty (BUG-3838).
			if serr == nil && fi.Size() != 0 && i == credentialsEmptyRereads {
				continue
			}
			if serr == nil {
				emptyConfirmed.set(path, fi)
			}
			return newEmptyStore(), nil
		}
		time.Sleep(credentialsEmptyRereadPause)
	}
}

// emptyConfirmed is the empty credentials file a locked load already waited
// out (BUG-3829). A save sets the file's mtime to now before it truncates
// (writeFileInPlace0600), even when the file is already empty, so a later
// empty read of a file a save is rewriting does not match and is re-read
// again. The save sets it explicitly because the truncate alone is not
// enough everywhere: ftruncate(0) of an empty file moved mtime on ext4
// (Linux 6.17), but POSIX requires that only when the size changes, and
// macOS and Windows were never measured (BUG-3838). Residuals: a save by a
// pad built before BUG-3838, or one whose touch fails (a foreign-owned
// file), relies on the truncate as before.
//
// Only a file whose mtime is emptyConfirmedMinAge older than the confirmation
// is remembered. A later save is stamped no earlier than the confirmation, so
// on a filesystem with coarse timestamps it could otherwise land in the same
// tick and leave the mtime unchanged. A file emptied within the
// last two seconds just pays the re-read bound on each load until it ages.
// So does a file whose mtime is in the future (clock skew): the age
// check reads it as recent and never remembers it. That errs toward the
// re-read, which is the safe side, at the cost of the bound on every load.
var emptyConfirmed confirmedEmptyFile

const emptyConfirmedMinAge = 2 * time.Second

type confirmedEmptyFile struct {
	mu   sync.Mutex
	path string
	fi   fs.FileInfo
}

func (c *confirmedEmptyFile) matches(path string, fi fs.FileInfo) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.fi != nil && c.path == path && fi.Size() == 0 &&
		os.SameFile(c.fi, fi) && c.fi.ModTime().Equal(fi.ModTime())
}

func (c *confirmedEmptyFile) set(path string, fi fs.FileInfo) {
	// The stat follows the empty read, so a save can complete in between: only
	// a state that is itself empty is remembered.
	if fi != nil && (fi.Size() != 0 || time.Since(fi.ModTime()) < emptyConfirmedMinAge) {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.path, c.fi = path, fi
}

// errCredentialsEmptyUnlocked is loadStoreUnlocked's answer for a file that
// stayed empty on every re-read: unknown, not empty (BUG-3828).
var errCredentialsEmptyUnlocked = errors.New("credentials file is empty and could not be read under the lock; another pad process may be writing it")

// credentialsEmptyRereads and credentialsEmptyRereadPause bound how long a
// read waits for an empty credentials file to fill, with the lock or without
// it (BUG-3828, BUG-3829).
// Variables so a test can shorten them.
var (
	credentialsEmptyRereads     = 10
	credentialsEmptyRereadPause = 20 * time.Millisecond
)

// loadStoreUnlocked is loadStoreLocked for a caller that could not take the
// lock (BUG-3828). Save truncates in place before it writes, so an empty file
// read without the lock may be another process's save caught between the two,
// not an empty store. It is re-read a bounded number of times; one that stays
// empty is errCredentialsEmptyUnlocked, never an empty store, so UpdateStore
// cannot save a store built from it over every other server's entry.
func loadStoreUnlocked(path string) (*CredentialStore, error) {
	for i := 0; ; i++ {
		data, err := readCredentialsFile(path)
		if err != nil {
			if os.IsNotExist(err) {
				return newEmptyStore(), nil
			}
			return nil, withForeignOwnerHint(path, fmt.Errorf("read credentials: %w", err))
		}
		if len(strings.TrimSpace(string(data))) != 0 {
			return parseStore(data)
		}
		if i >= credentialsEmptyRereads {
			return nil, errCredentialsEmptyUnlocked
		}
		time.Sleep(credentialsEmptyRereadPause)
	}
}

// readCredentialsFile is os.ReadFile, a variable so a test can count the
// re-reads and change the file between them (BUG-3828).
var readCredentialsFile = os.ReadFile

// parseStore parses a non-empty credentials file, v1 or v2.
func parseStore(data []byte) (*CredentialStore, error) {

	// Detect format. v1 has a top-level `token` string; v2 has a
	// top-level `credentials` object. Probe with a generic map so a
	// garbage file fails loudly here rather than silently parsing as
	// "empty v2."
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(data, &probe); err != nil {
		return nil, fmt.Errorf("parse credentials: %w", err)
	}
	if _, hasToken := probe["token"]; hasToken {
		return migrateV1(data)
	}
	return parseV2(data)
}

// migrateV1 reads a v1 single-blob file and returns an in-memory v2 store
// keyed by the legacy ServerURL. A v1 file with an empty server_url is
// treated as "no usable credentials" (returns an empty store) — that's
// the only safe interpretation, since we have no key to file the entry
// under. The on-disk file is unchanged; callers triggering Save (login,
// logout, setup) will write v2.
func migrateV1(data []byte) (*CredentialStore, error) {
	var legacy Credentials
	if err := json.Unmarshal(data, &legacy); err != nil {
		return nil, fmt.Errorf("parse v1 credentials: %w", err)
	}
	store := newEmptyStore()
	if normalizeServerURL(legacy.ServerURL) != "" && legacy.Token != "" {
		// The default profile, whichever one this command selected.
		if err := store.SetProfile(legacy.ServerURL, DefaultProfile, &legacy); err != nil {
			return nil, err
		}
	}
	return store, nil
}

// parseV2 unmarshals a v2 or v3 file. Tolerates a missing or zero version
// field and a nil credentials map by normalizing both — anything else
// (malformed JSON, wrong types) surfaces as an error.
func parseV2(data []byte) (*CredentialStore, error) {
	var store CredentialStore
	if err := json.Unmarshal(data, &store); err != nil {
		return nil, fmt.Errorf("parse v2 credentials: %w", err)
	}
	if store.Credentials == nil {
		store.Credentials = map[string]*Credentials{}
	}
	if store.Version == 0 {
		store.Version = credentialsVersion
	}
	return &store, nil
}

func newEmptyStore() *CredentialStore {
	return &CredentialStore{
		Version:     credentialsVersion,
		Credentials: map[string]*Credentials{},
	}
}

// Get returns the active profile's credential for the given server URL, or
// nil if none exists (see GetProfile). An invalid active profile name also
// returns nil, never the default login. Nil-receiver safe — callers can write
// `store.Get(url)` without a prior nil check on store.
func (s *CredentialStore) Get(serverURL string) *Credentials {
	name, err := ActiveProfile()
	if err != nil {
		return nil
	}
	return s.GetProfile(serverURL, name)
}

// Set adds or replaces the active profile's credential for the given server
// URL (see SetProfile). Under an invalid active profile name it changes
// nothing, and UpdateStore and Save refuse with the reason.
func (s *CredentialStore) Set(serverURL string, c *Credentials) {
	if name, err := ActiveProfile(); err == nil {
		_ = s.SetProfile(serverURL, name, c)
	}
}

// Delete removes the active profile's credential for the given server URL
// (see DeleteProfile). No-op under an invalid active profile name.
func (s *CredentialStore) Delete(serverURL string) {
	if name, err := ActiveProfile(); err == nil {
		s.DeleteProfile(serverURL, name)
	}
}

// GetProfile returns the named profile's credential for the given server URL,
// or nil if none exists: it never falls back to another profile. URL is
// canonicalized (trailing slash + whitespace stripped) before lookup.
func (s *CredentialStore) GetProfile(serverURL, name string) *Credentials {
	if s == nil {
		return nil
	}
	key := normalizeServerURL(serverURL)
	if name == DefaultProfile {
		return s.Credentials[key]
	}
	return s.Profiles[key][name]
}

// SetProfile adds or replaces the named profile's credential for the given
// server URL. The canonical URL is mirrored into the value's ServerURL field
// so a caller reading the credential standalone still sees a consistent URL.
// An invalid name is an error. Passing a nil credential is a no-op (use
// DeleteProfile to remove).
func (s *CredentialStore) SetProfile(serverURL, name string, c *Credentials) error {
	if err := ValidateProfileName(name); err != nil {
		return err
	}
	if c == nil {
		return nil
	}
	key := normalizeServerURL(serverURL)
	c.ServerURL = key
	if name == DefaultProfile {
		if s.Credentials == nil {
			s.Credentials = map[string]*Credentials{}
		}
		s.Credentials[key] = c
		return nil
	}
	if s.Profiles == nil {
		s.Profiles = map[string]map[string]*Credentials{}
	}
	if s.Profiles[key] == nil {
		s.Profiles[key] = map[string]*Credentials{}
	}
	s.Profiles[key][name] = c
	return nil
}

// DeleteProfile removes the named profile's credential for the given server
// URL. No-op if the entry isn't present, or if the receiver is nil.
func (s *CredentialStore) DeleteProfile(serverURL, name string) {
	if s == nil {
		return
	}
	key := normalizeServerURL(serverURL)
	if name == DefaultProfile {
		delete(s.Credentials, key)
		return
	}
	delete(s.Profiles[key], name)
	s.pruneProfiles()
}

// ProfileNames returns the profiles with a login saved for the given server
// URL, sorted, with DefaultProfile first when present.
func (s *CredentialStore) ProfileNames(serverURL string) []string {
	if s == nil {
		return nil
	}
	key := normalizeServerURL(serverURL)
	var names []string
	for name, c := range s.Profiles[key] {
		// A hand-edited file may hold names no command can select.
		if c != nil && name != DefaultProfile && ValidateProfileName(name) == nil {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	if s.Credentials[key] != nil {
		names = append([]string{DefaultProfile}, names...)
	}
	return names
}

// pruneProfiles drops null entries and emptied servers, so a file whose last
// named profile is gone is written as v2 again.
func (s *CredentialStore) pruneProfiles() {
	for key, named := range s.Profiles {
		for name, c := range named {
			if c == nil {
				delete(named, name)
			}
		}
		if len(named) == 0 {
			delete(s.Profiles, key)
		}
	}
}

// Save writes the store to disk in v2 format (v3 when it holds a named
// profile), restricted to the current user (mode 0600 on POSIX; a protected
// owner-only DACL on Windows, BUG-3807). Always writes the current version —
// even if the store was loaded from v1, this is the migration moment. An
// invalid active profile name is an error: Set changed nothing under it.
//
// The write is in place, the shape os.WriteFile had, so a symlinked,
// bind-mounted, foreign-owned or ACL-carrying credentials.json, or one in a
// read-only directory, keeps working as it did (option B on BUG-3649: an
// atomic temp-plus-rename was worse than os.WriteFile for each of those).
// What changes is privacy and readers. os.WriteFile applied 0600 only when
// it CREATED the file, so an existing loose-mode file kept its mode with
// fresh tokens in it (BUG-3648), and on Windows chmod does not restrict ACL
// access (BUG-3807); Save applies 0600 and the Windows owner-only DACL before
// it truncates or writes, warning once on credentialsLockWarning if restricting
// a file we own fails while still completing the save. And it writes under the
// exclusive side of the credentials lock, so LoadStore, which reads under the
// shared side, never sees the truncated file of a save that took the lock. A
// save that waited the lock out writes without it, and its truncate can be
// read; loadStoreLocked re-reads an empty file for that (BUG-3829).
//
// Save alone does not stop two processes losing each other's entries; a
// load-modify-save goes through UpdateStore. Never call Save, LoadStore,
// UpdateStore or WipeCredentialsFile from an UpdateStore callback: they take
// the same lock and would wait on it forever (flock is per open file, so
// this process's own hold blocks them too).
func (s *CredentialStore) Save() error {
	if _, err := ActiveProfile(); err != nil {
		return err
	}
	return withCredentialsLock(true, func(path string, _ bool) error {
		return s.saveLocked(path)
	})
}

// saveLocked is Save for a caller that holds the credentials lock.
func (s *CredentialStore) saveLocked(path string) error {
	s.pruneProfiles()
	s.Version = credentialsVersion
	if len(s.Profiles) > 0 {
		s.Version = credentialsVersionProfiles
	}
	if s.Credentials == nil {
		s.Credentials = map[string]*Credentials{}
	}

	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal credentials: %w", err)
	}
	if err := writeFileInPlace0600(path, data); err != nil {
		return withForeignOwnerHint(path, fmt.Errorf("write credentials: %w", err))
	}
	return nil
}

// withForeignOwnerHint appends an actionable chown command when a credentials
// read or write fails with a permission error and credentials.json or
// credentials.json.lock is owned by another Unix user (BUG-3807). It names
// only the files that exist and are foreign-owned, shell-quoted so the command
// can be pasted as is. The returned error keeps wrapping err so
// errors.Is(err, fs.ErrPermission) still holds.
func withForeignOwnerHint(path string, err error) error {
	if !errors.Is(err, fs.ErrPermission) {
		return err
	}
	foreign := foreignOwnedCredentials(path)
	if len(foreign) == 0 {
		return err
	}
	quoted := make([]string, len(foreign))
	for i, p := range foreign {
		quoted[i] = shellQuote(p)
	}
	return fmt.Errorf("%w (%s owned by another user, probably from running pad with sudo; fix it with: sudo chown %s %s)",
		err, strings.Join(foreign, " and "), shellQuote(currentUsername()), strings.Join(quoted, " "))
}

// shellQuote single-quotes s for a POSIX shell.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func currentUsername() string {
	if u, err := user.Current(); err == nil && u.Username != "" {
		return u.Username
	}
	return strconv.Itoa(os.Getuid())
}

// writeFileInPlace0600 writes data over path in place, following a symlink,
// as os.WriteFile did. A regular file is made 0600 on POSIX and given a
// protected owner-only DACL on Windows (BUG-3807) before it is touched,
// truncated or written, so new tokens never land under looser access on a file
// we own. On a file we cannot chmod (a foreign-owned file we may write) the
// write goes ahead silently, as os.WriteFile's did; if restricting access via
// restrictCredentials fails on a file owned by the current user, one warning is
// written to credentialsLockWarning and the save still completes (BUG-3807).
// Anything else a link may point at (/dev/null, a FIFO) is neither restricted
// nor truncated, as O_TRUNC leaves it, and the sync is best effort since
// os.WriteFile never synced: a target os.WriteFile could write stays writable.
//
// A failed stat fails the write before anything is written (BUG-3810): it
// cannot say whether the target is a regular file to truncate, and writing
// a shorter body without the truncate would leave the old tail behind.
func writeFileInPlace0600(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE, 0600)
	if err != nil {
		return err
	}
	fi, err := statOpenFile(f)
	if err != nil {
		_ = f.Close()
		return err
	}
	if fi.Mode().IsRegular() {
		_ = f.Chmod(0600)
		if err := restrictCredentials(path); err != nil && credentialsFileOwnedByUs(path) {
			fmt.Fprintf(credentialsLockWarning, "warning: could not restrict access to %s to the current user (%v); saving credentials anyway\n", path, err)
		}
		// The mtime is set before the truncate, so a reader's emptyConfirmed
		// memo stops matching even when the file is already empty: POSIX moves
		// mtime on ftruncate only when the size changes, and Windows'
		// SetEndOfFile need not either (BUG-3838). Best effort, like the chmod:
		// a foreign-owned file we may write but not touch keeps that residual.
		_ = touchCredentialsFile(f, path)
		if err := truncateCredentialsFile(f, 0); err != nil {
			_ = f.Close()
			return err
		}
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	_ = f.Sync()
	return f.Close()
}

// restrictCredentials is restrictCredentialsFile, swappable so a test can force
// an access-restriction failure on any OS (BUG-3807).
var restrictCredentials = restrictCredentialsFile

// statOpenFile is f.Stat, a variable so a test can fail it (BUG-3810).
var statOpenFile = (*os.File).Stat

// truncateCredentialsFile is f.Truncate, a variable so a test can stall a
// save between its truncate and its write, and give the truncate the
// semantics of a platform where it leaves an empty file's mtime alone
// (BUG-3838).
var truncateCredentialsFile = (*os.File).Truncate

// credentialsLockWarning is where a write that could not take the lock says
// so; a variable so a test can read it.
var credentialsLockWarning io.Writer = os.Stderr

// withCredentialsLock runs fn with the path of credentials.json while
// holding credentials.json.lock: exclusive for a write, shared for a read.
// fn is told whether it holds the lock: a read without it cannot tell an
// empty file from a save in progress (BUG-3828). A read with it can tell only
// up to a bound, since a writer that waited out the lock saves without it
// (BUG-3829, loadStoreLocked).
//
// The lock sits on top of what os.WriteFile and os.ReadFile did and is never
// the reason a working command fails (BUG-3649): when it cannot be
// taken for any reason (a read-only or foreign-owned ~/.pad, a lock file a
// sudo run left behind, a filesystem without flock such as NFS without
// lockd), fn runs unlocked, as before. A write says so on stderr; a read
// stays quiet, because every pad command reads. EINTR is retried first. A
// read whose directory does not exist has nothing to read and returns
// errNoCredentialsDir rather than creating it.
func withCredentialsLock(exclusive bool, fn func(path string, locked bool) error) error {
	path, err := credentialsPath()
	if err != nil {
		return err
	}
	if exclusive {
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return fmt.Errorf("create credentials directory: %w", err)
		}
	}
	unlock, err := lockCredentialsRetrying(path+".lock", exclusive)
	if !exclusive && errors.Is(err, fs.ErrNotExist) {
		// No ~/.pad when the lock was opened. If it is still absent there is
		// nothing to read, and the read is decided here, without opening a
		// file a save may since have created. If a save created it in between,
		// its lock exists now (Save creates the lock before the file), so take
		// it rather than read a file that save may be truncating.
		if _, serr := os.Stat(filepath.Dir(path)); errors.Is(serr, fs.ErrNotExist) {
			return errNoCredentialsDir
		}
		unlock, err = lockCredentialsRetrying(path+".lock", exclusive)
	}
	if err != nil {
		if exclusive {
			fmt.Fprintf(credentialsLockWarning, "warning: could not lock %s (%v); saving credentials without it\n", path+".lock", err)
		}
		return fn(path, false)
	}
	defer unlock()
	return fn(path, true)
}

// lockCredentials is lockCredentialsFile, swappable so a test can make the
// lock fail the way a filesystem without flock does.
var lockCredentials = lockCredentialsFile

// errCredentialsLockBusy is the platform lock's answer when another process
// holds it; the lock is only ever tried without blocking.
var errCredentialsLockBusy = errors.New("credentials lock is held by another process")

// credentialsLockWait bounds how long a busy lock is waited for. A holder
// that never lets go (a stopped process, a hung NFS lock) must not hang every
// pad command, so after this the caller proceeds unlocked.
// A variable so a test can shorten it.
var credentialsLockWait = 5 * time.Second

// lockCredentialsRetrying takes the lock, retrying a busy lock until
// credentialsLockWait passes and an interrupted call (EINTR) a few times.
func lockCredentialsRetrying(lockPath string, exclusive bool) (func(), error) {
	deadline := time.Now().Add(credentialsLockWait)
	interrupts := 0
	for {
		unlock, err := lockCredentials(lockPath, exclusive)
		switch {
		case errors.Is(err, syscall.EINTR) && interrupts < 4:
			interrupts++
		case errors.Is(err, errCredentialsLockBusy) && time.Now().Before(deadline):
			time.Sleep(20 * time.Millisecond)
		default:
			return unlock, err
		}
	}
}

// errNoCredentialsDir is a read's answer when ~/.pad does not exist: no
// credentials, decided without touching the file.
var errNoCredentialsDir = errors.New("no credentials directory")

// UpdateStore is the load-modify-save for credentials.json, under the
// exclusive credentials lock (BUG-3649): two `pad auth login` runs for
// different servers each used to load the same snapshot and save it with
// their own entry, so the second dropped the first's. fn mutates the
// freshly loaded store; when it returns an error nothing is saved. fn must
// not call Save, LoadStore, UpdateStore or WipeCredentialsFile (see Save);
// nothing slow (a network call) belongs inside it either, since the lock is
// held for the whole call.
//
// Without the lock, an empty file is not loaded as an empty store
// (BUG-3828): it may be another process's save between its truncate and its
// write, and saving fn's change over it would wipe every other server's
// credentials. UpdateStore re-reads it, and if it stays empty refuses with
// errCredentialsEmptyUnlocked and saves nothing. With the lock it re-reads
// too, since a writer that waited out the lock may be mid-save, and then
// treats one that stays empty as empty (BUG-3829, loadStoreLocked).
//
// An invalid active profile name fails here, before fn runs: Set and Delete
// have no error to return, and a save that silently kept nothing would lose a
// new login (TASK-5255).
func UpdateStore(fn func(*CredentialStore) error) error {
	if _, err := ActiveProfile(); err != nil {
		return err
	}
	return withCredentialsLock(true, func(path string, locked bool) error {
		var store *CredentialStore
		var err error
		if locked {
			store, err = loadStoreLocked(path)
		} else {
			store, err = loadStoreUnlocked(path)
		}
		if errors.Is(err, errCredentialsEmptyUnlocked) {
			return fmt.Errorf("%w; nothing was saved, retry (if it persists with no other pad running, remove the empty %s)", err, path)
		}
		if err != nil {
			return err
		}
		if err := fn(store); err != nil {
			return err
		}
		return store.saveLocked(path)
	})
}

// WipeCredentialsFile removes ~/.pad/credentials.json entirely. Distinct
// from CredentialStore.Delete (which removes a single server's entry)
// — used by tests and any future "pad auth wipe" that wants a clean
// slate. Silently succeeds if the file is already absent.
//
// Under the exclusive lock, so it cannot land in the middle of a save
// (BUG-3649). Never call it from an UpdateStore callback.
func WipeCredentialsFile() error {
	// No ~/.pad, nothing to wipe: answered without creating it, which on a
	// read-only home would fail where the wipe used to succeed.
	if path, err := credentialsPath(); err == nil {
		if _, err := os.Stat(filepath.Dir(path)); errors.Is(err, fs.ErrNotExist) {
			return nil
		}
	}
	return withCredentialsLock(true, func(path string, _ bool) error {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("delete credentials: %w", err)
		}
		return nil
	})
}

// normalizeServerURL canonicalizes a server URL for use as a credential
// key. Trailing slash and surrounding whitespace are stripped; nothing
// else is touched (no scheme normalization, no port-canonicalization
// — those are deliberate, since differently-spelled URLs may legitimately
// reach different servers). Mirrors normalizeURL in cmd/pad/server_info.go
// so the two stay consistent.
func normalizeServerURL(u string) string {
	return strings.TrimRight(strings.TrimSpace(u), "/")
}
