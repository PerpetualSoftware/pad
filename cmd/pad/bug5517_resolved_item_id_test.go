package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"path"
	"strings"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/PerpetualSoftware/pad/internal/store"
	"github.com/PerpetualSoftware/pad/internal/store/storetest"
)

// refSlugEnv is a real server holding a task, and a doc whose slug spells that
// task's ref in lowercase.
type refSlugEnv struct {
	*jsonContractEnv
	store     *store.Store
	task, doc *models.Item
}

func newRefSlugEnv(t *testing.T) refSlugEnv {
	t.Helper()
	var st *store.Store
	env := newJSONContractEnv(t, func(t *testing.T) *store.Store {
		st = storetest.NewSQLite(t)
		return st
	})
	ws, err := st.GetWorkspaceBySlug("demo")
	if err != nil || ws == nil {
		t.Fatalf("workspace: %v", err)
	}
	task, err := st.ResolveItem(ws.ID, env.refA)
	if err != nil || task == nil {
		t.Fatalf("task %s: %v", env.refA, err)
	}
	docs, err := st.GetCollectionBySlug(ws.ID, "docs")
	if err != nil || docs == nil {
		t.Fatalf("docs collection: %v", err)
	}
	doc, err := st.CreateItem(ws.ID, docs.ID, models.ItemCreate{Title: fmt.Sprintf("Task %d", *task.ItemNumber), Fields: "{}"})
	if err != nil {
		t.Fatal(err)
	}
	if doc, err = st.GetItem(doc.ID); err != nil {
		t.Fatal(err)
	}
	if doc.Slug != strings.ToLower(task.Ref) || doc.Ref == task.Ref {
		t.Fatalf("premise: doc %s has slug %q, want the lowercase of %s", doc.Ref, doc.Slug, task.Ref)
	}
	return refSlugEnv{jsonContractEnv: env, store: st, task: task, doc: doc}
}

func TestSetAsideDiscard_ItemWhoseSlugSpellsAnotherRef(t *testing.T) {
	env := newRefSlugEnv(t)
	if _, err := env.store.AppendYjsUpdate(env.task.ID, []byte{0x00, 0x02, 0x04, 0x01, 0x9A, 0x7C, 0x00}, "1"); err != nil {
		t.Fatal(err)
	}
	if moved, _, err := env.store.SetAsideAndClearOpLog(env.task.ID); err != nil || moved != 1 {
		t.Fatalf("premise: set aside %d rows on the task, want 1 (%v)", moved, err)
	}

	out, stderr, err := env.run(t, "item", "set-aside", env.doc.Ref, "--discard")
	if err != nil {
		t.Fatalf("set-aside: %v (stderr %q)", err, stderr)
	}
	var got struct {
		Ref       string `json:"ref"`
		Discarded *int64 `json:"discarded"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("decode %q: %v", out, err)
	}
	if got.Ref != env.doc.Ref || got.Discarded == nil || *got.Discarded != 0 {
		t.Errorf("answer %s, want 0 discarded on %s", out, env.doc.Ref)
	}
	rows, err := env.store.ListYjsSetAside(env.task.ID)
	if err != nil || len(rows) != 1 {
		t.Errorf("%s has %d set-aside rows, want its 1 kept (%v)", env.task.Ref, len(rows), err)
	}
}

// The command resolves the item before it writes only against an older server:
// one that does not advertise item_field_append and takes the whole fields blob.
// The front stands in for it, resolving the PATCH path as the server does.
func TestNote_ItemWhoseSlugSpellsAnotherRef(t *testing.T) {
	env := newRefSlugEnv(t)
	target, err := url.Parse(env.url)
	if err != nil {
		t.Fatal(err)
	}
	proxy := httputil.NewSingleHostReverseProxy(target)
	proxy.Transport = &http.Transport{}
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/server/capabilities") {
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodPatch {
			proxy.ServeHTTP(w, r)
			return
		}
		var body struct {
			Fields *string `json:"fields"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Fields == nil {
			t.Errorf("PATCH without a fields blob (%v)", err)
		}
		item, err := env.store.ResolveItem(env.doc.WorkspaceID, path.Base(r.URL.Path))
		if err != nil || item == nil {
			t.Errorf("PATCH %s resolves to no item (%v)", r.URL.Path, err)
			http.NotFound(w, r)
			return
		}
		updated, err := env.store.UpdateItem(item.ID, models.ItemUpdate{Fields: body.Fields})
		if err != nil {
			t.Errorf("UpdateItem: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(updated)
	}))
	t.Cleanup(front.Close)
	env.url = front.URL + "/"

	if _, stderr, err := env.run(t, "item", "note", env.doc.Ref, "Checked the figures"); err != nil {
		t.Fatalf("note: %v (stderr %q)", err, stderr)
	}
	doc, err := env.store.GetItem(env.doc.ID)
	if err != nil {
		t.Fatal(err)
	}
	if notes := models.ExtractItemImplementationNotes(doc.Fields); len(notes) != 1 || notes[0].Summary != "Checked the figures" {
		t.Errorf("notes on %s = %+v, want the one written", doc.Ref, notes)
	}
	task, err := env.store.GetItem(env.task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if task.Fields != env.task.Fields || task.Seq != env.task.Seq {
		t.Errorf("%s changed: fields %s seq %d, want %s seq %d", task.Ref, task.Fields, task.Seq, env.task.Fields, env.task.Seq)
	}
}
