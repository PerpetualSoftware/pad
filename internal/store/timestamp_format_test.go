package store

import (
	"slices"
	"testing"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
)

func TestFixedNano(t *testing.T) {
	t.Parallel()
	base := time.Date(2026, 1, 2, 4, 4, 5, 0, time.FixedZone("UTC+1", 3600))
	var stamps []string
	for _, offset := range []time.Duration{0, 100 * time.Millisecond, 120 * time.Millisecond, 123456789 * time.Nanosecond, 500 * time.Millisecond, time.Second} {
		instant := base.Add(offset)
		stamp := fixedNano(instant)
		if len(stamp) != 30 || stamp[29] != 'Z' {
			t.Errorf("expected 30-byte UTC timestamp, got %q", stamp)
		}
		if parsed, err := time.Parse(time.RFC3339Nano, stamp); err != nil || !parsed.Equal(instant) {
			t.Errorf("%q did not round-trip to %v: got %v, err %v", stamp, instant, parsed, err)
		}
		stamps = append(stamps, stamp)
	}
	if !slices.IsSorted(stamps) {
		t.Errorf("chronological timestamps are out of lexical order: %v", stamps)
	}
	if stamp := nowNano(); len(stamp) != 30 {
		t.Errorf("nowNano() = %q, want length 30", stamp)
	}
}

func TestMilestoneImportLatestEvidenceTimestamp(t *testing.T) {
	t.Parallel()
	m := newMsFix(t)
	m.seedFull(t)
	data := m.exportBundle(t)
	for _, sc := range data.Schedules {
		if sc.ItemID == m.ms.ID {
			evidence := sc.CompletionEvidence
			evidence[0].OccurrenceKey = "2026-10-29T09:00:00Z|2026-10-29T09:00:00"
			evidence[0].RecordedAt = "2026-01-02T03:04:05.1Z"
			evidence[1].RecordedAt = "2026-01-02T03:04:05.12Z"
		}
	}
	ws, report := m.importBundle(t, data, "Evidence order")
	if len(report.DroppedSchedules) != 0 {
		t.Fatalf("unexpected drops: %+v", report.DroppedSchedules)
	}
	dst := m.itemByTitle(t, ws.ID, m.ms.Title)
	c, err := m.s.GetCommitment(ws.ID, dst.ID)
	if err != nil {
		t.Fatal(err)
	}
	// GetCommitment exposes only the selected occurrence's evidence, without its key.
	if got := c.Milestone.Evidence; len(got) != 1 || got[0].RecordedAt != "2026-01-02T03:04:05.120000000Z" {
		t.Fatalf("want evidence for the .12Z occurrence, got %+v", got)
	}
}

func TestJournalImportFixedTimestamps(t *testing.T) {
	t.Parallel()
	f := newSchedFixture(t)
	sc := f.create(t, dailyUTC)
	data := f.exportBundle(t)
	data.ScheduleChanges = []models.ScheduleChangeExport{
		{ID: "a", ItemID: sc.ItemID, ScheduleID: sc.ID, ChangeType: "update", ReasonSource: "system", RecordedAt: "2026-01-02T03:04:05.1Z"},
		{ID: "b", ItemID: sc.ItemID, ScheduleID: sc.ID, ChangeType: "update", ReasonSource: "system", RecordedAt: "2026-01-02T03:04:05.12Z"},
	}
	ws, report := f.importBundle(t, data, "Journal order")
	if len(report.DroppedSchedules) != 0 {
		t.Fatalf("unexpected drops: %+v", report.DroppedSchedules)
	}
	rows, err := f.s.scheduleChangesQ(f.s.db, ws.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, row := range rows {
		if row.ChangeType == "update" { // Skip the import's own journal entry.
			got = append(got, row.RecordedAt)
		}
	}
	want := []string{"2026-01-02T03:04:05.100000000Z", "2026-01-02T03:04:05.120000000Z"}
	if !slices.Equal(got, want) {
		t.Fatalf("stored journal timestamps in reader order = %v, want %v", got, want)
	}
}
