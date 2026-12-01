package diff

import (
	"math/rand"
	"strings"
	"testing"
	"unicode/utf8"
)

// BUG-3839: LineCounts, FormatDiffSummary and Unified are reached by text
// that may not be valid UTF-8 and are not guarded the way ReversePatch is. A
// 200k-case fuzz (seed 1, the generator below) found no panic in them while
// it found go-diff 1.4.0's PatchApply panicking at about 4%. The panic shapes
// remain as seeds, then the same generator, with an instrument showing it
// reaches invalid input even though go-diff 1.4.5 no longer panics on it.

var bug3839Pieces = []string{"\xff", "\x80", "\xc3", "\xe2\x82", "\xf0\x9f\x98", "\xed\xa0\x80", "é", "😀", "\n", "a", "b", " "}

// bug3839Pairs yields the seed shapes, then n generated pairs.
func bug3839Pairs(n int) [][2]string {
	pairs := [][2]string{
		{"b\xe2\x82b\xff", "b"},
		{"\xff", ""},
		{"", "\x80"},
		{"\xe2\x82", "\xe2\x82\xac"},
		{"\xf0\x9f\x98", "\xf0\x9f\x98\x80"},
		{"\xed\xa0\x80", "a\xed\xa0\x80b"},
		{"x\n\xff\ny\n", "x\n\xc3\ny\n"},
	}
	for _, tc := range bug3839Cases {
		pairs = append(pairs, [2]string{tc.old, tc.new})
	}
	r := rand.New(rand.NewSource(1))
	gen := func() string {
		var b strings.Builder
		for i, k := 0, r.Intn(12); i < k; i++ {
			b.WriteString(bug3839Pieces[r.Intn(len(bug3839Pieces))])
		}
		return b.String()
	}
	for i := 0; i < n; i++ {
		o, nw := gen(), gen()
		if r.Intn(2) == 0 {
			nw = o[:r.Intn(len(o)+1)] + gen() + o[r.Intn(len(o)+1):]
		}
		pairs = append(pairs, [2]string{o, nw})
	}
	return pairs
}

func bug3839Panics(f func()) (panicked bool) {
	defer func() { panicked = recover() != nil }()
	f()
	return false
}

func TestBUG3839_DiffNeverPanicsOnInvalidUTF8(t *testing.T) {
	pairs := bug3839Pairs(20000)

	// Instrument: the generator reaches inputs that are not valid UTF-8.
	reached := 0
	for _, p := range pairs {
		if !utf8.ValidString(p[0]) || !utf8.ValidString(p[1]) {
			reached++
		}
	}
	t.Logf("instrument: %d of %d pairs contain invalid UTF-8", reached, len(pairs))
	if reached == 0 {
		t.Fatal("instrument: no pair contains invalid UTF-8, so a pass below shows nothing")
	}

	for _, p := range pairs {
		for name, f := range map[string]func(){
			"LineCounts":        func() { LineCounts(p[0], p[1]) },
			"FormatDiffSummary": func() { FormatDiffSummary(p[0], p[1]) },
			"Unified":           func() { Unified(p[0], p[1], 3) },
			"ApplyPatch":        func() { _, _ = ApplyPatch(p[0], "@@ -1,3 +1,4 @@\n a"+p[1]+"\n+b\n") },
		} {
			if bug3839Panics(f) {
				t.Fatalf("%s(%q, %q) panicked", name, p[0], p[1])
			}
		}
	}
}

// ApplyPatch refuses a base or a patch text that is not valid UTF-8 with an
// error, which the version walk reads as a patch that failed (BUG-3839).
func TestBUG3839_ApplyPatchRefusesInvalidUTF8(t *testing.T) {
	valid := CreatePatch("ab", "abb")
	for _, tc := range []struct{ name, base, patch string }{
		{"base_fuzz_first", "b\xe2\x82b\xff", "@@ -1,3 +1,4 @@\n ab\n+b\n"},
		{"base_lone_ff", "ab\xff", valid},
		{"base_truncated", "ab\xe2\x82", valid},
		{"patch_raw_byte", "ab", "@@ -1,2 +1,3 @@\n ab\n+\xff\n"},
		{"patch_escaped_byte", "ab", "@@ -1,2 +1,3 @@\n ab\n+%FF\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var err error
			if bug3839Panics(func() { _, err = ApplyPatch(tc.base, tc.patch) }) {
				t.Fatal("ApplyPatch panicked")
			}
			if err == nil {
				t.Fatal("ApplyPatch accepted text that is not valid UTF-8")
			}
		})
	}
	if got, err := ApplyPatch("ab", valid); err != nil || got != "abb" {
		t.Fatalf("valid patch: %q %v", got, err)
	}
	if got, err := ApplyPatch("a+b", CreatePatch("a+b", "a+b c%")); err != nil || got != "a+b c%" {
		t.Fatalf("valid patch over + and %%: %q %v", got, err)
	}
}

// go-diff up to 1.4.0 could panic or mangle valid UTF-8 when applying a patch
// over another base, as a version walk does after skipping a row. Keep the
// ApplyPatch guarantees and measure the upstream behavior without requiring
// a failure that go-diff 1.4.5 has fixed.
func TestBUG3839_ApplyPatchOverAnotherValidBaseNeverPanicsOrMangles(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	pieces := []string{"é", "😀", "À", "\n", "a", "b", " ", "ab", "%", "+"}
	gen := func() string {
		var b strings.Builder
		for i, k := 0, r.Intn(14); i < k; i++ {
			b.WriteString(pieces[r.Intn(len(pieces))])
		}
		return b.String()
	}
	reached, mangled := 0, 0
	for i := 0; i < 20000; i++ {
		a, b, base := gen(), gen(), gen()
		p := CreatePatch(a, b)
		patches, err := dmp.PatchFromText(p)
		if err != nil {
			t.Fatal(err)
		}
		// Measure whether go-diff itself panics on this input.
		if bug3839Panics(func() { dmp.PatchApply(patches, base) }) {
			reached++
		}
		// Measure whether go-diff returns text that is not valid UTF-8.
		bug3839Panics(func() {
			if out, _ := dmp.PatchApply(patches, base); !utf8.ValidString(out) {
				mangled++
			}
		})
		var got string
		var applyErr error
		if bug3839Panics(func() { got, applyErr = ApplyPatch(base, p) }) {
			t.Fatalf("ApplyPatch(%q, CreatePatch(%q, %q)) panicked", base, a, b)
		}
		if applyErr == nil && !utf8.ValidString(got) {
			t.Fatalf("ApplyPatch(%q, CreatePatch(%q, %q)) returned %q, which is not valid UTF-8", base, a, b, got)
		}
	}
	t.Logf("instrument: of 20000 inputs, %d panic go-diff's PatchApply and %d make it return invalid UTF-8", reached, mangled)
}
