package store

import (
	"database/sql"
	"errors"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/models"
)

func finalizeItem(t *testing.T, s *Store) *models.Item {
	t.Helper()
	ws := createTestWorkspace(t, s, "Finalize")
	c, err := s.CreateCollection(ws.ID, models.CollectionCreate{Name: "Notes", Schema: `{"fields":[]}`})
	if err != nil {
		t.Fatal(err)
	}
	it, err := s.CreateItem(ws.ID, c.ID, models.ItemCreate{Title: "Item", Content: "original", Fields: `{"start":"run","keep":true}`})
	if err != nil {
		t.Fatal(err)
	}
	return it
}
func TestUpdateItem_FieldsFinalizeInTx(t *testing.T) {
	s := testStore(t)
	it := finalizeItem(t, s)
	calls := 0
	content := "changed"
	input := models.ItemUpdate{Content: &content, FieldsPatch: map[string]any{"arguments": "new"}}
	input.FieldsFinalize = func(tx *sql.Tx, existing *models.Item, fields string, body *string) (string, error) {
		calls++
		if body == nil || *body != content || existing.Content != "original" {
			t.Fatalf("preimage/body: %+v %v", existing, body)
		}
		var stored string
		if err := tx.QueryRow(s.q(`SELECT fields FROM items WHERE id = ?`), it.ID).Scan(&stored); err != nil {
			t.Fatal(err)
		}
		if stored != it.Fields {
			t.Fatalf("fields already written: %s", stored)
		}
		merged, err := mergeFieldsPatch(it.Fields, map[string]any{"arguments": "new"})
		if err != nil {
			t.Fatal(err)
		}
		if fields != merged {
			t.Fatalf("retry base = %s, want %s", fields, merged)
		}
		return `{"start":"offer","keep":true,"arguments":"new"}`, nil
	}
	input.AfterWriteTx = func(tx *sql.Tx, updated *models.Item) error {
		if extractFieldValue(updated.Fields, "start") != "offer" {
			t.Fatalf("final fields not stored: %s", updated.Fields)
		}
		if calls == 1 {
			return errParentSetChanged
		}
		return nil
	}
	got, err := s.UpdateItem(it.ID, input)
	if err != nil {
		t.Fatal(err)
	}
	if calls != 2 || extractFieldValue(got.Fields, "start") != "offer" || got.Content != content {
		t.Fatalf("result: calls=%d %+v", calls, got)
	}
	// A finalize refusal rolls back the body along with the fields.
	refusal := errors.New("finalize refused")
	content = "refused"
	input.FieldsFinalize = func(*sql.Tx, *models.Item, string, *string) (string, error) { return "", refusal }
	if _, err := s.UpdateItem(it.ID, input); !errors.Is(err, refusal) {
		t.Fatalf("error: %v", err)
	}
	after, _ := s.GetItem(it.ID)
	if after.Content != got.Content || after.Fields != got.Fields || after.Seq != got.Seq {
		t.Fatalf("refused write changed row: %+v", after)
	}
}
func TestMaterializeFlush_Finalize(t *testing.T) {
	s := testStore(t)
	it := finalizeItem(t, s)
	cursor, err := s.AppendYjsUpdate(it.ID, []byte{0, 2, 5, 1, 1, 0, 127, 0}, "1")
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	outcome, got, err := s.MaterializeFlush(it.ID, cursor, "recovered", func(tx *sql.Tx, existing *models.Item, fields string, body *string) (string, error) {
		calls++
		var content string
		if err := tx.QueryRow(s.q(`SELECT content FROM items WHERE id = ?`), it.ID).Scan(&content); err != nil {
			t.Fatal(err)
		}
		if content != it.Content || fields != it.Fields || existing.ID != it.ID || body == nil || *body != "recovered" {
			t.Fatal("wrong finalize inputs")
		}
		return `{"start":"offer"}`, nil
	})
	if err != nil || outcome != MaterializeApplied || calls != 1 {
		t.Fatalf("flush: %s %v calls %d", outcome, err, calls)
	}
	stored, err := s.GetItem(it.ID)
	if err != nil {
		t.Fatal(err)
	}
	if extractFieldValue(got.Fields, "start") != "offer" || stored.Fields != got.Fields || stored.Content != "recovered" {
		t.Fatalf("stored: %+v", stored)
	}
}
