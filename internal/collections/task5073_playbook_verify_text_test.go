package collections

import (
	"strings"
	"testing"
)

// TASK-5073: the verify and ship playbooks record their verdicts on the
// acceptance criteria through `pad item verify`, and verify decides
// "all criteria pass" from the recorded verdicts.

// playbookSection returns the text from the heading line `heading` (exact,
// at the start of a line) up to the next heading of the same or a higher
// level, or "" when the heading is absent.
func playbookSection(body, heading string) string {
	level := strings.IndexFunc(heading, func(r rune) bool { return r != '#' })
	lines := strings.Split(body, "\n")
	start := -1
	for i, l := range lines {
		if start < 0 {
			if strings.TrimSpace(l) == heading {
				start = i
			}
			continue
		}
		if strings.HasPrefix(l, "#") {
			n := strings.IndexFunc(l, func(r rune) bool { return r != '#' })
			if n > 0 && n <= level && strings.HasPrefix(l[n:], " ") {
				return strings.Join(lines[start:i], "\n")
			}
		}
	}
	if start < 0 {
		return ""
	}
	return strings.Join(lines[start:], "\n")
}

// headingIndex is the byte offset of the first line starting with prefix,
// or -1.
func headingIndex(body, prefix string) int {
	off := 0
	for _, l := range strings.Split(body, "\n") {
		if strings.HasPrefix(l, prefix) {
			return off
		}
		off += len(l) + 1
	}
	return -1
}

func TestTask5073VerifyPlaybookRecordsVerdicts(t *testing.T) {
	body := VerifyPlaybook().Content

	report, record, resolve := headingIndex(body, "## Report"), headingIndex(body, "## Record"), headingIndex(body, "## Resolve")
	if report < 0 || record < 0 || resolve < 0 || !(report < record && record < resolve) {
		t.Fatalf("verify: want ## Report, ## Record, ## Resolve in that order; offsets %d, %d, %d", report, record, resolve)
	}

	rec := playbookSection(body, "## Record")
	for _, want := range []string{"pad item verify", "--stdin", "--run-id", "\"results\"", "cant_tell", "--code-rev auto", "--code-rev none", "<<'EOF'"} {
		if !strings.Contains(rec, want) {
			t.Errorf("verify Record step lacks %q", want)
		}
	}
	if strings.Contains(body, "--allow-dirty") {
		t.Error("verify must not tell the agent to use --allow-dirty")
	}

	res := playbookSection(body, "## Resolve")
	for _, want := range []string{"pad item verifications", "--format json", "current", "possibly_stale"} {
		if !strings.Contains(res, want) {
			t.Errorf("verify Resolve step lacks %q", want)
		}
	}
}

func TestTask5073ShipPlaybookRecordsMergedCriteria(t *testing.T) {
	body := ShipPlaybook().Content

	merge := headingIndex(body, "### 10. Merge")
	record := headingIndex(body, "### 11. Record")
	done := headingIndex(body, "### 12. Mark task done")
	if merge < 0 || record < 0 || done < 0 || !(merge < record && record < done) {
		t.Fatalf("ship: want ### 10. Merge, ### 11. Record..., ### 12. Mark task done in that order; offsets %d, %d, %d", merge, record, done)
	}
	if headingIndex(body, "### 13. Stop-between check") < 0 {
		t.Error("ship: the stop-between check should be renumbered to step 13")
	}

	rec := playbookSection(body, body[record:record+strings.Index(body[record:], "\n")])
	for _, want := range []string{"pad item verify", "--via", "--evidence-url", "mergeCommit", "merge SHA", "AC-N", "cant_tell", "not evidence"} {
		if !strings.Contains(rec, want) {
			t.Errorf("ship record step lacks %q", want)
		}
	}
	lower := strings.ToLower(rec)
	if !strings.Contains(lower, "only when") || !strings.Contains(lower, "skip") {
		t.Error("ship record step must say it runs only when the task names AC-N ids, and is skipped otherwise")
	}
	if strings.Contains(rec, "--allow-dirty") {
		t.Error("ship record step must not use --allow-dirty")
	}
}
