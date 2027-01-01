package mcpnotes

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"regexp"
	"slices"
	"strings"
)

var (
	fullSHA   = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)
	headingRE = regexp.MustCompile(`^## ([0-9.]+)(?:, no new number)? \(Pad ([0-9]+\.[0-9]+\.[0-9]+)\)\n`)
)

// Check compares head with its merge base with base, and returns an error when
// a note is invalid, when the goldens moved without a note, or when the number
// or the changelog is not what the release command writes. Warnings go to out.
func Check(root, base, head string, out io.Writer) error {
	for _, sha := range []string{base, head} {
		if !fullSHA.MatchString(sha) {
			return fmt.Errorf("%q is not a full commit SHA", sha)
		}
	}
	mb, err := git(root, "merge-base", base, head)
	if err != nil {
		return err
	}
	fork := strings.TrimSpace(string(mb))
	diff, err := git(root, "diff", "--name-only", "-z", "--no-renames", fork, head, "--",
		GoldenDir, NotesDir, NumberFile, ChangelogFile)
	if err != nil {
		return err
	}
	var golden, note, released bool
	for _, file := range splitNUL(diff) {
		switch {
		case file == NumberFile || file == ChangelogFile:
			released = true
		case strings.HasPrefix(file, GoldenDir+"/"):
			golden = true
		case file != NotesDir+"/"+readmeName:
			note = true
		}
	}

	headNotes, problems, err := notesAt(root, head)
	if err != nil {
		return err
	}
	if golden && !note {
		problems = append(problems, errors.New("the MCP surface changed ("+GoldenDir+"), but no note records it.\n"+HowToAddNote))
	}

	// An invalid note at the merge base cannot be compiled; leaving it out
	// makes the comparison below fail, which is right.
	baseNotes, _, err := notesAt(root, fork)
	if err != nil {
		return err
	}
	var deleted []Note
	for _, name := range slices.Sorted(maps.Keys(baseNotes)) {
		if _, kept := headNotes[name]; !kept {
			deleted = append(deleted, baseNotes[name])
		}
	}
	if released {
		if err := checkReleased(root, fork, head, deleted); err != nil {
			problems = append(problems, err)
		}
	} else {
		for _, n := range deleted {
			fmt.Fprintf(out, "::warning::This change deletes the pending MCP note %s. That is right only when it also reverts the change the note describes.\n",
				escapeCommand(n.Name))
		}
	}
	return errors.Join(problems...)
}

// checkReleased verifies that the number and the changelog at head are what
// the release command writes from the notes head deleted.
func checkReleased(root, fork, head string, deleted []Note) error {
	baseNumber, ok, err := fileAt(root, fork, NumberFile)
	if err != nil {
		return err
	}
	if !ok {
		return nil // The change that introduces these files has nothing to compare with.
	}
	baseLog, _, err := fileAt(root, fork, ChangelogFile)
	if err != nil {
		return err
	}
	headNumber, _, err := fileAt(root, head, NumberFile)
	if err != nil {
		return err
	}
	headLog, _, err := fileAt(root, head, ChangelogFile)
	if err != nil {
		return err
	}
	refuse := func(why string) error {
		return fmt.Errorf("%s and %s are written by make mcp-release, never by hand: %s", NumberFile, ChangelogFile, why)
	}

	section := topSection(string(headLog))
	heading := headingRE.FindStringSubmatch(section)
	if heading == nil || strings.Contains(string(baseLog), section) {
		return refuse("the changelog has no new section")
	}
	rest := section
	for _, n := range deleted {
		rest = strings.Replace(rest, "\n"+bullet(n), "\n", 1)
	}
	if _, entry, found := strings.Cut(rest, "\n- "); found {
		entry, _, _ = strings.Cut(entry, "\n")
		return refuse(fmt.Sprintf("the new section has an entry that matches no note deleted from main (%q). "+
			"The fix and its note must reach main first, then the notes commit", entry))
	}
	if string(headNumber) != heading[1]+"\n" {
		return refuse(fmt.Sprintf("the number file says %q and the new section says %q", strings.TrimSpace(string(headNumber)), heading[1]))
	}
	was, err := parseNumber(string(baseNumber))
	if err != nil {
		return err
	}
	now, err := parseNumber(heading[1])
	if err != nil {
		return refuse(err.Error())
	}
	if !was.less(now) && (now != was || !onlyNone(deleted)) {
		return refuse(fmt.Sprintf("the number must rise above %s, or stay when every note is `none`", was))
	}
	want, err := Compile(baseLog, heading[1], heading[2], deleted)
	if err != nil {
		return refuse(err.Error())
	}
	if string(want) != string(headLog) {
		return refuse("the changelog differs from what the command writes for the deleted notes")
	}
	return nil
}

// escapeCommand keeps a file name from ending the workflow command it is in.
func escapeCommand(s string) string {
	return strings.NewReplacer("%", "%25", "\r", "%0D", "\n", "%0A").Replace(s)
}
