package textguard

import (
	"testing"
)

// TestConstantsDidNotDecay is the guard against the mistake this package's own
// constants exist to prevent, and it compares against a value it BUILDS rather
// than one it types - because typing the six characters is the mistake.
func TestConstantsDidNotDecay(t *testing.T) {
	if len(NUL) != 1 || NUL[0] != 0 {
		t.Errorf("NUL is %q (len %d), want exactly one zero byte", NUL, len(NUL))
	}

	built := string([]byte{'\\', 'u', '0', '0', '0', '0'})
	if EscNUL != built {
		t.Errorf("EscNUL is %q (len %d), want the six-character escape TEXT %q", EscNUL, len(EscNUL), built)
	}
	if ContainsNUL(EscNUL) {
		t.Error("EscNUL carries a real NUL - it has decayed into the character it is supposed to spell")
	}
	if !ContainsNUL(NUL) {
		t.Error("NUL does not carry a real NUL")
	}
}

// TestParameterRefusedMatchesTheCorpus is the store layer's leg of the
// differential test - the predicate answering for every shape, before any
// database is involved. The remaining legs (HTTP gate, real SQLite write, real
// Postgres write) drive the same corpus from their own packages.
func TestParameterRefusedMatchesTheCorpus(t *testing.T) {
	for _, c := range Corpus {
		t.Run(c.Name, func(t *testing.T) {
			got := ParameterRefused(c.Value, c.IsJSON)
			if got != c.Refused {
				t.Errorf("ParameterRefused(%q, isJSON=%t) = %t, want %t\nwhy this case exists: %s",
					c.Value, c.IsJSON, got, c.Refused, c.Why)
			}
		})
	}
}

// TestKnownGapsStillGap asserts the recorded under-refusals are STILL
// under-refusals — and it is written to fail when one closes, not when one
// persists.
//
// That direction is the point. A gap that closes silently is a layer diverging
// from the others without anyone deciding to, which is the failure this whole
// cluster is made of. When BUG-2812's token-walk lands and this fails, the fix
// is to move the entry into Corpus with Refused as it should be.
func TestKnownGapsStillGap(t *testing.T) {
	// NOT a skip. An empty slice used to skip, so DELETING the last entry made
	// the suite green — exactly the edit this test exists to catch, passing
	// silently. Emptying it is a claim that every recorded gap
	// has closed, and that claim has a required consequence: the cases move
	// into Corpus. Assert the count instead.
	const wantGaps = 0 // BUG-2812 closed the last one
	if len(KnownGaps) != wantGaps {
		t.Fatalf("KnownGaps has %d entries, expected %d. If a gap CLOSED, move its case into Corpus and "+
			"update this count in the same edit. If a gap was ADDED, add it to Corpus's counterpart "+
			"reasoning too, and update this count.", len(KnownGaps), wantGaps)
	}
	for _, c := range KnownGaps {
		t.Run(c.Name, func(t *testing.T) {
			got := ParameterRefused(c.Value, c.IsJSON)
			if got == c.Refused {
				t.Errorf("this gap has CLOSED: ParameterRefused(%q, isJSON=%t) now returns %t, which is the "+
					"CORRECT answer. That is good news and a required action — move this case into Corpus "+
					"and delete it from KnownGaps, so the differential test starts enforcing it on every layer.\n"+
					"why it was a gap: %s", c.Value, c.IsJSON, got, c.Why)
			}
		})
	}
}
