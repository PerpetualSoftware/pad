package links

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

// bug3968Body is many inline code spans followed by many wiki-links: the
// shape that made a per-match range scan quadratic (BUG-3968).
func bug3968Body(n int) string {
	return strings.Repeat("`a` ", n) + strings.Repeat("[[x]] ", n)
}

// The code-range check walks the spans once per call, not once per match
// (BUG-3968).
func TestExtractWikiLinksLinearAfterCodeSpans(t *testing.T) {
	const n = 20000
	if got := len(ExtractWikiLinks(bug3968Body(n))); got != n {
		t.Fatalf("got %d links, want %d", got, n)
	}
	assertLinear(t, n, bug3968Body, func(b string) { ExtractWikiLinks(b) }, "a per-match range scan is back")
}

// The cursor must give the same answers as a full scan: links before,
// between, inside and after inline and fenced code, and at span edges.
func TestExtractWikiLinksAroundCodeSpans(t *testing.T) {
	body := "[[A]] `[[B]]` [[C]]`x`[[D]]\n```\n[[E]]\n```\n[[F]] `y` `[[G]]` [[H]]"
	var got []string
	for _, r := range ExtractWikiLinks(body) {
		got = append(got, r.Title)
	}
	want := []string{"A", "C", "D", "F", "H"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func BenchmarkExtractWikiLinksAfterCodeSpans(b *testing.B) {
	for _, n := range []int{10000, 20000, 40000} {
		body := bug3968Body(n)
		b.Run(fmt.Sprintf("n=%d", n), func(b *testing.B) {
			for i := 0; i < b.N; i++ {
				ExtractWikiLinks(body)
			}
		})
	}
}
