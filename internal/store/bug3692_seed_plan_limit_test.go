package store

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/collections"
	"github.com/PerpetualSoftware/pad/internal/models"
)

func TestBUG3692_SeedCollectionsPlanLimit(t *testing.T) {
	t.Parallel()
	tmpl := collections.GetTemplate("startup")
	fullPack := len(tmpl.SeedItems) + len(tmpl.Conventions) + len(tmpl.Playbooks) + 1
	if fullPack <= 1 {
		t.Fatal("startup must contain more than one starter item")
	}
	for _, tc := range []struct {
		name string
		cap  int
		opts []MintOption
		want int
	}{
		{name: "cap_one", cap: 1, opts: []MintOption{WithPlanLimit()}, want: 1},
		{name: "without_option", cap: 1, want: fullPack},
		{name: "cap_zero", cap: 0, opts: []MintOption{WithPlanLimit()}, want: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := testStore(t)
			ws := createTestWorkspace(t, s, "Seeded")
			owner, err := s.CreateUser(models.UserCreate{Email: "seed@test.com", Name: "Owner", Password: "password", Role: "member"})
			if err != nil {
				t.Fatalf("CreateUser: %v", err)
			}
			bug3691SetWorkspacePlanCap(t, s, ws.ID, owner.ID, tc.cap)

			if err := s.SeedCollectionsFromTemplate(ws.ID, "startup", tc.opts...); err != nil {
				t.Fatalf("SeedCollectionsFromTemplate: %v", err)
			}
			if got := bug3691LiveItems(t, s, ws.ID); got != tc.want {
				t.Errorf("live items = %d, want %d", got, tc.want)
			}
			// A retry (the startup auto-upgrade re-runs seeding) stays within
			// the cap and still succeeds.
			if err := s.SeedCollectionsFromTemplate(ws.ID, "startup", tc.opts...); err != nil {
				t.Fatalf("SeedCollectionsFromTemplate retry: %v", err)
			}
			if got := bug3691LiveItems(t, s, ws.ID); got != tc.want {
				t.Errorf("live items after retry = %d, want %d", got, tc.want)
			}
			for _, def := range tmpl.Collections {
				coll, err := s.GetCollectionBySlug(ws.ID, def.Slug)
				if err != nil || coll == nil {
					t.Fatalf("collection %q = %v, %v", def.Slug, coll, err)
				}
				var got, want any
				if err := json.Unmarshal([]byte(coll.Schema), &got); err != nil {
					t.Fatalf("decode schema %q: %v", def.Slug, err)
				}
				encoded, err := json.Marshal(def.Schema)
				if err != nil {
					t.Fatal(err)
				}
				if err := json.Unmarshal(encoded, &want); err != nil {
					t.Fatal(err)
				}
				if !reflect.DeepEqual(got, want) {
					t.Errorf("collection %q schema = %s, want %s", def.Slug, coll.Schema, encoded)
				}
			}
		})
	}
}
