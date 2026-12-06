package store

import (
	"database/sql"
	"testing"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
)

const bug4390CyrillicSchema = `{"fields":[{"key":"status","type":"select","options":["Открыто","Готово","Отменено"],"default":"Открыто","terminal_options":["Готово","Отменено"],"abandoned_options":["Отменено"]}]}`

func TestBUG4390NonASCIITerminal(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name         string
		closedStatus string
	}{
		{name: "exact case", closedStatus: "Готово"},
		{name: "mixed case", closedStatus: "ГОТОВО"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := testStore(t)
			ws := createTestWorkspace(t, s, "Cyrillic WS")

			col := createTestCollection(t, s, ws.ID, "Tasks")
			if _, err := s.db.Exec(s.q(`UPDATE collections SET schema = ? WHERE id = ?`), bug4390CyrillicSchema, col.ID); err != nil {
				t.Fatalf("update schema: %v", err)
			}

			plans := createTestCollection(t, s, ws.ID, "Plans")
			parent := createTestItem(t, s, ws.ID, plans.ID, "Parent Plan", "")

			openItem, err := s.CreateItem(ws.ID, col.ID, models.ItemCreate{
				Title:  "Open task",
				Fields: `{"status":"Открыто"}`,
			})
			if err != nil {
				t.Fatalf("create open item: %v", err)
			}
			closedItem, err := s.CreateItem(ws.ID, col.ID, models.ItemCreate{
				Title:  "Closed task",
				Fields: `{"status":"` + tc.closedStatus + `"}`,
			})
			if err != nil {
				t.Fatalf("create closed item: %v", err)
			}

			// 1. Default item list (NonTerminal: true) returns only the open item.
			items, err := s.ListItems(ws.ID, models.ItemListParams{
				CollectionSlug: col.Slug,
				NonTerminal:    true,
			})
			if err != nil {
				t.Fatalf("ListItems(NonTerminal): %v", err)
			}
			if len(items) != 1 || items[0].ID != openItem.ID {
				t.Errorf("ListItems(NonTerminal) = %d items (%v), want only open item %s", len(items), items, openItem.ID)
			}

			// 2. Collection active item count is 1.
			colls, err := s.ListCollections(ws.ID)
			if err != nil {
				t.Fatalf("ListCollections: %v", err)
			}
			foundCol := false
			for _, c := range colls {
				if c.ID == col.ID {
					foundCol = true
					if c.ActiveItemCount != 1 {
						t.Errorf("ActiveItemCount = %d, want 1", c.ActiveItemCount)
					}
				}
			}
			if !foundCol {
				t.Fatalf("collection %s not returned by ListCollections", col.ID)
			}

			// 3. Parent progress counts 1 done of 2.
			for _, child := range []*models.Item{openItem, closedItem} {
				if _, err := s.CreateItemLink(ws.ID, models.ItemLinkCreate{
					TargetID: parent.ID,
					LinkType: models.ItemLinkTypeParent,
				}, child.ID); err != nil {
					t.Fatalf("link child %s: %v", child.ID, err)
				}
			}
			total, done, err := s.GetItemProgress(parent.ID)
			if err != nil {
				t.Fatalf("GetItemProgress: %v", err)
			}
			if total != 2 || done != 1 {
				t.Errorf("GetItemProgress = (%d total, %d done), want (2, 1)", total, done)
			}

			// 4. Agenda read leaves the closed item out.
			createdAt := rt("2031-03-10T00:00:00Z")
			openSched, err := s.createScheduleAt(ws.ID, openItem.ID, models.ScheduleCreate{
				Kind:    "check",
				Dtstart: "2031-03-10T09:00",
				Tz:      "UTC",
				Rrule:   "FREQ=DAILY",
			}, createdAt)
			if err != nil {
				t.Fatalf("create open schedule: %v", err)
			}
			if _, err := s.createScheduleAt(ws.ID, closedItem.ID, models.ScheduleCreate{
				Kind:    "check",
				Dtstart: "2031-03-10T09:00",
				Tz:      "UTC",
				Rrule:   "FREQ=DAILY",
			}, createdAt); err != nil {
				t.Fatalf("create closed schedule: %v", err)
			}

			from, to := rt("2031-03-10T00:00:00Z"), rt("2031-03-17T00:00:00Z")
			agenda, truncated, err := s.ListSchedulesForAgenda(ws.ID, PendingReminderScope{}, from, to, 100)
			if err != nil || truncated {
				t.Fatalf("ListSchedulesForAgenda: truncated=%v err=%v", truncated, err)
			}
			if len(agenda) != 1 || agenda[0].Schedule.ID != openSched.ID {
				t.Errorf("ListSchedulesForAgenda returned %d rows, want only open schedule %s", len(agenda), openSched.ID)
			}

			// 5. Abandoned non-ASCII status is excluded from parent progress total and done.
			abandonedItem, err := s.CreateItem(ws.ID, col.ID, models.ItemCreate{
				Title:  "Abandoned task",
				Fields: `{"status":"ОТМЕНЕНО"}`,
			})
			if err != nil {
				t.Fatalf("create abandoned item: %v", err)
			}
			if _, err := s.CreateItemLink(ws.ID, models.ItemLinkCreate{
				TargetID: parent.ID,
				LinkType: models.ItemLinkTypeParent,
			}, abandonedItem.ID); err != nil {
				t.Fatalf("link abandoned child: %v", err)
			}
			total, done, err = s.GetItemProgress(parent.ID)
			if err != nil {
				t.Fatalf("GetItemProgress with abandoned: %v", err)
			}
			if total != 2 || done != 1 {
				t.Errorf("GetItemProgress with abandoned = (%d total, %d done), want (2, 1)", total, done)
			}

			// 6. Report WIP and status distribution recognize the non-ASCII statuses.
			report, err := s.GetReport(ws.ID, ReportOptions{
				Window:      "week",
				Collections: []string{col.Slug},
				Now:         time.Now().UTC().Add(time.Minute),
			})
			if err != nil {
				t.Fatalf("GetReport: %v", err)
			}
			if report.WIP.OpenCount != 1 {
				t.Errorf("Report.WIP.OpenCount = %d, want 1", report.WIP.OpenCount)
			}
			gotDist := map[string]int{}
			for _, sc := range report.StatusDistribution {
				gotDist[sc.Status] = sc.Count
			}
			if gotDist["открыто"] != 1 || gotDist["готово"] != 1 || gotDist["отменено"] != 1 {
				t.Errorf("Report.StatusDistribution = %v, want открыто:1 готово:1 отменено:1", gotDist)
			}
		})
	}
}

func TestBUG4390PadLowerSQL(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	if s.dialect.Driver() != DriverSQLite {
		t.Skip("pad_lower is a SQLite-only scalar function")
	}

	var gotText sql.NullString
	var gotNull sql.NullString
	if err := s.db.QueryRow(`SELECT pad_lower('ÄÖÜ Готово'), pad_lower(NULL)`).Scan(&gotText, &gotNull); err != nil {
		t.Fatalf("SELECT pad_lower: %v", err)
	}
	if !gotText.Valid || gotText.String != "äöü готово" {
		t.Errorf("pad_lower('ÄÖÜ Готово') = %q (valid=%v), want %q", gotText.String, gotText.Valid, "äöü готово")
	}
	if gotNull.Valid {
		t.Errorf("pad_lower(NULL) = %q, want NULL", gotNull.String)
	}

	// Non-text storage classes match SQLite's built-in LOWER().
	for _, expr := range []string{"123", "-42", "1.5", "1.0", "X'4142'"} {
		var want, got sql.NullString
		if err := s.db.QueryRow(`SELECT LOWER(`+expr+`), pad_lower(`+expr+`)`).Scan(&want, &got); err != nil {
			t.Fatalf("SELECT LOWER/pad_lower(%s): %v", expr, err)
		}
		if got != want {
			t.Errorf("pad_lower(%s) = %+v, want %+v", expr, got, want)
		}
	}
}

// TestBUG4390WikiTitleNonASCIICase: a title link resolves case-insensitively
// for non-ASCII letters, both when the target exists at write time (the
// resolver) and when it is created afterwards (the broken-link heal), so
// the two paths agree.
func TestBUG4390WikiTitleNonASCIICase(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	ws := createTestWorkspace(t, s, "Test")
	col := createTestCollection(t, s, ws.ID, "Tasks")

	existing := createTestItem(t, s, ws.ID, col.ID, "Цели Проекта", "")
	createTestItem(t, s, ws.ID, col.ID, "Source A", "See [[цели проекта]] for the plan.")
	if got, _ := s.GetBacklinks(existing.ID, ws.ID, 50, 0, BacklinksVisibility{Unrestricted: true}); len(got) != 1 {
		t.Errorf("resolver: expected 1 backlink for a non-ASCII case variant, got %d", len(got))
	}

	createTestItem(t, s, ws.ID, col.ID, "Source B", "See [[ОБЗОР ЗАДАЧ]] later.")
	later := createTestItem(t, s, ws.ID, col.ID, "Обзор задач", "")
	if got, _ := s.GetBacklinks(later.ID, ws.ID, 50, 0, BacklinksVisibility{Unrestricted: true}); len(got) != 1 {
		t.Errorf("heal: expected 1 backlink for a non-ASCII case variant, got %d", len(got))
	}
}
