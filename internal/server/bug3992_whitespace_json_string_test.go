package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/PerpetualSoftware/pad/internal/store"
)

// BUG-3992: a JSON-string field holding only whitespace is the "" sentinel.
// Every door must answer it, and store, exactly as it does for "". Before the
// decoder normalized it, tags and view config stored the whitespace verbatim
// on SQLite (not JSON) and answered 500 on Postgres, and an item create
// refused whitespace-only fields.
func TestBUG3992_WhitespaceJSONStringsActAsEmpty(t *testing.T) {
	t.Parallel()
	forEachDialect(t, func(t *testing.T, d store.DriverType) {
		f := newBUG3976Fixture(t, d)
		n := 0
		name := func() string { n++; return fmt.Sprintf("Blank %d", n) }

		// create posts body and returns the new row's id and slug.
		create := func(t *testing.T, path string, body map[string]any) (id, slug string) {
			t.Helper()
			rr := f.do("POST", path, f.ownerTok, body)
			if rr.Code != http.StatusCreated {
				t.Fatalf("seed POST %s: got %d %s, want 201", path, rr.Code, rr.Body.String())
			}
			var row struct {
				ID   string `json:"id"`
				Slug string `json:"slug"`
			}
			parseJSON(t, rr, &row)
			return row.ID, row.Slug
		}
		stored := func(t *testing.T, table, column, id string) string {
			t.Helper()
			var s string
			q := f.srv.store.D().Rebind("SELECT " + column + " FROM " + table + " WHERE id = ?")
			if err := f.srv.store.DB().QueryRow(q, id).Scan(&s); err != nil {
				t.Fatalf("read %s.%s: %v", table, column, err)
			}
			return s
		}

		_, collSlug := create(t, f.base, map[string]any{"name": name()})
		itemsPath := f.base + "/" + collSlug + "/items"
		viewsPath := f.base + "/" + collSlug + "/views"
		itemPath := "/api/v1/workspaces/" + f.wsSlug + "/items/"

		doors := []struct {
			name, table, column string
			// send writes raw through the door; id is the row it wrote to.
			send func(t *testing.T, raw string) (code int, body, id string)
		}{
			{"traits create", "collections", "traits", func(t *testing.T, raw string) (int, string, string) {
				return f.postRaw(f.base, map[string]any{"name": name(), "traits": raw})
			}},
			{"traits update", "collections", "traits", func(t *testing.T, raw string) (int, string, string) {
				id, slug := create(t, f.base, map[string]any{"name": name()})
				rr := f.do("PATCH", f.base+"/"+slug, f.ownerTok, map[string]any{"traits": raw})
				return rr.Code, rr.Body.String(), id
			}},
			{"item fields create", "items", "fields", func(t *testing.T, raw string) (int, string, string) {
				return f.postRaw(itemsPath, map[string]any{"title": name(), "fields": raw})
			}},
			{"item fields update", "items", "fields", func(t *testing.T, raw string) (int, string, string) {
				id, slug := create(t, itemsPath, map[string]any{"title": name()})
				rr := f.do("PATCH", itemPath+slug, f.ownerTok, map[string]any{"fields": raw})
				return rr.Code, rr.Body.String(), id
			}},
			{"item tags create", "items", "tags", func(t *testing.T, raw string) (int, string, string) {
				return f.postRaw(itemsPath, map[string]any{"title": name(), "tags": raw})
			}},
			{"item tags update", "items", "tags", func(t *testing.T, raw string) (int, string, string) {
				id, slug := create(t, itemsPath, map[string]any{"title": name(), "tags": `["a"]`})
				rr := f.do("PATCH", itemPath+slug, f.ownerTok, map[string]any{"tags": raw})
				return rr.Code, rr.Body.String(), id
			}},
			{"view config create", "views", "config", func(t *testing.T, raw string) (int, string, string) {
				return f.postRaw(viewsPath, map[string]any{"name": name(), "view_type": "list", "config": raw})
			}},
			{"view config update", "views", "config", func(t *testing.T, raw string) (int, string, string) {
				id, _ := create(t, viewsPath, map[string]any{"name": name(), "view_type": "list", "config": `{"sort":"title"}`})
				rr := f.do("PATCH", viewsPath+"/"+id, f.ownerTok, map[string]any{"config": raw})
				return rr.Code, rr.Body.String(), id
			}},
		}

		for _, door := range doors {
			t.Run(door.name, func(t *testing.T) {
				wantCode, wantBody, wantID := door.send(t, "")
				wantStored := ""
				if wantID != "" {
					wantStored = stored(t, door.table, door.column, wantID)
					if !json.Valid([]byte(wantStored)) {
						t.Fatalf(`"": stored %q, which is not JSON`, wantStored)
					}
				}
				t.Logf(`"": %d, stored %q`, wantCode, wantStored)

				for _, raw := range []string{" ", "\t\r\n "} {
					code, body, id := door.send(t, raw)
					got := ""
					if id != "" {
						got = stored(t, door.table, door.column, id)
					}
					t.Logf("%q: %d, stored %q", raw, code, got)
					if code != wantCode {
						t.Errorf("%q: got %d %s, want %d as for \"\" (%s)", raw, code, body, wantCode, wantBody)
					}
					if got != wantStored {
						t.Errorf("%q: stored %q, want %q as for \"\"", raw, got, wantStored)
					}
				}
			})
		}
	})
}

// postRaw posts body as the owner and returns the answer and, on a 201, the
// new row's id.
func (f *bug3976Fixture) postRaw(path string, body map[string]any) (code int, text, id string) {
	f.t.Helper()
	rr := f.do("POST", path, f.ownerTok, body)
	text = rr.Body.String()
	if rr.Code == http.StatusCreated {
		var row models.Item
		parseJSON(f.t, rr, &row)
		id = row.ID
	}
	return rr.Code, text, id
}
