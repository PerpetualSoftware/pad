package mcp

import (
	"encoding/json"
	"testing"
)

func TestTASK5252_CollectionMappersCarryNewItems(t *testing.T) {
	for _, v := range []string{"top", "bottom"} {
		_, _, body, err := mapCollectionCreate(map[string]any{
			"workspace": "w",
			"name":      "Queue",
			"new_items": v,
		})
		if err != nil {
			t.Fatalf("create(%s): %v", v, err)
		}
		var createPayload map[string]any
		if err := json.Unmarshal(body, &createPayload); err != nil {
			t.Fatalf("decode create payload: %v", err)
		}
		settingsStr, ok := createPayload["settings"].(string)
		if !ok {
			t.Fatalf("create settings = %T (%v), want JSON string", createPayload["settings"], createPayload["settings"])
		}
		var createSettings map[string]any
		if err := json.Unmarshal([]byte(settingsStr), &createSettings); err != nil {
			t.Fatalf("decode create settings: %v", err)
		}
		if createSettings["new_items"] != v {
			t.Fatalf("create settings.new_items = %v, want %q", createSettings["new_items"], v)
		}

		_, _, body, err = mapCollectionUpdate(map[string]any{
			"workspace": "w",
			"slug":      "queue",
			"new_items": v,
		})
		if err != nil {
			t.Fatalf("update(%s): %v", v, err)
		}
		var updatePayload map[string]any
		if err := json.Unmarshal(body, &updatePayload); err != nil {
			t.Fatalf("decode update payload: %v", err)
		}
		updateSettings, ok := updatePayload["settings"].(map[string]any)
		if !ok {
			t.Fatalf("update settings = %T (%v), want map", updatePayload["settings"], updatePayload["settings"])
		}
		if updateSettings["new_items"] != v {
			t.Fatalf("update settings.new_items = %v, want %q", updateSettings["new_items"], v)
		}
	}

	// Omitted new_items is not sent on update or added on create.
	_, _, createBody, err := mapCollectionCreate(map[string]any{"workspace": "w", "name": "Queue"})
	if err != nil {
		t.Fatal(err)
	}
	var createPayload map[string]any
	_ = json.Unmarshal(createBody, &createPayload)
	var createSettings map[string]any
	_ = json.Unmarshal([]byte(createPayload["settings"].(string)), &createSettings)
	if _, has := createSettings["new_items"]; has {
		t.Fatalf("omitted new_items was added to create settings: %s", createPayload["settings"])
	}

	_, _, updateBody, err := mapCollectionUpdate(map[string]any{"workspace": "w", "slug": "queue", "name": "Q"})
	if err != nil {
		t.Fatal(err)
	}
	var updatePayload map[string]any
	_ = json.Unmarshal(updateBody, &updatePayload)
	if _, has := updatePayload["settings"]; has {
		t.Fatalf("omitted new_items sent settings on update: %s", updateBody)
	}
}
