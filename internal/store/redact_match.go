package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"regexp"
	"regexp/syntax"
	"strings"
	"time"
	"unicode/utf8"
)

// RedactError contains only fixed messages and non-content details.
type RedactError struct {
	Status          int
	Code            string
	Reason          string
	Field           string
	Expected, Total int
}

func (e *RedactError) Error() string { return e.Code }
func redactValidation(reason string) error {
	return &RedactError{Status: 400, Code: "validation_error", Reason: reason}
}

type RedactMatcher struct {
	re     *regexp.Regexp
	marker string
	regex  bool
}

func CompileRedactMatcher(match string, regex bool, date time.Time) (*RedactMatcher, error) {
	if len(match) < 1 || len(match) > 1024 || (!regex && utf8.RuneCountInString(match) < 3) {
		return nil, redactValidation("match_length")
	}
	if regex && len(match) > 512 {
		return nil, redactValidation("regex_length")
	}
	pattern := match
	if !regex {
		pattern = regexp.QuoteMeta(match)
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		var se *syntax.Error
		if errors.As(err, &se) {
			return nil, redactValidation(string(se.Code))
		}
		return nil, redactValidation("syntax")
	}
	m := &RedactMatcher{re: re, marker: "[redacted " + date.UTC().Format("2006-01-02") + "]", regex: regex}
	if re.MatchString("") {
		return nil, redactValidation("matches_empty")
	}
	if re.MatchString(m.marker) {
		return nil, redactValidation("matches_marker")
	}
	return m, nil
}
func (m *RedactMatcher) Marker() string { return m.marker }
func (m *RedactMatcher) Count(text string) (int, error) {
	matches := m.re.FindAllStringIndex(text, 10001)
	for _, at := range matches {
		if strings.Contains(text[at[0]:at[1]], "\n") {
			return 0, redactValidation("multiline")
		}
	}
	if len(matches) > 10000 {
		return 0, &RedactError{Status: 422, Code: "redact_too_many_matches"}
	}
	return len(matches), nil
}
func (m *RedactMatcher) Replace(text string) string {
	return m.re.ReplaceAllStringFunc(text, func(string) string { return m.marker })
}

// JSON is visited as decoded leaves. Some event snapshots carry fields and
// tags as JSON strings; descend through that serialization layer as well.
func (m *RedactMatcher) rewriteJSON(raw string) (string, int, error) {
	var value any
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&value); err != nil {
		return "", 0, &RedactError{Status: 500, Code: "redact_incomplete"}
	}
	total := 0
	var visit func(any, string) (any, error)
	visit = func(v any, key string) (any, error) {
		switch x := v.(type) {
		case string:
			switch key {
			case "fields", "tags", "answer", "edits", "seed_fields", "phase_data":
				if json.Valid([]byte(x)) {
					out, n, err := m.rewriteJSON(x)
					if err == nil && n == 0 {
						// A serialized value with no string leaves
						// ("12345", "true") that still matches cannot be
						// rewritten without changing its type: refuse.
						c, e := m.Count(x)
						if e != nil {
							return nil, e
						}
						if c > 0 {
							return nil, &RedactError{Status: 422, Code: "redact_structured_field", Field: m.Replace(key)}
						}
					}
					total += n
					return out, err
				}
			}
			n, err := m.Count(x)
			total += n
			if err != nil {
				return nil, err
			}
			return m.Replace(x), nil
		case []any:
			for i := range x {
				next, err := visit(x[i], "")
				if err != nil {
					return nil, err
				}
				x[i] = next
			}
		case map[string]any:
			for k, v := range x {
				next, err := visit(v, k)
				if err != nil {
					return nil, err
				}
				x[k] = next
			}
		}
		return v, nil
	}
	value, err := visit(value, "")
	if err != nil {
		return "", 0, err
	}
	if total == 0 {
		return raw, 0, nil
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(value); err != nil {
		return "", 0, &RedactError{Status: 500, Code: "redact_incomplete"}
	}
	return strings.TrimSuffix(b.String(), "\n"), total, nil
}

// redactStructuralKey reports keys of an owned event snapshot that hold
// identity or structure rather than the item's text: ids, refs, timestamps,
// and collection or workspace names. They are left as written, so an event
// built later from the database still matches them. Everything else in an
// owned snapshot is rewritten: a key missing here can only make a
// redaction refuse (post-check), never leave the item's text behind.
func redactStructuralKey(k string) bool {
	if k == "id" || strings.HasSuffix(k, "_id") || strings.HasSuffix(k, "_at") {
		return true
	}
	switch k {
	case "ref", "item_ref", "item_number", "parent_ref", "event", "kind", "type", "action", "source", "actor", "created_by", "updated_by", "last_modified_by",
		"collection_slug", "collection_name", "collection_icon", "collection_prefix", "workspace_slug", "workspace_name", "seq", "prev_seq", "version":
		return true
	}
	return false
}

// Bulk events may contain several items. Rewrite only snapshots owned by this
// item, preserving snapshots of other items in the same event.
func (m *RedactMatcher) rewriteOwnedJSON(raw, itemID string, whole bool) (string, int, error) {
	var value any
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	if dec.Decode(&value) != nil {
		return "", 0, &RedactError{Status: 500, Code: "redact_incomplete"}
	}
	total := 0
	root := true
	var visit func(any) (any, error)
	visit = func(v any) (any, error) {
		isRoot := root
		root = false
		switch x := v.(type) {
		case map[string]any:
			owned := (whole && isRoot) || x["id"] == itemID || x["item_id"] == itemID || x["renamed_item_id"] == itemID
			for k, v := range x {
				if owned && !redactStructuralKey(k) {
					b, err := redactJSONEncode(map[string]any{k: v})
					if err != nil {
						return nil, err
					}
					b, n, err := m.rewriteJSON(b)
					if err != nil {
						return nil, err
					}
					total += n
					var next map[string]any
					d := json.NewDecoder(strings.NewReader(b))
					d.UseNumber()
					if err = d.Decode(&next); err != nil {
						return nil, err
					}
					x[k] = next[k]
					continue
				}
				next, err := visit(v)
				if err != nil {
					return nil, err
				}
				x[k] = next
			}
		case []any:
			for i, v := range x {
				next, err := visit(v)
				if err != nil {
					return nil, err
				}
				x[i] = next
			}
		}
		return v, nil
	}
	value, err := visit(value)
	if err != nil {
		return "", 0, err
	}
	if total == 0 {
		return raw, 0, nil
	}
	out, err := redactJSONEncode(value)
	return out, total, err
}
func (m *RedactMatcher) rewriteSnapshotTitles(raw string) (string, int, error) {
	var values []map[string]any
	d := json.NewDecoder(strings.NewReader(raw))
	d.UseNumber()
	if d.Decode(&values) != nil {
		return "", 0, &RedactError{Status: 500, Code: "redact_incomplete"}
	}
	n := 0
	for _, v := range values {
		if t, ok := v["title"].(string); ok {
			c, err := m.Count(t)
			if err != nil {
				return "", 0, err
			}
			n += c
			v["title"] = m.Replace(t)
		}
	}
	if n == 0 {
		return raw, 0, nil
	}
	out, err := redactJSONEncode(values)
	return out, n, err
}
func redactJSONEncode(value any) (string, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(value); err != nil {
		return "", &RedactError{Status: 500, Code: "redact_incomplete"}
	}
	return strings.TrimSuffix(b.String(), "\n"), nil
}
