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

// JSON is visited as decoded leaves. Item-owned JSON uses the same walker as
// event snapshots, including structural keys at every depth.
func (m *RedactMatcher) rewriteJSON(raw string) (string, int, error) {
	return m.rewriteOwnedJSON(raw, "", true)
}

// redactStructuralKey reports identity and structure, not item text. Keep this
// check recursive: an unrecognized key may cause the post-check to refuse,
// but must never cause an unknown text leaf to be silently skipped.
func redactStructuralKey(k string) bool {
	k = strings.ToLower(k)
	if k == "id" || strings.HasSuffix(k, "_id") || strings.HasSuffix(k, "_ids") ||
		strings.HasSuffix(k, "_at") || strings.HasSuffix(k, "_by") ||
		strings.HasSuffix(k, "_seq") || strings.HasSuffix(k, "_status") ||
		strings.HasSuffix(k, "_state") || strings.HasSuffix(k, "_wall") ||
		strings.HasSuffix(k, "_days") || strings.HasSuffix(k, "_secs") {
		return true
	}
	switch k {
	case "ref", "item_ref", "item_number", "parent_ref", "event", "kind", "type", "action", "source", "actor", "last_modified_by",
		"collection_slug", "collection_name", "collection_icon", "collection_prefix", "workspace_slug", "workspace_name", "seq", "prev_seq", "version",
		"status", "state", "number", "role", "author", "agent", "agent_name", "actor_name", "creator", "via_app", "via_app_name", "actor_via_app",
		"parent_title", "parent_slug", "parent_collection_slug", "moved_to", "assigned_user_name", "assigned_user_email", "agent_role_name", "agent_role_slug", "agent_role_icon",
		"undo_of", "holder", "worker", "workspace_owner_username",
		"from_collection", "to_collection", "bulk_op", "original_actor", "actual_source", "reason_source", "set_by_kind",
		"tz", "floating", "dtstart", "dtend", "rrule", "rdates", "exdates", "anchor", "audience", "lead_minutes", "deadline_behavior", "roles_deadline_behavior", "roles_origin",
		"occurrence_key", "target", "earliest", "deadline", "occupied_until", "done_value", "transition_seq", "error_code",
		// Checkpoint structs use Go field names rather than JSON tags.
		"scheduleid", "resolutionid", "actoruserid", "commentid", "itemseq", "journalids", "key", "operation", "blockedcode", "updatedat", "recipient", "identities":
		return true
	}
	return false
}

// A bare id can also identify an implementation note, decision-log entry or
// schedule row. Item snapshots have item fields; item_id explicitly owns child
// rows (including comments whose own id is different).
func redactSnapshotID(x map[string]any, key string) string {
	id, _ := x["id"].(string)
	if id == "" {
		return ""
	}
	if key == "item" || key == "items" || key == "members" {
		return id
	}
	for _, k := range []string{"title", "content", "ref", "collection_id", "item_number", "fields", "tags"} {
		if _, ok := x[k]; ok {
			return id
		}
	}
	return ""
}

// Ownership is inherited through maps, arrays and serialized JSON. An explicit
// foreign item snapshot terminates that inheritance for its entire subtree.
func (m *RedactMatcher) rewriteOwnedJSON(raw, itemID string, whole bool) (string, int, error) {
	return m.rewriteOwnedJSONAt(raw, itemID, whole, false)
}

// redactFieldMapKey names a map whose own keys are schema field keys chosen by
// users, so no key name at that level marks a structural value: typed values
// are refused by the schema check before any rewrite. Entries below a field
// value (notes, decision-log rows) are ordinary JSON again.
func redactFieldMapKey(k string) bool {
	k = strings.ToLower(k)
	return k == "fields" || k == "seed_fields"
}

// rewriteOwnedJSONAt is rewriteOwnedJSON for a column whose root may itself be
// a field map (items.fields, item_builtin_origin.seed_fields).
func (m *RedactMatcher) rewriteOwnedJSONAt(raw, itemID string, whole, rootFields bool) (string, int, error) {
	var value any
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	if dec.Decode(&value) != nil {
		return "", 0, &RedactError{Status: 500, Code: "redact_incomplete"}
	}
	total := 0
	var visit func(any, string, bool, bool) (any, error)
	visit = func(v any, key string, owned, fieldMap bool) (any, error) {
		switch x := v.(type) {
		case string:
			switch strings.ToLower(key) {
			case "fields", "tags", "answer", "edits", "seed_fields", "phase_data", "schedule", "before_json", "after_json":
				if json.Valid([]byte(x)) {
					var nested any
					d := json.NewDecoder(strings.NewReader(x))
					d.UseNumber()
					if err := d.Decode(&nested); err != nil {
						return nil, err
					}
					// Serialized scalars cannot change type. Structural-only
					// objects and foreign snapshots are simply out of scope.
					if owned {
						switch nested.(type) {
						case json.Number, bool, nil:
							c, err := m.Count(x)
							if err != nil {
								return nil, err
							}
							if c > 0 {
								return nil, &RedactError{Status: 422, Code: "redact_structured_field", Field: m.Replace(key)}
							}
						}
					}
					before := total
					next, err := visit(nested, "", owned, redactFieldMapKey(key))
					if err != nil {
						return nil, err
					}
					if total == before {
						return x, nil
					}
					return redactJSONEncode(next)
				}
			}
			if owned {
				n, err := m.Count(x)
				total += n
				if err != nil {
					return nil, err
				}
				return m.Replace(x), nil
			}
		case map[string]any:
			if itemID != "" {
				owner, _ := x["item_id"].(string)
				if owner == "" {
					owner = redactSnapshotID(x, key)
				}
				if owner != "" && owner != itemID {
					return v, nil
				}
				owned = owned || owner == itemID || x["id"] == itemID || x["renamed_item_id"] == itemID
			}
			for k, v := range x {
				// Forecast row images store a date under the otherwise textual
				// name "value"; other stores can use that name for item text.
				// A copy's answer keeps an object under "source", which is
				// otherwise the name of a write's origin.
				if m, ok := v.(map[string]any); ok && !fieldMap && k == "source" {
					next, err := visit(m, k, owned, false)
					if err != nil {
						return nil, err
					}
					x[k] = next
					continue
				}
				if !fieldMap && (redactStructuralKey(k) || (key == "forecast" && k == "value")) {
					continue
				}
				next, err := visit(v, k, owned, redactFieldMapKey(k))
				if err != nil {
					return nil, err
				}
				x[k] = next
			}
		case []any:
			for i, v := range x {
				entryKey := key
				if _, ok := v.(string); ok {
					// Array strings are text, not another serialization layer.
					entryKey = ""
				}
				next, err := visit(v, entryKey, owned, false)
				if err != nil {
					return nil, err
				}
				x[i] = next
			}
		}
		return v, nil
	}
	value, err := visit(value, "", whole, rootFields)
	if err != nil {
		return "", 0, err
	}
	if total == 0 {
		return raw, 0, nil
	}
	out, err := redactJSONEncode(value)
	return out, total, err
}
func (m *RedactMatcher) rewriteSnapshotTitles(raw, originalTitle string) (string, int, error) {
	var values []map[string]any
	d := json.NewDecoder(strings.NewReader(raw))
	d.UseNumber()
	if d.Decode(&values) != nil {
		return "", 0, &RedactError{Status: 500, Code: "redact_incomplete"}
	}
	n := 0
	for _, v := range values {
		if t, ok := v["title"].(string); ok && t == originalTitle {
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
