package server

import (
	"log/slog"
	"sync"
	"time"

	"github.com/PerpetualSoftware/pad/internal/store"
)

type analyticsKey struct {
	day    string
	metric string
	reason string
}

type analyticsRecorder struct {
	mu     sync.Mutex
	counts map[analyticsKey]int
}

// recordAnalytics increments an in-memory counter for the current UTC day.
// It performs no database I/O so request refusal paths never write to storage.
func (s *Server) recordAnalytics(metric, reason string) {
	day := s.now().UTC().Format("2006-01-02")
	key := analyticsKey{day: day, metric: metric, reason: reason}
	s.analytics.mu.Lock()
	if s.analytics.counts == nil {
		s.analytics.counts = make(map[analyticsKey]int)
	}
	s.analytics.counts[key]++
	s.analytics.mu.Unlock()
}

// recordAgentSignupRefusal increments both the in-memory analytics count and
// the Prometheus refusal counter for a refused POST /api/v1/agent-signup call.
func (s *Server) recordAgentSignupRefusal(reason string) {
	s.recordAnalytics(store.AdminMetricAgentRefused, reason)
	if s.metrics != nil && s.metrics.AgentSignupRefusalsTotal != nil {
		s.metrics.AgentSignupRefusalsTotal.WithLabelValues(reason).Inc()
	}
}

// flushAnalytics persists accumulated daily counts together with a snapshot of
// today's active human users. If the database write fails, the swapped counts
// are merged back so no increments are lost.
func (s *Server) flushAnalytics() {
	if s.store == nil {
		return
	}

	now := s.now().UTC()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	todayStr := today.Format("2006-01-02")

	s.analytics.mu.Lock()
	swapped := s.analytics.counts
	s.analytics.counts = nil
	s.analytics.mu.Unlock()

	rows := make([]store.AdminDailyCount, 0, len(swapped)+1)
	for k, n := range swapped {
		if n <= 0 {
			continue
		}
		rows = append(rows, store.AdminDailyCount{
			Day:    k.day,
			Metric: k.metric,
			Reason: k.reason,
			Count:  n,
		})
	}

	if active, err := s.store.CountActiveHumansSince(today); err != nil {
		slog.Warn("admin analytics: failed to count active users", "error", err)
	} else {
		rows = append(rows, store.AdminDailyCount{
			Day:    todayStr,
			Metric: store.AdminMetricActiveUsers,
			Count:  active,
		})
	}

	if len(rows) == 0 {
		return
	}

	if err := s.store.AddAdminDailyCounts(rows); err != nil {
		slog.Warn("admin analytics: failed to flush daily counts", "error", err)
		if len(swapped) > 0 {
			s.analytics.mu.Lock()
			if s.analytics.counts == nil {
				s.analytics.counts = make(map[analyticsKey]int, len(swapped))
			}
			for k, n := range swapped {
				s.analytics.counts[k] += n
			}
			s.analytics.mu.Unlock()
		}
	}
}
