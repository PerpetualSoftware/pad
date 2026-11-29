package store

import (
	"testing"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
)

func TestListCommentsBeforeTime_BeforeOffset(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	ws := createTestWorkspace(t, s, "Comments")
	coll := createTestCollection(t, s, ws.ID, "Tasks")
	item := createTestItem(t, s, ws.ID, coll.ID, "Subject", "")
	comment, err := s.CreateComment(ws.ID, item.ID, "", models.CommentCreate{
		Body: "Comment", Author: "Tester", CreatedBy: "user", Source: "web",
	})
	if err != nil {
		t.Fatalf("create comment: %v", err)
	}

	west := time.FixedZone("UTC-11", -11*60*60)
	for _, tc := range []struct {
		name     string
		before   time.Time
		beforeID string
		want     int
	}{
		{"first page", time.Now().Add(time.Minute).In(west), "", 1},
		{"cursor page", comment.CreatedAt.Add(time.Second).In(west), "g", 1},
		{"earlier bound", comment.CreatedAt.Add(-time.Hour).In(west), "", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := s.ListCommentsBeforeTime(item.ID, tc.before, tc.beforeID, 50)
			if err != nil {
				t.Fatalf("ListCommentsBeforeTime: %v", err)
			}
			if len(got) != tc.want {
				t.Fatalf("got %d comments, want %d", len(got), tc.want)
			}
			if tc.want == 1 && got[0].ID != comment.ID {
				t.Errorf("comment ID = %q, want %q", got[0].ID, comment.ID)
			}
		})
	}
}

func TestListDocumentActivityBeforeTime_BeforeOffset(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	ws := createTestWorkspace(t, s, "Activity")
	coll := createTestCollection(t, s, ws.ID, "Tasks")
	item := createTestItem(t, s, ws.ID, coll.ID, "Subject", "")
	id, err := s.CreateActivity(models.Activity{
		WorkspaceID: ws.ID, DocumentID: item.ID,
		Action: "viewed", Actor: "user", Source: "web",
	})
	if err != nil {
		t.Fatalf("create activity: %v", err)
	}
	activities, err := s.ListDocumentActivity(item.ID, models.ActivityListParams{})
	if err != nil {
		t.Fatalf("ListDocumentActivity: %v", err)
	}
	if len(activities) != 1 || activities[0].ID != id {
		t.Fatalf("expected the one created activity, got %+v", activities)
	}
	activity := activities[0]

	west := time.FixedZone("UTC-11", -11*60*60)
	for _, tc := range []struct {
		name     string
		before   time.Time
		beforeID string
		want     int
	}{
		{"first page", time.Now().Add(time.Minute).In(west), "", 1},
		{"cursor page", activity.CreatedAt.Add(time.Second).In(west), "g", 1},
		{"earlier bound", activity.CreatedAt.Add(-time.Hour).In(west), "", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := s.ListDocumentActivityBeforeTime(item.ID, tc.before, tc.beforeID, 50)
			if err != nil {
				t.Fatalf("ListDocumentActivityBeforeTime: %v", err)
			}
			if len(got) != tc.want {
				t.Fatalf("got %d activities, want %d", len(got), tc.want)
			}
			if tc.want == 1 && got[0].ID != activity.ID {
				t.Errorf("activity ID = %q, want %q", got[0].ID, activity.ID)
			}
		})
	}
}

func TestListItemVersionsBeforeTime_BeforeOffset(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	ws := createTestWorkspace(t, s, "Versions")
	coll := createTestCollection(t, s, ws.ID, "Tasks")
	// Non-empty initial content creates exactly one version snapshot.
	item := createTestItem(t, s, ws.ID, coll.ID, "Subject", "Initial content")
	versions, err := s.ListItemVersions(item.ID)
	if err != nil {
		t.Fatalf("ListItemVersions: %v", err)
	}
	if len(versions) != 1 {
		t.Fatalf("expected one initial version, got %d", len(versions))
	}
	version := versions[0]

	west := time.FixedZone("UTC-11", -11*60*60)
	for _, tc := range []struct {
		name     string
		before   time.Time
		beforeID string
		want     int
	}{
		{"first page", time.Now().Add(time.Minute).In(west), "", 1},
		{"cursor page", version.CreatedAt.Add(time.Second).In(west), "g", 1},
		{"earlier bound", version.CreatedAt.Add(-time.Hour).In(west), "", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := s.ListItemVersionsBeforeTime(item.ID, tc.before, tc.beforeID, 50)
			if err != nil {
				t.Fatalf("ListItemVersionsBeforeTime: %v", err)
			}
			if len(got) != tc.want {
				t.Fatalf("got %d versions, want %d", len(got), tc.want)
			}
			if tc.want == 1 && got[0].ID != version.ID {
				t.Errorf("version ID = %q, want %q", got[0].ID, version.ID)
			}
		})
	}
}
