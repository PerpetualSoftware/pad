package cli

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"

	"github.com/BurntSushi/toml"
)

// PadToml represents the per-project workspace link file.
type PadToml struct {
	Workspace string `toml:"workspace"`
	// URL is the base URL of the Pad server hosting this workspace (e.g.
	// "https://app.getpad.dev" or a self-hosted remote). When set, it
	// overrides the user's global ~/.pad/config.toml URL so the directory
	// targets the right server regardless of which workspace the user's
	// default config points at. Empty for local-mode workspaces (the
	// default loopback server is implied). See BUG-1535.
	URL       string `toml:"url,omitempty"`
	AgentName string `toml:"agent_name,omitempty"` // optional: identifies which AI agent is acting
	// Push carries per-repository push/consent settings (PLAN-2613 S2).
	// A pointer so an absent `[push]` table is distinguishable from one
	// written with every field at its zero value — though for AutoArm the
	// two mean the same thing (not opted in), the distinction keeps the
	// door open for future push settings where it would matter, and lets
	// PadTomlAutoArm answer without a second nil check leaking out.
	Push *PadTomlPush `toml:"push,omitempty"`
}

// PadTomlPush is the `[push]` table in a repository's .pad.toml
// (PLAN-2613 S2, D4).
type PadTomlPush struct {
	// AutoArm, when true, opts THIS repository's sessions into arming at
	// connect — declaring consent to receive `pad push` notifications
	// without an explicit in-session `pad session arm` (D4). It is the
	// ONLY per-repo enabler, and it lives in a committed file on purpose:
	// D4's "explicit file edit = deliberate act" is the whole consent
	// story for the auto path. Default (absent/false) is not opted in —
	// see ResolveAutoArm for how a per-user setting can veto a true here
	// but nothing can turn arming on machine-wide.
	AutoArm bool `toml:"auto_arm"`
}

// PadTomlAutoArm reports whether this .pad.toml opts the repository into
// auto-arm. Nil-safe: a nil *PadToml (no workspace linked) or a missing
// `[push]` table both read as "not opted in", so callers need no guard.
func (p *PadToml) PadTomlAutoArm() bool {
	return p != nil && p.Push != nil && p.Push.AutoArm
}

// DetectWorkspace returns flagOverride when set, otherwise the workspace of
// the directory's link file (see FindWorkspaceLink).
func DetectWorkspace(flagOverride string) (string, error) {
	if flagOverride != "" {
		return flagOverride, nil
	}
	link, err := FindWorkspaceLink()
	if err != nil {
		return "", err
	}
	if link == nil {
		return "", fmt.Errorf("no workspace linked. Run 'pad workspace init' to create one")
	}
	return link.Workspace, nil
}

// FindWorkspaceLink walks up from cwd to the nearest .pad.toml that names a
// workspace and returns that whole file, so the workspace and the url always
// come from the same place (BUG-5584). Files without a workspace are skipped.
// Returns nil if no file names one, and an error if a file on the way cannot
// be parsed.
func FindWorkspaceLink() (*PadToml, error) {
	return nearestPadToml(func(p *PadToml) bool { return p.Workspace != "" })
}

// LoadPadToml finds and reads the nearest .pad.toml by walking up from cwd.
// Returns nil if no .pad.toml is found (not an error). Use it for settings
// such as agent_name and [push]; use FindWorkspaceLink for workspace and url.
func LoadPadToml() (*PadToml, error) {
	return nearestPadToml(func(*PadToml) bool { return true })
}

// nearestPadToml returns the first .pad.toml, from cwd up, that accept takes.
func nearestPadToml(accept func(*PadToml) bool) (*PadToml, error) {
	dir, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	for {
		configPath := filepath.Join(dir, ".pad.toml")
		if _, err := os.Stat(configPath); err == nil {
			var cfg PadToml
			if _, err := toml.DecodeFile(configPath, &cfg); err != nil {
				return nil, fmt.Errorf("parse %s: %w", configPath, err)
			}
			if accept(&cfg) {
				return &cfg, nil
			}
		}

		parent := filepath.Dir(dir)
		if parent == dir {
			return nil, nil
		}
		dir = parent
	}
}

// WriteWorkspaceLink writes a .pad.toml in the given directory.
//
// serverURL is the base URL of the Pad server hosting this workspace. Pass
// the empty string for local-mode workspaces; pass cfg.BaseURL() (or
// equivalently cfg.URL) for any non-local mode (remote, cloud) so that the
// directory targets the right server even when the user's global config
// points at a different one. See BUG-1535.
//
// An existing .pad.toml in dir is UPDATED, not replaced (TASK-3612): only
// `workspace` and `url` change, so `agent_name`, the `[push]` table (the
// repository's auto-arm consent) and any key a newer pad wrote survive a
// relink. Comments and key order are not preserved; values are.
func WriteWorkspaceLink(dir, slug, serverURL string) error {
	path := filepath.Join(dir, ".pad.toml")
	doc := map[string]any{}
	if _, err := os.Stat(path); err == nil {
		if _, err := toml.DecodeFile(path, &doc); err != nil {
			// Refuse rather than overwrite: a file we cannot read may hold
			// settings the caller would lose without being told.
			return fmt.Errorf("parse %s: %w", path, err)
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	doc["workspace"] = slug
	if serverURL != "" {
		doc["url"] = serverURL
	} else {
		delete(doc, "url")
	}
	// Encode before touching the file, so a failed encode leaves it intact.
	var buf bytes.Buffer
	if err := toml.NewEncoder(&buf).Encode(doc); err != nil {
		return err
	}
	return os.WriteFile(path, buf.Bytes(), 0o644)
}
