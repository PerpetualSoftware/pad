package main

import (
	"os"
	"strings"
	"testing"
)

func TestSkillsOfferCloudAgentSignupWhenUnconfigured(t *testing.T) {
	files := []string{
		"skills/pad/SKILL.md",
		"plugin/skills/pad/SKILL.md",
		"plugin/skills/onboard/SKILL.md",
	}
	needles := []string{
		"pad auth signup --agent --name <your name> --url https://app.getpad.dev",
		"--accept-terms",
		"never run it unasked",
		"claim link",
		"pad workspace link <slug> --url https://app.getpad.dev",
		"never run `pad workspace init` for this account",
	}

	for _, rel := range files {
		t.Run(rel, func(t *testing.T) {
			b, err := os.ReadFile("../../" + rel)
			if err != nil {
				t.Fatalf("read %s: %v", rel, err)
			}
			text := strings.Join(strings.Fields(string(b)), " ")
			for _, want := range needles {
				if !strings.Contains(text, want) {
					t.Errorf("%s missing %q", rel, want)
				}
			}
		})
	}
}
