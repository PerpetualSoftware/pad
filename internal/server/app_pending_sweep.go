package server

import (
	"log/slog"
	"sync"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/PerpetualSoftware/pad/internal/store"
)

// The expired pending-install sweep (SPEC-6 U8a, DOC-3371 §2: "expiry (1
// hour, swept)"; TASK-3397). Expired reservations already stop counting
// against the caps, because every count reads expires_at; this sweep is what
// deletes their staged bytes, so an abandoned preview does not keep them
// until some later install happens to sweep. Same lifecycle
// shape as the reminder tick: its own mutex and stop channel, tracked by
// Server.bg so Stop() drains it, started only from the real bootstrap path.

const defaultAppPendingSweepInterval = 5 * time.Minute

type appPendingSweepConfig struct {
	mu       sync.Mutex
	interval time.Duration
	stop     chan struct{}
	running  bool
}

// StartAppPendingSweep starts the sweep. Idempotent.
func (s *Server) StartAppPendingSweep() {
	s.appPendingSweep.mu.Lock()
	if s.appPendingSweep.running {
		s.appPendingSweep.mu.Unlock()
		return
	}
	if s.appPendingSweep.interval == 0 {
		s.appPendingSweep.interval = defaultAppPendingSweepInterval
	}
	s.appPendingSweep.stop = make(chan struct{})
	s.appPendingSweep.running = true
	interval, stop := s.appPendingSweep.interval, s.appPendingSweep.stop
	s.appPendingSweep.mu.Unlock()

	s.bg.Add(1)
	go func() {
		defer s.bg.Done()
		defer s.recoverSweeper("app-pending-sweep")
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				s.runAppPendingSweep()
			}
		}
	}()
}

func (s *Server) stopAppPendingSweep() {
	s.appPendingSweep.mu.Lock()
	defer s.appPendingSweep.mu.Unlock()
	if !s.appPendingSweep.running {
		return
	}
	close(s.appPendingSweep.stop)
	s.appPendingSweep.running = false
}

// runAppPendingSweep is one pass.
func (s *Server) runAppPendingSweep() {
	n, err := s.store.SweepExpiredPendingInstalls()
	if err != nil {
		slog.Warn("apps: pending install sweep failed", "error", err)
	} else if n > 0 {
		slog.Info("apps: swept expired pending installs", "count", n)
	}
	// Item-action context codes: single-use, two minutes; nothing reads one
	// that is consumed or expired (TASK-3414 U11).
	if _, err := s.store.PruneContextCodes(); err != nil {
		slog.Warn("apps: context code prune failed", "error", err)
	}
	// Idempotency keys older than their 24h window (TASK-3585). Rides this
	// pass, the server's one periodic maintenance tick, rather than a loop of
	// its own: one cheap indexed DELETE.
	if n, err := s.store.SweepIdempotencyKeys(time.Now()); err != nil {
		slog.Warn("idempotency: key sweep failed", "error", err)
	} else if n > 0 {
		slog.Info("idempotency: swept expired keys", "count", n)
	}
	// Agent signup ledger rows past their retention (TASK-4932): the signup
	// insert prunes too, but only while signups keep arriving.
	if n, err := s.store.PruneAgentSignupLedger(time.Now()); err != nil {
		slog.Warn("agent signup: ledger prune failed", "error", err)
	} else if n > 0 {
		slog.Info("agent signup: pruned ledger rows", "count", n)
	}
	// Workspace-less activities rows (account and sign-in audit events, with
	// their IP addresses and user agents) past their retention: no workspace
	// purge ever reaches them.
	if n, err := s.store.SweepWorkspacelessActivities(time.Now()); err != nil {
		slog.Warn("activities: workspace-less sweep failed", "error", err)
	} else if n > 0 {
		slog.Info("activities: swept workspace-less rows", "count", n)
	}
	expired, err := s.store.ExpireAgentSignups(time.Now(), 100)
	deleted := 0
	for _, e := range expired {
		// Kick on the disable, which committed even when the deletion failed.
		s.invalidateUserAccess(e.UserID)
		for _, ws := range e.IssuedGrantWorkspaces {
			s.invalidateWorkspaceAccess(ws)
		}
		if !e.Deleted {
			continue
		}
		deleted++
		// Like account_deleted, leave user_id empty because the user row is gone.
		_, _ = s.store.CreateActivity(models.Activity{
			Action: models.ActionAgentSignupExpired, Actor: "system", Source: "system", UserID: "",
			Metadata: auditMeta(map[string]string{"deleted_user_id": e.UserID, "workspace_id": e.WorkspaceID}),
		})
		s.recordAnalytics(store.AdminMetricAgentExpired, "")
		if s.metrics != nil && s.metrics.AgentSignupExpiriesTotal != nil {
			s.metrics.AgentSignupExpiriesTotal.Inc()
		}
	}
	if err != nil {
		slog.Warn("agent signup: expiry failed", "error", err)
	}
	if deleted > 0 {
		slog.Info("agent signup: expired unclaimed accounts", "count", deleted)
	}
	s.flushAnalytics()
}
