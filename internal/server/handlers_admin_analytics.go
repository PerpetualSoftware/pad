package server

import (
	"net/http"
)

// handleAdminAnalytics serves GET /api/v1/admin/analytics.
// It returns aggregate platform counts for signups, active users, usage, and
// plans over a 7, 30 (default), or 90 day UTC window.
func (s *Server) handleAdminAnalytics(w http.ResponseWriter, r *http.Request) {
	if !requireAdmin(w, r) {
		return
	}

	days := 30
	if raw := r.URL.Query().Get("days"); raw != "" {
		switch raw {
		case "7":
			days = 7
		case "30":
			days = 30
		case "90":
			days = 90
		default:
			writeError(w, http.StatusBadRequest, "validation_error", "days must be 7, 30, or 90")
			return
		}
	}

	s.flushAnalytics()

	analytics, err := s.store.AdminAnalytics(s.now(), days)
	if err != nil {
		writeInternalError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, analytics)
}
