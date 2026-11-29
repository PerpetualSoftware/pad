package store

import (
	"encoding/json"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/models"
)

func TestMigrateStartSlot(t *testing.T) {
	for _, n := range []int{1, 2} {
		t.Run(string(rune('0'+n))+" active", func(t *testing.T) {
			s := testStore(t)
			ws := newTestWorkspace(t, s, "start-"+string(rune('0'+n)))
			if err := s.SeedCollectionsFromTemplate(ws.ID, ""); err != nil {
				t.Fatal(err)
			}
			coll, err := s.GetCollectionBySlug(ws.ID, "playbooks")
			if err != nil {
				t.Fatal(err)
			}
			var schema models.CollectionSchema
			if err := json.Unmarshal([]byte(coll.Schema), &schema); err != nil {
				t.Fatal(err)
			}
			fields := schema.Fields[:0]
			for _, f := range schema.Fields {
				if f.Key != "start" {
					fields = append(fields, f)
				}
			}
			schema.Fields = fields
			raw, _ := json.Marshal(schema)
			sc := string(raw)
			name := "Renamed workflows"
			if _, err := s.UpdateCollection(coll.ID, models.CollectionUpdate{Name: &name, Schema: &sc}); err != nil {
				t.Fatal(err)
			}
			var active []*models.Item
			for i := 0; i < n; i++ {
				it, err := s.CreateItem(ws.ID, coll.ID, models.ItemCreate{Title: "Active " + string(rune('a'+i)), Fields: `{"status":"active","trigger":"on-session-start","arguments":[{"default":9007199254740993}]}`})
				if err != nil {
					t.Fatal(err)
				}
				active = append(active, it)
			}
			draft, err := s.CreateItem(ws.ID, coll.ID, models.ItemCreate{Title: "Draft", Fields: `{"status":"draft","trigger":"on-session-start"}`})
			if err != nil {
				t.Fatal(err)
			}
			// Each subtest models an independent instance migration.
			if err := s.SetPlatformSetting("start_slot_migration_v1", ""); err != nil {
				t.Fatal(err)
			}
			res, err := s.MigrateStartSlot()
			if err != nil {
				t.Fatal(err)
			}
			if res.ItemsMarked != n || res.FieldsAdded != 1 || res.Raced != 0 {
				t.Fatalf("result: %+v", res)
			}
			coll, err = s.GetCollection(coll.ID)
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal([]byte(coll.Schema), &schema); err != nil {
				t.Fatal(err)
			}
			found := false
			for _, f := range schema.Fields {
				if f.Key == "start" {
					found = true
					if f.Label != "Session start" || f.Type != "select" || len(f.Options) != 2 || f.Options[0] != "run" || f.Options[1] != "offer" {
						t.Fatal(f)
					}
				}
			}
			if !found {
				t.Fatal("missing start field on renamed collection")
			}
			for _, it := range active {
				got, err := s.GetItem(it.ID)
				if err != nil {
					t.Fatal(err)
				}
				var f map[string]any
				if err := models.DecodeJSONKeepingNumbers([]byte(got.Fields), &f); err != nil {
					t.Fatal(err)
				}
				if args, ok := f["arguments"].([]any); !ok || len(args) != 1 || args[0].(map[string]any)["default"] != json.Number("9007199254740993") {
					t.Fatalf("migration changed arguments: %v", f["arguments"])
				}
				if f["start"] != "offer" || f["trigger"] != "on-session-start" || got.Seq <= it.Seq {
					t.Fatalf("item: %+v", got)
				}
				var actor, source, meta string
				if err := s.db.QueryRow(s.q(`SELECT actor, source, metadata FROM activities WHERE document_id = ? AND actor = 'system'`), it.ID).Scan(&actor, &source, &meta); err != nil {
					t.Fatal(err)
				}
				seq, prev, _, broken, ok := seqStamp(meta)
				if source != "system" || !ok || broken || seq != got.Seq || prev != it.Seq {
					t.Fatalf("activity %s %s", source, meta)
				}
			}
			got, err := s.GetItem(draft.ID)
			if err != nil {
				t.Fatal(err)
			}
			if got.Fields != draft.Fields || got.Seq != draft.Seq {
				t.Fatal("draft changed")
			}
			cleared := `{"status":"active","trigger":"on-session-start"}`
			if _, err := s.UpdateItem(active[0].ID, models.ItemUpdate{Fields: &cleared}); err != nil {
				t.Fatal(err)
			}
			res, err = s.MigrateStartSlot()
			if err != nil {
				t.Fatal(err)
			}
			if res.WorkspacesScanned != 0 || res.ItemsMarked != 0 {
				t.Fatalf("marker not honored: %+v", res)
			}
			got, err = s.GetItem(active[0].ID)
			if err != nil {
				t.Fatal(err)
			}
			var clearedFields map[string]any
			if err := json.Unmarshal([]byte(got.Fields), &clearedFields); err != nil {
				t.Fatal(err)
			}
			if clearedFields["start"] != nil || clearedFields["status"] != "active" || clearedFields["trigger"] != "on-session-start" {
				t.Fatal("owner choice overwritten")
			}
		})
	}
}

func TestMigrateStartSlot_ConditionalWrite(t *testing.T) {
	s := testStore(t)
	ws := newTestWorkspace(t, s, "start-race")
	if err := s.SeedCollectionsFromTemplate(ws.ID, ""); err != nil {
		t.Fatal(err)
	}
	coll, err := s.GetCollectionBySlug(ws.ID, "playbooks")
	if err != nil {
		t.Fatal(err)
	}
	it, err := s.CreateItem(ws.ID, coll.ID, models.ItemCreate{Title: "Changed", Fields: `{"status":"active","trigger":"on-session-start"}`})
	if err != nil {
		t.Fatal(err)
	}
	fields := `{"status":"draft","trigger":"manual"}`
	updated, err := s.UpdateItem(it.ID, models.ItemUpdate{Fields: &fields})
	if err != nil {
		t.Fatal(err)
	}
	changed, already, err := s.migrateStartItem(*it, `{"start":"offer","status":"active"}`)
	if err != nil || changed || already {
		t.Fatalf("stale write: %v %v", changed, err)
	}
	got, err := s.GetItem(it.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Fields != updated.Fields || got.Seq != updated.Seq {
		t.Fatal("concurrent write overwritten")
	}
	var n int
	if err := s.db.QueryRow(s.q(`SELECT COUNT(*) FROM activities WHERE document_id = ? AND actor = 'system'`), it.ID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatal("activity written for losing update")
	}
}

// An unfinished run leaves the marker unset, so the next boot reruns. An
// item the first run marked and the owner then cleared must stay cleared.
func TestMigrateStartSlot_RerunKeepsOwnerClear(t *testing.T) {
	s := testStore(t)
	ws := newTestWorkspace(t, s, "start-rerun")
	if err := s.SeedCollectionsFromTemplate(ws.ID, ""); err != nil {
		t.Fatal(err)
	}
	coll, err := s.GetCollectionBySlug(ws.ID, "playbooks")
	if err != nil {
		t.Fatal(err)
	}
	it, err := s.CreateItem(ws.ID, coll.ID, models.ItemCreate{Title: "Legacy", Fields: `{"status":"active","trigger":"on-session-start"}`})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetPlatformSetting(startSlotMigrationMarker, ""); err != nil {
		t.Fatal(err)
	}
	if res, err := s.MigrateStartSlot(); err != nil || res.ItemsMarked != 1 {
		t.Fatalf("first run: %+v %v", res, err)
	}
	cleared := `{"status":"active","trigger":"on-session-start","start":""}`
	if _, err := s.UpdateItem(it.ID, models.ItemUpdate{Fields: &cleared}); err != nil {
		t.Fatal(err)
	}
	// Model the first run having lost a race elsewhere: no marker.
	if err := s.SetPlatformSetting(startSlotMigrationMarker, ""); err != nil {
		t.Fatal(err)
	}
	res, err := s.MigrateStartSlot()
	if err != nil {
		t.Fatal(err)
	}
	if res.ItemsMarked != 0 || res.Raced != 0 {
		t.Fatalf("rerun: %+v", res)
	}
	got, err := s.GetItem(it.ID)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal([]byte(got.Fields), &fields); err != nil {
		t.Fatal(err)
	}
	if fields["start"] != "" {
		t.Fatalf("rerun re-marked an item the owner cleared: %v", fields)
	}
	if v, _ := s.GetPlatformSetting(startSlotMigrationMarker); v == "" {
		t.Fatal("a clean rerun must write the marker")
	}
}

// A workspace whose playbooks already carry their own start field keeps it:
// no schema change and no item written.
func TestMigrateStartSlot_UnrelatedStartFieldUntouched(t *testing.T) {
	s := testStore(t)
	ws := newTestWorkspace(t, s, "start-custom")
	if err := s.SeedCollectionsFromTemplate(ws.ID, ""); err != nil {
		t.Fatal(err)
	}
	coll, err := s.GetCollectionBySlug(ws.ID, "playbooks")
	if err != nil {
		t.Fatal(err)
	}
	var schema models.CollectionSchema
	if err := json.Unmarshal([]byte(coll.Schema), &schema); err != nil {
		t.Fatal(err)
	}
	fields := schema.Fields[:0]
	for _, f := range schema.Fields {
		if f.Key != "start" {
			fields = append(fields, f)
		}
	}
	schema.Fields = append(fields, models.FieldDef{Key: "start", Label: "Start date", Type: "text"})
	raw, _ := json.Marshal(schema)
	sc := string(raw)
	if _, err := s.UpdateCollection(coll.ID, models.CollectionUpdate{Schema: &sc}); err != nil {
		t.Fatal(err)
	}
	it, err := s.CreateItem(ws.ID, coll.ID, models.ItemCreate{Title: "Legacy", Fields: `{"status":"active","trigger":"on-session-start"}`})
	if err != nil {
		t.Fatal(err)
	}
	before, err := s.GetCollection(coll.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetPlatformSetting(startSlotMigrationMarker, ""); err != nil {
		t.Fatal(err)
	}
	res, err := s.MigrateStartSlot()
	if err != nil {
		t.Fatal(err)
	}
	if res.ItemsMarked != 0 || res.FieldsAdded != 0 || res.SkippedIncompatible != 1 {
		t.Fatalf("result: %+v", res)
	}
	after, err := s.GetCollection(coll.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.Schema != before.Schema {
		t.Fatal("schema changed")
	}
	got, err := s.GetItem(it.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Seq != it.Seq || got.Fields != it.Fields {
		t.Fatalf("item written: %s", got.Fields)
	}
}
