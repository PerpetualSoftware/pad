package store

import (
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
)

const mb = int64(1) << 20

// put uploads size bytes with the given content hash through the limited door.
func (f *storageFixture) put(size int64, hash string) (*models.Attachment, error) {
	a := &models.Attachment{ID: newID(), WorkspaceID: f.wsID, StorageKey: "fs:" + hash, ContentHash: hash,
		MimeType: "application/octet-stream", SizeBytes: size, Filename: "f.bin"}
	return a, f.s.CreateAttachmentForLiveItem(a, WithPlanLimit())
}

// cycle uploads size new bytes through the limited door and deletes them.
func (f *storageFixture) cycle(t *testing.T, size int64) {
	t.Helper()
	a, err := f.put(size, newID())
	if err != nil {
		t.Fatalf("upload of %d: %v", size, err)
	}
	if err := f.s.SoftDeleteAttachment(f.wsID, a.ID); err != nil {
		t.Fatal(err)
	}
}

// seedDeleted writes a deleted original directly, created at the given time.
func (f *storageFixture) seedDeleted(t *testing.T, size int64, hash string, created time.Time) *models.Attachment {
	t.Helper()
	a := &models.Attachment{ID: newID(), WorkspaceID: f.wsID, StorageKey: "fs:" + hash, ContentHash: hash,
		MimeType: "application/octet-stream", SizeBytes: size, Filename: "f.bin", CreatedAt: created}
	if err := f.s.CreateAttachment(a); err != nil {
		t.Fatal(err)
	}
	if err := f.s.SoftDeleteAttachment(f.wsID, a.ID); err != nil {
		t.Fatal(err)
	}
	return a
}

func (f *storageFixture) limit(t *testing.T, bytes string) {
	t.Helper()
	if err := f.s.SetUserPlanOverrides(f.owner.ID, `{"storage_bytes":`+bytes+`}`); err != nil {
		t.Fatal(err)
	}
}

// recentRefusal asserts err refuses because of recently deleted files, and
// returns its result.
func recentRefusal(t *testing.T, err error, deleted int64) LimitResult {
	t.Helper()
	r := planLimitErr(t, err).Result
	if r.Feature != "storage_bytes" || r.Allowed || r.RecentlyDeletedBytes != deleted || r.AvailableAt.IsZero() {
		t.Fatalf("refusal = %+v, want storage_bytes with %d recently deleted bytes and a release time", r, deleted)
	}
	return r
}

// Free: the bound is the limit plus the 500 MB floor, per workspace.
func TestTASK3631_FreeChurnStopsAtTheBound(t *testing.T) {
	f := newStorageFixture(t, "free")
	f.limit(t, "209715200") // 200 MB: the bound is 700 MB
	for range 3 {
		f.cycle(t, 200*mb)
	}
	_, err := f.put(100*mb+1, newID())
	r := recentRefusal(t, err, 600*mb)
	if int64(r.Limit) != 200*mb || r.Current != 0 || int64(r.Requested) != 100*mb+1 || r.Plan != "free" ||
		r.Scope != StorageScopeWorkspace || r.PayerID != f.owner.ID {
		t.Fatalf("refusal = %+v", r)
	}
	if _, err := f.put(100*mb, newID()); err != nil {
		t.Fatalf("landing on the bound: %v", err)
	}
	_, err = f.put(1, newID())
	if r := recentRefusal(t, err, 600*mb); int64(r.Current) != 100*mb {
		t.Fatalf("current = %d, want the live bytes", r.Current)
	}
	// Another workspace of the owner has its own pool on free.
	if _, err := f.sibling(t).put(200*mb, newID()); err != nil {
		t.Fatalf("sibling workspace: %v", err)
	}
}

// Pro: one pool for the account, a soft-deleted workspace included.
func TestTASK3631_ProChurnIsPooled(t *testing.T) {
	f := newStorageFixture(t, "pro")
	f.limit(t, "629145600") // 600 MB: the bound is 1200 MB
	second := f.sibling(t)
	f.cycle(t, 400*mb)
	second.cycle(t, 400*mb)
	if err := f.s.DeleteWorkspace("cap-" + second.wsID[:8]); err != nil {
		t.Fatal(err)
	}
	_, err := f.put(400*mb+1, newID())
	if r := recentRefusal(t, err, 800*mb); r.Scope != StorageScopeAccount {
		t.Fatalf("scope = %q, want account", r.Scope)
	}
	if _, err := f.put(400*mb, newID()); err != nil {
		t.Fatalf("landing on the bound: %v", err)
	}
}

// A full replacement of the pool fits once within the window.
func TestTASK3631_ProFullReplacementFitsOnce(t *testing.T) {
	f := newStorageFixture(t, "pro")
	limit := int64(DefaultProLimits.StorageBytes)
	f.cycle(t, limit)
	f.cycle(t, limit)
	_, err := f.put(1, newID())
	recentRefusal(t, err, 2*limit)
}

func TestTASK3631_OnlyFilesCreatedInsideTheWindowCount(t *testing.T) {
	for _, tc := range []struct {
		name    string
		age     time.Duration
		refused bool
	}{
		{"before the window", DefaultAttachmentGrace + time.Hour, false},
		{"inside the window", DefaultAttachmentGrace - time.Hour, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newStorageFixture(t, "free")
			for range 9 {
				f.seedDeleted(t, 100*mb, newID(), time.Now().Add(-tc.age))
			}
			_, err := f.put(mb, newID())
			if tc.refused {
				recentRefusal(t, err, 900*mb)
			} else if err != nil {
				t.Fatalf("upload: %v", err)
			}
		})
	}
}

func TestTASK3631_EachContentHashCountsOnce(t *testing.T) {
	f := newStorageFixture(t, "free")
	f.limit(t, "209715200") // the bound is 700 MB
	recent, old := time.Now().Add(-time.Hour), time.Now().Add(-DefaultAttachmentGrace-time.Hour)
	f.seedDeleted(t, 190*mb, "again", recent)
	f.seedDeleted(t, 510*mb, "twice", recent)
	f.seedDeleted(t, 510*mb, "twice", recent)
	f.seedDeleted(t, 10*mb, "old", old)

	// 700 MB of distinct recently deleted content: one new byte is past it.
	_, err := f.put(1, newID())
	recentRefusal(t, err, 700*mb)
	// Bytes the pool already holds add nothing, whenever their row was made.
	if _, err := f.put(10*mb, "old"); err != nil {
		t.Fatalf("a hash held by an older deleted row: %v", err)
	}
	if _, err := f.put(190*mb, "again"); err != nil {
		t.Fatalf("re-uploading deleted bytes: %v", err)
	}
	// 200 MB live, and only "twice" still counts as deleted: with a 300 MB
	// limit the bound is 800 MB, so 90 MB is left.
	f.limit(t, "314572800")
	_, err = f.put(90*mb+1, newID())
	recentRefusal(t, err, 510*mb)
	if _, err := f.put(90*mb, newID()); err != nil {
		t.Fatalf("landing on the bound: %v", err)
	}
}

func TestTASK3631_RestoreIsCheckedAgainstTheLiveLimitOnly(t *testing.T) {
	f := newStorageFixture(t, "pro")
	limit := int64(DefaultProLimits.StorageBytes)
	now := time.Now()
	a := f.seedDeleted(t, limit, newID(), now)
	b := f.seedDeleted(t, limit, newID(), now)
	f.seedDeleted(t, limit, newID(), now)
	cutoff := now.Add(-time.Hour)
	if _, err := f.s.RestoreAttachment(f.wsID, a.ID, cutoff, WithPlanLimit()); err != nil {
		t.Fatalf("restore past the recently deleted bound: %v", err)
	}
	_, err := f.s.RestoreAttachment(f.wsID, b.ID, cutoff, WithPlanLimit())
	if r := planLimitErr(t, err).Result; r.RecentlyDeletedBytes != 0 || !r.AvailableAt.IsZero() || int64(r.Current) != limit {
		t.Fatalf("refusal = %+v, want the live limit's", r)
	}
}

// Two uploads into two workspaces of one account, with room under the bound
// for one: exactly one lands. Repeated, because one race can interleave
// benignly; SQLite serialises every writer.
func TestTASK3631_ConcurrentUploadsCannotBothPassTheBound(t *testing.T) {
	f := newStorageFixture(t, "pro")
	second := f.sibling(t)
	limit := int64(DefaultProLimits.StorageBytes)
	for round := range 25 {
		if _, err := f.s.db.Exec(`DELETE FROM attachments`); err != nil {
			t.Fatal(err)
		}
		f.seedDeleted(t, 2*limit-1000, newID(), time.Now())
		var wg sync.WaitGroup
		start := make(chan struct{})
		errs := make([]error, 2)
		for i, fx := range []*storageFixture{f, second} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				_, errs[i] = fx.put(600, newID())
			}()
		}
		close(start)
		wg.Wait()
		refused := 0
		for _, err := range errs {
			var ple *PlanLimitError
			if errors.As(err, &ple) {
				refused++
			} else if err != nil {
				t.Fatalf("round %d: unexpected error: %v", round, err)
			}
		}
		if refused != 1 {
			t.Fatalf("round %d: refused = %d of 2, want exactly 1 (errs %v)", round, refused, errs)
		}
	}
}

// An unclaimed account gets no 500 MB floor.
func TestTASK3631_UnclaimedAccountStopsAtTwiceItsLimit(t *testing.T) {
	s := testStore(t)
	owner, ws := newUnclaimedFixture(t, s)
	f := &storageFixture{s: s, owner: owner, wsID: ws.ID}
	f.cycle(t, 10*mb)
	f.cycle(t, 10*mb)
	_, err := f.put(1, newID())
	recentRefusal(t, err, 20*mb)
}

func TestTASK3631_UnlimitedNeverRefuses(t *testing.T) {
	f := newStorageFixture(t, "self-hosted")
	f.seedDeleted(t, 50<<30, newID(), time.Now())
	if _, err := f.put(mb, newID()); err != nil {
		t.Fatalf("unlimited plan: %v", err)
	}
	g := newStorageFixture(t, "free")
	g.seedDeleted(t, 50<<30, newID(), time.Now())
	if err := g.add(mb, true); err != nil {
		t.Fatalf("no WithPlanLimit: %v", err)
	}
	_, err := g.put(mb, newID())
	recentRefusal(t, err, 50<<30)
}

func TestTASK3631_ConfiguredGraceSetsTheWindow(t *testing.T) {
	f := newStorageFixture(t, "free")
	created := time.Now().Add(-72 * time.Hour).UTC().Truncate(time.Second)
	f.seedDeleted(t, 700*mb, newID(), created)
	_, err := f.put(1, newID())
	if r := recentRefusal(t, err, 700*mb); !r.AvailableAt.Equal(created.Add(DefaultAttachmentGrace)) {
		t.Fatalf("available at %s, want created + the default grace", r.AvailableAt)
	}
	f.s.SetAttachmentGrace(96 * time.Hour)
	_, err = f.put(1, newID())
	if r := recentRefusal(t, err, 700*mb); !r.AvailableAt.Equal(created.Add(96 * time.Hour)) {
		t.Fatalf("available at %s, want created + 96h", r.AvailableAt)
	}
	f.s.SetAttachmentGrace(48 * time.Hour)
	if _, err := f.put(1, newID()); err != nil {
		t.Fatalf("a file older than the configured grace counted: %v", err)
	}
}

// The release time is that of the file whose release makes the request fit,
// and the request does fit then, not a second earlier.
func TestTASK3631_ReleaseTime(t *testing.T) {
	f := newStorageFixture(t, "pro")
	f.limit(t, "629145600") // the bound is 1200 MB
	at := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	f.s.storageNow = at
	day := 24 * time.Hour
	f.seedDeleted(t, 300*mb, newID(), at.Add(-20*day))
	// One hash in two rows leaves the count with its newest row.
	f.seedDeleted(t, 500*mb, "pair", at.Add(-25*day))
	f.seedDeleted(t, 500*mb, "pair", at.Add(-10*day))
	f.seedDeleted(t, 400*mb, newID(), at.Add(-5*day))

	want := at.Add(20 * day)
	_, err := f.put(400*mb, newID())
	if r := recentRefusal(t, err, 1200*mb); !r.AvailableAt.Equal(want) {
		t.Fatalf("available at %s, want %s", r.AvailableAt, want)
	}
	// A smaller file waits only for the first release.
	_, err = f.put(300*mb, newID())
	if r := recentRefusal(t, err, 1200*mb); !r.AvailableAt.Equal(at.Add(10 * day)) {
		t.Fatalf("smaller file available at %s, want %s", r.AvailableAt, at.Add(10*day))
	}

	f.s.storageNow = want.Add(-time.Second)
	_, err = f.put(400*mb, newID())
	if r := recentRefusal(t, err, 900*mb); !r.AvailableAt.Equal(want) {
		t.Fatalf("a second early: available at %s, want %s", r.AvailableAt, want)
	}
	f.s.storageNow = want
	if _, err := f.put(400*mb, newID()); err != nil {
		t.Fatalf("at the release time: %v", err)
	}
}

// setSourceFiles makes the copy fixture's source item reference one live
// original per (hash, size) pair.
func (f *copyStorageFixture) setSourceFiles(t *testing.T, files ...newFile) {
	t.Helper()
	var content strings.Builder
	for _, file := range files {
		a := &models.Attachment{ID: newID(), WorkspaceID: f.wsID, ItemID: &f.itemID, StorageKey: "fs:" + file.hash,
			ContentHash: file.hash, MimeType: "text/plain", SizeBytes: file.size, Filename: "f.txt"}
		if err := f.s.CreateAttachment(a); err != nil {
			t.Fatal(err)
		}
		content.WriteString("[f](pad-attachment:" + a.ID + ")\n")
	}
	body := content.String()
	if _, err := f.s.UpdateItem(f.itemID, models.ItemUpdate{Content: &body}); err != nil {
		t.Fatal(err)
	}
}

func (f *copyStorageFixture) dstItems(t *testing.T) int {
	t.Helper()
	var n int
	if err := f.s.db.QueryRow(f.s.q(`SELECT COUNT(*) FROM items WHERE workspace_id = ?`), f.dst.wsID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// Thumbnails count against the live limit and not against this bound, on
// either side of it.
func TestTASK3631_CopyPastTheBoundIsRefused(t *testing.T) {
	f := newCopyStorageFixture(t, "free", 100*mb, 30*mb)
	f.limit(t, "209715200") // the bound is 700 MB
	parent, variant := f.dst.seedDeleted(t, 600*mb, newID(), time.Now()), models.AttachmentVariantThumbSm
	thumb := &models.Attachment{ID: newID(), WorkspaceID: f.dst.wsID, StorageKey: "fs:t", ContentHash: newID(),
		MimeType: "image/png", SizeBytes: 300 * mb, Filename: "t.png", ParentID: &parent.ID, Variant: &variant}
	if err := f.s.CreateAttachment(thumb); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.db.Exec(f.s.q(`UPDATE attachments SET deleted_at = created_at WHERE id = ?`), thumb.ID); err != nil {
		t.Fatal(err)
	}
	extra := f.dst.seedDeleted(t, 1, newID(), time.Now())

	r := recentRefusal(t, f.copy(true), 600*mb+1)
	if int64(r.Requested) != 130*mb {
		t.Fatalf("requested = %d, want every cloned byte", r.Requested)
	}
	if rows, items := f.dstRows(t), f.dstItems(t); rows != 0 || items != 0 {
		t.Fatalf("refused copy left %d attachment rows and %d items", rows, items)
	}

	if _, err := f.s.db.Exec(f.s.q(`DELETE FROM attachments WHERE id = ?`), extra.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.copy(true); err != nil {
		t.Fatalf("copy landing on the bound: %v", err)
	}
}

func TestTASK3631_CopyCountsOnlyNewContentOnce(t *testing.T) {
	f := newCopyStorageFixture(t, "free", 1, 1)
	f.limit(t, "209715200") // the bound is 700 MB
	f.setSourceFiles(t, newFile{"same", 60 * mb}, newFile{"same", 60 * mb}, newFile{"held", 20 * mb}, newFile{"other", 10 * mb})
	old := time.Now().Add(-DefaultAttachmentGrace - time.Hour)
	f.dst.seedDeleted(t, 20*mb, "held", old)
	f.dst.seedDeleted(t, 630*mb, newID(), time.Now())
	extra := f.dst.seedDeleted(t, 1, newID(), time.Now())

	recentRefusal(t, f.copy(true), 630*mb+1)
	if _, err := f.s.db.Exec(f.s.q(`DELETE FROM attachments WHERE id = ?`), extra.ID); err != nil {
		t.Fatal(err)
	}
	// 60 once, 0 for the held one, 10: exactly the 70 MB that is left.
	if err := f.copy(true); err != nil {
		t.Fatalf("copy adding 70 MB of new content: %v", err)
	}
}

// The reads use the partial tombstone index and never scan attachments.
func TestTASK3631_RecentDeletesReadUsesTheTombstoneIndex(t *testing.T) {
	f := newStorageFixture(t, "pro")
	for _, scope := range []string{StorageScopeWorkspace, StorageScopeAccount} {
		pool := storagePool{scope: scope, workspaceID: f.wsID, ownerID: f.owner.ID}
		query, args := recentDeletesSQL(pool, "2026-01-01T00:00:00Z")
		plan := explainPlan(t, f.s, query, args...)
		t.Logf("%s:\n%s", scope, plan)
		if !strings.Contains(plan, "idx_attach_tombstones") {
			t.Errorf("%s: tombstone index absent from plan:\n%s", scope, plan)
		}
		for _, line := range strings.Split(plan, "\n") {
			if s := strings.TrimSpace(line); strings.HasPrefix(s, "SCAN d") || strings.HasPrefix(s, "SCAN l") || strings.Contains(s, "Seq Scan on attachments") {
				t.Errorf("%s: full scan of attachments:\n%s", scope, plan)
			}
		}
	}
}
