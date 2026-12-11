package textguard

import "unicode/utf8"

// CutBytes returns the longest prefix of s that is at most maxBytes bytes and
// does not end inside a rune. A string that fits is returned unchanged, and a
// maxBytes of zero or less returns "".
//
// A plain s[:n] can split a multi-byte rune. A value that passed the request
// body check then becomes unbindable on its way to the store, and Postgres
// refuses it (SQLSTATE 22021). ASCII fixtures cannot show the fault.
//
// Valid in, valid out: CutBytes does not repair input that was already
// invalid. Sanitise such input before cutting it.
func CutBytes(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}
