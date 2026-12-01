// Package diff provides compact text diffing for version storage.
// It uses the Myers diff algorithm via go-diff to create and apply patches.
package diff

import (
	"fmt"
	"net/url"
	"strings"
	"unicode/utf8"

	difflib "github.com/sergi/go-diff/diffmatchpatch"
)

var dmp = difflib.New()

// go-diff 1.4.5 no longer fails on the BUG-3839 inputs. Inject an applier
// in tests so the panic and invalid-result guards still exercise failures.
var patchApplyFn = dmp.PatchApply

// CreatePatch computes a compact patch that transforms oldText into newText.
// The patch can be applied with ApplyPatch to recover newText from oldText.
// Both texts must be valid UTF-8 (BUG-3839; see ReversePatch).
func CreatePatch(oldText, newText string) string {
	diffs := dmp.DiffMain(oldText, newText, true)
	patches := dmp.PatchMake(oldText, diffs)
	return dmp.PatchToText(patches)
}

// ApplyPatch applies a patch to baseText to produce the target text.
// Returns an error if the patch cannot be applied cleanly, or if the base or
// the patch's text is not valid UTF-8 (BUG-3839).
//
// go-diff up to 1.4.0 could panic or return invalid UTF-8 even on valid text
// when applying a patch over another base, as a version walk does after
// skipping a row. The guards stay as defence, tested with an injected applier.
//
// An empty patch returns baseText as it is, valid or not: it records a
// version byte-identical to its base, and go-diff is never reached.
func ApplyPatch(baseText, patchText string) (string, error) {
	if patchText == "" {
		return baseText, nil
	}
	if !utf8.ValidString(baseText) {
		return "", fmt.Errorf("base text is not valid UTF-8")
	}
	if !patchTextValidUTF8(patchText) {
		return "", fmt.Errorf("patch text is not valid UTF-8")
	}
	patches, err := dmp.PatchFromText(patchText)
	if err != nil {
		return "", fmt.Errorf("parse patch: %w", err)
	}
	result, applied, err := patchApply(patches, baseText)
	if err != nil {
		return "", err
	}
	// Check that all hunks applied
	for i, ok := range applied {
		if !ok {
			return "", fmt.Errorf("patch hunk %d failed to apply", i)
		}
	}
	// Over a base it was not made from, go-diff can also succeed and cut a
	// rune in half: valid text in, invalid text out. No version recorded that.
	if !utf8.ValidString(result) {
		return "", fmt.Errorf("applying the patch produced text that is not valid UTF-8")
	}
	return result, nil
}

// patchTextValidUTF8 reports whether every text line of a patch decodes to
// valid UTF-8. A line is escaped, so "%FF" is the byte 0xFF once parsed; this
// decodes each line the way PatchFromText does, whose result is unexported.
func patchTextValidUTF8(patchText string) bool {
	for _, line := range strings.Split(patchText, "\n") {
		if line == "" {
			continue
		}
		switch line[0] {
		case ' ', '-', '+':
			// PatchFromText ignores the error too: a malformed line decodes
			// to "", which is valid.
			text, _ := url.QueryUnescape(strings.ReplaceAll(line[1:], "+", "%2b"))
			if !utf8.ValidString(text) {
				return false
			}
		}
	}
	return true
}

// patchApply is go-diff's PatchApply with its panic returned as an error.
func patchApply(patches []difflib.Patch, base string) (result string, applied []bool, err error) {
	defer func() {
		if r := recover(); r != nil {
			result, applied, err = "", nil, fmt.Errorf("go-diff panicked applying the patch: %v", r)
		}
	}()
	result, applied = patchApplyFn(patches, base)
	return result, applied, nil
}

// IsDiffSmaller returns true if storing a diff would be meaningfully smaller
// than storing the full content. Returns false for near-complete rewrites
// where the diff is >= 80% of the full content size.
func IsDiffSmaller(patch, fullContent string) bool {
	if len(fullContent) == 0 {
		return false
	}
	return len(patch) < (len(fullContent) * 80 / 100)
}

// CreateReversePatch computes a patch that transforms newText back into oldText.
// Used for reverse-diff version storage: current doc has latest content,
// versions store patches to go backwards.
//
// Both texts must be valid UTF-8, as for CreatePatch; production code calls
// ReversePatch, which checks (BUG-3839, TestNoUncheckedPatchCallers).
func CreateReversePatch(oldText, newText string) string {
	return CreatePatch(newText, oldText)
}

// ReversePatch is CreateReversePatch with UTF-8 and round-trip checks.
// If either text is invalid UTF-8 (BUG-3839), or applying the patch does not
// reproduce oldText, ok is false and the caller stores the full body instead.
// go-diff 1.4.0 built unusable patches for about half of valid multi-byte pairs
// in a fuzz; verification keeps a future regression from storing history that
// cannot be reconstructed. Never sanitize and diff: that records another body.
func ReversePatch(oldText, newText string) (patch string, ok bool) {
	if !utf8.ValidString(oldText) || !utf8.ValidString(newText) {
		return "", false
	}
	patch = CreatePatch(newText, oldText)
	got, err := ApplyPatch(newText, patch)
	if err != nil || got != oldText {
		return "", false
	}
	return patch, true
}

// FormatDiffSummary returns a human-readable summary of changes. Its "lines"
// are character-diff CHUNKS (a one-character edit reads +1/-1); LineCounts is
// the line-level count the version rows store (PLAN-2348 U2).
func FormatDiffSummary(oldText, newText string) string {
	oldLines := strings.Count(oldText, "\n")
	newLines := strings.Count(newText, "\n")
	added := 0
	removed := 0
	diffs := dmp.DiffMain(oldText, newText, false)
	for _, d := range diffs {
		switch d.Type {
		case difflib.DiffInsert:
			added += strings.Count(d.Text, "\n") + 1
		case difflib.DiffDelete:
			removed += strings.Count(d.Text, "\n") + 1
		}
	}
	_ = oldLines
	_ = newLines
	return fmt.Sprintf("+%d/-%d lines", added, removed)
}

// LineCounts returns how many lines a line-level diff of oldText → newText
// adds and removes (PLAN-2348 U2). It counts the way the web DiffView renders
// jsdiff's diffLines: each changed run is split on newlines after dropping one
// trailing newline, so a run "a\nb\n" is two lines. Both sides are Myers
// line diffs; diffmatchpatch's speed-up heuristics can choose a different,
// equally valid split on unusual inputs, in which case a count can differ from
// the rendered diff by the lines those splits trade.
func LineCounts(oldText, newText string) (added, removed int) {
	a, b, lines := dmp.DiffLinesToChars(oldText, newText)
	diffs := dmp.DiffCharsToLines(dmp.DiffMain(a, b, false), lines)
	for _, d := range diffs {
		n := strings.Count(strings.TrimSuffix(d.Text, "\n"), "\n") + 1
		switch d.Type {
		case difflib.DiffInsert:
			added += n
		case difflib.DiffDelete:
			removed += n
		}
	}
	return added, removed
}
