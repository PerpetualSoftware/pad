package server

import (
	"encoding/json"

	"github.com/PerpetualSoftware/pad/internal/models"
)

// adminActivityMetadataKeys is the explicit allow-list of metadata JSON keys
// preserved for each activity action on admin-only activity endpoints
// (GET /api/v1/audit-log and GET /api/v1/admin/users/{userID}/activity).
//
// Rules:
//   - Account, sign-in, token, plan, billing, member, invitation, settings,
//     app-install and support_access rows keep the fields they carry today,
//     each listed by name.
//   - Workspace-content rows (item, comment, attachment, collection, playbook,
//     schedule, workspace rename) keep only the agent name key ("agent"), "via",
//     and fields that are IDs or fixed enums — never "changes", titles, names,
//     field values, comment text, user-typed reasons, collection slugs,
//     workspace slugs, or file names.
//   - Any action not present in this map keeps no metadata ("{}").
var adminActivityMetadataKeys = map[string][]string{
	// Account, authentication, and security
	models.ActionBootstrap:                      {"email"},
	models.ActionRegister:                       {"email", "method"},
	models.ActionLogin:                          {"email", "2fa"},
	models.ActionLoginFailed:                    {"email", "reason"},
	models.ActionLogout:                         {},
	models.ActionPasswordChanged:                {},
	models.ActionPasswordReset:                  {"email"},
	models.ActionPasswordResetByAdmin:           {"target_user_id", "method"},
	models.ActionEmailVerified:                  {"email"},
	models.ActionEmailVerifiedByAdmin:           {"target_user_id"},
	models.ActionEmailVerificationResentByAdmin: {"target_user_id"},
	models.ActionAccountClaimed:                 {"provider", "stripped_workspaces", "deleted_workspaces"},
	models.ActionAccountDeleted:                 {"deleted_user_id"},
	models.ActionUserDisabled:                   {"target_user_id"},
	models.ActionUserEnabled:                    {"target_user_id"},
	models.ActionTOTPEnabled:                    {},
	models.ActionTOTPDisabled:                   {"factor"},
	models.ActionPasskeyAdded:                   {},
	models.ActionPasskeyRemoved:                 {},
	models.ActionStepUpVerified:                 {"factor"},
	models.ActionStepUpFailed:                   {"factor"},
	models.ActionSessionIPChanged:               {"old_ip", "new_ip"},
	models.ActionSessionUAChanged:               {"session_ip", "client_ip"},
	models.ActionCLIAuthApproved:                {"requester_ip", "method"},
	models.ActionCLIAuthDenied:                  {"requester_ip", "method"},
	models.ActionOAuthLogin:                     {"provider", "email", "email_verified", "new_user", "action", "via"},
	models.ActionOAuthLoginFailed:               {"provider", "email", "reason", "via"},
	models.ActionOAuthConnectionRevoked:         {"connection_id", "app_install_id", "client_id"},
	models.ActionAgentSignupClaimed:             {"workspace", "via", "kept_agent_access", "claimer_email_verified", "paused_playbooks", "paused_conventions", "collections_reset"},
	models.ActionAgentSignupExpired:             {"deleted_user_id", "workspace_id"},
	models.ActionAgentClaimLinkRotated:          {},

	// API tokens
	models.ActionTokenCreated: {"name", "workspace_id"},
	models.ActionTokenRevoked: {"token_id", "name", "prefix", "via", "target_user_id"},
	models.ActionTokenRotated: {"token_id", "name", "prefix"},
	models.ActionTokenUpdated: {"token_id", "old_scopes", "new_scopes", "step_up", "old_name", "name"},

	// Plan and billing
	models.ActionPlanChanged:            {"target_user_id", "old_plan", "new_plan", "expires_at", "source", "stripe_customer_id", "action"},
	models.ActionPlanOverridesChanged:   {"target_user_id", "old_overrides", "new_overrides"},
	models.ActionStripeEventUnmarked:    {"event_id", "processed_at", "unmarked", "actor_is_admin"},
	models.ActionPaymentFailedEmailSent: {"stripe_customer_id", "amount_display", "next_retry_display", "reason", "sent", "admin_actor_id"},

	// Members, invitations, and roles
	models.ActionMemberInvited:        {"invitation_id", "role", "email", "workspace", "resend"},
	models.ActionMemberInviteDeclined: {"invitation_id", "role"},
	models.ActionMemberRemoved:        {"user_id", "revoked_grants"},
	models.ActionRoleChanged:          {"target_user_id", "old_role", "new_role", "user_id", "role"},

	// Platform settings
	models.ActionSettingsChanged: {"keys", "scope"},

	// App installs
	models.ActionAppInstalled:         {"workspace_id", "install_id", "origin", "manifest_sha256"},
	models.ActionAppInstallCodeIssued: {"workspace_id", "install_id"},
	models.ActionAppInstallLifecycle:  {"workspace_id", "install_id", "action", "state", "from_manifest_sha256", "manifest_sha256"},

	// Support access
	models.ActionSupportAccessGranted: {"grant_id", "duration", "expires_at"},
	models.ActionSupportAccessUsed:    {"grant_id", "kind", "item_ref"},
	models.ActionSupportAccessRevoked: {"grant_id"},
	models.ActionSupportAccessExpired: {"grant_id"},

	// Workspace content rows: only agent name, via, IDs, and fixed enums.
	"workspace.renamed":      {},
	"created":                {"agent", "via", "prev_seq", "seq"},
	"updated":                {"agent", "via", "assigned_user_id", "body_edited", "prev_seq", "seq", "version_id", "seq_chain_broken", "patch_id", "patch_edits", "patch_undo_of", "patch_rebased_from_seq", "bulk_op", "reason", "backfill", "migration"},
	"archived":               {"agent", "via", "bulk_op"},
	"restored":               {"agent", "via", "bulk_op"},
	"moved":                  {"agent", "via", "bulk_op"},
	"reordered":              {"agent", "via", "sort_order_from", "sort_order_to", "reorder_batch"},
	"commented":              {"agent", "via"},
	"redacted":               {"agent", "via", "occurrences", "mode", "stores", "attachments_untouched", "op_log_rows_pruned"},
	"verified":               {"agent", "via", "run_id", "criteria", "verdicts"},
	"read":                   {"agent", "via"},
	"searched":               {"agent", "via"},
	"schedule_created":       {"agent", "via", "kind"},
	"schedule_updated":       {"agent", "via", "kind", "fields"},
	"schedule_deleted":       {"agent", "via", "kind"},
	"schedule_resolved":      {"agent", "via", "kind", "state"},
	"schedule_acknowledged":  {"agent", "via", "kind", "state"},
	"schedule_reopened":      {"agent", "via", "resolution_id", "change_id", "state", "original_actor", "original_actor_user_id"},
	"schedule_end_dismissed": {"agent", "via", "kind"},
}

// filterAdminActivityMetadata parses raw activity metadata JSON and returns a
// new JSON object containing only the keys allow-listed for action. Unlisted
// actions and unparseable metadata return "{}".
func filterAdminActivityMetadata(action, raw string) string {
	allowed, ok := adminActivityMetadataKeys[action]
	if !ok || len(allowed) == 0 || raw == "" {
		return "{}"
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil || parsed == nil {
		return "{}"
	}
	out := make(map[string]any, len(allowed))
	for _, k := range allowed {
		if v, exists := parsed[k]; exists {
			out[k] = v
		}
	}
	if len(out) == 0 {
		return "{}"
	}
	b, err := json.Marshal(out)
	if err != nil {
		return "{}"
	}
	return string(b)
}

func scrubAdminActivities(activities []models.Activity) {
	for i := range activities {
		activities[i].Metadata = filterAdminActivityMetadata(activities[i].Action, activities[i].Metadata)
	}
}
