package store

import (
	"database/sql"
	"fmt"
	"log/slog"
	"sort"
	"strings"
)

// The enforcement population for the NUL invariant (DOC-2823 S2, Layer B).
//
// ONE LIST, THREE CONSUMERS. The trigger migration is GENERATED from this list,
// the guard test compares this list against the live schema, and a reader
// looking for "which columns are protected" has exactly one place to look.
// TASK-2825 delivered the census and named this shape: the migration and the
// test must both derive from the shared list, or they drift and the drift is
// invisible.
//
// The census is on TASK-2825's trail with a file:line citation per column. What
// is reproduced here is the CLASSIFICATION, because that is what the triggers
// need; the reasoning stays there rather than being copied and going stale.

// nulColumnClass says which check a column gets.
type nulColumnClass int

const (
	// classText gets the raw-NUL check only. No JSON parser will ever read the
	// value, so an escape in it is six ordinary characters.
	classText nulColumnClass = iota

	// classJSON gets the raw-NUL check AND the decoded-escape check, because
	// Postgres's jsonb parser reads these and refuses an escape that decodes
	// to a NUL (SQLSTATE 22P05). A SQLite instance that stores one cannot
	// later migrate.
	classJSON
)

// nulColumn is one protected column.
type nulColumn struct {
	Table  string
	Column string
	Class  nulColumnClass
}

// nulColumns is the 86-column population from TASK-2825 (45 JSON / 36
// user-text / 5 derived) plus the second ring, admitted wholesale.
//
// DERIVED columns are classed as text: status_transitions and item_wiki_links
// carry values extracted from stored item content, which is the BUG-2814
// re-emit in miniature — they need the raw check and no JSON parser reads them.
//
// The SECOND RING is included by design: instr triggers are
// near-free, so caller-influenced text columns go in wholesale rather than
// being litigated one at a time. The condition is that a
// header-derived value (user agent, IP) must not surface as a 500 or a broken
// login when the trigger refuses — which is why S2 also maps the trigger's
// error, and why those columns are marked in the comments below.
var nulColumns = []nulColumn{
	{"item_ref_aliases", "workspace_id", classText},
	{"item_ref_aliases", "prefix", classText},
	{"item_ref_aliases", "item_id", classText},
	{"item_ref_aliases", "provenance", classText},
	{"item_ref_aliases", "created_at", classText},

	{"calendar_feeds", "name", classText},
	{"calendar_feeds", "workspace_ids", classJSON},
	// items
	{"items", "fields", classJSON},
	{"items", "tags", classJSON},
	{"items", "title", classText},
	{"items", "content", classText},
	// items.slug IS protected, and the reasoning that excluded
	// it was true of one write path and false of another — the lesson this
	// cluster keeps re-teaching. The API path derives the slug through slugify,
	// whose [a-z0-9-] output cannot carry a NUL. ImportWorkspace has its OWN
	// INSERT and keeps the BUNDLE's slug unless length or ref-shape coercion
	// applies. Neither coercion sanitizes NUL bytes, so a crafted bundle can
	// still put a NUL in this column.
	{"items", "slug", classText},

	// Attribution columns. The handlers let a request body's value win over the
	// server's own, so these carry caller text.
	{"items", "created_by", classText},
	{"items", "last_modified_by", classText},
	{"items", "source", classText},

	// collections
	{"collections", "schema", classJSON},
	{"collections", "settings", classJSON},
	{"collections", "traits", classJSON},
	{"collections", "name", classText},
	{"collections", "description", classText},
	{"collections", "icon", classText},
	{"collections", "prefix", classText},

	// Claims can carry preserved legacy slugs and IDs during migration.
	{"workspace_slug_claims", "slug", classText},
	{"workspace_slug_claims", "workspace_id", classText},

	// workspaces
	{"workspaces", "settings", classJSON},
	{"workspaces", "name", classText},
	{"workspaces", "description", classText},

	// documents
	{"documents", "tags", classJSON},
	{"documents", "title", classText},
	{"documents", "content", classText},
	{"documents", "doc_type", classText}, // second ring

	// versions
	{"item_versions", "content", classText},
	{"item_versions", "change_summary", classText},
	{"item_versions", "created_by", classText},
	{"item_versions", "source", classText},
	{"item_links", "created_by", classText},
	// link_type is normalized on the ordinary create path and written VERBATIM
	// by ImportWorkspace — the second-write-path shape again, and the third
	// column in this unit found that way.
	{"item_links", "link_type", classText},
	{"versions", "content", classText},
	{"versions", "change_summary", classText},

	// comments
	{"comments", "body", classText},
	{"comments", "author", classText},

	// activities
	{"activities", "metadata", classJSON},
	{"activities", "actor", classText},
	{"activities", "user_agent", classText}, // second ring, header-derived
	{"activities", "ip_address", classText}, // second ring, header-derived

	// event outbox
	{"event_outbox", "payload", classJSON},

	// derived-from-stored-content columns
	{"status_transitions", "from_status", classText},
	{"status_transitions", "to_status", classText},
	{"item_wiki_links", "target_title", classText},
	{"item_wiki_links", "display_text", classText},
	{"item_wiki_links", "target_ref", classText},

	// views
	{"views", "config", classJSON},
	{"views", "name", classText},
	// view_type is `viewType := input.ViewType` with "list" only as a fallback,
	// on create AND update — caller text, not an enum the store validates
	{"views", "view_type", classText},

	// agent roles
	// tools is FREE TEXT, not JSON — migration 019 says so in as many words
	// ("free-text notes about preferred tools/models", e.g. "Claude Code +
	// Sonnet 4.6"). TASK-2825's census classed it J and this list inherited
	// that, which was wrong. Classing it JSON would refuse a user's
	// note that happens to be valid JSON carrying an escape.
	{"agent_roles", "tools", classText},
	{"agent_roles", "name", classText},
	{"agent_roles", "description", classText},
	{"agent_roles", "icon", classText},

	// templates
	{"custom_templates", "content", classText},
	{"custom_templates", "name", classText},
	{"custom_templates", "description", classText},
	{"custom_templates", "icon", classText},
	{"custom_templates", "doc_type", classText}, // second ring

	// webhooks
	{"webhooks", "events", classJSON},
	{"webhooks", "url", classText},
	{"webhooks", "secret", classText}, // second ring, caller-supplied

	// api tokens
	{"api_tokens", "scopes", classJSON},
	{"api_tokens", "name", classText},

	// users
	{"users", "plan_overrides", classJSON},
	{"users", "oauth_providers", classJSON},
	{"users", "name", classText},
	{"users", "email", classText},
	{"users", "username", classText},
	{"users", "avatar_url", classText},
	{"users", "timezone", classText},
	{"user_passkeys", "name", classText},
	// users.recovery_codes is deliberately absent: newline-joined bcrypt
	// hashes of server-generated codes. It LOOKS like JSON and is not.

	// oauth
	{"oauth_clients", "redirect_uris", classJSON},
	{"oauth_clients", "grant_types", classJSON},
	{"oauth_clients", "response_types", classJSON},
	{"oauth_clients", "scopes", classJSON},
	{"oauth_clients", "name", classText},
	{"oauth_connections", "name", classText},

	// report layouts, snapshots, watches
	{"user_report_layouts", "config", classJSON},
	{"progress_snapshots", "phase_data", classJSON},
	{"watches", "predicate", classText},

	// platform + sharing + invitations
	{"platform_settings", "value", classText},
	{"share_links", "restrict_to_email", classText},
	{"workspace_invitations", "email", classText},

	// CALLER-SUPPLIED SLUGS.
	//
	// These are caller-supplied, and were missed because items.slug's
	// derived-only reasoning was read as covering slugs generally.
	// CreateWorkspace and
	// CreateCollection both start with `slug := input.Slug` and only fall back
	// to slugify when the caller supplied none. The census's exclusion note was
	// right about items and was read as covering slugs generally.
	{"workspaces", "slug", classText},
	{"collections", "slug", classText},
	{"views", "slug", classText},
	{"agent_roles", "slug", classText},

	// Other caller-influenced columns the census did not reach.
	{"comment_reactions", "emoji", classText},
	{"oauth_clients", "logo_url", classText},

	// ATTRIBUTION COLUMNS, swept as a CLASS (CONVE-18).
	//
	// These columns kept being named one or two at a time, which is the signal
	// that a population was being sampled rather than instances found.
	// Enumerating every created_by / last_modified_by / source /
	// actor / author / *_by column in the schema found SIXTEEN unprotected,
	// against the eight an earlier list had.
	//
	// Some are server-set today (granted_by, invited_by, uploaded_by are user
	// ids). They go in anyway, on the second ring's posture: an
	// instr trigger is near-free, and litigating each one never ends.
	{"activities", "source", classText},
	{"attachments", "uploaded_by", classText},
	{"collection_grants", "granted_by", classText},
	{"comment_reactions", "actor", classText},
	{"comments", "created_by", classText},
	{"comments", "source", classText},
	{"documents", "created_by", classText},
	{"documents", "last_modified_by", classText},
	{"documents", "source", classText},
	{"item_grants", "granted_by", classText},
	{"item_workspace_moves", "created_by", classText},
	{"share_links", "created_by", classText},
	{"versions", "created_by", classText},
	{"versions", "source", classText},
	{"workspace_invitations", "invited_by", classText},
	{"workspaces", "source", classText},
	// Found by re-running the sweep as a PATTERN (*_by) instead of the
	// hand-written name list an earlier pass used — which was an enumeration one level
	// up, and missed exactly the two names nobody thought to write down
	{"event_outbox", "claimed_by", classText},
	{"oauth_connection_workspaces", "added_by", classText},

	// second ring, remaining
	{"attachments", "filename", classText},
	{"attachments", "mime_type", classText},
	{"sessions", "device_info", classText},
	{"sessions", "ip_address", classText}, // header-derived
	{"email_optouts", "email", classText},
	{"mcp_audit_log", "request_id", classText},

	// POST-084 COLUMNS (BUG-3108). Their triggers cannot live in 084, which
	// runs before these columns exist, so each is assigned a later trigger
	// file in nulColumnTriggerFile below. The population table (every text
	// column a migration after 084 introduced, and the decision on each) is on
	// BUG-3108's trail.
	//
	// lease_holder is the request body's `holder`, stored verbatim by
	// resolveLeaseRequest; the server's own value is only the fallback. The
	// attribution columns above have the same shape.
	{"items", "lease_holder", classText},
	// The model pin is free text, trimmed and length-bounded and nothing else,
	// copied into every answer. It resolves from the config file, the admin
	// setting and the environment. The admin setting's column is protected,
	// but a config-file string can decode a \u0000 escape to a real NUL, so
	// the copy is not covered by its source. Second ring.
	{"item_decisions", "model", classText},
	// A workspace tab's last_route is the request body's `last_route`
	// (TASK-3256). The handler refuses control characters, NUL among them,
	// before the store sees it; the trigger holds the rule for every writer.
	// The table's other text columns are ids and timestamps the server mints.
	{"user_workspace_tabs", "last_route", classText},
	{"user_workspace_groups", "name", classText},
	// TASK-3462: a built-in's seed text. Written by this binary from its own
	// library, and by a workspace import from the bundle (validated, and the
	// text must hash to the seed hash, but a hash can be computed for any
	// text). seed_fields is parsed as JSON by the state and update paths.
	{"item_builtin_origin", "seed_content", classText},
	{"item_builtin_origin", "seed_fields", classJSON},
	// TASK-2253: who asked for a CLI sign-in, header-derived like
	// sessions.ip_address. The agent is the request's User-Agent verbatim
	// (capped); the address is clientIP, which a trusted proxy's
	// X-Forwarded-For can set.
	{"cli_auth_sessions", "requester_ip", classText},
	{"cli_auth_sessions", "user_code_hash", classText},
	{"cli_auth_sessions", "requester_user_agent", classText},
	// PLAN-3578 step 3: a patch's edits, caller text plus body context.
	{"item_patches", "edits", classJSON},
	// TASK-3585: the caller's key, the route label, the stored answer and the
	// body a patch was sent against.
	{"idempotency_keys", "key", classText},
	{"idempotency_keys", "response", classJSON},
	{"idempotency_keys", "base_body", classText},
	// TASK-3617: a verification's evidence and evidence_url are the request
	// body's text (capped, and the URL parsed, but neither refuses a NUL on
	// its own). created_by and agent_name are the attribution the server
	// stamps from the request's agent header, the same shape as the
	// created_by columns above.
	{"item_verifications", "evidence", classText},
	{"item_verifications", "evidence_url", classText},
	{"item_verifications", "created_by", classText},
	{"item_verifications", "agent_name", classText},

	// push_devices (TASK-3937): all three are to arrive in a registration
	// request body, whose endpoint lands with TASK-3938.
	{"push_devices", "connection_id", classText},
	{"push_devices", "token", classText},
	{"push_devices", "app_version", classText},

	// conversations (TASK-4038): dm_key is built from the agent key, which is
	// a request-supplied name; title is reserved for 2b threads. source and
	// the agent keys are attribution, op_key arrives in the send request.
	{"conversations", "dm_key", classText},
	{"conversations", "title", classText},
	{"conversation_members", "agent_key", classText},
	{"conversation_messages", "body", classText},
	{"conversation_messages", "source", classText},
	{"conversation_messages", "author_agent_key", classText},
	{"conversation_messages", "op_key", classText},
	{"conversation_messages", "deleted_by_agent_key", classText},

	// schedules (TASK-4102). Machine-normalised walls and rule text derived from
	// request text, the same posture as users.timezone. rdates and exdates are
	// TEXT, not jsonb, so no decoded-escape check applies.
	{"item_schedules", "dtstart", classText},
	{"item_schedules", "dtend", classText},
	{"item_schedules", "tz", classText},
	{"item_schedules", "rrule", classText},
	{"item_schedules", "rdates", classText},
	{"item_schedules", "exdates", classText},
	{"item_schedules", "next_wall", classText},
	{"item_schedules", "anchor_wall", classText},
	{"schedule_occurrences", "occurrence_wall", classText},
	{"schedule_occurrences", "actor", classText},
	{"item_schedules", "outcome", classText},
	{"schedule_occurrence_overrides", "occurrence_key", classText},
	{"schedule_occurrence_overrides", "role", classText},
	{"schedule_occurrence_overrides", "value_wall", classText},
	{"schedule_changes", "occurrence_key", classText},
	{"schedule_changes", "role", classText},
	{"schedule_changes", "before_json", classJSON},
	{"schedule_changes", "after_json", classJSON},
	{"schedule_changes", "actor", classText},
	{"schedule_changes", "reason", classText},

	// milestone forecasts and outcomes (TASK-4358).
	{"schedule_forecasts", "source", classText},
	{"schedule_forecast_events", "source", classText},
	{"milestone_children", "reason", classText},
	{"milestone_completion_evidence", "done_value", classText},
	{"schedule_reopen_checkpoints", "occurrence_key", classText},
	{"schedule_reopen_checkpoints", "operation", classText},
	{"schedule_reopen_checkpoints", "before_json", classJSON},
	{"schedule_reopen_checkpoints", "after_json", classJSON},
	{"schedule_reopen_checkpoints", "blocked_code", classText},

	// item_entries (TASK-4491): derived from items.fields, which is classJSON,
	// and the extraction in migration 184 also cuts a value at its first NUL,
	// so a legacy row cannot reach these triggers either and they never
	// refuse an item write. Classed as text like the other derived columns.
	{"item_entries", "entry_id", classText},
	{"item_entries", "head", classText},
	{"item_entries", "body", classText},

	// agent_roles park columns (TASK-4852, migration 192).
	{"agent_roles", "park_mode", classText},
	{"agent_roles", "park_set_at", classText},
	{"agent_roles", "park_set_by_user_id", classText},
	// TASK-4930: an agent signup's name and template are request body text;
	// the user agent is header-derived (second ring), capped and stripped of
	// control characters by the handler before the write.
	{"agent_signups", "agent_name", classText},
	{"agent_signups", "template", classText},
	{"agent_signups", "user_agent", classText},
	// TASK-4317: a chat receipt's agent key is the request's self-declared
	// agent name; the session is the X-Pad-Worker header, kept only when it
	// passes models.ValidWorkerID (second ring, header-derived).
	{"conversation_message_receipts", "receiver_agent_key", classText},
	{"conversation_message_receipts", "receiver_session", classText},
	// Support access grant note is request body text, trimmed and stripped of
	// control characters before storage; the trigger holds the NUL invariant.
	{"support_access_grants", "note", classText},
}

// nulTriggerMigrations are the generated trigger files, in migration order.
//
// A trigger can only be created after its column exists, and 084 runs before
// every later migration's columns do. Putting a later column's trigger in 084
// breaks two things: SQLite re-parses every trigger in the schema during an
// ALTER TABLE ... RENAME, so the next table-rebuild migration fails with "no
// such column", and ensureNULTriggers re-executes the file after every
// migration, including the ones that run before that column exists (BUG-3108).
//
// So a column added after a trigger file ships gets its trigger in a LATER
// file. Adding one means appending a new file here, numbered after the
// column's migration, and mapping the column to it in nulColumnTriggerFile.
// TestNULTriggerFilesFollowTheirColumns fails, naming the column and the
// migration that introduced it, until that is done. A shipped file is never
// rewritten to take a new column: databases that already applied it would
// never run it again.
var nulTriggerMigrations = []string{
	"084_nul_invariant_triggers.sql",
	"094_nul_invariant_triggers_post084.sql",
	"099_nul_invariant_triggers_post098.sql",
	"129_nul_invariant_triggers_post128.sql",
	"133_nul_invariant_triggers_post132.sql",
	"138_nul_invariant_triggers_post137.sql",
	"140_nul_invariant_triggers_post139.sql",
	"152_nul_invariant_triggers_post151.sql",
	"156_nul_invariant_triggers_post155.sql",
	"159_nul_invariant_triggers_post158.sql",
	"161_nul_invariant_triggers_post160.sql",
	"163_nul_invariant_triggers_post162.sql",
	"166_nul_invariant_triggers_post165.sql",
	"168_nul_invariant_triggers_post167.sql",
	"171_nul_invariant_triggers_post170.sql",
	"177_nul_invariant_triggers_post176.sql",
	"182_nul_invariant_triggers_post181.sql",
	"185_nul_invariant_triggers_post184.sql",
	"188_nul_invariant_triggers_post187.sql",
	"193_nul_invariant_triggers_post192.sql",
	"196_nul_invariant_triggers_post195.sql",
	"198_nul_invariant_triggers_post197.sql",
	"202_nul_invariant_triggers_post201.sql",
	"207_nul_invariant_triggers_post206.sql",
	"210_nul_invariant_triggers_post209.sql",
	"222_nul_invariant_triggers_post221.sql",
}

// nulColumnTriggerFile assigns a column to a trigger file other than the
// first. Every column not named here is in nulTriggerMigrations[0].
var nulColumnTriggerFile = map[string]string{
	// 221 introduced user_passkeys.
	"user_passkeys.name": "222_nul_invariant_triggers_post221.sql",
	// 209 introduced support_access_grants.
	"support_access_grants.note": "210_nul_invariant_triggers_post209.sql",
	// 206 introduced the table (TASK-4317).
	"conversation_message_receipts.receiver_agent_key": "207_nul_invariant_triggers_post206.sql",
	"conversation_message_receipts.receiver_session":   "207_nul_invariant_triggers_post206.sql",
	"item_ref_aliases.workspace_id":                    "202_nul_invariant_triggers_post201.sql",
	"item_ref_aliases.prefix":                          "202_nul_invariant_triggers_post201.sql",
	"item_ref_aliases.item_id":                         "202_nul_invariant_triggers_post201.sql",
	"item_ref_aliases.provenance":                      "202_nul_invariant_triggers_post201.sql",
	"item_ref_aliases.created_at":                      "202_nul_invariant_triggers_post201.sql",

	// 197 introduced the table (TASK-4930).
	"agent_signups.agent_name":         "198_nul_invariant_triggers_post197.sql",
	"agent_signups.template":           "198_nul_invariant_triggers_post197.sql",
	"agent_signups.user_agent":         "198_nul_invariant_triggers_post197.sql",
	"cli_auth_sessions.user_code_hash": "196_nul_invariant_triggers_post195.sql",
	// 192 added role park columns (TASK-4852).
	"agent_roles.park_mode":           "193_nul_invariant_triggers_post192.sql",
	"agent_roles.park_set_at":         "193_nul_invariant_triggers_post192.sql",
	"agent_roles.park_set_by_user_id": "193_nul_invariant_triggers_post192.sql",

	"workspace_slug_claims.slug":         "188_nul_invariant_triggers_post187.sql",
	"workspace_slug_claims.workspace_id": "188_nul_invariant_triggers_post187.sql",
	// 184 introduced the table (TASK-4491).
	"item_entries.entry_id": "185_nul_invariant_triggers_post184.sql",
	"item_entries.head":     "185_nul_invariant_triggers_post184.sql",
	"item_entries.body":     "185_nul_invariant_triggers_post184.sql",

	"schedule_reopen_checkpoints.occurrence_key": "182_nul_invariant_triggers_post181.sql",
	"schedule_reopen_checkpoints.operation":      "182_nul_invariant_triggers_post181.sql",
	"schedule_reopen_checkpoints.before_json":    "182_nul_invariant_triggers_post181.sql",
	"schedule_reopen_checkpoints.after_json":     "182_nul_invariant_triggers_post181.sql",
	"schedule_reopen_checkpoints.blocked_code":   "182_nul_invariant_triggers_post181.sql",

	// 176 introduced calendar feeds (TASK-4246).
	"calendar_feeds.name":          "177_nul_invariant_triggers_post176.sql",
	"calendar_feeds.workspace_ids": "177_nul_invariant_triggers_post176.sql",
	// 165 introduced workspace groups (TASK-4243).
	"user_workspace_groups.name": "166_nul_invariant_triggers_post165.sql",

	"items.lease_holder":   "094_nul_invariant_triggers_post084.sql",
	"item_decisions.model": "094_nul_invariant_triggers_post084.sql",
	// 098 introduced the table (TASK-3256).
	"user_workspace_tabs.last_route": "099_nul_invariant_triggers_post098.sql",
	// 128 introduced the table (TASK-3462).
	"item_builtin_origin.seed_content": "129_nul_invariant_triggers_post128.sql",
	"item_builtin_origin.seed_fields":  "129_nul_invariant_triggers_post128.sql",
	// 132 added the columns (TASK-2253).
	"cli_auth_sessions.requester_ip":         "133_nul_invariant_triggers_post132.sql",
	"cli_auth_sessions.requester_user_agent": "133_nul_invariant_triggers_post132.sql",
	// 137 introduced the table (PLAN-3578 step 3).
	"item_patches.edits": "138_nul_invariant_triggers_post137.sql",
	// 139 introduced the table (TASK-3585).
	"idempotency_keys.key":       "140_nul_invariant_triggers_post139.sql",
	"idempotency_keys.response":  "140_nul_invariant_triggers_post139.sql",
	"idempotency_keys.base_body": "140_nul_invariant_triggers_post139.sql",
	// 151 introduced the table (TASK-3617).
	"item_verifications.evidence":     "152_nul_invariant_triggers_post151.sql",
	"item_verifications.evidence_url": "152_nul_invariant_triggers_post151.sql",
	"item_verifications.created_by":   "152_nul_invariant_triggers_post151.sql",
	"item_verifications.agent_name":   "152_nul_invariant_triggers_post151.sql",
	// 155 introduced the table (TASK-3937).
	"push_devices.connection_id": "156_nul_invariant_triggers_post155.sql",
	"push_devices.token":         "156_nul_invariant_triggers_post155.sql",
	"push_devices.app_version":   "156_nul_invariant_triggers_post155.sql",
	// 158 introduced the tables (TASK-4038).
	"conversations.dm_key":                       "159_nul_invariant_triggers_post158.sql",
	"conversations.title":                        "159_nul_invariant_triggers_post158.sql",
	"conversation_members.agent_key":             "159_nul_invariant_triggers_post158.sql",
	"conversation_messages.body":                 "159_nul_invariant_triggers_post158.sql",
	"conversation_messages.source":               "159_nul_invariant_triggers_post158.sql",
	"conversation_messages.author_agent_key":     "159_nul_invariant_triggers_post158.sql",
	"conversation_messages.op_key":               "159_nul_invariant_triggers_post158.sql",
	"conversation_messages.deleted_by_agent_key": "159_nul_invariant_triggers_post158.sql",
	// 160 added the column (TASK-4101).
	"users.timezone": "161_nul_invariant_triggers_post160.sql",
	// 162 introduced the tables (TASK-4102).
	"item_schedules.dtstart":                       "163_nul_invariant_triggers_post162.sql",
	"item_schedules.dtend":                         "163_nul_invariant_triggers_post162.sql",
	"item_schedules.tz":                            "163_nul_invariant_triggers_post162.sql",
	"item_schedules.rrule":                         "163_nul_invariant_triggers_post162.sql",
	"item_schedules.rdates":                        "163_nul_invariant_triggers_post162.sql",
	"item_schedules.exdates":                       "163_nul_invariant_triggers_post162.sql",
	"item_schedules.next_wall":                     "163_nul_invariant_triggers_post162.sql",
	"item_schedules.anchor_wall":                   "163_nul_invariant_triggers_post162.sql",
	"schedule_occurrences.occurrence_wall":         "163_nul_invariant_triggers_post162.sql",
	"schedule_occurrences.actor":                   "163_nul_invariant_triggers_post162.sql",
	"item_schedules.outcome":                       "168_nul_invariant_triggers_post167.sql",
	"schedule_occurrence_overrides.occurrence_key": "168_nul_invariant_triggers_post167.sql",
	"schedule_occurrence_overrides.role":           "168_nul_invariant_triggers_post167.sql",
	"schedule_occurrence_overrides.value_wall":     "168_nul_invariant_triggers_post167.sql",
	"schedule_changes.occurrence_key":              "168_nul_invariant_triggers_post167.sql",
	"schedule_changes.role":                        "168_nul_invariant_triggers_post167.sql",
	"schedule_changes.before_json":                 "168_nul_invariant_triggers_post167.sql",
	"schedule_changes.after_json":                  "168_nul_invariant_triggers_post167.sql",
	"schedule_changes.actor":                       "168_nul_invariant_triggers_post167.sql",
	"schedule_changes.reason":                      "168_nul_invariant_triggers_post167.sql",
	// 170 introduced the tables (TASK-4358).
	"schedule_forecasts.source":                "171_nul_invariant_triggers_post170.sql",
	"schedule_forecast_events.source":          "171_nul_invariant_triggers_post170.sql",
	"milestone_children.reason":                "171_nul_invariant_triggers_post170.sql",
	"milestone_completion_evidence.done_value": "171_nul_invariant_triggers_post170.sql",
}

// nulTriggerFileFor names the trigger file a column's triggers are rendered
// into.
func nulTriggerFileFor(c nulColumn) string {
	if f, ok := nulColumnTriggerFile[c.Table+"."+c.Column]; ok {
		return f
	}
	return nulTriggerMigrations[0]
}

// oauthRequestTables share one writer and one column set, so they are expanded
// rather than written out four times — the census counted them the same way
// (19 of the 45 JSON columns come from this extension).
var oauthRequestTables = []string{
	"oauth_authorization_codes",
	"oauth_access_tokens",
	"oauth_refresh_tokens",
	"oauth_pkce_requests",
}

// Only session_data is JSON. The other five are NOT, and the census's
// "shared-writer extension" classed all six alike.
//
// Measured in internal/oauth/storage.go: RequestForm is
// `req.GetRequestForm().Encode()` — url-encoded form data; Scopes,
// GrantedScopes, Audience and GrantedAudience are `strings.Join(..., " ")`.
// Only SessionData is `string(sessionBytes)` from a marshal.
//
// oauth_clients.scopes and friends ARE json, via jsonStringList — same word,
// different tables, which is how the extension went wrong.
var oauthRequestJSONColumns = []string{
	"session_data",
}

var oauthRequestTextColumns = []string{
	"request_form",
	"scopes",
	"granted_scopes",
	"audience",
	"granted_audience",
}

// NULProtectedColumns returns the full population, oauth expansion included.
//
// Exported so the guard test and the migration generator consume the SAME
// value rather than two readings of the same table.
func NULProtectedColumns() []nulColumn {
	out := make([]nulColumn, 0, len(nulColumns)+len(oauthRequestTables)*(len(oauthRequestJSONColumns)+len(oauthRequestTextColumns)))
	out = append(out, nulColumns...)
	for _, t := range oauthRequestTables {
		for _, c := range oauthRequestJSONColumns {
			out = append(out, nulColumn{t, c, classJSON})
		}
		for _, c := range oauthRequestTextColumns {
			out = append(out, nulColumn{t, c, classText})
		}
	}
	return out
}

// nulExcluded records columns the census WALKED and deliberately left out, with
// the reason.
//
// It exists so the guard test can tell "a column nobody has looked at" from "a
// column someone looked at and excluded" — without it, the test's only options
// on an unlisted column are to fail on every known exclusion or to ignore the
// class entirely.
//
// The push_devices and user_notifications reasons (TASK-3937) state the
// CONTRACT their writers must keep, and each names the unit that owns the
// writer: the enqueue (TASK-3937 part B, notifications.go) writes the queue
// columns tagged part B; the device register endpoint (TASK-3938) and the
// dispatcher's claim and send columns (TASK-3939) do not exist yet.
// user_notification_settings is written by PutNotificationSettings.
var nulExcluded = map[string]string{
	"app_code_redemptions.code_id":     "validated as 64 lowercase hex characters by handleAppCodeRedeem before storage (migration 215)",
	"app_code_redemptions.expires_at":  "server timestamp formatted from parsed time.Time in UTC RFC3339 by RedeemAppCode (migration 215)",
	"app_code_redemptions.redeemed_at": "server timestamp from time.Now().UTC() in RFC3339 written by RedeemAppCode (migration 215)",

	"admin_daily_counts.day":    "server value: UTC date YYYY-MM-DD written by the analytics recorder and migration backfill",
	"admin_daily_counts.metric": "fixed analytics metric constant written by the server",
	"admin_daily_counts.reason": "fixed refusal reason constant or empty string written by the server",

	"agent_signup_ledger.signup_net": "server value: a network prefix formatted by netip from the parsed client address (TASK-4932, migration 199)",
	"agent_signup_ledger.created_at": "server value: RFC3339 signup time (TASK-4932, migration 199)",

	"users.unclaimed_until":          "server value: RFC3339 account expiry written by CreateUnclaimedUser (TASK-4930, migration 197)",
	"agent_signups.user_id":          "server UUID foreign key (TASK-4930, migration 197)",
	"agent_signups.workspace_id":     "workspace UUID foreign key (TASK-4930, migration 197)",
	"agent_signups.claim_token_hash": "server value: SHA256 hex of a server-generated token (TASK-4930, migration 197)",
	"agent_signups.claim_code_hash":  "server value: SHA256 hex of a server-generated code (TASK-4930, migration 197)",
	"agent_signups.signup_net":       "server value: a network prefix formatted by netip from the parsed client address (TASK-4930, migration 197)",
	"agent_signups.created_at":       "server value: RFC3339 creation time (TASK-4930, migration 197)",
	"agent_signups.expires_at":       "server value: RFC3339 expiry (TASK-4930, migration 197)",

	"item_entries.item_id": "server UUID: the id of the items row whose trigger wrote it (TASK-4491, migration 184)",
	"item_entries.kind":    "fixed enum constrained by CHECK: note or decision (TASK-4491, migration 184)",

	"sessions.parent_session_id": "server value: the parent session UUID read from the authenticated session (TASK-4454, migration 194)",

	"users.totp_enabled_at":    "server value: RFC3339 enrollment time (TASK-3867)",
	"sessions.signed_in_at":    "server value: RFC3339 sign-in time (TASK-3867)",
	"sessions.step_up_until":   "server value: RFC3339 grant deadline (TASK-3867)",
	"step_up_codes.id":         "server value: UUID (TASK-3867)",
	"step_up_codes.user_id":    "server value: user UUID (TASK-3867)",
	"step_up_codes.session_id": "server value: session UUID (TASK-3867)",
	"step_up_codes.purpose":    "server value: fixed enum step_up|totp_disable (TASK-5619)",
	"step_up_codes.code_hash":  "server value: salted SHA256 hex (TASK-3867)",
	"step_up_codes.expires_at": "server value: RFC3339 expiry (TASK-3867)",
	"step_up_codes.used_at":    "server value: RFC3339 consume time (TASK-3867)",
	"step_up_codes.created_at": "server value: RFC3339 creation time (TASK-3867)",

	"users.passkey_offer_off_at":        "server value: RFC3339 time from now() (TASK-5609, migration 221)",
	"user_passkeys.id":                  "server value: UUID (TASK-5609)",
	"user_passkeys.user_id":             "server value: user UUID (TASK-5609)",
	"user_passkeys.rp_id":               "server value: host name from the server's own configuration (TASK-5609)",
	"user_passkeys.credential_id":       "server-encoded base64url of decoded bytes (TASK-5609)",
	"user_passkeys.public_key":          "server-encoded base64url of decoded bytes (TASK-5609)",
	"user_passkeys.transports":          "JSON array the server writes from a fixed set of transport names (TASK-5609)",
	"user_passkeys.created_at":          "server value: RFC3339 time from now() (TASK-5609)",
	"user_passkeys.last_used_at":        "server value: RFC3339 time from now() (TASK-5609)",
	"passkey_challenges.challenge_hash": "server value: SHA256 hex (TASK-5609)",
	"passkey_challenges.user_id":        "server value: user UUID (TASK-5609)",
	"passkey_challenges.purpose":        "fixed enum constrained by CHECK (TASK-5609)",
	"passkey_challenges.bind_hash":      "server value: SHA256 hex (TASK-5609)",
	"passkey_challenges.session_data":   "JSON the server builds when it opens the prompt; no request text (TASK-5609)",
	"passkey_challenges.expires_at":     "server value: RFC3339 expiry (TASK-5609)",
	"passkey_challenges.created_at":     "server value: RFC3339 time from now() (TASK-5609)",

	"oauth_pending_links.id":         "server value: UUID (TASK-4745)",
	"oauth_pending_links.token_hash": "server value: SHA256 hex of a server-generated token (TASK-4745)",
	"oauth_pending_links.user_id":    "server value: user UUID (TASK-4745)",
	"oauth_pending_links.provider":   "allow-listed provider name, isSupportedOAuthProvider (TASK-4745)",
	"oauth_pending_links.subject":    "provider account id, refused with any control byte by validOAuthSubject before the write (TASK-4745)",
	"oauth_pending_links.email":      "the account address as stored, matched by emailRegexp before the write (TASK-4745)",
	"oauth_pending_links.expires_at": "server value: RFC3339 expiry (TASK-4745)",
	"oauth_pending_links.used_at":    "server value: RFC3339 consume time (TASK-4745)",
	"oauth_pending_links.created_at": "server value: RFC3339 creation time (TASK-4745)",

	"schedule_links.id":                              "server UUID (TASK-4353, migration 172)",
	"schedule_links.workspace_id":                    "workspace UUID foreign key (TASK-4353, migration 172)",
	"schedule_links.parent_schedule_id":              "schedule UUID foreign key (TASK-4353, migration 172)",
	"schedule_links.child_schedule_id":               "schedule UUID foreign key (TASK-4353, migration 172)",
	"schedule_links.parent_role":                     "fixed role enum constrained by CHECK (TASK-4353, migration 172)",
	"schedule_links.child_role":                      "fixed role enum constrained by CHECK (TASK-4353, migration 172)",
	"schedule_links.offset_mode":                     "fixed enum constrained by CHECK (TASK-4353, migration 172)",
	"schedule_links.offset_zone":                     "IANA zone accepted only if time.LoadLocation loads it, which a NUL cannot (TASK-4353, migration 172)",
	"schedule_links.cancel_policy":                   "fixed enum constrained by CHECK (TASK-4353, migration 172)",
	"schedule_links.created_at":                      "RFC3339 timestamp: the server clock on a live write, parsed by time.Parse on a bundle import before it is stored, so a NUL cannot reach it (TASK-4353, migration 172)",
	"schedule_links.updated_at":                      "RFC3339 timestamp: the server clock on a live write, parsed by time.Parse on a bundle import before it is stored, so a NUL cannot reach it (TASK-4353, migration 172)",
	"schedule_link_overrides.id":                     "server UUID (TASK-4353, migration 172)",
	"schedule_link_overrides.link_id":                "link UUID foreign key (TASK-4353, migration 172)",
	"schedule_link_overrides.occurrence_key":         "an occurrence key: derived server-side from the stored schedule walls on a live write, and on a bundle import re-emitted by canonicalCarriedKey from a parsed instant and wall, never the bundle text (TASK-4353, migration 172)",
	"schedule_link_overrides.offset_mode":            "fixed enum constrained by CHECK (TASK-4353, migration 172)",
	"schedule_link_overrides.offset_zone":            "IANA zone accepted only if time.LoadLocation loads it, which a NUL cannot (TASK-4353, migration 172)",
	"schedule_link_overrides.no_longer_needed_at":    "RFC3339 timestamp: the server clock on a live write, parsed by time.Parse on a bundle import before it is stored, so a NUL cannot reach it (TASK-4353, migration 172)",
	"schedule_link_overrides.created_at":             "RFC3339 timestamp: the server clock on a live write, parsed by time.Parse on a bundle import before it is stored, so a NUL cannot reach it (TASK-4353, migration 172)",
	"schedule_link_overrides.updated_at":             "RFC3339 timestamp: the server clock on a live write, parsed by time.Parse on a bundle import before it is stored, so a NUL cannot reach it (TASK-4353, migration 172)",
	"schedule_gates.id":                              "server UUID (TASK-4353, migration 172)",
	"schedule_gates.workspace_id":                    "workspace UUID foreign key (TASK-4353, migration 172)",
	"schedule_gates.blocked_item_id":                 "item UUID foreign key (TASK-4353, migration 174)",
	"schedule_gates.blocker_item_id":                 "item UUID foreign key (TASK-4353, migration 172)",
	"schedule_gates.blocker_schedule_id":             "schedule UUID foreign key (TASK-4353, migration 172)",
	"schedule_gates.blocker_occurrence_key":          "derived from schedule walls on create; bundle import rejects NUL and invalid UTF-8 (migration 172)",
	"schedule_gates.opened_at":                       "server timestamp; bundle import parses RFC3339 before storing (migration 172)",
	"schedule_gates.created_at":                      "server timestamp; bundle import parses RFC3339 before storing (migration 172)",
	"item_schedules.deadline_behavior":               "fixed enum constrained by CHECK (TASK-4349)",
	"item_schedules.roles_origin":                    "fixed origin enum constrained by CHECK (TASK-4349)",
	"schedule_occurrences.actual_source":             "fixed provenance enum constrained by CHECK (TASK-4349)",
	"schedule_occurrences.actual_done_at":            "UTC instant formatted from a parsed time (TASK-4349)",
	"schedule_occurrences.roles_deadline_behavior":   "fixed enum constrained by CHECK, copied from item_schedules or a validated bundle (TASK-4714, migration 189)",
	"schedule_occurrence_overrides.id":               "server UUID (TASK-4349)",
	"schedule_occurrence_overrides.schedule_id":      "schedule UUID foreign key (TASK-4349)",
	"schedule_occurrence_overrides.value_at":         "UTC instant formatted from a parsed time (TASK-4349)",
	"schedule_occurrence_overrides.created_at":       "server timestamp (TASK-4349)",
	"schedule_occurrence_overrides.updated_at":       "server timestamp (TASK-4349)",
	"schedule_reopen_checkpoints.schedule_id":        "server UUID (TASK-4539)",
	"schedule_reopen_checkpoints.resolution_id":      "server UUID (TASK-4539)",
	"schedule_reopen_checkpoints.reopened_change_id": "server UUID (TASK-4539)",
	"schedule_changes.id":                            "server UUID (TASK-4349)",
	"schedule_changes.workspace_id":                  "workspace UUID foreign key (TASK-4349)",
	"schedule_changes.item_id":                       "resolved item UUID (TASK-4349)",
	"schedule_changes.schedule_id":                   "resolved schedule UUID (TASK-4349)",
	"schedule_changes.change_type":                   "fixed change enum constrained by CHECK (TASK-4349)",
	"schedule_changes.reason_source":                 "fixed provenance enum constrained by CHECK (TASK-4349)",
	"schedule_changes.root_change_id":                "server UUID (TASK-4349)",
	"schedule_changes.parent_change_id":              "server UUID (TASK-4349)",
	"schedule_changes.recorded_at":                   "server timestamp (TASK-4349)",

	"schedule_forecasts.schedule_id":               "schedule UUID foreign key (TASK-4358)",
	"schedule_forecasts.workspace_id":              "workspace UUID foreign key (TASK-4358)",
	"schedule_forecasts.item_id":                   "resolved item UUID (TASK-4358)",
	"schedule_forecasts.value":                     "canonical date or UTC instant re-formatted from a parsed time (TASK-4358)",
	"schedule_forecasts.set_by":                    "authenticated user UUID from the request context (TASK-4358)",
	"schedule_forecasts.set_by_kind":               "fixed actor enum constrained by CHECK (TASK-4358)",
	"schedule_forecasts.set_at":                    "server timestamp (TASK-4358)",
	"schedule_forecast_events.id":                  "server UUID (TASK-4358)",
	"schedule_forecast_events.workspace_id":        "workspace UUID foreign key (TASK-4358)",
	"schedule_forecast_events.item_id":             "resolved item UUID (TASK-4358)",
	"schedule_forecast_events.schedule_id":         "resolved schedule UUID (TASK-4358)",
	"schedule_forecast_events.action":              "fixed action enum constrained by CHECK (TASK-4358)",
	"schedule_forecast_events.value":               "canonical date or UTC instant re-formatted from a parsed time (TASK-4358)",
	"schedule_forecast_events.prev_value":          "canonical value copied from the forecast row (TASK-4358)",
	"schedule_forecast_events.set_by":              "authenticated user UUID from the request context (TASK-4358)",
	"schedule_forecast_events.set_by_kind":         "fixed actor enum constrained by CHECK (TASK-4358)",
	"schedule_forecast_events.recorded_at":         "server timestamp (TASK-4358)",
	"milestone_children.id":                        "server UUID (TASK-4358)",
	"milestone_children.workspace_id":              "workspace UUID foreign key (TASK-4358)",
	"milestone_children.schedule_id":               "schedule UUID foreign key (TASK-4358)",
	"milestone_children.child_item_id":             "resolved item UUID, a foreign key to items(id) (TASK-4358)",
	"milestone_children.kind":                      "fixed selection enum constrained by CHECK (TASK-4358)",
	"milestone_children.added_by":                  "authenticated user UUID from the request context (TASK-4358)",
	"milestone_children.added_at":                  "server timestamp (TASK-4358)",
	"milestone_children.removed_by":                "authenticated user UUID from the request context (TASK-4358)",
	"milestone_children.removed_at":                "server timestamp (TASK-4358)",
	"milestone_completion_evidence.id":             "server UUID (TASK-4358)",
	"milestone_completion_evidence.workspace_id":   "workspace UUID foreign key (TASK-4358)",
	"milestone_completion_evidence.schedule_id":    "resolved schedule UUID (TASK-4358)",
	"milestone_completion_evidence.occurrence_key": "server-derived occurrence key from stored schedule columns (TASK-4358)",
	"milestone_completion_evidence.child_item_id":  "resolved item UUID (TASK-4358)",
	"milestone_completion_evidence.kind":           "fixed selection enum constrained by CHECK (TASK-4358)",
	"milestone_completion_evidence.close_state":    "fixed close-state enum constrained by CHECK (TASK-4358)",
	"milestone_completion_evidence.transition_seq": "integer mark read from status_transitions (TASK-4358)",
	"milestone_completion_evidence.recorded_at":    "server timestamp (TASK-4358)",

	"calendar_feeds.id":                         "server-minted feed UUID (TASK-4246)",
	"calendar_feeds.user_id":                    "authenticated user UUID, foreign key to users(id) (TASK-4246)",
	"calendar_feeds.token_hash":                 "hex SHA-256 of a server-minted random credential (TASK-4246)",
	"calendar_feeds.layer":                      "CHECK-constrained mine or agent enum (TASK-4246)",
	"calendar_feeds.created_at":                 "server timestamp from nowNano() (TASK-4246)",
	"calendar_feeds.revoked_at":                 "nullable server timestamp from nowNano() (TASK-4246)",
	"calendar_feeds.last_used_at":               "nullable server timestamp (TASK-4246)",
	"user_workspace_groups.id":                  "server-minted group UUID (TASK-4243)",
	"user_workspace_groups.user_id":             "authenticated user UUID, a foreign key to users(id) (TASK-4243)",
	"user_workspace_groups.created_at":          "server timestamp from nowNano() (TASK-4243)",
	"user_workspace_groups.updated_at":          "server timestamp from nowNano() (TASK-4243)",
	"user_workspace_group_members.group_id":     "owner-scoped group UUID, a foreign key to user_workspace_groups(id) (TASK-4243)",
	"user_workspace_group_members.workspace_id": "admission-checked workspace UUID, a foreign key to workspaces(id) (TASK-4243)",

	"item_schedules.id":                      "server-minted schedule UUID (TASK-4102, migration 162)",
	"item_schedules.workspace_id":            "server-minted workspace UUID from the resolved item (TASK-4102, migration 162)",
	"item_schedules.item_id":                 "server-minted item UUID, a foreign key to items(id) (TASK-4102, migration 162)",
	"item_schedules.kind":                    "fixed enum, a CHECK constraint (TASK-4102, migration 162)",
	"item_schedules.floating":                "boolean (TASK-4102, migration 162)",
	"item_schedules.anchor":                  "fixed enum, a CHECK constraint (TASK-4102, migration 162)",
	"item_schedules.audience":                "fixed enum, a CHECK constraint (TASK-4102, migration 162)",
	"item_schedules.lead_minutes":            "integer, range-checked by a CHECK constraint (TASK-4102, migration 162)",
	"item_schedules.next_at":                 "re-formatted from a computed time, never the request's text (TASK-4102, migration 162)",
	"item_schedules.next_override_at":        "re-formatted from a parsed RFC3339 time, never the request's text (TASK-4102, migration 162)",
	"item_schedules.ended_at":                "server timestamp from now() (TASK-4102, migration 162)",
	"item_schedules.ended_dismissed_at":      "server timestamp from now(); a bundle import re-formats a parsed instant, never the bundle text (TASK-4537, migration 180)",
	"item_schedules.error_code":              "a fixed schedule.Code or cap code constant, never third-party text (TASK-4102, migration 162)",
	"item_schedules.created_at":              "server timestamp from now() (TASK-4102, migration 162)",
	"item_schedules.updated_at":              "server timestamp from now() (TASK-4102, migration 162)",
	"schedule_occurrences.id":                "server-minted occurrence UUID (TASK-4102, migration 162)",
	"schedule_occurrences.schedule_id":       "server-minted schedule UUID, a foreign key to item_schedules(id) (TASK-4102, migration 162)",
	"schedule_occurrences.occurrence_at":     "re-formatted from a computed time, never the request's text (TASK-4102, migration 162)",
	"schedule_occurrences.state":             "fixed enum, a CHECK constraint (TASK-4102, migration 162)",
	"schedule_occurrences.comment_id":        "server-minted comment UUID (TASK-4102, migration 162)",
	"schedule_occurrences.resolved_at":       "server timestamp from now() (TASK-4102, migration 162)",
	"item_reminders.schedule_id":             "server-minted schedule UUID, a foreign key to item_schedules(id) (TASK-4102, migration 162)",
	"push_devices.id":                        "server-minted device UUID (TASK-3938, migration 155)",
	"push_devices.user_id":                   "the authenticated user's server-minted UUID (TASK-3938)",
	"push_devices.session_id":                "server-minted session id read from the authenticated session (TASK-3938)",
	"push_devices.platform":                  "fixed enum ios | android, a CHECK constraint (TASK-3938)",
	"push_devices.created_at":                "server timestamp from now() (TASK-3938)",
	"push_devices.updated_at":                "server timestamp from now() (TASK-3938)",
	"user_notifications.id":                  "server-minted notification UUID (TASK-3937 part B, migration 155)",
	"user_notifications.user_id":             "server-minted user UUID read from items and comments rows (TASK-3937 part B)",
	"user_notifications.workspace_id":        "server-minted workspace UUID from the written row (TASK-3937 part B)",
	"user_notifications.item_id":             "server-minted item UUID from the written row (TASK-3937 part B)",
	"user_notifications.comment_id":          "server-minted comment UUID from the written row (TASK-3937 part B)",
	"user_notifications.kind":                "fixed server constant, a CHECK constraint (TASK-3937 part B)",
	"user_notifications.actor_user_id":       "server-minted user UUID of the authenticated writer (TASK-3937 part B)",
	"user_notifications.dedupe_key":          "server-built from a fixed kind and server-minted ids and timestamps (TASK-3937 part B)",
	"user_notifications.created_at":          "server timestamp from now() (TASK-3937 part B)",
	"user_notifications.push_state":          "fixed server constant, a CHECK constraint (TASK-3939)",
	"user_notifications.skip_reason":         "fixed server constant set by the dispatcher (TASK-3939)",
	"user_notifications.claim_token":         "server-minted UUID (TASK-3939)",
	"user_notifications.claimed_at":          "server timestamp from now() (TASK-3939)",
	"user_notifications.sent_at":             "server timestamp from now() (TASK-3939)",
	"user_notification_settings.user_id":     "the authenticated user's server-minted UUID (TASK-3937, migration 155)",
	"user_notification_settings.updated_at":  "server timestamp from now() (TASK-3937)",
	"workspace_import_status.workspace_id":   "server-minted workspace UUID, a foreign key to workspaces(id) (TASK-896, migration 131)",
	"workspace_import_status.status":         "one of two fixed server constants, ImportStatusPartial (TASK-896) or importStatusImporting (BUG-5592); never from a request or a bundle",
	"workspace_import_status.note":           "composed by the server from a fixed category, a fixed detail and a server-minted correlation id (TASK-896): never request bytes, paths or driver text",
	"workspace_import_status.created_at":     "server timestamp from now() (TASK-896), refreshed while an import runs (BUG-5592)",
	"item_builtin_origin.item_id":            "server-minted item UUID, a foreign key to items(id) (TASK-3462, migration 128)",
	"item_builtin_origin.created_at":         "server timestamp from now() (TASK-3462)",
	"item_patches.id":                        "server-minted patch UUID (PLAN-3578 step 3, migration 137)",
	"item_patches.item_id":                   "server-minted item UUID, a foreign key to items(id) (PLAN-3578 step 3)",
	"item_patches.workspace_id":              "server-minted workspace UUID from the resolved item (PLAN-3578 step 3)",
	"item_patches.version_id":                "server-minted version UUID from the same transaction (PLAN-3578 step 3)",
	"item_patches.created_at":                "server timestamp from now() (PLAN-3578 step 3)",
	"workspace_read_cursors.user_id":         "the authenticated user's server-minted UUID (TASK-3615, migration 149)",
	"workspace_read_cursors.workspace_id":    "server-minted workspace UUID from the resolved request (TASK-3615)",
	"item_verifications.id":                  "server-minted verification UUID (TASK-3617, migration 151)",
	"item_verifications.workspace_id":        "server-minted workspace UUID from the resolved item (TASK-3617)",
	"item_verifications.item_id":             "server-minted item UUID, a foreign key to items(id) (TASK-3617)",
	"item_verifications.criterion_id":        "refused unless it is a non-placeholder AC-[0-9]+ id that acceptance.Parse finds in the item's body (TASK-3617)",
	"item_verifications.criterion_hash":      "server-computed sha256 hex of the criterion's parsed text (TASK-3617)",
	"item_verifications.code_revision":       "refused unless it is empty or 40 lowercase hex digits (TASK-3617)",
	"item_verifications.verdict":             "fixed enum pass | fail | cant_tell, refused otherwise (TASK-3617)",
	"item_verifications.via_item_id":         "server-minted item UUID resolved from the request's via ref, a foreign key to items(id) (TASK-3617)",
	"item_verifications.run_id":              "server-minted UUID, or the request's run_id refused unless it parses as a UUID (TASK-3617)",
	"item_verifications.user_id":             "the authenticated user's server-minted UUID, or empty before setup (TASK-3617)",
	"item_verifications.created_at":          "server timestamp from now() in the fixed-width decisionTime format (TASK-3617)",
	"workspace_read_cursors.seen_at":         "server timestamp from now() in the fixed-width decisionTime format (TASK-3615); never from a request",
	"user_recent_items.user_id":              "the authenticated user's server-minted UUID, a foreign key to users(id) (TASK-5110, migration 208)",
	"user_recent_items.item_id":              "copied from the stored items.id by the insert's SELECT, never the request's text (TASK-5110)",
	"user_recent_items.viewed_at":            "server clock less a clamped age, in the fixed-width decisionTime format (TASK-5110)",
	"user_legal_notices.user_id":             "the authenticated user's server-minted UUID, a foreign key to users(id) (migration 211)",
	"user_legal_notices.version":             "validated against ^[A-Za-z0-9._-]{1,64}$ and matched against the configured legal notice version before write (migration 211)",
	"user_legal_notices.seen_at":             "server timestamp from now() in RFC3339 format (migration 211)",
	"support_access_grants.id":               "server-minted UUID, migration 209",
	"support_access_grants.workspace_id":     "server-minted workspace UUID, a foreign key to workspaces(id)",
	"support_access_grants.granted_by":       "authenticated owner's server-minted UUID, a foreign key to users(id)",
	"support_access_grants.created_at":       "server timestamp in the fixed-width decisionTime format",
	"support_access_grants.expires_at":       "server timestamp in the fixed-width decisionTime format",
	"support_access_grants.ended_at":         "server timestamp in the fixed-width decisionTime format",
	"support_access_grants.ended_by":         "authenticated user's server-minted UUID, a foreign key to users(id)",
	"support_access_grants.end_reason":       "fixed server enum revoked | expired, a CHECK constraint",
	"support_access_uses.id":                 "server-minted UUID, migration 209",
	"support_access_uses.grant_id":           "server-minted grant UUID, a foreign key to support_access_grants(id)",
	"support_access_uses.admin_id":           "authenticated admin's server-minted UUID, a foreign key to users(id)",
	"support_access_uses.kind":               "fixed server enum list | search | item | attachment, a CHECK constraint",
	"support_access_uses.object_id":          "resolved stored item or attachment UUID, or empty string, never request text",
	"support_access_uses.hour":               "server-computed UTC hour bucket in fixed-width RFC3339 format",
	"support_access_uses.created_at":         "server timestamp in the fixed-width decisionTime format",
	"item_needs_snoozes.user_id":             "the authenticated user's server-minted UUID (TASK-3918, migration 153)",
	"item_needs_snoozes.item_id":             "server-minted item UUID from the resolved, visibility-checked item (TASK-3918)",
	"item_needs_snoozes.workspace_id":        "server-minted workspace UUID from the resolved request (TASK-3918)",
	"item_needs_snoozes.kind":                "validated against the two-value enum before the write, and a CHECK constraint (TASK-3918)",
	"item_needs_snoozes.defer_until":         "re-formatted from a parsed RFC3339 time, never the request's text (TASK-3918)",
	"item_needs_snoozes.seen_comment_at":     "re-formatted from a parsed time and clamped to the normalized UTC second of a stored comments.created_at (TASK-3918, TASK-3960)",
	"item_needs_snoozes.seen_comment_ids":    "JSON array of comment UUIDs read back from the comments table; the client's ids only filter that set (TASK-3918)",
	"item_needs_snoozes.created_at":          "server timestamp from time.Now (TASK-3918)",
	"item_needs_not_mine.user_id":            "the authenticated user's server-minted UUID (TASK-4643, migration 186)",
	"item_needs_not_mine.item_id":            "server-minted item UUID from the resolved, visibility-checked item (TASK-4643)",
	"item_needs_not_mine.workspace_id":       "server-minted workspace UUID from the resolved request (TASK-4643)",
	"item_needs_not_mine.seen_comment_at":    "re-formatted from a parsed time and clamped to the normalized UTC second of a stored comments.created_at (TASK-4643, TASK-3960)",
	"item_needs_not_mine.seen_comment_ids":   "JSON array of comment UUIDs read back from the comments table; the client's ids only filter that set (TASK-4643)",
	"item_needs_not_mine.seen_collection_id": "the item's own stored collection_id, or empty: the client's value is kept only when it equals it (TASK-4643)",
	"item_needs_not_mine.seen_assignee_id":   "the item's own stored assigned_user_id, or empty: the client's value is kept only when it equals it (TASK-4643)",
	"item_needs_not_mine.seen_at":            "re-formatted from a parsed RFC3339 time held at or before the server's now, or empty (TASK-4643)",
	"item_needs_not_mine.source":             "server enum 'web' | 'cli' from actorFromRequest's auth shape, never the body, and a CHECK constraint (TASK-4643)",
	"item_needs_not_mine.created_at":         "server timestamp from time.Now (TASK-4643)",
	"comment_mentions.comment_id":            "server-minted UUID of the comment being indexed (TASK-3917, migration 154)",
	"comment_mentions.user_id":               "server-minted UUID read from the users table by username lookup (TASK-3917)",
	"comment_mentions.item_id":               "server-minted UUID of the comment's own item (TASK-3917)",
	"comment_mentions.workspace_id":          "server-minted UUID of the comment's own workspace (TASK-3917)",
	"comment_mentions.created_at":            "server timestamp from time.Now (TASK-3917)",
	"idempotency_keys.workspace_id":          "server-minted workspace UUID from the resolved request (TASK-3585, migration 139)",
	"idempotency_keys.user_id":               "the authenticated user's server-minted UUID, or empty before setup (TASK-3585)",
	"idempotency_keys.route":                 "fixed server constant naming the handler (TASK-3585); never from a request",
	"idempotency_keys.request_hash":          "server-computed sha256 hex of the canonical request (TASK-3585)",
	"idempotency_keys.state":                 "fixed server constant 'pending' | 'done' | 'unknown' (TASK-3585)",
	"idempotency_keys.claim_token":           "server-minted UUID (TASK-3585)",
	"idempotency_keys.lease_until":           "server timestamp, now() + lease in RFC3339 (TASK-3585)",
	"idempotency_keys.patch_id":              "server-minted patch UUID (TASK-3585)",
	"idempotency_keys.item_id":               "server-minted item UUID (BUG-5510)",
	"idempotency_keys.conn_id":               "server-minted collab connection id (TASK-3585)",
	"idempotency_keys.created_at":            "server timestamp from now() (TASK-3585)",
	"item_builtin_origin.builtin_key":        "refused by models.BuiltinOrigin.Validate unless it matches a lowercase [a-z0-9-/] path, so no NUL can be stored, on every write including import (TASK-3462)",
	"item_builtin_origin.seed_hash":          "refused by models.BuiltinOrigin.Validate unless it is 64 lowercase hex digits, on every write including import (TASK-3462)",
	"stripe_processed_events.state":          "fixed server constant 'processing' | 'done', written only by ClaimStripeEvent and CompleteStripeEvent (BUG-3561, migration 136); never request-derived",
	"stripe_processed_events.lease_until":    "server timestamp, time.Now().UTC().Add(lease) in RFC3339, written only by ClaimStripeEvent (BUG-3561, migration 136); never request-derived",
	"activities.subject_user_id":             "resolved from users.id by the store",
	"activities.action":                      "fixed enum, models.ValidActions",
	"collections.source":                     "server enum 'web' | 'cli' | 'mcp' from actorFromRequest's auth shape, never the body (BUG-3447, migration 126); a bundle import carries the bundle's value only after models.ValidCollectionSource accepts it, else ''",
	"event_outbox.last_error":                "Go error string, server-composed",
	"mcp_audit_log.tool_name":                "server enum, mcp_audit.go",
	"mcp_audit_log.error_kind":               "server enum, mcp_audit.go",
	"mcp_audit_log.tool_name_source":         "server enum (models.MCPToolNameSource), CHECK-constrained by migration 096; never request-derived",
	"users.plan_source":                      "server enum (store.PlanSource*), validated by SetUserPlan before any write; request-derived only after ValidPlanSource accepts it (TASK-3295)",
	"attachments.filename_source":            "server enum (attachments.FilenameSource), CHECK-constrained by migration 096; a bundle import may carry the bundle's value, but only after attachments.ValidFilenameSource accepts it",
	"users.recovery_codes":                   "newline-joined bcrypt hashes of server-generated codes; looks like JSON, is not",
	"workspace_members.collection_access":    "validated enum all/selected",
	"decision_jobs.claimed_by":               "runner id minted by the server's decision tick, never request-derived",
	"items.lease_worker_id":                  "request-derived, but written only after models.ValidWorkerID accepts it (\"wk_\" + 32 lowercase hex, enforced in store.leaseOurs before any SQL), so it cannot hold a NUL (TASK-3613, migration 142)",
	"items.lease_user_id":                    "the authenticated caller's server-generated user id, set only by ClaimItemLease from the session; never request-derived (BUG-3341, migration 104)",
	"decision_jobs.last_error":               "may embed the provider response body (it stores cause.Error()), so NOT server-composed; NUL-free because truncateDecisionError sanitizes it through textguard.Repair before the write (BUG-4018)",
	"decision_jobs.not_before":               "server timestamp, decisionTime of an evaluated_at plus a server-installed window (TASK-3916, migration 150)",
	"item_decisions.answer":                  "json.Marshal of decision.Answer: a NUL anywhere in it is written as the six-byte escape, never a raw byte, and the column is TEXT on both dialects so no jsonb parser decodes it (migration 090)",
	"item_relation_links.source_field_key":   "only written by replaceRelationLinks, as a field definition's key value read from collections.schema in the same transaction; that column's classJSON trigger checks every decoded value; migration 088 states the derivation (BUG-3108 writer list)",
	"item_yjs_updates_set_aside.update_data": "BINARY (BLOB/BYTEA): op-log frames a schema rebuild moved here verbatim (BUG-3244), so the same raw Yjs bytes as item_yjs_updates.update_data, NULs included, and exempt for the same reason. A bundle import writes it only after base64-decoding the bundle's bytes.",
	"item_yjs_updates.update_data":           "BINARY (BLOB/BYTEA), one of two such columns in either schema (the other is its set-aside twin, BUG-3244). Raw Yjs updates legitimately contain NUL bytes; Layer A exempts it for the same reason and TestBinaryColumnCensus pins that. Surfaced here when the census's type filter was widened to include BLOB affinity, which is correct — the decision to exclude it is a judgment, not an oversight.",
}

// ensureNULTriggers re-applies the applied Layer B trigger migrations if any of
// their triggers are missing.
//
// It runs after every migration pass, and exists because a table rebuild drops
// the table's triggers while the trigger files stay recorded as applied — so
// without this, the first rebuild after S2 would remove protection from that
// table forever, with nothing to see.
//
// It re-runs the migration FILE rather than regenerating SQL here, so there is
// still exactly one definition of what the triggers are. Every statement is
// CREATE TRIGGER IF NOT EXISTS, so re-running it is a no-op when nothing is
// missing — which is the common case, checked with one query first.
func (s *Store) ensureNULTriggers() error {
	_, err := s.ensureNULTriggersReporting()
	return err
}

// ensureNULTriggersReporting is ensureNULTriggers, reporting whether it
// actually RESTORED anything.
//
// The bool exists for tests and is not decoration: the no-op case was asserted
// first on the trigger COUNT and then on sqlite_master ROWIDs, and BOTH are
// satisfied by a full drop-and-recreate — SQLite reuses the rowids when the
// drops and creates happen in one transaction in the same order. Two wrong
// observables in a row is the point at which the honest fix is to make the
// thing itself observable.
func (s *Store) ensureNULTriggersReporting() (restored bool, err error) {
	return s.ensureNULTriggersFor(nulTriggerMigrations)
}

// ensureNULTriggersFor is the restore, over the trigger files a binary KNOWS.
//
// Production passes every file this binary ships. The parameter exists so a
// test can run the restore as an OLDER binary would, knowing fewer files, and
// check that it leaves a newer file's triggers alone (see nulTriggerPrefix).
func (s *Store) ensureNULTriggersFor(known []string) (restored bool, err error) {
	if s.dialect.Driver() != DriverSQLite {
		return false, nil
	}

	// NOTHING TO RESTORE BEFORE THE MIGRATION THAT CREATES THEM.
	//
	// This runs after every migration (to narrow the window in
	// which a rebuild has dropped the triggers), which means it also runs
	// during a FRESH install while the early migrations are still creating the
	// tables. Attempting the trigger SQL then fails on "no such table" — caught
	// immediately by the test suite when the per-migration call was added.
	//
	// The same holds per FILE (BUG-3108): a later trigger file's triggers name
	// columns that do not exist until the migrations before it have run, so
	// only the files already applied are wanted or re-executed.
	applied, err := s.nulTriggerMigrationsApplied(known)
	if err != nil {
		return false, err
	}
	if len(applied) == 0 {
		return false, nil
	}

	// name -> the exact CREATE statement the list renders, so the check can
	// compare DEFINITIONS.
	want := renderedNULTriggers(applied)

	// The SET, not the count. A database with the right NUMBER
	// of triggers but a missing one and an extra one read as healthy, and
	// CREATE TRIGGER IF NOT EXISTS would then never repair the missing one.
	//
	// Matched with GLOB rather than LIKE because LIKE's `_` is a single-
	// character wildcard, so 'pad_nul_%' also matches names this code never
	// generates — a loose pattern in a health check is a health check that can
	// be satisfied by the wrong thing.
	files := make([]string, 0, len(applied))
	for _, name := range applied {
		data, err := migrationsFS.ReadFile("migrations/" + name)
		if err != nil {
			return false, fmt.Errorf("read %s: %w", name, err)
		}
		files = append(files, string(data))
	}

	// TRANSACTION FIRST, THEN INSPECT.
	//
	// An earlier version put the CREATE statements in a transaction, which closed the
	// window between them. A later fix found the window BEFORE them: checking
	// whether triggers were missing outside the transaction let a raw writer
	// commit an invalid row between the check and the lock. The store's DSN
	// carries _txlock=immediate, so Begin takes the write lock up front and the
	// inspection below sees the state the restore will act on.
	//
	// The restore is still all-or-nothing: SQLite's DDL is transactional, so
	// there is never a moment where some tables are protected and others are
	// not.
	tx, err := s.db.Begin()
	if err != nil {
		return false, fmt.Errorf("begin trigger restore: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	have, err := nulTriggersIn(tx, known)
	if err != nil {
		return false, err
	}
	missing := false
	// An EXTRA trigger in a known namespace is unhealthy too. A stray one
	// left by a partial restore or a manual edit can ABORT legitimate writes,
	// and a check that only asks "is everything I expect present" reports that
	// database as fine. The drop-then-recreate below removes them, so detecting
	// them is all that was missing.
	for name := range have {
		if _, expected := want[name]; !expected {
			missing = true
			break
		}
	}
	for name, stmt := range want {
		// DEFINITION, not just presence. A same-name trigger
		// with a stale or no-op body satisfies CREATE TRIGGER IF NOT EXISTS
		// forever, so a name check can never repair it.
		if have[name] != stmt {
			missing = true
			break
		}
	}
	if !missing {
		return false, nil
	}

	// Drop first, so a stale DEFINITION is actually replaced rather than
	// skipped by IF NOT EXISTS.
	for name := range have {
		// QUOTED. Names come from sqlite_master, and a legal identifier that
		// matches the GLOB — one containing a hyphen, say — would otherwise
		// produce a syntax error here, failing the restoration and, because
		// migrate propagates it, STARTUP. The one place a
		// stray trigger is most likely to have an unusual name is the one
		// place this code must survive it.
		if _, derr := tx.Exec(`DROP TRIGGER IF EXISTS "` + strings.ReplaceAll(name, `"`, `""`) + `"`); derr != nil {
			return false, fmt.Errorf("drop stale NUL trigger %s: %w", name, derr)
		}
	}
	for i, data := range files {
		if err := execMulti(tx, data); err != nil {
			return false, fmt.Errorf("restore NUL triggers from %s: %w", applied[i], err)
		}
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("commit trigger restore: %w", err)
	}

	// THE RESIDUAL, stated because it is real and this unit cannot close it.
	//
	// The DROP (inside a rebuild migration's own transaction) and this recreate
	// are in DIFFERENT transactions, so a concurrent raw writer — an old binary
	// on the same file, which is the population Layer B exists for — can commit
	// a violating row in between. Restoring the triggers does not remove it.
	//
	// Running after EVERY migration narrows the window to one statement's worth
	// of time rather than the whole remaining chain, which is as far as
	// enforcement can go from here. Making an existing violating row go away is
	// S3's repair sweep, and it is needed regardless: rows written before S2
	// shipped are the same problem arriving by a different route.
	slog.Warn("NUL invariant triggers were missing and have been restored — a table rebuild most likely "+
		"dropped them; rows written while they were absent are NOT retroactively checked",
		"had", len(have), "want", len(want))
	return true, nil
}

// nulTriggersIn reads the NUL triggers present in the named files' namespaces,
// name -> stored SQL.
//
// GLOB rather than LIKE: LIKE's `_` is a single-character wildcard, so
// 'pad_nul_%' also matches names this code never generates, and a loose pattern
// in a health check is a check that can be satisfied by the wrong thing.
func nulTriggersIn(q Queryer, files []string) (map[string]string, error) {
	out := map[string]string{}
	for _, f := range files {
		if err := readNULTriggers(q, nulTriggerPrefix(f), out); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func readNULTriggers(q Queryer, prefix string, out map[string]string) error {
	rows, err := q.Query(
		`SELECT name, sql FROM sqlite_master WHERE type = 'trigger' AND name GLOB ?`, prefix+"*",
	)
	if err != nil {
		return fmt.Errorf("list NUL triggers: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var n string
		var sqlText sql.NullString
		if err := rows.Scan(&n, &sqlText); err != nil {
			return err
		}
		out[n] = normalizeTriggerSQL(sqlText.String)
	}
	return rows.Err()
}

// nulTriggerPrefix is the name prefix of one trigger file's triggers: pad_nul_
// for 084, and pad_nul<NNN>_ for a later file NNN.
//
// Separate namespaces are what keep an OLDER binary from destroying a newer
// file's triggers (BUG-3108). The restore reads its triggers by
// GLOB, treats any name in that namespace it does not expect as a stray, and
// drops it. A binary that predates 094 reads 'pad_nul_*'; had 094's triggers
// used that prefix, such a binary started with --force would drop them all.
// 'pad_nul094_x' is outside 'pad_nul_*', because the eighth character is '0',
// not '_'. migratedTriggerPrefix stays out of this family for the same reason.
func nulTriggerPrefix(file string) string {
	if file == nulTriggerMigrations[0] {
		return "pad_nul_"
	}
	num, _, _ := strings.Cut(file, "_")
	return "pad_nul" + num + "_"
}

// renderedNULTriggers returns the exact CREATE statement each trigger in the
// named trigger files should have, keyed by name.
//
// It parses the SAME rendered migration text the files are generated from, so
// there is still one definition of what a trigger is. Comparing DEFINITIONS
// rather than names is what lets the restoration replace a stale trigger — a
// same-name no-op body satisfies CREATE TRIGGER IF NOT EXISTS forever, so a
// name check can never repair one.
func renderedNULTriggers(files []string) map[string]string {
	out := map[string]string{}
	var all strings.Builder
	for _, f := range files {
		all.WriteString(renderNULTriggerMigration(f))
	}
	for _, stmt := range strings.Split(all.String(), ";\n\n") {
		stmt = strings.TrimSpace(stmt)
		i := strings.Index(stmt, "CREATE TRIGGER IF NOT EXISTS ")
		if i < 0 {
			continue
		}
		rest := stmt[i+len("CREATE TRIGGER IF NOT EXISTS "):]
		j := strings.IndexAny(rest, " \n")
		if j < 0 {
			continue
		}
		out[rest[:j]] = normalizeTriggerSQL(stmt[i:])
	}
	return out
}

// normalizeTriggerSQL makes two spellings of the same trigger comparable.
//
// SQLite stores the statement text as written, minus the trailing semicolon,
// and its whitespace survives verbatim — so the comparison collapses runs of
// whitespace rather than requiring byte equality. Collapsing is safe here
// because none of the generated triggers contain a string literal in which
// whitespace is significant beyond a single space.
func normalizeTriggerSQL(s string) string {
	// IF NOT EXISTS is dropped, because SQLite does NOT store it: the generated
	// statement says CREATE TRIGGER IF NOT EXISTS and sqlite_master holds
	// CREATE TRIGGER. Comparing the two verbatim made every trigger look
	// changed, so every startup dropped and recreated all 226 of them under an
	// immediate write lock.
	//
	// The no-op test did not catch it because it asserted the trigger COUNT was
	// unchanged, which is true of a full drop-and-recreate — the assertion was
	// on the wrong observable.
	out := strings.Join(strings.Fields(s), " ")
	return strings.Replace(out, "CREATE TRIGGER IF NOT EXISTS ", "CREATE TRIGGER ", 1)
}

// nulTriggerMigrationsApplied returns the trigger files that have run, in
// migration order.
//
// A QUERY ERROR IS AN ERROR. The first version folded it in
// with "not applied" behind a nolint:nilerr, so a migrated database with a
// transient read failure would start successfully with the invariant
// unenforced — the one outcome this whole layer exists to prevent. Only the
// schema_migrations table being ABSENT means "earlier than that migration".
func (s *Store) nulTriggerMigrationsApplied(known []string) ([]string, error) {
	var exists int
	if err := s.db.QueryRow(
		`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='schema_migrations'`,
	).Scan(&exists); err != nil {
		return nil, fmt.Errorf("check schema_migrations: %w", err)
	}
	if exists == 0 {
		return nil, nil
	}
	var out []string
	for _, name := range known {
		var applied int
		if err := s.db.QueryRow(
			`SELECT COUNT(*) FROM schema_migrations WHERE version = ?`, name,
		).Scan(&applied); err != nil {
			return nil, fmt.Errorf("check %s applied: %w", name, err)
		}
		if applied > 0 {
			out = append(out, name)
		}
	}
	return out, nil
}

// renderNULTriggerMigration is the single definition of one trigger file's
// text: its header, then the triggers of every column assigned to it.
//
// It lives in PRODUCTION code, not the generator test, because it has three
// production-relevant readers: the generator writes it, the pin test compares
// the committed file against it byte for byte, and the startup restoration
// compares the LIVE triggers against it. One definition, three
// consumers — the same shape the column list has, for the same reason.
func renderNULTriggerMigration(file string) string {
	var cols []nulColumn
	for _, c := range NULProtectedColumns() {
		if nulTriggerFileFor(c) == file {
			cols = append(cols, c)
		}
	}
	sort.Slice(cols, func(i, j int) bool {
		if cols[i].Table != cols[j].Table {
			return cols[i].Table < cols[j].Table
		}
		return cols[i].Column < cols[j].Column
	})

	var b strings.Builder
	if file == nulTriggerMigrations[0] {
		b.WriteString(nulTriggerMigrationHeader)
	} else if file < "168_" {
		b.WriteString(nulLaterTriggerMigrationHeader)
	} else {
		b.WriteString(strings.ReplaceAll(nulLaterTriggerMigrationHeader, "084's", "those of 084"))
	}
	for _, c := range cols {
		for _, ev := range []struct{ suffix, on string }{
			{"ins", "INSERT"},
			{"upd", "UPDATE OF " + c.Column},
		} {
			name := fmt.Sprintf("%s%s_%s_%s", nulTriggerPrefix(file), c.Table, c.Column, ev.suffix)
			cond := fmt.Sprintf("instr(NEW.%s, char(0)) > 0", c.Column)
			if c.Class == classJSON {
				cond += fmt.Sprintf(`
			OR (json_valid(NEW.%s) AND EXISTS (
				SELECT 1 FROM json_tree(NEW.%s)
				WHERE instr(value, char(0)) > 0 OR instr(key, char(0)) > 0
			))`, c.Column, c.Column)
			}
			fmt.Fprintf(&b, `CREATE TRIGGER IF NOT EXISTS %s
BEFORE %s ON %s
FOR EACH ROW WHEN NEW.%s IS NOT NULL AND (
			%s
)
BEGIN
	SELECT RAISE(ABORT, '%s: %s.%s must not contain a NUL');
END;

`, name, ev.on, c.Table, c.Column, cond, nulTriggerMarker, c.Table, c.Column)
		}
	}
	return b.String()
}
