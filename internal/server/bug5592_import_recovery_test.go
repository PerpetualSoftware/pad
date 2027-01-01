package server

import (
	"testing"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/PerpetualSoftware/pad/internal/store"
)

func TestImportRecovery_BUG5592_SkipsAnImportThisProcessRuns(t *testing.T) {
	srv := testServer(t)
	importer, err := srv.store.CreateUser(models.UserCreate{
		Email: "running-import@example.test", Name: "Importer", Password: "correct-horse-battery-staple",
	})
	if err != nil {
		t.Fatalf("create importer: %v", err)
	}
	data := &models.WorkspaceExport{Version: models.WorkspaceExportVersion}
	data.Workspace.Name = "Running Import"
	ws, err := srv.store.ImportWorkspace(data, "", importer.ID, "web", store.WithImportingMark())
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	run := &importRun{s: srv}
	run.start(ws.ID)
	defer run.end()

	// An hour on, with no heartbeat in between: the row is long dead by age.
	later := time.Now().Add(time.Hour)
	srv.runImportRecoverySweep(later)
	if m, err := srv.store.GetWorkspaceMember(ws.ID, importer.ID); err != nil || m != nil {
		t.Fatalf("the sweep took a running import: member %+v (err=%v)", m, err)
	}
	if st, err := srv.store.GetWorkspaceImportStatus(ws.ID); err != nil || st != nil {
		t.Fatalf("the sweep marked a running import: %+v (err=%v)", st, err)
	}

	// The same row is recovered once the run is over.
	run.end()
	srv.runImportRecoverySweep(later)
	if m, err := srv.store.GetWorkspaceMember(ws.ID, importer.ID); err != nil || m == nil || m.Role != "owner" {
		t.Errorf("after the run ended: member %+v (err=%v), want owner", m, err)
	}
}
