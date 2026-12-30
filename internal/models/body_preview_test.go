package models

import (
	"strings"
	"testing"
)

// TestBodyPreview_TruncatesAndStrips checks the preview helper.
func TestBodyPreview_TruncatesAndStrips(t *testing.T) {
	if got := BodyPreview(""); got != "" {
		t.Errorf("empty content should yield empty preview, got %q", got)
	}
	if got := BodyPreview("\n\n## Title line\nmore"); got != "Title line" {
		t.Errorf("preview should take first non-blank line, heading-stripped, got %q", got)
	}
	long := strings.Repeat("a", bodyPreviewLimit+50)
	got := BodyPreview(long)
	if !strings.HasSuffix(got, "…") {
		t.Errorf("over-long preview should be ellipsized, got %q", got)
	}
	if len([]rune(got)) > bodyPreviewLimit+1 {
		t.Errorf("preview should be capped near %d runes, got %d", bodyPreviewLimit, len([]rune(got)))
	}
}
