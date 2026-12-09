package config

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// A data dir that is not absolute is refused by every reader of
// PAD_DATA_DIR / PAD_DB_PATH, with a message naming the variable, its value
// and where it would have resolved from this directory.
func TestRelativeDataDirIsRefused(t *testing.T) {
	cwd := t.TempDir()
	t.Chdir(cwd)
	abs := func(v string) string { a, _ := filepath.Abs(v); return a }
	for _, tc := range []struct {
		name, dataDir, dbPath string
		want                  string
	}{
		{"relative PAD_DATA_DIR", "data", "",
			`PAD_DATA_DIR must be an absolute path, got "data" (from this directory it would be ` + abs("data") + `)`},
		{"dot-relative PAD_DATA_DIR", "./data", "",
			`PAD_DATA_DIR must be an absolute path, got "./data" (from this directory it would be ` + abs("./data") + `)`},
		{"unexpanded tilde gets the hint", "~/data", "",
			`PAD_DATA_DIR must be an absolute path, got "~/data" (from this directory it would be ` + abs("~/data") + `) The leading ~ was not expanded by your shell; use $HOME or the full path.`},
		{"relative PAD_DB_PATH", "", "db/pad.db",
			`PAD_DB_PATH must be an absolute path, got "db/pad.db" (from this directory it would be ` + abs("db/pad.db") + `)`},
		{"relative PAD_DB_PATH beats an absolute PAD_DATA_DIR", filepath.Join(cwd, "d"), "pad.db",
			`PAD_DB_PATH must be an absolute path, got "pad.db" (from this directory it would be ` + abs("pad.db") + `)`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			t.Setenv("PAD_DATA_DIR", tc.dataDir)
			t.Setenv("PAD_DB_PATH", tc.dbPath)

			check := func(what string, err error) {
				t.Helper()
				if err == nil {
					t.Fatalf("%s accepted a relative data dir", what)
				}
				if !errors.Is(err, ErrRelativeDataDir) {
					t.Fatalf("%s: errors.Is(%v, ErrRelativeDataDir) = false", what, err)
				}
				if err.Error() != tc.want {
					t.Fatalf("%s message:\n got %q\nwant %q", what, err.Error(), tc.want)
				}
			}

			cfg, err := Load()
			if cfg != nil {
				t.Fatalf("Load returned a config beside the refusal: %+v", cfg)
			}
			check("Load", err)
			check("CheckDataDir", CheckDataDir())
			armed, err := LoadPushConfigAutoArm()
			if armed != nil {
				t.Fatalf("LoadPushConfigAutoArm returned a value beside the refusal: %v", *armed)
			}
			check("LoadPushConfigAutoArm", err)
			_, err = userConfigPath()
			check("userConfigPath", err)

			// The refusal comes before anything is created on disk.
			entries, err := os.ReadDir(cwd)
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 0 {
				t.Fatalf("a refused Load left %d entries in the working directory (first %q)", len(entries), entries[0].Name())
			}
		})
	}
}

// An absolute data dir is accepted, including an absolute PAD_DB_PATH beside
// a relative PAD_DATA_DIR: PAD_DB_PATH wins, so the relative value is moot.
func TestAbsoluteDataDirIsAccepted(t *testing.T) {
	cwd := t.TempDir()
	t.Chdir(cwd)
	for _, tc := range []struct {
		name, dataDir, dbPath, wantDir string
	}{
		{"absolute PAD_DB_PATH beside a relative PAD_DATA_DIR", "data", filepath.Join(cwd, "x", "pad.db"), filepath.Join(cwd, "x")},
		{"both absolute", filepath.Join(cwd, "a"), filepath.Join(cwd, "b", "pad.db"), filepath.Join(cwd, "b")},
		{"absolute PAD_DATA_DIR", filepath.Join(cwd, "d"), "", filepath.Join(cwd, "d")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			t.Setenv("PAD_DATA_DIR", tc.dataDir)
			t.Setenv("PAD_DB_PATH", tc.dbPath)
			cfg, err := Load()
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if cfg.DataDir != tc.wantDir {
				t.Fatalf("DataDir = %q, want %q", cfg.DataDir, tc.wantDir)
			}
			if err := CheckDataDir(); err != nil {
				t.Fatalf("CheckDataDir: %v", err)
			}
			if _, err := LoadPushConfigAutoArm(); err != nil {
				t.Fatalf("LoadPushConfigAutoArm: %v", err)
			}
			path, err := userConfigPath()
			if err != nil {
				t.Fatalf("userConfigPath: %v", err)
			}
			if path != filepath.Join(tc.wantDir, "config.toml") {
				t.Fatalf("userConfigPath = %q, want %q", path, filepath.Join(tc.wantDir, "config.toml"))
			}
		})
	}

	t.Run("neither set", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("PAD_DATA_DIR", "")
		t.Setenv("PAD_DB_PATH", "")
		if _, err := Load(); err != nil {
			t.Fatalf("Load: %v", err)
		}
		if err := CheckDataDir(); err != nil {
			t.Fatalf("CheckDataDir: %v", err)
		}
	})
}

// Windows: a drive-relative path ("C:data") and a rooted one with no drive
// ("\\data") are not absolute there, so they are refused.
func TestWindowsNonAbsoluteDataDirIsRefused(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows path semantics")
	}
	t.Chdir(t.TempDir())
	for _, v := range []string{`C:data`, `\data`} {
		t.Setenv("HOME", t.TempDir())
		t.Setenv("PAD_DATA_DIR", v)
		t.Setenv("PAD_DB_PATH", "")
		if _, err := userConfigPath(); !errors.Is(err, ErrRelativeDataDir) {
			t.Fatalf("userConfigPath accepted %q: %v", v, err)
		}
		if _, err := Load(); !errors.Is(err, ErrRelativeDataDir) {
			t.Fatalf("Load accepted %q: %v", v, err)
		}
	}
}
