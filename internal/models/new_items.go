package models

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

const (
	NewItemsTop    = "top"
	NewItemsBottom = "bottom"
)

var errNewItemsInvalid = errors.New(`settings.new_items must be "top" or "bottom"`)

// CollectionNewItemsJSON reports where newly created parentless items land in
// manual order for the given stored settings JSON. Anything other than the
// exact JSON string "bottom" reads as "top".
func CollectionNewItemsJSON(settingsJSON string) string {
	var m map[string]json.RawMessage
	if err := json.Unmarshal([]byte(settingsJSON), &m); err != nil {
		return NewItemsTop
	}
	raw, ok := m["new_items"]
	if !ok {
		return NewItemsTop
	}
	var v string
	if err := json.Unmarshal(raw, &v); err != nil {
		return NewItemsTop
	}
	if v == NewItemsBottom {
		return NewItemsBottom
	}
	return NewItemsTop
}

// ValidateNewItemsSetting refuses a present new_items key whose value is not
// the string "top" or "bottom" (including JSON null). An absent key or
// settings that do not parse as an object return nil.
func ValidateNewItemsSetting(settingsJSON string) error {
	raw := strings.TrimSpace(settingsJSON)
	if raw == "" {
		return nil
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &m); err != nil || m == nil {
		return nil
	}
	v, ok := m["new_items"]
	if !ok {
		return nil
	}
	var s string
	if err := json.Unmarshal(v, &s); err != nil {
		return errNewItemsInvalid
	}
	if s != NewItemsTop && s != NewItemsBottom {
		return errNewItemsInvalid
	}
	return nil
}

// SetNewItems returns settingsJSON with new_items set to v and every other key
// unchanged. Settings that do not parse as an object wrap ErrSettingsNotObject.
func SetNewItems(settingsJSON, v string) (string, error) {
	if v != NewItemsTop && v != NewItemsBottom {
		return "", errNewItemsInvalid
	}
	raw := strings.TrimSpace(settingsJSON)
	if raw == "" {
		raw = "{}"
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &m); err != nil || m == nil {
		return "", fmt.Errorf("%w; new_items cannot be set", ErrSettingsNotObject)
	}
	encoded, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	m["new_items"] = json.RawMessage(encoded)
	out, err := json.Marshal(m)
	if err != nil {
		return "", err
	}
	return string(out), nil
}
