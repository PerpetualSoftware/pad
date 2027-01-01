package mcpnotes

import (
	"bytes"
	"fmt"
	"os/exec"
	"path"
	"strings"
)

// git runs one git command in root. Arguments go to git as they are, never
// through a shell.
func git(root string, args ...string) ([]byte, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = root
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

// fileAt returns a file's content at rev; ok is false when rev lacks the file.
func fileAt(root, rev, file string) (data []byte, ok bool, err error) {
	listed, err := git(root, "ls-tree", "-z", "--name-only", rev, "--", file)
	if err != nil || len(listed) == 0 {
		return nil, false, err
	}
	data, err = git(root, "cat-file", "blob", rev+":"+file)
	return data, err == nil, err
}

// notesAt returns the notes at rev by file name, with one error per file that
// is not a valid note.
func notesAt(root, rev string) (notes map[string]Note, invalid []error, err error) {
	listed, err := git(root, "ls-tree", "-r", "-z", "--name-only", rev, "--", NotesDir+"/")
	if err != nil {
		return nil, nil, err
	}
	notes = map[string]Note{}
	for _, file := range splitNUL(listed) {
		name := strings.TrimPrefix(file, NotesDir+"/")
		if name == readmeName {
			continue
		}
		if path.Ext(name) != ".md" || strings.Contains(name, "/") {
			invalid = append(invalid, fmt.Errorf("%q: a note is a .md file directly in %s", name, NotesDir))
			continue
		}
		data, err := git(root, "cat-file", "blob", rev+":"+file)
		if err != nil {
			return nil, nil, err
		}
		n, err := Parse(name, data)
		if err != nil {
			invalid = append(invalid, err)
			continue
		}
		notes[name] = n
	}
	return notes, invalid, nil
}

func splitNUL(b []byte) []string {
	return strings.FieldsFunc(string(b), func(r rune) bool { return r == 0 })
}
