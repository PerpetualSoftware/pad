package server

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/PerpetualSoftware/pad/internal/watchevents"
)

// A bundle import commits its workspace before it restores attachments and
// before the importer becomes the owner (BUG-5592). If the server stops in
// between, the workspace is live with no members. So the import leaves an
// importing row that it refreshes while it runs, and a sweep finishes every
// row that went quiet: the importer becomes the owner and the workspace is
// marked partial.

const (
	importHeartbeatInterval = 30 * time.Second
	// importDeadAfter is many missed beats, so a slow database or an old
	// server still draining during a deploy does not look dead.
	importDeadAfter             = 10 * time.Minute
	importRecoverySweepInterval = 5 * time.Minute
)

// deadImportCategory is the note's fixed text for an import the server did not
// live to finish.
const deadImportCategory = "the server stopped during the import, so attachments, and links to them in the content, may be missing"

type importRecovery struct {
	mu sync.Mutex
	// running holds the imports of this process. The sweep skips them however
	// old their row is: after a sleep or a blocked database it can run before
	// the heartbeat does.
	running map[string]*importRun
	stop    chan struct{}
	sweeps  bool
	stopped bool
}

// importRun is one bundle import. Its zero workspace means nothing was created
// yet. end is safe to call more than once and without start.
type importRun struct {
	s           *Server
	workspaceID string
	cancel      context.CancelFunc
	done        chan struct{}
}

// start registers the created workspace and begins its heartbeat.
func (run *importRun) start(workspaceID string) {
	s := run.s
	s.importRecovery.mu.Lock()
	defer s.importRecovery.mu.Unlock()
	run.workspaceID = workspaceID
	if s.importRecovery.running == nil {
		s.importRecovery.running = map[string]*importRun{}
	}
	s.importRecovery.running[workspaceID] = run
	if s.importRecovery.stopped {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	run.cancel, run.done = cancel, make(chan struct{})
	s.bg.Add(1)
	go func() {
		defer s.bg.Done()
		defer close(run.done)
		defer s.recoverSweeper("import-heartbeat")
		t := time.NewTicker(importHeartbeatInterval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if err := s.store.TouchWorkspaceImport(ctx, workspaceID); err != nil && ctx.Err() == nil {
					slog.Warn("import: heartbeat failed", "workspace_id", workspaceID, "error", err)
				}
			}
		}
	}()
}

// end stops the heartbeat, waits for it, and only then lets the sweep see the
// workspace again.
func (run *importRun) end() {
	if run.workspaceID == "" {
		return
	}
	if run.cancel != nil {
		run.cancel()
		<-run.done
	}
	run.s.importRecovery.mu.Lock()
	defer run.s.importRecovery.mu.Unlock()
	delete(run.s.importRecovery.running, run.workspaceID)
}

func (s *Server) importRunning(workspaceID string) bool {
	s.importRecovery.mu.Lock()
	defer s.importRecovery.mu.Unlock()
	return s.importRecovery.running[workspaceID] != nil
}

// StartImportRecoverySweeper starts the sweep: once now, then every five
// minutes. Idempotent. Started only from the server command, and not tied to
// attachment storage: a dead import needs its owner either way.
func (s *Server) StartImportRecoverySweeper() {
	s.importRecovery.mu.Lock()
	defer s.importRecovery.mu.Unlock()
	if s.importRecovery.sweeps || s.importRecovery.stopped {
		return
	}
	s.importRecovery.sweeps = true
	stop := make(chan struct{})
	s.importRecovery.stop = stop

	s.bg.Add(1)
	go func() {
		defer s.bg.Done()
		defer s.recoverSweeper("import-recovery")
		s.runImportRecoverySweep(time.Now())
		t := time.NewTicker(importRecoverySweepInterval)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				s.runImportRecoverySweep(time.Now())
			}
		}
	}()
}

// stopImportRecovery ends the sweep and every heartbeat. An import that
// outlives it keeps its importing row, which the next start recovers.
func (s *Server) stopImportRecovery() {
	s.importRecovery.mu.Lock()
	defer s.importRecovery.mu.Unlock()
	if s.importRecovery.stopped {
		return
	}
	s.importRecovery.stopped = true
	if s.importRecovery.stop != nil {
		close(s.importRecovery.stop)
	}
	for _, run := range s.importRecovery.running {
		if run.cancel != nil {
			run.cancel()
		}
	}
}

// runImportRecoverySweep is one pass.
func (s *Server) runImportRecoverySweep(at time.Time) {
	cutoff := at.Add(-importDeadAfter)
	ids, err := s.store.ListDeadImports(cutoff)
	if err != nil {
		slog.Warn("import recovery: could not list dead imports", "error", err)
		return
	}
	for _, id := range ids {
		if s.importRunning(id) {
			continue
		}
		ref := newImportCorrelationID()
		res, err := s.store.RecoverDeadImport(id, cutoff, partialImportNote(deadImportCategory, ref))
		switch {
		case err != nil:
			slog.Error("import recovery: failed; it will be tried again", "workspace_id", id, "import_ref", ref, "error", err)
		case !res.Claimed:
		case res.Attached:
			slog.Warn("import recovery: the import died; its importer is now the owner and the workspace is marked partial",
				"workspace_id", id, "user_id", res.OwnerID, "import_ref", ref)
			s.publishWorkspaceAccessChanged(id, watchevents.AccessGained, []string{res.OwnerID}, "system", "")
		default:
			slog.Warn("import recovery: the import died; the workspace is marked partial and no owner was attached",
				"workspace_id", id, "owner_id", res.OwnerID, "reason", res.Reason, "import_ref", ref)
		}
	}
}
