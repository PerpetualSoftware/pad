// Package mcpnotes keeps the record of MCP tool surface changes: one note file
// per change while it is unreleased, compiled into docs/mcp-changelog.md and a
// new surface number at release.
//
// It imports only the standard library, so scripts/mcp-notes builds without
// the server and its embedded web assets.
package mcpnotes

import (
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Repository paths, slash-separated and relative to the root.
const (
	NotesDir      = "internal/mcp/unreleased"
	NumberFile    = "internal/mcp/tool_surface_version.txt"
	ChangelogFile = "docs/mcp-changelog.md"
	GoldenDir     = "cmd/pad/testdata/mcp_wire"
)

// readmeName documents the format inside NotesDir and is never a note.
const readmeName = "README.md"

// marker is the line new changelog sections are inserted under.
const marker = "<!-- newest first; written by make mcp-release, never by hand -->"

// HowToAddNote is shown wherever a change is missing its note.
const HowToAddNote = `Add ` + NotesDir + `/<name>.md, named after the issue or the change.
The kind is breaking, behavior, additive or none; ` + "`kind: none`" + ` is fine for wording.
A complete example, ` + NotesDir + `/bug-5393.md:

kind: behavior

The ` + "`content_write_unguarded`" + ` refusal now applies to every stdio call, whether
or not the CLI names an agent. No tool name, action or parameter moved. (BUG-5393)
`

// Kind says what a change means for a client of the tool surface.
type Kind string

const (
	Breaking Kind = "breaking"
	Behavior Kind = "behavior"
	Additive Kind = "additive"
	None     Kind = "none"
)

// groups is the order and the headings of a compiled section.
var groups = []struct {
	kind  Kind
	title string
}{
	{Breaking, "Breaking"},
	{Behavior, "Behavior"},
	{Additive, "Additive"},
	{None, "No new number"},
}

// Note is one unreleased change.
type Note struct {
	Name string // file name inside NotesDir
	Kind Kind
	Text string
}

// Parse reads a note: a "kind: <kind>" line, then the text.
func Parse(name string, data []byte) (Note, error) {
	head, text, _ := strings.Cut(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	value, ok := strings.CutPrefix(head, "kind:")
	if !ok {
		return Note{}, fmt.Errorf("%q: the first line must be \"kind: breaking|behavior|additive|none\"", name)
	}
	n := Note{Name: name, Kind: Kind(strings.TrimSpace(value)), Text: strings.TrimSpace(text)}
	switch n.Kind {
	case Breaking, Behavior, Additive, None:
	default:
		return Note{}, fmt.Errorf("%q: unknown kind %q; use breaking, behavior, additive or none", name, string(n.Kind))
	}
	if n.Text == "" {
		return Note{}, fmt.Errorf("%q: the note has no text", name)
	}
	return n, nil
}

// Advertised is the version a build reports: the released number, plus "+dev"
// when a note under unreleased/ in notes changes the contract. A note that
// cannot be read or parsed counts as a change, since a server must still start.
func Advertised(released string, notes fs.FS) string {
	released = strings.TrimSpace(released)
	names, _ := fs.Glob(notes, "unreleased/*.md")
	for _, name := range names {
		if name == "unreleased/"+readmeName {
			continue
		}
		data, err := fs.ReadFile(notes, name)
		if err == nil {
			var n Note
			if n, err = Parse(name, data); err == nil && n.Kind == None {
				continue
			}
		}
		return released + "+dev"
	}
	return released
}

// Compile returns changelog with a section for notes added under the marker.
func Compile(changelog []byte, number, padVersion string, notes []Note) ([]byte, error) {
	if len(notes) == 0 {
		return nil, errors.New("no notes to compile")
	}
	before, after, ok := strings.Cut(string(changelog), marker+"\n")
	if !ok {
		return nil, fmt.Errorf("%s has no %q line", ChangelogFile, marker)
	}

	var b strings.Builder
	b.WriteString(before + marker + "\n\n## " + number)
	if onlyNone(notes) {
		b.WriteString(", no new number")
	}
	b.WriteString(" (Pad " + padVersion + ")\n")

	sorted := slices.Clone(notes)
	slices.SortFunc(sorted, func(x, y Note) int { return strings.Compare(x.Name, y.Name) })
	for _, g := range groups {
		title := "\n### " + g.title + "\n\n"
		for _, n := range sorted {
			if n.Kind == g.kind {
				b.WriteString(title + bullet(n))
				title = ""
			}
		}
	}
	b.WriteString("\n" + strings.TrimLeft(after, "\n"))
	return []byte(b.String()), nil
}

// bullet renders a note as a list entry. Indenting every further line keeps a
// note's own headings and lists from being read as the section's.
func bullet(n Note) string {
	lines := strings.Split(n.Text, "\n")
	for i := 1; i < len(lines); i++ {
		if lines[i] != "" {
			lines[i] = "  " + lines[i]
		}
	}
	return "- " + strings.Join(lines, "\n") + "\n"
}

func onlyNone(notes []Note) bool {
	return !slices.ContainsFunc(notes, func(n Note) bool { return n.Kind != None })
}

// topSection returns the section directly under the marker, or "".
func topSection(changelog string) string {
	_, after, _ := strings.Cut(changelog, marker+"\n")
	after = strings.TrimLeft(after, "\n")
	if !strings.HasPrefix(after, "## ") {
		return ""
	}
	if end := strings.Index(after, "\n## "); end >= 0 {
		return after[:end+1]
	}
	return after
}

var numberRE = regexp.MustCompile(`^(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})$`)

// surfaceNumber is a major.minor surface number.
type surfaceNumber struct{ major, minor int }

func parseNumber(s string) (surfaceNumber, error) {
	m := numberRE.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return surfaceNumber{}, fmt.Errorf("%q is not a major.minor number", s)
	}
	major, _ := strconv.Atoi(m[1])
	minor, _ := strconv.Atoi(m[2])
	return surfaceNumber{major, minor}, nil
}

func (n surfaceNumber) less(o surfaceNumber) bool {
	return n.major < o.major || n.major == o.major && n.minor < o.minor
}

func (n surfaceNumber) String() string { return fmt.Sprintf("%d.%d", n.major, n.minor) }
