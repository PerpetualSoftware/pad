package models

// AdminAnalytics is the aggregate platform analytics response for GET /api/v1/admin/analytics.
// It exposes only counts and workspace slugs, never item content, workspace names,
// IP addresses, or user-agent strings.
type AdminAnalytics struct {
	WindowDays  int                   `json:"window_days"`
	GeneratedAt string                `json:"generated_at"`
	Signups     AdminAnalyticsSignups `json:"signups"`
	Active      AdminAnalyticsActive  `json:"active"`
	Usage       AdminAnalyticsUsage   `json:"usage"`
	Plans       AdminAnalyticsPlans   `json:"plans"`
}

// AdminDailyPoint is one UTC day bucket in a time series.
type AdminDailyPoint struct {
	Date  string `json:"date"`
	Count int    `json:"count"`
}

// AdminRefusalPoint is one UTC day and reason count for refused agent signups.
type AdminRefusalPoint struct {
	Date   string `json:"date"`
	Reason string `json:"reason"`
	Count  int    `json:"count"`
}

// AdminAnalyticsRefusals aggregates refused agent signup attempts in the window.
type AdminAnalyticsRefusals struct {
	Totals map[string]int      `json:"totals"`
	Series []AdminRefusalPoint `json:"series"`
}

// AdminUnclaimedLive summarizes currently live unclaimed agent signups by expiry horizon.
type AdminUnclaimedLive struct {
	Total           int `json:"total"`
	ExpiresWithin1d int `json:"expires_within_1d"`
	Within7d        int `json:"within_7d"`
	Later           int `json:"later"`
}

// AdminAnalyticsSignups holds signup and agent-trial lifecycle metrics.
type AdminAnalyticsSignups struct {
	Human         []AdminDailyPoint      `json:"human"`
	Agent         []AdminDailyPoint      `json:"agent"`
	Claimed       []AdminDailyPoint      `json:"claimed"`
	Expired       []AdminDailyPoint      `json:"expired"`
	Refusals      AdminAnalyticsRefusals `json:"refusals"`
	UnclaimedLive AdminUnclaimedLive     `json:"unclaimed_live"`
	HistorySince  *string                `json:"history_since"`
	// RecordingSince is the first day the live recorder ran (it writes an
	// active_users row every day, zero included). Refusal counts and the DAU
	// series exist only from this day; backfilled series reach further back.
	RecordingSince *string `json:"recording_since"`
}

// AdminAnalyticsActive holds active human user counts and daily active history.
type AdminAnalyticsActive struct {
	DAU             int               `json:"dau"`
	WAU             int               `json:"wau"`
	MAU             int               `json:"mau"`
	NewActive       int               `json:"new_active"`
	ReturningActive int               `json:"returning_active"`
	DAUSeries       []AdminDailyPoint `json:"dau_series"`
}

// AdminTopWorkspace identifies an active workspace without exposing its name.
type AdminTopWorkspace struct {
	WorkspaceID   string `json:"workspace_id"`
	Slug          string `json:"slug"`
	OwnerUsername string `json:"owner_username"`
	Events        int    `json:"events"`
	ItemsCreated  int    `json:"items_created"`
}

// AdminAnalyticsUsage holds platform activity and surface breakdowns.
type AdminAnalyticsUsage struct {
	WorkspacesCreated []AdminDailyPoint   `json:"workspaces_created"`
	ItemsCreated      []AdminDailyPoint   `json:"items_created"`
	BySurface         map[string]int      `json:"by_surface"`
	MCPCalls          int                 `json:"mcp_calls"`
	TopWorkspaces     []AdminTopWorkspace `json:"top_workspaces"`
}

// AdminAnalyticsPlans holds user counts grouped by effective plan.
type AdminAnalyticsPlans struct {
	ByPlan map[string]int `json:"by_plan"`
}
