package mcpnotes

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

var (
	padVersionRE = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)
	stableTagRE  = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+$`)
)

// Release compiles the pending notes in the working tree at root into the
// changelog, raises the number when a note calls for it, and deletes the
// notes. It edits files and never commits.
func Release(root, padVersion string, out io.Writer) error {
	if !padVersionRE.MatchString(padVersion) {
		return fmt.Errorf("version %q is not X.Y.Z", padVersion)
	}
	changelog, err := os.ReadFile(filepath.Join(root, ChangelogFile))
	if err != nil {
		return err
	}
	if err := checkPreviousRelease(root, padVersion, string(changelog)); err != nil {
		return err
	}
	current, err := os.ReadFile(filepath.Join(root, NumberFile))
	if err != nil {
		return err
	}
	number, err := parseNumber(string(current))
	if err != nil {
		return fmt.Errorf("%s: %w", NumberFile, err)
	}
	names, err := pendingNames(root)
	if err != nil {
		return err
	}
	if len(names) == 0 {
		fmt.Fprintf(out, "no MCP notes; the number stays %s\n", number)
		return nil
	}
	var notes []Note
	for _, name := range names {
		data, err := os.ReadFile(filepath.Join(root, NotesDir, name))
		if err != nil {
			return err
		}
		n, err := Parse(name, data)
		if err != nil {
			return err
		}
		notes = append(notes, n)
	}

	if !onlyNone(notes) {
		if number, err = highestNumber(root, number); err != nil {
			return err
		}
		number.minor++
	}
	compiled, err := Compile(changelog, number.String(), padVersion, notes)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(root, ChangelogFile), compiled, 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(root, NumberFile), []byte(number.String()+"\n"), 0o644); err != nil {
		return err
	}
	for _, name := range names {
		if err := os.Remove(filepath.Join(root, NotesDir, name)); err != nil {
			return err
		}
	}
	fmt.Fprintf(out, "MCP surface %s: %d note(s) moved to %s. Commit these files alone.\n", number, len(notes), ChangelogFile)
	return nil
}

// ReleaseCheck fails while the working tree at root has pending notes.
func ReleaseCheck(root string) error {
	names, err := pendingNames(root)
	if err != nil || len(names) == 0 {
		return err
	}
	return fmt.Errorf("%d pending MCP note(s) in %s: %q. Run make mcp-release VERSION=X.Y.Z and commit the result", len(names), NotesDir, names)
}

// checkPreviousRelease refuses when the last stable release's section never
// came back to this branch: the changelog would lose it and the next number
// could repeat.
func checkPreviousRelease(root, padVersion, changelog string) error {
	cmd := exec.Command(filepath.Join(root, "scripts", "release-previous-tag.sh"), "v"+padVersion)
	cmd.Dir = root
	cmd.Stderr = os.Stderr
	tag, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("find the previous stable tag: %w", err)
	}
	previous, ok, err := fileAt(root, strings.TrimSpace(string(tag)), ChangelogFile)
	if err != nil || !ok {
		return err // A tag without the file predates it.
	}
	if !strings.Contains(changelog, topSection(string(previous))) {
		return fmt.Errorf("the MCP notes commit of the last release (%s) is not on this branch. Merge its PR first", strings.TrimSpace(string(tag)))
	}
	return nil
}

// highestNumber returns the highest of number and the numbers in every stable
// tag, so a release from an older line never reuses one.
func highestNumber(root string, number surfaceNumber) (surfaceNumber, error) {
	tags, err := git(root, "tag", "--list", "v*")
	if err != nil {
		return number, err
	}
	for _, tag := range strings.Fields(string(tags)) {
		if !stableTagRE.MatchString(tag) {
			continue
		}
		data, ok, err := fileAt(root, tag, NumberFile)
		if err != nil {
			return number, err
		}
		if !ok {
			continue
		}
		n, err := parseNumber(string(data))
		if err != nil {
			return number, fmt.Errorf("%s at %s: %w", NumberFile, tag, err)
		}
		if number.less(n) {
			number = n
		}
	}
	return number, nil
}

// pendingNames lists the note files in the working tree, sorted by name.
func pendingNames(root string) ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(root, NotesDir))
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if e.Name() != readmeName && filepath.Ext(e.Name()) == ".md" {
			names = append(names, e.Name())
		}
	}
	return names, nil
}
