package collections

import (
	"os"
	"strings"
	"testing"
)

func TestSkillPlaybookMatchRequiresLiveInteractiveProvider(t *testing.T) {
	b, err := os.ReadFile("../../skills/pad/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	_, rest, found := strings.Cut(string(b), "**Matching by typed decision (rung 3")
	if !found {
		t.Fatal("missing rung-3 paragraph")
	}
	paragraph, _, _ := strings.Cut(rest, "\n\n")
	for _, rule := range []string{"playbook_match.available", "non-interactive"} {
		if !strings.Contains(paragraph, rule) {
			t.Errorf("rung-3 paragraph missing %q", rule)
		}
	}
}
