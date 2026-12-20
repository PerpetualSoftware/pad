package store

import (
	"database/sql"
	"fmt"
	"sort"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
)

// Metric names stored in admin_daily_counts.
const (
	AdminMetricAgentSignup  = "agent_signup"
	AdminMetricAgentClaimed = "agent_claimed"
	AdminMetricAgentExpired = "agent_expired"
	AdminMetricAgentRefused = "agent_refused"
	AdminMetricActiveUsers  = "active_users"
)

// Refusal reason values stored for AdminMetricAgentRefused and exported by metrics.
const (
	AgentRefusalDisabled         = "disabled"
	AgentRefusalRateLimited      = "rate_limited"
	AgentRefusalNetworkCap       = "network_cap"
	AgentRefusalHourlyCap        = "hourly_cap"
	AgentRefusalTermsNotAccepted = "terms_not_accepted"
)

// AgentRefusalReasons lists all allowed refusal reasons in canonical order.
var AgentRefusalReasons = []string{
	AgentRefusalDisabled,
	AgentRefusalRateLimited,
	AgentRefusalNetworkCap,
	AgentRefusalHourlyCap,
	AgentRefusalTermsNotAccepted,
}

// AdminDailyCount is one row to upsert into admin_daily_counts.
type AdminDailyCount struct {
	Day    string
	Metric string
	Reason string
	Count  int
}

// AddAdminDailyCounts upserts a batch of daily count rows in a single transaction.
// Counts are additive except for active_users, which keeps the maximum observed value.
func (s *Store) AddAdminDailyCounts(rows []AdminDailyCount) error {
	if len(rows) == 0 {
		return nil
	}

	sorted := make([]AdminDailyCount, len(rows))
	copy(sorted, rows)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].Day != sorted[j].Day {
			return sorted[i].Day < sorted[j].Day
		}
		if sorted[i].Metric != sorted[j].Metric {
			return sorted[i].Metric < sorted[j].Metric
		}
		return sorted[i].Reason < sorted[j].Reason
	})

	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("add admin daily counts: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	addQ := s.q(`
		INSERT INTO admin_daily_counts (day, metric, reason, count)
		VALUES (?, ?, ?, ?)
		ON CONFLICT (day, metric, reason) DO UPDATE SET
			count = admin_daily_counts.count + excluded.count
	`)
	maxQ := s.q(`
		INSERT INTO admin_daily_counts (day, metric, reason, count)
		VALUES (?, ?, ?, ?)
		ON CONFLICT (day, metric, reason) DO UPDATE SET
			count = CASE
				WHEN excluded.count > admin_daily_counts.count THEN excluded.count
				ELSE admin_daily_counts.count
			END
	`)

	for _, row := range sorted {
		q := addQ
		if row.Metric == AdminMetricActiveUsers {
			q = maxQ
		}
		if _, err := tx.Exec(q, row.Day, row.Metric, row.Reason, row.Count); err != nil {
			return fmt.Errorf("add admin daily counts (%s/%s/%s): %w", row.Day, row.Metric, row.Reason, err)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("add admin daily counts: commit: %w", err)
	}
	return nil
}

// CountActiveHumansSince returns the number of enabled, claimed human users
// whose last_active_at is at or after t.
func (s *Store) CountActiveHumansSince(t time.Time) (int, error) {
	var count int
	err := s.db.QueryRow(s.q(`
		SELECT COUNT(*)
		FROM users
		WHERE kind = 'human'
		  AND unclaimed_until IS NULL
		  AND disabled_at IS NULL
		  AND last_active_at >= ?
	`), t.UTC().Format(time.RFC3339)).Scan(&count)
	if err != nil {
		return 0, fmt.Errorf("count active humans: %w", err)
	}
	return count, nil
}

// AdminAnalytics aggregates platform signup, active-user, usage, and plan counts
// across a UTC calendar window of the given number of days ending on now's UTC date.
func (s *Store) AdminAnalytics(now time.Time, days int) (*models.AdminAnalytics, error) {
	if days <= 0 {
		days = 30
	}
	nowUTC := now.UTC()
	today := time.Date(nowUTC.Year(), nowUTC.Month(), nowUTC.Day(), 0, 0, 0, 0, time.UTC)
	startDay := today.AddDate(0, 0, -(days - 1))
	startDayStr := startDay.Format(reportDayLayout)
	endDayStr := today.Format(reportDayLayout)
	windowStartStr := startDay.Format(time.RFC3339)
	windowEndStr := today.AddDate(0, 0, 1).Format(time.RFC3339)

	humanMap, err := s.queryDailyBucketCounts(
		`SELECT `+s.dialect.DateBucket("created_at", "day")+`, COUNT(*)
		 FROM users
		 WHERE kind = 'human'
		   AND unclaimed_until IS NULL
		   AND created_at >= ?
		   AND created_at < ?
		 GROUP BY `+s.dialect.DateBucket("created_at", "day"),
		windowStartStr, windowEndStr,
	)
	if err != nil {
		return nil, fmt.Errorf("admin analytics human signups: %w", err)
	}

	agentMap := map[string]int{}
	claimedMap := map[string]int{}
	expiredMap := map[string]int{}
	dauMap := map[string]int{}
	refusalTotals := make(map[string]int, len(AgentRefusalReasons))
	for _, reason := range AgentRefusalReasons {
		refusalTotals[reason] = 0
	}
	refusalSeries := []models.AdminRefusalPoint{}

	dailyRows, err := s.db.Query(s.q(`
		SELECT day, metric, reason, count
		FROM admin_daily_counts
		WHERE day >= ? AND day <= ?
		ORDER BY day ASC, metric ASC, reason ASC
	`), startDayStr, endDayStr)
	if err != nil {
		return nil, fmt.Errorf("admin analytics daily counts: %w", err)
	}
	defer dailyRows.Close()
	for dailyRows.Next() {
		var day, metric, reason string
		var count int
		if err := dailyRows.Scan(&day, &metric, &reason, &count); err != nil {
			return nil, fmt.Errorf("admin analytics scan daily count: %w", err)
		}
		switch metric {
		case AdminMetricAgentSignup:
			agentMap[day] += count
		case AdminMetricAgentClaimed:
			claimedMap[day] += count
		case AdminMetricAgentExpired:
			expiredMap[day] += count
		case AdminMetricActiveUsers:
			if count > dauMap[day] {
				dauMap[day] = count
			}
		case AdminMetricAgentRefused:
			refusalTotals[reason] += count
			if count > 0 {
				refusalSeries = append(refusalSeries, models.AdminRefusalPoint{
					Date:   day,
					Reason: reason,
					Count:  count,
				})
			}
		}
	}
	if err := dailyRows.Err(); err != nil {
		return nil, fmt.Errorf("admin analytics iterate daily counts: %w", err)
	}

	var minDay sql.NullString
	if err := s.db.QueryRow(s.q(`SELECT MIN(day) FROM admin_daily_counts`)).Scan(&minDay); err != nil {
		return nil, fmt.Errorf("admin analytics history_since: %w", err)
	}
	var historySince *string
	if minDay.Valid && minDay.String != "" {
		v := minDay.String
		historySince = &v
	}

	// The recorder writes an active_users row on every flush, zero included,
	// and the backfill never writes that metric, so its first row is the day
	// live recording began.
	var minRecorded sql.NullString
	if err := s.db.QueryRow(s.q(`SELECT MIN(day) FROM admin_daily_counts WHERE metric = ?`), AdminMetricActiveUsers).Scan(&minRecorded); err != nil {
		return nil, fmt.Errorf("admin analytics recording_since: %w", err)
	}
	var recordingSince *string
	if minRecorded.Valid && minRecorded.String != "" {
		v := minRecorded.String
		recordingSince = &v
	}

	// Rows past expires_at are waiting for the expiry sweep and are no longer
	// live trials, so they are left out of the total and every bucket.
	nowStr := nowUTC.Format(time.RFC3339)
	in1d := nowUTC.Add(24 * time.Hour).Format(time.RFC3339)
	in7d := nowUTC.Add(7 * 24 * time.Hour).Format(time.RFC3339)
	var unclaimedLive models.AdminUnclaimedLive
	if err := s.db.QueryRow(s.q(`
		SELECT
			COUNT(*),
			COALESCE(SUM(CASE WHEN expires_at <= ? THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN expires_at > ? AND expires_at <= ? THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN expires_at > ? THEN 1 ELSE 0 END), 0)
		FROM agent_signups
		WHERE expires_at > ?
	`), in1d, in1d, in7d, in7d, nowStr).Scan(
		&unclaimedLive.Total,
		&unclaimedLive.ExpiresWithin1d,
		&unclaimedLive.Within7d,
		&unclaimedLive.Later,
	); err != nil {
		return nil, fmt.Errorf("admin analytics unclaimed_live: %w", err)
	}

	dauCutoff := nowUTC.Add(-24 * time.Hour)
	wauCutoff := nowUTC.Add(-7 * 24 * time.Hour)
	mauCutoff := nowUTC.Add(-30 * 24 * time.Hour)
	minActiveCutoff := mauCutoff
	if startDay.Before(minActiveCutoff) {
		minActiveCutoff = startDay
	}

	var active models.AdminAnalyticsActive
	if err := s.db.QueryRow(s.q(`
		SELECT
			COALESCE(SUM(CASE WHEN last_active_at >= ? THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN last_active_at >= ? THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN last_active_at >= ? THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN last_active_at >= ? AND created_at >= ? THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN last_active_at >= ? AND created_at < ? THEN 1 ELSE 0 END), 0)
		FROM users
		WHERE kind = 'human'
		  AND unclaimed_until IS NULL
		  AND disabled_at IS NULL
		  AND last_active_at IS NOT NULL
		  AND last_active_at >= ?
	`),
		dauCutoff.Format(time.RFC3339),
		wauCutoff.Format(time.RFC3339),
		mauCutoff.Format(time.RFC3339),
		windowStartStr, windowStartStr,
		windowStartStr, windowStartStr,
		minActiveCutoff.Format(time.RFC3339),
	).Scan(
		&active.DAU,
		&active.WAU,
		&active.MAU,
		&active.NewActive,
		&active.ReturningActive,
	); err != nil {
		return nil, fmt.Errorf("admin analytics active users: %w", err)
	}
	active.DAUSeries = zeroFillAdminSeries(startDay, today, dauMap)

	wsCreatedMap, err := s.queryDailyBucketCounts(
		`SELECT `+s.dialect.DateBucket("created_at", "day")+`, COUNT(*)
		 FROM workspaces
		 WHERE deleted_at IS NULL
		   AND created_at >= ?
		   AND created_at < ?
		 GROUP BY `+s.dialect.DateBucket("created_at", "day"),
		windowStartStr, windowEndStr,
	)
	if err != nil {
		return nil, fmt.Errorf("admin analytics workspaces created: %w", err)
	}

	itemsCreatedMap, err := s.queryDailyBucketCounts(
		`SELECT `+s.dialect.DateBucket("created_at", "day")+`, COUNT(*)
		 FROM activities
		 WHERE action = 'created' AND actor <> 'system'
		   AND created_at >= ?
		   AND created_at < ?
		 GROUP BY `+s.dialect.DateBucket("created_at", "day"),
		windowStartStr, windowEndStr,
	)
	if err != nil {
		return nil, fmt.Errorf("admin analytics items created: %w", err)
	}

	bySurface := map[string]int{
		"web":   0,
		"app":   0,
		"cli":   0,
		"agent": 0,
	}
	surfaceRows, err := s.db.Query(s.q(`
		SELECT
			CASE
				WHEN actor = 'agent' THEN 'agent'
				WHEN COALESCE(user_agent, '') LIKE '%PadShell/%' THEN 'app'
				WHEN source = 'cli' THEN 'cli'
				ELSE 'web'
			END AS surface,
			COUNT(*)
		FROM activities
		WHERE action IN ('created', 'updated') AND actor <> 'system'
		  AND created_at >= ?
		  AND created_at < ?
		GROUP BY surface
	`), windowStartStr, windowEndStr)
	if err != nil {
		return nil, fmt.Errorf("admin analytics by_surface: %w", err)
	}
	defer surfaceRows.Close()
	for surfaceRows.Next() {
		var surface string
		var count int
		if err := surfaceRows.Scan(&surface, &count); err != nil {
			return nil, fmt.Errorf("admin analytics scan by_surface: %w", err)
		}
		bySurface[surface] = count
	}
	if err := surfaceRows.Err(); err != nil {
		return nil, fmt.Errorf("admin analytics iterate by_surface: %w", err)
	}

	var mcpCalls int
	if err := s.db.QueryRow(s.q(`
		SELECT COUNT(*)
		FROM mcp_audit_log
		WHERE timestamp >= ?
		  AND timestamp < ?
	`), windowStartStr, windowEndStr).Scan(&mcpCalls); err != nil {
		return nil, fmt.Errorf("admin analytics mcp_calls: %w", err)
	}

	topWorkspaces := []models.AdminTopWorkspace{}
	topRows, err := s.db.Query(s.q(`
		SELECT
			w.id,
			w.slug,
			COALESCE(u.username, ''),
			COUNT(*) AS events,
			COALESCE(SUM(CASE WHEN a.action = 'created' THEN 1 ELSE 0 END), 0) AS items_created
		FROM activities a
		JOIN workspaces w ON w.id = a.workspace_id
		LEFT JOIN users u ON u.id = w.owner_id
		WHERE a.action IN ('created', 'updated') AND a.actor <> 'system'
		  AND a.created_at >= ?
		  AND a.created_at < ?
		  AND w.deleted_at IS NULL
		GROUP BY w.id, w.slug, u.username
		ORDER BY events DESC, w.id ASC
		LIMIT 10
	`), windowStartStr, windowEndStr)
	if err != nil {
		return nil, fmt.Errorf("admin analytics top_workspaces: %w", err)
	}
	defer topRows.Close()
	for topRows.Next() {
		var row models.AdminTopWorkspace
		if err := topRows.Scan(&row.WorkspaceID, &row.Slug, &row.OwnerUsername, &row.Events, &row.ItemsCreated); err != nil {
			return nil, fmt.Errorf("admin analytics scan top_workspace: %w", err)
		}
		topWorkspaces = append(topWorkspaces, row)
	}
	if err := topRows.Err(); err != nil {
		return nil, fmt.Errorf("admin analytics iterate top_workspaces: %w", err)
	}

	billingAgg, err := s.CountBillingAggregates(startDay)
	if err != nil {
		return nil, fmt.Errorf("admin analytics plans: %w", err)
	}

	return &models.AdminAnalytics{
		WindowDays:  days,
		GeneratedAt: nowUTC.Format(time.RFC3339),
		Signups: models.AdminAnalyticsSignups{
			Human:   zeroFillAdminSeries(startDay, today, humanMap),
			Agent:   zeroFillAdminSeries(startDay, today, agentMap),
			Claimed: zeroFillAdminSeries(startDay, today, claimedMap),
			Expired: zeroFillAdminSeries(startDay, today, expiredMap),
			Refusals: models.AdminAnalyticsRefusals{
				Totals: refusalTotals,
				Series: refusalSeries,
			},
			UnclaimedLive:  unclaimedLive,
			HistorySince:   historySince,
			RecordingSince: recordingSince,
		},
		Active: active,
		Usage: models.AdminAnalyticsUsage{
			WorkspacesCreated: zeroFillAdminSeries(startDay, today, wsCreatedMap),
			ItemsCreated:      zeroFillAdminSeries(startDay, today, itemsCreatedMap),
			BySurface:         bySurface,
			MCPCalls:          mcpCalls,
			TopWorkspaces:     topWorkspaces,
		},
		Plans: models.AdminAnalyticsPlans{
			ByPlan: billingAgg.CustomersByPlan,
		},
	}, nil
}

func (s *Store) queryDailyBucketCounts(query string, args ...any) (map[string]int, error) {
	rows, err := s.db.Query(s.q(query), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var day string
		var count int
		if err := rows.Scan(&day, &count); err != nil {
			return nil, err
		}
		out[day] = count
	}
	return out, rows.Err()
}

func zeroFillAdminSeries(startDay, endDay time.Time, counts map[string]int) []models.AdminDailyPoint {
	buckets := zeroFilledBucketsIn(startDay, endDay, "day", time.UTC, counts, nil)
	out := make([]models.AdminDailyPoint, len(buckets))
	for i, b := range buckets {
		out[i] = models.AdminDailyPoint{
			Date:  b.Bucket,
			Count: b.Created,
		}
	}
	return out
}
