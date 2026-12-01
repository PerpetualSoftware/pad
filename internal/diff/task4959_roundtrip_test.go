package diff

import (
	"math/rand"
	"strings"
	"testing"
)

func TestReversePatchRoundTripsMultiByteText(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	pieces := []string{"é", "😀", "—", "中文", "\n", "a", "b", " ", "the quick brown fox ", "%", "+"}
	gen := func(maxPieces int) string {
		var b strings.Builder
		for i, n := 0, r.Intn(maxPieces+1); i < n; i++ {
			b.WriteString(pieces[r.Intn(len(pieces))])
		}
		return b.String()
	}
	refused, invalid, mismatched := 0, 0, 0
	for i := 0; i < 20000; i++ {
		oldText := gen(200)
		newText := oldText
		for j, n := 0, 1+r.Intn(4); j < n; j++ {
			start := r.Intn(len(newText) + 1)
			end := start + r.Intn(len(newText)-start+1)
			newText = strings.ToValidUTF8(newText[:start]+gen(6)+newText[end:], "?")
		}
		p, ok := ReversePatch(oldText, newText)
		if !ok {
			refused++
			continue
		}
		if !patchTextValidUTF8(p) {
			invalid++
		}
		if got, err := ApplyPatch(newText, p); err != nil || got != oldText {
			mismatched++
		}
	}
	if refused != 0 || invalid != 0 || mismatched != 0 {
		t.Fatalf("of 20000 pairs: refused=%d, invalid patch UTF-8=%d, failed round trips=%d", refused, invalid, mismatched)
	}
}
