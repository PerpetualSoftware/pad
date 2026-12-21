package models

import (
	"errors"
	"testing"
)

func TestNewItems_ReadSetValidate(t *testing.T) {
	readCases := []struct {
		name string
		in   string
		want string
	}{
		{name: "empty", in: "", want: NewItemsTop},
		{name: "empty object", in: "{}", want: NewItemsTop},
		{name: "unparseable", in: "not json", want: NewItemsTop},
		{name: "array", in: `[1]`, want: NewItemsTop},
		{name: "top", in: `{"new_items":"top"}`, want: NewItemsTop},
		{name: "bottom", in: `{"new_items":"bottom"}`, want: NewItemsBottom},
		{name: "wrong case", in: `{"new_items":"Bottom"}`, want: NewItemsTop},
		{name: "number", in: `{"new_items":5}`, want: NewItemsTop},
		{name: "null", in: `{"new_items":null}`, want: NewItemsTop},
		{name: "boolean", in: `{"new_items":true}`, want: NewItemsTop},
		{name: "other string", in: `{"new_items":"middle"}`, want: NewItemsTop},
	}
	for _, tc := range readCases {
		t.Run("read/"+tc.name, func(t *testing.T) {
			if got := CollectionNewItemsJSON(tc.in); got != tc.want {
				t.Errorf("CollectionNewItemsJSON(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}

	const wantErrMsg = `settings.new_items must be "top" or "bottom"`
	validateCases := []struct {
		name   string
		in     string
		wantOK bool
	}{
		{name: "empty", in: "", wantOK: true},
		{name: "empty object", in: "{}", wantOK: true},
		{name: "unparseable", in: "not json", wantOK: true},
		{name: "non-object", in: `[1]`, wantOK: true},
		{name: "top", in: `{"new_items":"top"}`, wantOK: true},
		{name: "bottom", in: `{"new_items":"bottom"}`, wantOK: true},
		{name: "middle", in: `{"new_items":"middle"}`, wantOK: false},
		{name: "wrong case", in: `{"new_items":"Bottom"}`, wantOK: false},
		{name: "null", in: `{"new_items":null}`, wantOK: false},
		{name: "number", in: `{"new_items":5}`, wantOK: false},
		{name: "boolean", in: `{"new_items":false}`, wantOK: false},
		{name: "empty string", in: `{"new_items":""}`, wantOK: false},
	}
	for _, tc := range validateCases {
		t.Run("validate/"+tc.name, func(t *testing.T) {
			err := ValidateNewItemsSetting(tc.in)
			if tc.wantOK {
				if err != nil {
					t.Errorf("ValidateNewItemsSetting(%q) = %v, want nil", tc.in, err)
				}
				return
			}
			if err == nil {
				t.Fatalf("ValidateNewItemsSetting(%q) = nil, want error", tc.in)
			}
			if err.Error() != wantErrMsg {
				t.Errorf("ValidateNewItemsSetting(%q) error = %q, want %q", tc.in, err.Error(), wantErrMsg)
			}
		})
	}

	// SetNewItems on an existing object preserves other keys.
	set, err := SetNewItems(`{"layout":"balanced"}`, NewItemsBottom)
	if err != nil {
		t.Fatalf("SetNewItems on object: %v", err)
	}
	if got := CollectionNewItemsJSON(set); got != NewItemsBottom {
		t.Errorf("CollectionNewItemsJSON(%q) = %q, want %q", set, got, NewItemsBottom)
	}
	if err := ValidateNewItemsSetting(set); err != nil {
		t.Errorf("ValidateNewItemsSetting(%q) = %v, want nil", set, err)
	}

	// SetNewItems on empty settings starts a fresh object.
	setEmpty, err := SetNewItems("", NewItemsTop)
	if err != nil {
		t.Fatalf("SetNewItems on empty: %v", err)
	}
	if got := CollectionNewItemsJSON(setEmpty); got != NewItemsTop {
		t.Errorf("CollectionNewItemsJSON(%q) = %q, want %q", setEmpty, got, NewItemsTop)
	}

	// SetNewItems on a non-object wraps ErrSettingsNotObject.
	for _, bad := range []string{`[1]`, `"text"`, `null`, `not json`} {
		if _, err := SetNewItems(bad, NewItemsBottom); !errors.Is(err, ErrSettingsNotObject) {
			t.Errorf("SetNewItems(%q) err = %v, want wrapping ErrSettingsNotObject", bad, err)
		}
	}
}
