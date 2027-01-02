package store

import (
	"regexp"
	"strings"
	"testing"
)

// This inventory is deliberately explicit: a new user reference needs a claim
// disposition before the schema guard permits it.
var agentClaimUserRefClasses = map[string]string{
	"workspaces.owner_id": "move", "workspace_members.user_id": "move", "api_tokens.user_id": "move",
	"items.created_by_user_id": "repoint", "items.last_modified_by_user_id": "repoint", "items.assigned_user_id": "repoint", "items.lease_user_id": "repoint",
	"comments.user_id": "repoint", "comment_reactions.user_id": "repoint", "item_links.user_id": "repoint", "item_versions.user_id": "repoint", "activities.user_id": "repoint",
	"activities.subject_user_id":      "not_content", // Account security history stays with its subject.
	"agent_roles.park_set_by_user_id": "repoint", "attachments.uploaded_by": "repoint", "item_verifications.user_id": "repoint",
	"milestone_children.added_by": "repoint", "milestone_children.removed_by": "repoint", "schedule_forecasts.set_by": "repoint", "schedule_forecast_events.set_by": "repoint", "item_workspace_moves.created_by": "repoint",
	"agent_signups.user_id": "erase", "sessions.user_id": "erase", "email_verification_tokens.user_id": "erase", "password_reset_tokens.user_id": "erase", "step_up_codes.user_id": "erase", "user_passkeys.user_id": "erase", "passkey_challenges.user_id": "erase", "mcp_audit_log.user_id": "erase", "idempotency_keys.user_id": "erase",
	"item_stars.user_id": "erase", "user_recent_items.user_id": "erase", "user_legal_notices.user_id": "erase", "watches.user_id": "erase", "user_workspace_tabs.user_id": "erase", "user_workspace_groups.user_id": "erase", "user_report_layouts.user_id": "erase", "workspace_read_cursors.user_id": "erase", "item_needs_not_mine.user_id": "erase", "item_needs_snoozes.user_id": "erase", "comment_mentions.user_id": "erase", "user_notifications.user_id": "erase", "user_notifications.actor_user_id": "erase", "user_notification_settings.user_id": "erase", "member_collection_access.user_id": "erase",
	"app_install_pending.owner_id": "not_content", "app_installs.bot_user_id": "not_content", "app_token_bindings.delegated_user_id": "not_content", "calendar_feeds.user_id": "not_content", "collection_grants.user_id": "not_content", "collection_grants.granted_by": "not_content", "item_grants.user_id": "not_content", "item_grants.granted_by": "not_content", "conversations.owner_user_id": "not_content", "conversation_members.user_id": "not_content", "conversation_messages.author_user_id": "not_content", "conversation_messages.deleted_by_user_id": "not_content", "oauth_pending_links.user_id": "not_content", "oauth_connections.user_id": "not_content", "oauth_connection_workspaces.added_by": "not_content", "push_devices.user_id": "not_content", "share_links.created_by": "not_content", "share_link_views.viewer_user_id": "not_content", "support_access_grants.granted_by": "not_content", "support_access_grants.ended_by": "not_content", "support_access_uses.admin_id": "not_content", "user_oauth_identities.user_id": "not_content", "workspace_invitations.invited_by": "not_content", "cli_auth_sessions.user_id": "not_content", "app_context_codes.viewer_user_id": "not_content",
	// These writers store actor kinds, not principal IDs.
	"activities.actor": "not_a_user_id", "comments.created_by": "not_a_user_id", "comment_reactions.actor": "not_a_user_id", "items.created_by": "not_a_user_id", "items.last_modified_by": "not_a_user_id", "item_links.created_by": "not_a_user_id", "item_versions.created_by": "not_a_user_id", "item_verifications.created_by": "not_a_user_id", "documents.created_by": "not_a_user_id", "documents.last_modified_by": "not_a_user_id", "versions.created_by": "not_a_user_id", "schedule_changes.actor": "not_a_user_id", "schedule_occurrences.actor": "not_a_user_id", "user_notifications.actor_is_agent": "not_a_user_id",
	// The decision and outbox runners store worker text here.
	"decision_jobs.claimed_by": "not_a_user_id", "event_outbox.claimed_by": "not_a_user_id",
}

func agentClaimUserFKs(t *testing.T, s *Store) map[string]bool {
	t.Helper()
	query := `SELECT m.name, p."from" FROM sqlite_master m, pragma_foreign_key_list(m.name) p WHERE m.type='table' AND p."table"='users'`
	if s.dialect.Driver() == DriverPostgres {
		query = `SELECT cl.relname, a.attname FROM pg_constraint c JOIN pg_class cl ON cl.oid=c.conrelid JOIN pg_attribute a ON a.attrelid=c.conrelid AND a.attnum = ANY(c.conkey) WHERE c.contype='f' AND c.confrelid='users'::regclass`
	}
	rows, err := s.db.Query(query)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var table, col string
		if err := rows.Scan(&table, &col); err != nil {
			t.Fatal(err)
		}
		out[table+"."+col] = true
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}
func TestAgentClaim_SchemaCoversEveryUserFK(t *testing.T) {
	s := testStore(t)
	for ref := range agentClaimUserFKs(t, s) {
		if agentClaimUserRefClasses[ref] == "" {
			t.Errorf("unclassified FK: %s", ref)
		}
	}
	actual := map[string]bool{}
	for _, r := range agentClaimRepoint {
		ref := r.Table + "." + r.Column
		actual[ref] = true
		if agentClaimUserRefClasses[ref] != "repoint" {
			t.Errorf("unexpected re-point %s", ref)
		}
	}
	for ref, class := range agentClaimUserRefClasses {
		if class == "repoint" && !actual[ref] {
			t.Errorf("missing re-point %s", ref)
		}
	}
}
func TestAgentClaim_UnconstrainedUserColumnsClassified(t *testing.T) {
	s := testStore(t)
	fks := agentClaimUserFKs(t, s)
	query := `SELECT m.name, p.name FROM sqlite_master m, pragma_table_info(m.name) p WHERE m.type='table'`
	if s.dialect.Driver() == DriverPostgres {
		query = `SELECT table_name,column_name FROM information_schema.columns WHERE table_schema='public'`
	}
	rows, err := s.db.Query(query)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	all := map[string]bool{}
	pattern := regexp.MustCompile(`(^|_)user_id$|_by$|^owner_id$|_by_user_id$`)
	for rows.Next() {
		var table, col string
		if err := rows.Scan(&table, &col); err != nil {
			t.Fatal(err)
		}
		ref := table + "." + col
		all[ref] = true
		if !strings.HasPrefix(table, "sqlite_") && pattern.MatchString(col) && !fks[ref] && agentClaimUserRefClasses[ref] == "" {
			t.Errorf("unclassified unconstrained column: %s", ref)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	for ref := range agentClaimUserRefClasses {
		if !all[ref] {
			t.Errorf("classification names absent column: %s", ref)
		}
	}
}
