package main

import (
	"bytes"
	"database/sql"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/PerpetualSoftware/pad/internal/store"
)

func TestStartupOwnerBackfill_CloudLogsAndAssignsNothing(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "cloud-start.db")
	s, err := store.New(dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer s.Close()

	admin, err := s.CreateUser(models.UserCreate{
		Email: "cloud-bf-admin@example.test", Name: "Cloud Admin", Password: "correct-horse-battery-staple", Role: "admin",
	})
	if err != nil {
		t.Fatalf("create admin: %v", err)
	}
	wsOrphan, err := s.CreateWorkspace(models.WorkspaceCreate{Name: "Cloud Orphan"})
	if err != nil {
		t.Fatalf("create orphan ws: %v", err)
	}
	if _, err := s.DB().Exec(`UPDATE workspaces SET owner_id = NULL WHERE id = ?`, wsOrphan.ID); err != nil {
		t.Fatalf("clear owner_id: %v", err)
	}

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelInfo}))

	// Cloud startup: logs workspace ID once and changes nothing.
	if err := runStartupOwnerBackfill(s, true, logger); err != nil {
		t.Fatalf("runStartupOwnerBackfill(cloud=true): %v", err)
	}
	logOut := logBuf.String()
	if !strings.Contains(logOut, wsOrphan.ID) {
		t.Errorf("cloud startup log did not include orphan workspace ID %q: %s", wsOrphan.ID, logOut)
	}
	var ownerID sql.NullString
	if err := s.DB().QueryRow(`SELECT owner_id FROM workspaces WHERE id = ?`, wsOrphan.ID).Scan(&ownerID); err != nil {
		t.Fatalf("read owner_id: %v", err)
	}
	if ownerID.String != "" {
		t.Errorf("cloud startup assigned owner_id %q, want empty", ownerID.String)
	}
	if m, err := s.GetWorkspaceMember(wsOrphan.ID, admin.ID); err != nil || m != nil {
		t.Errorf("cloud startup added admin as member: m=%+v err=%v", m, err)
	}

	// Self-hosted startup: assigns the active admin as owner and owner_id.
	if err := runStartupOwnerBackfill(s, false, logger); err != nil {
		t.Fatalf("runStartupOwnerBackfill(cloud=false): %v", err)
	}
	if err := s.DB().QueryRow(`SELECT owner_id FROM workspaces WHERE id = ?`, wsOrphan.ID).Scan(&ownerID); err != nil {
		t.Fatalf("read owner_id after self-hosted: %v", err)
	}
	if ownerID.String != admin.ID {
		t.Errorf("self-hosted startup owner_id = %q, want %q", ownerID.String, admin.ID)
	}
	if m, err := s.GetWorkspaceMember(wsOrphan.ID, admin.ID); err != nil || m == nil || m.Role != "owner" {
		t.Errorf("self-hosted startup admin member = %+v (err=%v), want owner", m, err)
	}
}
