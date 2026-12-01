package diff

import (
	"strings"
	"testing"

	difflib "github.com/sergi/go-diff/diffmatchpatch"
)

func TestApplyPatchRejectsApplierFailures(t *testing.T) {
	for _, tc := range []struct {
		name  string
		apply func([]difflib.Patch, string) (string, []bool)
		error string
	}{
		{"panic", func([]difflib.Patch, string) (string, []bool) {
			panic("injected failure")
		}, "go-diff panicked applying the patch"},
		{"invalid_utf8", func([]difflib.Patch, string) (string, []bool) {
			return "a\x80", []bool{true}
		}, "applying the patch produced text that is not valid UTF-8"},
		{"unapplied_hunk", func([]difflib.Patch, string) (string, []bool) {
			return "ab", []bool{false}
		}, "patch hunk 0 failed to apply"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			original := patchApplyFn
			t.Cleanup(func() { patchApplyFn = original })
			patchApplyFn = tc.apply
			if got, err := ApplyPatch("ab", CreatePatch("ab", "abc")); err == nil || !strings.Contains(err.Error(), tc.error) || got != "" {
				t.Fatalf("ApplyPatch = %q, %v; want empty result and %q", got, err, tc.error)
			}
		})
	}
}

func TestReversePatchRefusesDifferentAppliedBody(t *testing.T) {
	original := patchApplyFn
	t.Cleanup(func() { patchApplyFn = original })
	patchApplyFn = func([]difflib.Patch, string) (string, []bool) {
		return "a different valid body", []bool{true}
	}
	if p, ok := ReversePatch("old body", "new body"); ok || p != "" {
		t.Fatalf("ReversePatch = %q, %v; want empty patch and ok=false", p, ok)
	}
}
