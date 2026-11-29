package collections

import (
	"fmt"
	"regexp"
	"strings"
)

// RefPlaceholderOpen starts a {{ref:<seed key>}} placeholder (TASK-4918): a
// template seed's body may name an earlier seed of the same template by its
// key, and seeding replaces the placeholder with that seed's item ref.
const RefPlaceholderOpen = "{{ref:"

const refPlaceholderClose = "}}"

// seedKeyPattern is the shape of a seed item or operating doc key.
var seedKeyPattern = regexp.MustCompile(`^[a-z0-9]+(?:[-/][a-z0-9]+)*$`)

// HasRefPlaceholder reports whether a body carries a {{ref:}} placeholder.
// Such a seed's stored body depends on the workspace it lands in, so it can
// never be a built-in text: it gets no origin and is not in the registry.
func HasRefPlaceholder(body string) bool {
	return strings.Contains(body, RefPlaceholderOpen)
}

// refPlaceholderKeys returns the keys a body's placeholders name, in order.
// A placeholder that is unclosed or whose key is not a seed key is an error.
func refPlaceholderKeys(body string) ([]string, error) {
	var keys []string
	rest := body
	for {
		i := strings.Index(rest, RefPlaceholderOpen)
		if i < 0 {
			return keys, nil
		}
		rest = rest[i+len(RefPlaceholderOpen):]
		j := strings.Index(rest, refPlaceholderClose)
		if j < 0 {
			return nil, fmt.Errorf("malformed {{ref:}} placeholder: unclosed")
		}
		key := rest[:j]
		if !seedKeyPattern.MatchString(key) {
			return nil, fmt.Errorf("malformed {{ref:}} placeholder: invalid key %q", key)
		}
		keys = append(keys, key)
		rest = rest[j+len(refPlaceholderClose):]
	}
}

// RenderRefs replaces each {{ref:<key>}} in body with refs[key], or, when the
// seed made no item (its collection is missing from the workspace), with
// titles[key]. A key in neither map is an error.
func RenderRefs(body string, refs, titles map[string]string) (string, error) {
	if !HasRefPlaceholder(body) {
		return body, nil
	}
	var b strings.Builder
	rest := body
	for {
		i := strings.Index(rest, RefPlaceholderOpen)
		if i < 0 {
			b.WriteString(rest)
			return b.String(), nil
		}
		b.WriteString(rest[:i])
		after := rest[i+len(RefPlaceholderOpen):]
		j := strings.Index(after, refPlaceholderClose)
		if j < 0 {
			return "", fmt.Errorf("malformed {{ref:}} placeholder: unclosed")
		}
		key := after[:j]
		if ref := refs[key]; ref != "" {
			b.WriteString(ref)
		} else if title, ok := titles[key]; ok {
			b.WriteString(title)
		} else {
			return "", fmt.Errorf("unresolved {{ref:%s}}", key)
		}
		rest = after[j+len(refPlaceholderClose):]
	}
}
