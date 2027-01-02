import { uniqueBy, uniqueStrings } from '#lib/utils/unique.ts';

// ─── User & Auth ──────────────────────────────────────────────────────────────

export interface User {
	timezone?: string | null;
	// Chat display preference (TASK-4315): per user, off by default. A display
	// preference only, not access control.
	chat_enabled?: boolean;
	// Touch-device preference (TASK-4988): per user, off by default. On a
	// coarse-pointer device the item body is read-only until Edit is tapped.
	// Carried only on the caller's own /auth/me and session payloads.
	touch_edit_button?: boolean;
	item_history?: boolean;
	// Day start (TASK-4699): 24-hour "HH:MM", null when never set (read as
	// 09:00). Carried only on the caller's own /auth/me and session payloads.
	day_start?: string | null;
	// An agent's own unclaimed account (TASK-4930): present, true, only on
	// that account's session payload, with the date it ends.
	unclaimed?: boolean;
	unclaimed_expires_at?: string;
	id: string;
	email: string;
	username: string;
	name: string;
	role: string;
	avatar_url?: string;
	oauth_providers?: string[];
	totp_enabled?: boolean;
	password_set?: boolean;
	// Present only when the account has a Stripe customer (GET /auth/me);
	// the billing page gates Manage Billing on it (BUG-3898).
	stripe_customer_id?: string;
	created_at: string;
	updated_at: string;
}

export interface TOTPSetupResponse {
	secret: string;
	url: string;
}

export interface TOTPVerifyResponse {
	enabled: boolean;
	recovery_codes: string[];
}

/** What turning 2FA off is proved with: the password, where the account has
 *  one, and one other field (TASK-5619). lost_codes counts only on a server
 *  that sends no email. */
export interface TOTPDisableProof {
	password?: string;
	code?: string;
	recovery_code?: string;
	passkey?: AuthenticationResponseJSON;
	email_code?: string;
	lost_codes?: true;
}

export interface TOTPDisableResponse {
	enabled: boolean;
}

export interface UserProfileUpdate {
	timezone?: string;
	chat_enabled?: boolean;
	touch_edit_button?: boolean;
	item_history?: boolean;
	day_start?: string;
	if_unset?: boolean;
	name?: string;
	username?: string;
	current_password?: string;
	new_password?: string;
}

export interface APIToken {
	id: string;
	workspace_id: string;
	user_id?: string;
	name: string;
	prefix: string;
	scopes: string;
	expires_at?: string;
	last_used_at?: string;
	created_at: string;
}

export interface APITokenUpdate {
	name?: string;
	scopes?: string;
}

export interface StepUpStatus {
	factor: 'totp' | 'email' | 'password' | 'unavailable';
	active_until: string | null;
	/** Set only when factor is 'unavailable'; an older server omits it. */
	unavailable_reason?: 'sign_in_again' | 'no_factor';
	/** A passkey can stand in for the code; factor stays 'totp'. */
	passkey?: boolean;
}

export interface StepUpProof {
	code?: string;
	recovery_code?: string;
	password?: string;
	passkey?: AuthenticationResponseJSON;
}

// ─── Passkeys (TASK-5609) ─────────────────────────────────────────────────────

export interface Passkey {
	id: string;
	name: string;
	created_at: string;
	last_used_at: string | null;
	/** False for a passkey that belongs to another address. */
	usable: boolean;
	/** The host name the passkey belongs to. */
	rp_id: string;
}

export interface PasskeyList {
	/** Whether this server can use passkeys at all. */
	available: boolean;
	/** The one origin they work on, or ''. */
	origin: string;
	/** What adding one needs from this session first. */
	add: 'ready' | 'step_up' | 'sign_in_again' | 'totp_required';
	passkeys: Passkey[];
}

/** Options for one passkey prompt. Each answer is good for a single try. */
export type PasskeyRequest =
	| { available: false }
	| { available: true; options: PublicKeyCredentialRequestOptionsJSON };

export interface APITokenWithSecret extends APIToken {
	token: string;
}

// ─── Share Links ────────────────────────────────────────────────────────────

export interface ShareLink {
	id: string;
	token?: string;
	target_type: string;
	target_id: string;
	workspace_id: string;
	permission: string;
	created_by: string;
	has_password: boolean;
	expires_at?: string;
	max_views?: number;
	require_auth: boolean;
	view_count: number;
	unique_viewers: number;
	last_viewed_at?: string;
	created_at: string;
	url?: string;
	target_title?: string;
}

/** Presentation-only subset of CollectionSettings emitted by the public share
 *  endpoint (GET /api/v1/s/{token}). Authoring affordances (quick_actions,
 *  content_template) are deliberately omitted. */
export type PublicShareSettings = Pick<
	CollectionSettings,
	'layout' | 'default_view' | 'board_group_by' | 'list_sort_by' | 'list_group_by'
>;

/** One saved view in the public share payload (TASK-1681). Projected from
 *  models.View with internal UUIDs (id, workspace_id, collection_id) and
 *  timestamps stripped; `config` is a parsed JSON object. Powers the
 *  read-only view switcher (TASK-1682). */
export interface PublicShareView {
	name: string;
	slug: string;
	view_type: string;
	config: Record<string, unknown>;
	is_default: boolean;
	sort_order: number;
}

/** The `collection` branch of the public share payload (TASK-1678). `settings`
 *  and `schema` are parsed JSON objects, present only when the source collection
 *  defined them. `views` (TASK-1681) is always present — an empty array when the
 *  collection has no saved views (the switcher falls back to settings.default_view). */
export interface PublicShareCollection {
	name: string;
	icon?: string;
	description?: string;
	settings?: PublicShareSettings;
	schema?: CollectionSchema;
	views?: PublicShareView[];
}

/** One item in the public share payload. `fields` is still a JSON string;
 *  `content` is the item's markdown body. */
export interface PublicShareItem {
	title: string;
	ref?: string;
	fields?: string;
	content?: string;
	/** BUG-3000 marker: `content` is behind the live document (BUG-3050 U3). */
	content_state?: 'applied_pending_flush' | 'superseded_set_aside';
}

/** The shape returned by GET /api/v1/s/{token}. Auth/password gates short-circuit
 *  with `require_auth` / `require_password`; otherwise `type` discriminates the
 *  item vs collection payload. */
export interface SharePayload {
	type?: 'item' | 'collection';
	require_auth?: boolean;
	require_password?: boolean;
	permission?: string;
	share_link?: { target_type: string };
	item?: {
		title: string;
		content?: string;
		fields?: string;
		ref?: string;
		item_ref?: string;
		collection_name?: string;
		collection_icon?: string;
		/** BUG-3000 marker: `content` is behind the live document (BUG-3050 U3). */
		content_state?: 'applied_pending_flush' | 'superseded_set_aside';
	};
	/** Single-item shares only (TASK-2248 U3): defs for the fields the item
	 *  shows, in schema order. Deliberately NOT the schema: key, label, type,
	 *  and terminal_options holding at most the item's own current value. */
	field_defs?: Pick<FieldDef, 'key' | 'label' | 'type' | 'terminal_options'>[];
	collection?: PublicShareCollection;
	items?: PublicShareItem[];
	// Renderable image-attachment refs embedded in the shared content
	// (BUG-2389 2b / TASK-2637). Keyed by attachment UUID; presence = the
	// server minted a ref (anchored image with a served variant). `sig` is
	// the signed "exp=..&sig=.." fragment a protected link's asset URL must
	// carry — absent for plain links. Omitted entirely when nothing is
	// renderable.
	attachment_refs?: Record<string, ShareAttachmentRef>;
}

export interface ShareAttachmentRef {
	sig?: string;
	mime_type: string;
	filename: string;
	width?: number | null;
	height?: number | null;
}

// ─── Grants ──────────────────────────────────────────────────────────────────

export interface CollectionGrant {
	id: string;
	collection_id: string;
	workspace_id: string;
	user_id: string;
	permission: string;
	granted_by: string;
	created_at: string;
	user_name?: string;
	user_email?: string;
	user_username?: string;
}

export interface ItemGrant {
	id: string;
	item_id: string;
	workspace_id: string;
	user_id: string;
	permission: string;
	granted_by: string;
	created_at: string;
	user_name?: string;
	user_email?: string;
	user_username?: string;
}

// ─── Workspace Membership (current user) ─────────────────────────────────────

/**
 * The current user's effective workspace context, returned by
 * `GET /api/v1/workspaces/{ws}/me`. Used by the workspace store's permission
 * helpers (canEditWorkspace / canEditCollection / canEditItem etc.) to decide
 * which UI affordances to render.
 *
 * The shape mirrors the server's permission cascade:
 * - role: owner / editor / viewer / guest (an admin under an open support
 *   access grant receives "viewer"; legacy workspace-scoped tokens normalize
 *   to "editor")
 * - collection_access: "all" means no per-collection filter; "specific" means
 *   visibility is gated by visible_collection_ids
 * - visible_collection_ids: nav-visibility list when collection_access is
 *   "specific"; empty when "all". Includes system collections, direct
 *   collection grants, and collections containing item-granted items
 *   (so the collection appears in the sidebar). NOT a sufficient signal
 *   for per-item access — see full_access_collection_ids.
 * - full_access_collection_ids: strict per-item access list when
 *   collection_access is "specific"; empty when "all". Includes only
 *   collections where every item is accessible (member_collection_access
 *   + system collections + direct collection grants). Item-grant
 *   collections are intentionally excluded — having an item grant in
 *   collection X does NOT confer access to siblings in X.
 * - collection_grants / item_grants: direct overrides that beat membership
 *   role per the server's ResolveUserPermission cascade.
 * - support_view: present only when the caller is viewing the workspace under
 *   an open support access grant.
 * - support_access: present only for a workspace owner on a browser cookie
 *   session when a support access grant is currently open and unexpired.
 */
export interface WorkspaceSupportGrantWindow {
	expires_at: string;
}

export interface WorkspaceMembership {
	role: 'owner' | 'editor' | 'viewer' | 'guest';
	collection_access: 'all' | 'specific';
	visible_collection_ids: string[];
	full_access_collection_ids: string[];
	collection_grants: CollectionGrant[];
	item_grants: ItemGrant[];
	support_view?: WorkspaceSupportGrantWindow;
	support_access?: WorkspaceSupportGrantWindow;
}

export type SupportAccessDuration = '1h' | '24h' | '3d' | '7d';

export interface SupportAccessCreateInput {
	duration?: SupportAccessDuration;
	note?: string;
}

export interface SupportAccessUse {
	admin_name: string;
	kind: 'list' | 'item' | 'search' | 'attachment';
	item_ref: string;
	at: string;
}

export interface SupportAccessGrant {
	id: string;
	note: string;
	granted_by_name: string;
	created_at: string;
	expires_at: string;
	ended_at: string | null;
	end_reason: 'revoked' | 'expired' | null;
	ended_by_name: string;
	use_count: number;
	uses: SupportAccessUse[];
}

export interface SupportAccessWorkspaceResponse {
	open: SupportAccessGrant | null;
	history: SupportAccessGrant[];
}

export interface AdminOpenSupportGrant {
	id: string;
	workspace_id: string;
	workspace_name: string;
	workspace_slug: string;
	owner_username: string;
	granted_by_name: string;
	note: string;
	created_at: string;
	expires_at: string;
}

export interface AdminOpenSupportGrantsResponse {
	grants: AdminOpenSupportGrant[];
}

export type LegalNoticeDocument = 'privacy' | 'terms' | 'dpa' | 'subprocessors';

export interface LegalNotice {
	version: string;
	documents: LegalNoticeDocument[];
	summary: string;
	effective_date: string;
	privacy_url: string;
	terms_url: string;
	privacy_previous_url?: string;
	terms_previous_url?: string;
	dpa_url?: string;
	subprocessors_url?: string;
}

export interface LegalNoticeResponse {
	notice: LegalNotice | null;
}

export interface AdminLegalNotice extends LegalNotice {
	published_at: string;
}

export interface AdminLegalNoticeResponse {
	notice: AdminLegalNotice | null;
}

export interface LegalNoticeSeen {
	version: string;
	seen_at: string;
}

export interface AdminUserWorkspaceDetail {
	workspace_id: string;
	workspace_name: string;
	workspace_slug: string;
	owner_username: string;
	can_open: boolean;
	role: string;
	joined_at: string;
	collections_count: number;
	items_open: number;
	items_total: number;
	members_count: number;
	storage_bytes: number;
	last_activity_at?: string;
}

export interface AdminUserDetail {
	user: {
		id: string;
		email: string;
		username: string;
		name: string;
		role: string;
		plan: string;
		plan_expires_at: string | null;
		plan_expired: boolean;
		plan_source: string;
		plan_overrides: string | null;
		totp_enabled: boolean;
		disabled_at: string | null;
		last_active_at: string | null;
		last_write_at: string | null;
		created_at: string;
		updated_at: string;
	};
	workspaces: AdminUserWorkspaceDetail[];
	legal_notices: LegalNoticeSeen[];
}

// ─── Workspace ────────────────────────────────────────────────────────────────

// ClaimCodeResponse is the wire shape returned by
// GET /api/v1/workspaces/{slug}/claim-code (PLAN-1519 / TASK-1525 /
// IDEA-1517 §4). Two mutually-exclusive states:
//
//   - suppressed=false → `code` is set; the modal renders the digits
//     + the locked prompt block and lets the user copy either.
//   - suppressed=true  → `code` is omitted; the modal renders the
//     "your agent can already see this workspace — Connected apps"
//     hint instead. `suppression_grant_name` is the name of the
//     covering connection if available (may be empty).
//
// `has_any_connection` (present only when suppressed=false) tells the
// modal whether the user has ANY active OAuth connection at all. A
// claim code is inert without one — nothing can redeem it — so when
// this is false the modal steers the user to set up an agent (MCP tab)
// first instead of rendering a dead code. When true, the user has a
// connection that merely doesn't reach this workspace (a scoped grant),
// which is exactly what the code is for.
//
// `expires_at` is the END of the CURRENT 5-minute bucket in RFC3339;
// verification still accepts the previous bucket for ~5 additional
// minutes (sliding 5–10 min lifetime). UI drives a countdown from
// here.
export interface ClaimCodeResponse {
	workspace: string;
	code?: string;
	expires_at: string;
	suppressed: boolean;
	suppression_grant_name?: string;
	has_any_connection?: boolean;
}

// ImportArtifactResult is the wire shape returned by
// POST /workspaces/{ws}/import-artifact — the new item's ref + slug plus
// any non-fatal warnings (coerced fields, renamed slug, forced-draft) the
// server surfaced while importing the Markdown+frontmatter artifact.
export interface ImportArtifactResult {
	ref: string;
	slug: string;
	warnings: string[];
}

/** What a bundle import carried next to what the new workspace holds
 *  (TASK-3612). Sent on the bundle import's 201 as `import_summary`. */
export interface ImportCounts {
	collections: number;
	items: number;
	comments: number;
	attachments: number;
}

export interface ImportSummary {
	in_bundle: ImportCounts;
	imported: ImportCounts;
}

/** One unique value an import dropped because another item already held it
 *  (BUG-3825). Sent on the import's 201 as `dropped_unique_values`. Mirrors
 *  `models.ImportUniqueDrop`. */
export interface ImportUniqueDrop {
	/** The imported item that lost the value. */
	item: string;
	key: string;
	value: string;
	/** The item that holds it. */
	holder: string;
}

export interface Workspace {
	id: string;
	name: string;
	slug: string;
	owner_id?: string;
	owner_username?: string;
	is_guest?: boolean;
	description: string;
	settings: string;
	sort_order: number;
	context?: WorkspaceContext;
	created_at: string;
	updated_at: string;
	// `deleted_at` marks a soft-deleted workspace. Present (non-null) only
	// on soft-deleted rows — e.g. entries from GET /workspaces/deleted; the
	// normal switcher list omits it.
	deleted_at?: string | null;
	// Present only on a workspace a bundle import created and KEPT after an
	// error partway through (TASK-896). `note` is sent to owners and admins
	// only, and only by GET /workspaces/{slug}; the list carries the status.
	import_status?: WorkspaceImportStatus;
}

export interface WorkspaceImportStatus {
	status: 'partial';
	note?: string;
}

// DeletedWorkspace is one entry from GET /api/v1/workspaces/deleted — a
// soft-deleted workspace still inside the restore window, plus the
// purge-window fields (derived server-side from the shared purge
// retention constant) the UI renders as "N days left" before permanent
// deletion. (Web api.workspaces methods land in TASK-1971.)
export interface DeletedWorkspace extends Workspace {
	// When the retention sweeper will hard-delete the workspace
	// (deleted_at + purge retention), RFC3339.
	purge_at: string;
	// Whole days remaining until purge_at, rounded up and clamped at 0.
	days_left: number;
}

// A pending invitation addressed to the caller's verified email
// (PLAN-3002 U4b / TASK-3277). Mirrors store.MyInvitation. It carries no join
// code: it is accepted by id through api.members.acceptMyInvitation.
export interface MyInvitation {
	id: string;
	role: string;
	workspace_slug: string;
	workspace_name: string;
	workspace_owner_username: string;
	invited_by_name: string;
	created_at: string;
	expires_at?: string;
}

export interface MyInvitationsResponse {
	invitations: MyInvitation[];
	// False when the caller's email is unverified, which lists nothing.
	email_verified: boolean;
}

// The success body of both invitation accept routes.
// What every accept names about the workspace joined: both accept doors and
// a signup with an invitation code (BUG-3284). Mirrors the server's
// invitationAcceptedFields.
export interface InvitationAcceptedFields {
	workspace_id: string;
	role: string;
	workspace_slug?: string;
	owner_username?: string;
}

export interface InvitationAccepted extends InvitationAcceptedFields {
	accepted: boolean;
}

export type AgendaWorkspaceSelection = { kind: 'group'; id: string } | { kind: 'workspace'; id: string };

export interface WorkspaceGroup {
	id: string;
	name: string;
	kind: 'all' | 'mine' | 'named';
	workspace_ids: string[];
	created_at?: string;
	updated_at?: string;
}

export interface WorkspaceGroupsResponse {
	groups: WorkspaceGroup[];
}

export interface SecurityEvent {
	id: string;
	action: string;
	created_at: string;
	actor_kind: 'self' | 'admin' | 'workspace_owner' | 'system';
	details: Record<string, unknown>;
	ip_address?: string;
	user_agent?: string;
}

export interface SecurityLogPage {
	events: SecurityEvent[];
	next_before: string | null;
	next_before_id: string | null;
}

export type CalendarFeedLayer = 'mine' | 'agent';

export interface CalendarFeed {
	id: string;
	layer: CalendarFeedLayer;
	workspace_ids: string[];
	name: string;
	created_at: string;
	last_used_at: string | null;
}

export interface CalendarFeedCreateResponse {
	feed: CalendarFeed;
	token: string;
	url?: string;
}

// One workspace in the caller's open set: a tab in the workspace tab bar
// (PLAN-3002 U1 / TASK-3256). Mirrors models.WorkspaceTab. The whole set is
// server-side, so it is the same on every device.
export interface WorkspaceTab {
	slug: string;
	name: string;
	owner_username: string;
	// A workspace reached through grants only (PLAN-3002 Q10).
	is_guest: boolean;
	position: number;
	// Opened by a landing and not kept yet. At most one per user.
	ephemeral: boolean;
	// The in-workspace path the tab returns to; absent when none is stored.
	last_route?: string;
	created_at: string;
	updated_at: string;
}

export interface WorkspaceTabsResponse {
	tabs: WorkspaceTab[];
	// Orders list answers (BUG-3285): a higher one was processed later, and
	// equal ones hold the same rows. See tabs.svelte.ts.
	revision: number;
}

// One recently viewed item (TASK-5110), from GET/POST /me/recent-items. Titles
// and labels are read when the list is, so a rename shows.
export interface RecentItemRow {
	item_id: string;
	ref: string;
	title: string;
	collection_slug: string;
	collection_name: string;
	icon: string;
	// Absent for an item without one, and from an older server.
	status?: string;
	workspace: { slug: string; name: string; owner_username: string };
	// How long ago the item was viewed. An age, not a time, so a wrong device
	// clock does not matter.
	age_ms: number;
}

export interface RecentItemsResponse {
	// Newest first; never null.
	items: RecentItemRow[];
}

export interface RecentItemView {
	item_id: string;
	age_ms: number;
}

export interface WorkspaceRepository {
	name?: string;
	role?: string;
	path?: string;
	repo?: string;
}

export interface WorkspacePaths {
	root?: string;
	docs_repo?: string;
	web?: string;
	server?: string;
	skills?: string;
	config?: string;
	install_root?: string;
}

export interface WorkspaceCommands {
	setup?: string;
	build?: string;
	test?: string;
	lint?: string;
	format?: string;
	dev?: string;
	start?: string;
	web?: string;
}

export interface WorkspaceStack {
	languages?: string[];
	frameworks?: string[];
	package_managers?: string[];
}

export interface WorkspaceDeployment {
	mode?: string;
	base_url?: string;
	host?: string;
}

export interface WorkspaceContext {
	repositories?: WorkspaceRepository[];
	paths?: WorkspacePaths;
	commands?: WorkspaceCommands;
	stack?: WorkspaceStack;
	deployment?: WorkspaceDeployment;
	assumptions?: string[];
}

export interface WorkspaceCreate {
	name: string;
	description?: string;
	template?: string;
	context?: WorkspaceContext;
}

export interface WorkspaceUpdate {
	name?: string;
	description?: string;
	settings?: string;
	context?: WorkspaceContext;
	// Removes the partial-import marker (TASK-896). Owner-only, like every
	// workspace PATCH.
	clear_import_status?: boolean;
}

export interface WorkspaceTemplate {
	name: string;
	category?: string;
	description: string;
	icon?: string;
	collections: string[];
}

// ─── Collections ─────────────────────────────────────────────────────────────

export interface FieldDef {
	key: string;
	label: string;
	type: 'text' | 'number' | 'select' | 'multi_select' | 'date' | 'checkbox' | 'url' | 'relation' | 'multi_relation' | 'json';
	options?: string[];
	terminal_options?: string[];
	/** Subset of terminal_options that closes WITHOUT delivering; excluded from changelog/standup/report throughput (BUG-2347). */
	abandoned_options?: string[];
	/**
	 * Options that mean "waiting on a person" (TASK-4643). Each must be one of
	 * `options` and none terminal. Per-option, unlike the collection-level
	 * `settings.awaits_human`. Only the done field's declaration is read.
	 */
	awaits_human_options?: string[];
	default?: any;
	required?: boolean;
	computed?: boolean;
	collection?: string;
	suffix?: string;
	/** Optional ECMAScript-style regex applied to text values. Empty = no pattern check. */
	pattern?: string;
	/** "workspace_collection" enforces uniqueness within a collection (non-empty values only). */
	unique_scope?: string;
}

export interface CollectionSchema {
	fields: FieldDef[];
}

export interface QuickAction {
	label: string;
	prompt: string;
	scope: 'item' | 'collection';
	icon?: string;
}

export interface CollectionSettings {
	layout: 'fields-primary' | 'content-primary' | 'balanced';
	default_view: 'list' | 'board' | 'table' | 'calendar';
	board_group_by?: string;
	list_sort_by?: string;
	list_group_by?: string;
	quick_actions?: QuickAction[];
	content_template?: string;
	/**
	 * false: the collection holds REFERENCE material (PLAN-3535). Absent means work.
	 * Read it through collectionTracksWork, never directly.
	 */
	tracks_work?: boolean;
	/**
	 * true: the collection's items are asks of a person (IDEA-3906), routed to
	 * their assignee's needs-you list. Absent means false. Read it through
	 * collectionAwaitsHuman.
	 */
	awaits_human?: boolean;
	/**
	 * Where newly created parentless items land in manual order ('top' or 'bottom').
	 * Absent means 'top'. Read it through collectionNewItems, never directly.
	 */
	new_items?: 'top' | 'bottom';
}

export interface Collection {
	id: string;
	workspace_id: string;
	name: string;
	slug: string;
	icon: string;
	description: string;
	schema: string;
	settings: string;
	/**
	 * Kernel-trait declarations (SPEC-5), as a JSON string like `schema` and
	 * `settings`. Parse with `parseTraits`. Optional because archives and
	 * fixtures predating TASK-2657 don't carry it.
	 */
	traits?: string;
	sort_order: number;
	is_default: boolean;
	is_system: boolean;
	created_at: string;
	updated_at: string;
	item_count?: number;
	active_item_count?: number;
	prefix: string;
}

/** One bootstrap_include declaration — see SPEC-5 §Collection traits. */
export interface BootstrapInclude {
	mode: 'bodies' | 'metadata';
	filter?: Record<string, string>;
	key: string;
}

export interface CollectionTraits {
	bootstrap_include?: BootstrapInclude[];
	invocation_field?: string;
	artifact_kind?: { kind: string };
}

/**
 * Parse a collection's traits blob. Returns an empty object for absent,
 * empty, or malformed values — a collection that declares nothing is the
 * common case, not an error worth surfacing in the UI.
 */
export function parseTraits(collection: Pick<Collection, 'traits'>): CollectionTraits {
	if (!collection.traits) return {};
	try {
		const parsed = JSON.parse(collection.traits);
		return parsed && typeof parsed === 'object' ? (parsed as CollectionTraits) : {};
	} catch {
		return {};
	}
}

/**
 * True when a collection's items are loaded into an agent's boot context —
 * i.e. it declares at least one bootstrap_include (SPEC-5).
 *
 * This is what the sidebar and the editor's collection pickers group under
 * "Agent" instead of listing beside ordinary work collections. It replaced a
 * hardcoded `['conventions', 'playbooks']` array repeated at five call sites,
 * which mis-grouped any workspace that renamed either collection and could
 * never recognise a third agent-facing collection. TASK-2657.
 */
export function isAgentCollection(collection: Pick<Collection, 'traits'>): boolean {
	const traits = parseTraits(collection);
	return (traits.bootstrap_include?.length ?? 0) > 0;
}

export interface CollectionCreate {
	name: string;
	slug?: string;
	prefix?: string;
	icon?: string;
	description?: string;
	schema?: string;
	settings?: string;
}

export interface FieldMigration {
	field: string;
	rename_options?: Record<string, string>;
}

export interface CollectionUpdate {
	name?: string;
	prefix?: string;
	icon?: string;
	description?: string;
	schema?: string;
	settings?: string;
	sort_order?: number;
	migrations?: FieldMigration[];
	// Optimistic-concurrency token (BUG-2265). Round-trip the `updated_at`
	// you last read; the server re-reads under a write lock and rejects a
	// stale write with a 409 `update_conflict`. Omit for last-write-wins.
	expected_updated_at?: string;
}

// ─── Agent Roles ─────────────────────────────────────────────────────────────

export interface AgentRole {
	id: string;
	workspace_id: string;
	slug: string;
	name: string;
	description: string;
	icon: string;
	tools: string;
	sort_order: number;
	created_at: string;
	updated_at: string;
	/** Present only when the lane is parked (mode top or line). */
	park?: AgentRolePark;
	item_count?: number;
}

/** A role lane's park line, as GET agent-roles projects it. */
export interface AgentRolePark {
	mode: 'top' | 'line';
	/** The line's position in role_sort_order space; null in mode top. */
	sort_order: number | null;
	set_at: string | null;
	set_by: string | null;
	park_seq: number;
}

/** `live` is self-scoped: busy, idle or offline only for the caller's own lease. */
export type RoleQueueLive = 'busy' | 'idle' | 'offline' | 'unknown';

export interface RoleQueueLease {
	holder: string;
	expires_at: string;
}

/** A lane item that is leased or active: not in the queue. */
export interface RoleQueueNowItem {
	ref: string;
	/** The item's collection slug. */
	collection: string;
	title: string;
	status: string;
	since: string;
	lease: RoleQueueLease | null;
	live: RoleQueueLive;
}

/** One queued item, in canonical lane order. */
export interface RoleQueueItem {
	/** Item UUID; the reorder endpoint's item_id. */
	id: string;
	ref: string;
	/** The item's collection slug. */
	collection: string;
	title: string;
	status: string;
	priority: string;
	role_sort_order: number;
	blocked: boolean;
	ready: boolean;
	can_edit: boolean;
}

/** The park line relative to the caller's visible queue; omitted when unparked. */
export interface RoleQueuePark {
	mode: 'top' | 'line';
	/** The line position P in mode line; null in mode top. */
	sort_order: number | null;
	/** Index of the first parked visible queue item; null when none is parked. */
	index: number | null;
	first_parked_ref: string | null;
	set_by: string | null;
	set_at: string | null;
	park_seq: number;
}

/** GET /workspaces/{ws}/agent-roles/{role}/queue, and each lane of GET /me/agents. */
export interface RoleQueueResponse {
	/** Workspace slug. */
	workspace: string;
	/** The workspace owner's username, the first segment of item page paths. */
	owner_username: string;
	role: { slug: string; name: string; icon: string };
	can_reorder: boolean;
	can_park: boolean;
	now: RoleQueueNowItem[];
	queue: RoleQueueItem[];
	park?: RoleQueuePark;
	queue_total: number;
	parked_total: number;
	queue_more: boolean;
}

export interface MeAgentFinished {
	workspace: string;
	/** The workspace owner's username. */
	owner_username: string;
	ref: string;
	/** The item's collection slug. */
	collection: string;
	title: string;
	value: string;
	completed_at: string;
}

export interface MeAgentSummary {
	now_count: number;
	queue_total: number;
	parked: 'none' | 'some' | 'all';
}

export interface MeAgent {
	slug: string;
	name: string;
	icon: string;
	lanes: RoleQueueResponse[];
	finished: MeAgentFinished[];
	summary: MeAgentSummary;
}

/** GET /me/agents. */
export interface MeAgentsResponse {
	agents: MeAgent[];
	degraded: string[];
}

/** PUT .../agent-roles/{role}/park: exactly one of at, before or after. */
export type RoleParkRequest = ({ at: 'top' } | { before: string } | { after: string }) & { expected_park_seq?: number };

export interface RoleParkDetail {
	mode: 'top' | 'line';
	sort_order: number | null;
	first_parked_ref: string | null;
	set_by: string | null;
	set_at: string | null;
	park_seq: number;
}

export interface AgentRoleCreate {
	name: string;
	slug?: string;
	description?: string;
	icon?: string;
	tools?: string;
}

export interface AgentRoleUpdate {
	name?: string;
	slug?: string;
	description?: string;
	icon?: string;
	tools?: string;
	sort_order?: number;
}

export interface RoleBoardLane {
	role: AgentRole | null;
	items: Item[];
	assigned_users: string[];
}

// ─── Items ───────────────────────────────────────────────────────────────────

export interface ItemRelationRef {
	id: string;
	slug?: string;
	ref?: string;
	title: string;
	collection_slug?: string;
	status?: string;
}

export interface ItemDerivedClosure {
	is_closed: boolean;
	kind: string;
	summary: string;
	related_items?: ItemRelationRef[];
}

export interface ItemPullRequestMetadata {
	number: number;
	url: string;
	title: string;
	state: string;
	updated_at?: string;
}

export interface ItemCodeContext {
	provider: string;
	repo?: string;
	branch?: string;
	pull_request?: ItemPullRequestMetadata;
}

export interface ItemConventionMetadata {
	category?: string;
	trigger?: string;
	surfaces?: string[];
	enforcement?: string;
	commands?: string[];
}

export interface ItemImplementationNote {
	id?: string;
	summary: string;
	details?: string;
	created_at?: string;
	created_by?: string;
}

export interface ItemDecisionLogEntry {
	id?: string;
	decision: string;
	rationale?: string;
	created_at?: string;
	created_by?: string;
}

/**
 * A distinct tag used within a workspace and the number of items carrying it.
 * Returned by `GET /workspaces/{ws}/tags` (api.tags.list), ordered by count
 * desc then tag asc.
 */
export interface TagCount {
	tag: string;
	count: number;
}

/**
 * One destination an archived item was moved to (PLAN-2357 / TASK-2359).
 *
 * Displayable by construction — slugs and refs, never UUIDs — so a banner can
 * link to the destination without a second request.
 *
 * The list is ACL-filtered per destination and newest-first, but it carries no
 * "current" marker and cannot promise its head is the most recent move: such a
 * marker would announce that a newer destination exists and is being withheld.
 * Word any UI as provenance ("this item was moved; copies exist at …"), not as
 * a current location.
 */
export interface ItemMovedTo {
	workspace_slug: string;
	workspace_name?: string;
	/** Completes the /{username}/{workspace}/… route; may be absent. */
	workspace_owner_username?: string;
	collection_slug?: string;
	/** Issue ID, e.g. "TASK-14". */
	ref?: string;
	item_slug: string;
	title: string;
	/** RFC3339 UTC timestamp of the move. */
	moved_at?: string;
}

// ItemLease is a live execution lease on an item (#1221). holder is a
// freeform identity string (defaults server-side to the authenticated
// user); the lease is live iff expires_at is in the future, and the server
// never returns an expired one.
export interface ItemLease {
	// Display label (the agent name). Show this in lists and badges.
	holder: string;
	// SHORT worker id ("wk_3f2a", TASK-3613), absent for a name-only lease:
	// for item detail and hover only. The full id is never sent on a read.
	worker?: string;
	acquired_at: string;
	expires_at: string;
}

// One stored typed-decision answer (TASK-3117 / TASK-3118), from
// GET /items/{ref}/decisions. `answer` is kind-shaped — a Noul carries
// `noul` (a probability) and nothing else. `current` is true only when the
// answer was computed from the item's present state, for the question as
// registered now.
export interface ItemDecision {
	id: string;
	item_id: string;
	question_set: string;
	question_key: string;
	kind: 'choice' | 'score' | 'noul' | string;
	answer: { type: string; noul?: number; choice?: string; score?: number };
	confidence: number | null;
	provider: string;
	model: string;
	evaluated_at: string;
	current: boolean;
}

export interface ItemDecisionsResponse {
	ref: string;
	decisions: ItemDecision[];
}

// Advisory hint on a verdict (TASK-3617): a linked PR merged after the
// verdict's code revision was recorded. It never changes `state`.
// Mirrors internal/models/verification.go VerificationStaleHint.
export interface VerificationStaleHint {
	via: string;
	merged_sha: string;
	merged_at?: string;
}

// One stored verdict on one acceptance criterion, from
// GET /items/{ref}/verifications. Mirrors internal/models/verification.go
// ItemVerification; `state` and `possibly_stale` are computed at read time.
export interface ItemVerification {
	id: string;
	item_id: string;
	criterion: string;
	criterion_hash: string;
	spec_seq: number;
	code_revision?: string;
	verdict: 'pass' | 'fail' | 'cant_tell';
	evidence?: string;
	evidence_url?: string;
	via?: string;
	run_id: string;
	created_by?: string;
	agent_name?: string;
	created_at: string;
	state: 'current' | 'superseded' | 'criterion_changed' | 'criterion_removed';
	possibly_stale?: VerificationStaleHint;
}

// GET /items/{ref}/verifications (latest per criterion, in body order):
// `criteria` is the body's criterion ids (internal/server/handlers_verifications.go).
export interface ItemVerificationsResponse {
	ref: string;
	criteria: string[];
	verifications: ItemVerification[];
}

export interface Item {
	id: string;
	workspace_id: string;
	collection_id: string;
	title: string;
	slug: string;
	content: string;
	/**
	 * Set when `content` above is known to be BEHIND the item's live
	 * collaborative document (BUG-3000) — absent whenever the row is current,
	 * which is the common case. Takes the same values as a write response's
	 * `warnings.content_outcome`, so a caller has one story about where content
	 * is whether it learned from a write or a read.
	 *
	 * The web editor rarely needs it: an open tab reads the Y.Doc, not this
	 * field. It matters for surfaces that render `content` straight from the
	 * API without joining the room.
	 */
	content_state?: 'applied_pending_flush' | 'superseded_set_aside';
	fields: string;
	tags: string;
	pinned: boolean;
	sort_order: number;
	parent_id?: string;
	assigned_user_id?: string | null;
	agent_role_id?: string | null;
	assigned_user_name?: string;
	assigned_user_email?: string;
	agent_role_name?: string;
	agent_role_slug?: string;
	agent_role_icon?: string;
	role_sort_order?: number;
	created_by: string;
	last_modified_by: string;
	source: string;
	created_at: string;
	updated_at: string;
	// `deleted_at` marks soft-deleted ("archived") items. Server `Item.DeletedAt`
	// uses `omitempty` so this is undefined for live rows and a UTC string for
	// archived ones. The local-first read model (PLAN-1343) keeps archived
	// rows alongside live rows; consumers gate on this field at render time.
	deleted_at?: string | null;
	collection_slug?: string;
	collection_name?: string;
	collection_icon?: string;
	collection_prefix?: string;
	item_number?: number;
	// `seq` is the workspace-scoped monotonic mutation cursor (PLAN-1343 /
	// DOC-1342 decision #1). Stamped server-side on every create / update /
	// soft-delete / restore. Clients track the max `seq` they have seen
	// and request `?since=<seq>` deltas to resume. Optional because old
	// snapshots may predate the column; new responses always populate it.
	seq?: number;
	parent_link_id?: string;
	parent_ref?: string;
	parent_title?: string;
	parent_slug?: string;
	parent_collection_slug?: string;
	has_children?: boolean;
	// Structural local-first projection. Unrestricted index/delta responses
	// always include it; restricted callers omit it entirely.
	is_unparented?: boolean;
	// Destination(s) an ARCHIVED item was moved to by a cross-workspace move
	// (PLAN-2357 / TASK-2359). Present ONLY on the single-item GET response,
	// and only for destinations the caller was independently authorized to
	// read — the server omits the key entirely otherwise, so `undefined`
	// means "nothing to show", never "there is one you may not see". Do not
	// render a distinction between the two; there isn't one.
	moved_to?: ItemMovedTo[];
	// Live execution lease (#1221): who is actively executing this item right
	// now, distinct from assigned_user_id's longer-term ownership. Present on
	// the single-item GET and on list responses; the server omits the key for
	// unclaimed items AND for expired leases (expiry is absence — there is no
	// reaper), so `undefined` always means "no one holds this right now".
	lease?: ItemLease;
	derived_closure?: ItemDerivedClosure;
	code_context?: ItemCodeContext;
	convention?: ItemConventionMetadata;
	implementation_notes?: ItemImplementationNote[];
	decision_log?: ItemDecisionLogEntry[];
	/**
	 * Advisory notes about a write that SUCCEEDED. Present on create and
	 * update responses only — never on a read, and never stored — so
	 * `undefined` is the normal case and says nothing went unreported.
	 *
	 * The Go side has carried this since BUG-2850 and has gained members
	 * since (TASK-2878, BUG-2995); nothing here mirrored it at first, so typed
	 * code could not reach a warning the server was already sending. Keep this interface in step with `models.ItemWriteWarnings`
	 * — the members are listed there, and a count in this sentence would go
	 * stale on the next addition.
	 */
	warnings?: ItemWriteWarnings;
	/**
	 * The installed app that created this item (not its last app writer) (SPEC-6 U9c, TASK-3413): its install id
	 * and name (the app's bot name, else its origin; kept after uninstall).
	 * Absent for anything a person or an agent wrote.
	 */
	via_app?: string;
	via_app_name?: string;
}

/**
 * Mirrors `models.ItemWriteWarnings`. Every member is optional because the Go
 * struct marks each `omitempty`: an absent key means "nothing to report for
 * this kind", not "unknown".
 */
/**
 * One carried value dropped for colliding on a destination unique field
 * (BUG-2367). `holder` is the ref of the item holding the value, present only
 * when the caller may see that item; `message` is the sentence every surface
 * prints.
 */
export interface NotUniqueDrop {
	key: string;
	value: string;
	holder?: string;
	message: string;
}

export interface ItemWriteWarnings {
	/** Field keys stored in the blob that the collection's schema does not declare (BUG-2850). */
	undeclared_fields?: string[];
	/** Keys the write DISCARDED — a relation whose referent did not resolve, a value the destination schema has no home for (TASK-2878). */
	dropped_fields?: string[];
	/**
	 * Keys KEPT with a value that does not resolve to a live item. Import only:
	 * an import must carry junk relation values rather than refuse them, or no
	 * artifact written before referent validation could be imported. Distinct
	 * from `dropped_fields` — the value survives — and from `undeclared_fields`,
	 * which is about the key rather than what it points at.
	 */
	unresolved_relations?: string[];
	/**
	 * Select options this create ADDED to its collection's schema, keyed by
	 * field (BUG-3446): a library trigger or scope a `blank` workspace's
	 * Conventions or Playbooks collection did not list yet. Only words the
	 * library itself uses are ever added; anything else is refused.
	 */
	options_added?: Record<string, string[]>;
	/**
	 * Carried values a move or copy dropped because the destination declares
	 * the field unique and another item already holds the value (BUG-2367).
	 * Their keys are also in `dropped_fields`; `message` is the sentence to show.
	 */
	not_unique?: NotUniqueDrop[];
	/**
	 * Where a content write ended up, in the same vocabulary the
	 * `content_not_applied` error uses. On a 200 it takes exactly one value,
	 * `"applied_pending_flush"`: the content went to the collaborative document
	 * rather than to `items.content` — the row is updated only by a later
	 * collab-snapshot flush, usually from the tab that applied it — so this
	 * response's `content` is the markdown as SENT rather than as stored
	 * (BUG-2995). It describes the WRITE, not the row's state when you read it:
	 * a concurrent flush may already have updated the row.
	 *
	 * A caller comparing this response's `content` to a later read needs it: the
	 * two can still differ after the row is updated, because the markdown makes
	 * a round trip through the editor on its way there — setext headings, bullet
	 * markers, emphasis characters, list renumbering and blank-line runs
	 * normalise, while already-canonical markdown survives unchanged (see
	 * `lib/collab/bug2995Roundtrip.svelte.test.ts`). Nothing guarantees the
	 * stored copy is ever updated (BUG-3000), so this carries no duration.
	 */
	content_outcome?: 'applied_pending_flush';
	/** BUG-3133: unflushed edit rows a direct content write deleted. */
	pruned_pending_edits?: number;
	/**
	 * After this write the item is an open ask that reaches no person: it has
	 * an agent role, no eligible assigned person and no open @mention of an
	 * eligible person, so nobody sees it in Needs you. Advisory; the write was
	 * stored.
	 */
	unrouted_ask?: boolean;
	/**
	 * RFC3339 instant of an unfired reminder paused when this write closed its
	 * item. It will not fire unless the item is reopened.
	 */
	reminder_paused?: string;
	/**
	 * The update was stored, but its comment write returned an error, so the
	 * comment may or may not exist (BUG-5523). Check the item's comments and,
	 * if it is absent, add only the comment again.
	 */
	comment_unconfirmed?: boolean;
}

// ─── Items index (skinny projection) ─────────────────────────────────────────
// `ItemIndexRow` is the row shape returned by `GET /workspaces/{ws}/items-index`
// (TASK-1344): every column on `Item` EXCEPT the rich-text `content` body, so
// the local-first read model (PLAN-1343) can hydrate a workspace-wide index
// without paying the body cost on bootstrap.
//
// Derived from `Item` via `Omit<…>` so adding a new column to `Item`
// automatically flows into the index row without a second edit.
//
// `moved_to` is omitted alongside `content` for a different reason: it is not
// a column at all but a per-caller, ACL-gated block the server populates on
// the single-item GET and nowhere else (PLAN-2357 / TASK-2359). Leaving it in
// would advertise a field the index and delta endpoints never emit, and invite
// a consumer to read it from a cached index row where its absence means
// nothing.
export type ItemIndexRow = Omit<Item, 'content' | 'moved_to'>;

// ─── Cross-workspace copy preflight (PLAN-2357 / TASK-2364) ──────────────────
//
//   POST /api/v1/workspaces/{ws}/items/{itemSlug}/copy/preflight
//
// The URL's workspace is the SOURCE; the destination is named in the body.
// The server owns the bucketing (DR-6) — do NOT reimplement any of this in
// TypeScript, or the dialog and the CLI will disagree the first time a
// migration rule changes. Call the endpoint again whenever the user changes
// the destination or an override: it leaves no trace a copy would have left
// (no item, no attachment rows, no provenance row, neither workspace's seq
// advances, no activity/SSE/webhook) and is safe to call repeatedly. It is
// still an ordinary authenticated request, so the usual middleware effects
// — rate-limit budget, request metrics, last-active timestamp — apply.
//
// Error statuses worth branching on (envelope: `{error:{code,message}}`):
//   400 `malformed_override`   — an override names a field the destination
//                                schema does not declare
//   400 `invalid_override`     — an override's VALUE is rejected by the
//                                destination schema
//   403 `forbidden` / `permission_denied` — destination workspace not
//                                accessible to the caller
//   404 `collection_not_found` — destination collection absent OR hidden
//                                (deliberately indistinguishable)
//   409 `archived`             — source item exists and is visible, but is
//                                archived
//   404 `not_found`            — source item absent or not visible
export interface ItemCopyPreflightRequest {
	/** Destination workspace slug (a UUID is also accepted). */
	target_workspace: string;
	/** Destination collection slug. */
	target_collection: string;
	/**
	 * Destination-schema field key → value. A `null` value means "leave this
	 * key unset": the key is removed before validation, not written as null.
	 * What it becomes then depends on the destination schema — a field with
	 * a default comes back in `carried` with `from: "default"`, a REQUIRED
	 * field with no default lands in `needs_value`, and an optional one with
	 * no default is simply absent. Keys the destination schema does not
	 * declare are rejected with 400 `malformed_override`.
	 */
	field_overrides?: Record<string, unknown>;
	/** The MOVE path: copy, then archive the source. Default false. */
	archive_source?: boolean;
}

/** Where the value in a `carried` row came from. */
export type ItemCopyPreflightOrigin = 'migrated' | 'override' | 'default';

export interface ItemCopyPreflightCarried {
	key: string;
	label?: string;
	type?: string;
	/** Final value — after migration, overrides and destination defaults. */
	value: unknown;
	from: ItemCopyPreflightOrigin;
}

export interface ItemCopyPreflightDropped {
	key: string;
	label?: string;
	/** `assignment` covers the assignee / agent-role pair, not a schema field. */
	kind: 'field' | 'assignment';
	/** One sentence naming what was lost where `reason` cannot (BUG-2367). */
	detail?: string;
	reason:
		| 'no_target_field'
		| 'incompatible_type'
		/** The item carries a key its own source schema no longer declares. */
		| 'undeclared_source_field'
		| 'assignee_not_a_member'
		| 'agent_role_not_portable'
		/**
		 * The VALUE points at something belonging to the source workspace's
		 * context, so it describes nothing true in the destination. Emitted for
		 * `github_pr` (BUG-2674) and for every carried `relation` value on a
		 * cross-workspace copy (TASK-2878) — a relation stores an item id, and a
		 * source-workspace id cannot mean anything here.
		 */
		| 'referent_not_portable'
		/**
		 * The three same-workspace referent failures (TASK-2878): the value names
		 * no item, names one in a collection other than the field's declared
		 * target, or the field declares no target collection at all.
		 */
		| 'not_found'
		| 'wrong_collection'
		| 'target_missing'
		/**
		 * An exact TITLE matched two or more live items inside the field's
		 * declared collection, so it names no single one (PLAN-2857 U6). Only
		 * the title path can produce it — a UUID and a ref are unique by
		 * construction. It is its own reason rather than `not_found` because
		 * that would tell the caller the opposite of what happened: the title
		 * matched too much, not too little.
		 */
		| 'ambiguous'
		/**
		 * The destination schema's default for this field is not a reference at
		 * all. Injected defaults are never type-checked, so this is the one
		 * route by which a non-string reaches a relation field.
		 */
		| 'invalid_shape'
		/**
		 * Two elements of one `multi_relation` value resolve to the SAME item
		 * (PLAN-2857 U4). Only an ARRAY-valued relation can produce it, and only
		 * after resolution: the duplicated elements are usually different
		 * strings — a UUID and a ref, or a ref and an exact title — so nothing
		 * that cannot resolve them can see the duplication.
		 */
		| 'duplicate_referent'
		/** The destination field is computed by the server (BUG-2367). */
		| 'target_computed'
		/**
		 * The destination declares the field unique and another item already
		 * holds the carried value (BUG-2367). `detail` says which value, and
		 * which item when the caller may see it.
		 */
		| 'not_unique';
}

export interface ItemCopyPreflightNeedsValue {
	key: string;
	label?: string;
	type?: string;
	options?: string[];
	/**
	 * Target collection SLUG for a `relation` field; absent for every other
	 * type (TASK-2869).
	 *
	 * It names a collection in the DESTINATION workspace, which is what the
	 * field editor scopes its picker to. Absent on a relation row means the
	 * server could not say what to point at — render the non-editable state
	 * rather than an unscoped picker, which would otherwise offer SOURCE
	 * workspace items the copy cannot use.
	 */
	collection?: string;
	/**
	 * True when `collection` names a target this caller cannot USE in the
	 * destination — the slug names no live collection, or names one they cannot
	 * read (IDEA-2899).
	 *
	 * The client cannot work this out for itself. `destCollections` is filtered
	 * through `canEditCollection` because it drives the copy-INTO picker, while
	 * a relation TARGET needs only READ access, so a perfectly usable target
	 * routinely does not appear there. Testing against that list would refuse
	 * rows the user could have filled in.
	 *
	 * ABSENT IS NOT FALSE-ish BY ACCIDENT — it is the contract. The server omits
	 * the field when the target is fine, and a server predating this change
	 * omits it always. So absence means "no information" and must never block;
	 * only an explicit `true` does. Deleted and unreadable are deliberately
	 * indistinguishable here: same consequence, and separating them would tell a
	 * caller who cannot read a collection that it nonetheless exists.
	 */
	collection_unavailable?: boolean;
	required: boolean;
	/**
	 * `state_change` (BUG-2367): the copy or move would change the item between
	 * open, done and abandoned, so the destination done field must be chosen.
	 * `message` names the change and the values; `options` carry them.
	 */
	reason: 'missing_required' | 'invalid_value' | 'state_change';
	message?: string;
}

/**
 * The three bucket names are the contract (DR-15) — renaming one is a
 * breaking change. All three arrays are always present, never null.
 */
export interface ItemCopyPreflightFields {
	carried: ItemCopyPreflightCarried[];
	dropped: ItemCopyPreflightDropped[];
	needs_value: ItemCopyPreflightNeedsValue[];
}

/**
 * DR-15's full warning set. None of it blocks the copy — it is what the user
 * is entitled to know before agreeing (DR-17: "none of this may be silent").
 */
export interface ItemCopyPreflightWarnings {
	schedule?: ItemCopySchedule;
	/** Live children of the source. Never copied (DR-4). */
	child_count: number;
	/** `child_count > 0 && archive_source` — the move path orphans them. */
	children_orphaned: boolean;
	/**
	 * The source has a parent; the copy is unparented (DR-17). Covers both
	 * the `parent` item_links edge and the legacy `parent_id` column, since
	 * the copy scrubs both.
	 */
	dropped_parent: boolean;
	/**
	 * Dependency edges by `link_type`, e.g. `{ blocks: 2 }`. Hierarchy types
	 * (`parent` / `implements` / legacy `plan`) are excluded — they are
	 * reported by `child_count` and `dropped_parent`. Always present; `{}`
	 * means no dependency edges. None of these carry.
	 */
	outgoing_links: Record<string, number>;
	incoming_links: Record<string, number>;
	/** False when the assignee IS a member of the destination (DR-8). */
	dropped_assignee: boolean;
	/** Role slugs are workspace-local, so an agent role never carries (DR-8). */
	dropped_agent_role: boolean;
	/** Reported, not enforced (DR-16). Includes thumbnail variants. */
	attachment_count: number;
	/**
	 * Serialized from a Go int64 as a JSON number. Safe as a JS `number`:
	 * the value is a sum of per-attachment byte counts for ONE item, so
	 * exceeding Number.MAX_SAFE_INTEGER (~9 PB) is not reachable.
	 */
	attachment_bytes: number;
	/** `pad-attachment:` refs that resolve to nothing (DR-11a). Not fatal. */
	unresolvable_ref_count: number;
	/**
	 * The five relationship counters above — `child_count`,
	 * `children_orphaned`, `dropped_parent`, `outgoing_links` and
	 * `incoming_links` — are a FLOOR, not a total: at least one of the
	 * source's relationships hangs off an item this caller may not see, and
	 * the server does not count what it will not show (TASK-2369).
	 *
	 * Render it as a qualifier ON those counters, not as a sixth warning —
	 * the point is that `0` and `0 that you can see` must stop looking
	 * alike, or a restricted user runs a move believing nothing is stranded.
	 *
	 * ONE EXCEPTION: do NOT qualify `children_orphaned` unless
	 * `archive_source` is true. A plain copy archives nothing, so no child —
	 * visible or hidden — can be orphaned by it, and `false` is the complete
	 * answer there. Qualifying it anyway invents a risk the operation does
	 * not carry. The other four are qualified in both modes.
	 *
	 * A bare boolean by design. How many are hidden, of what type and in
	 * which collection are exactly the facts the ACL filter exists to
	 * withhold; do not try to infer a count from it.
	 *
	 * False for an unrestricted caller and for a restricted caller with
	 * nothing hidden — so the common case must stay unqualified.
	 */
	relationships_partial: boolean;
}

export interface ItemCopyPreflight {
	source: {
		workspace_slug: string;
		collection_slug: string;
		ref?: string;
		slug: string;
		title: string;
	};
	destination: {
		workspace_slug: string;
		workspace_name: string;
		collection_slug: string;
		collection_name: string;
	};
	/** Echoes the request, and selects `warnings.children_orphaned`. */
	archive_source: boolean;
	/**
	 * True when `fields.needs_value` is empty — i.e. the field mapping is
	 * complete. Gate the confirm button on it.
	 *
	 * It is NOT a promise that the copy will succeed: unique-slug
	 * collisions, the destination's item quota, cross-backend attachment
	 * transfer and any concurrent change are all decided inside the
	 * mutating copy's transaction. Always handle that call's error path.
	 */
	valid: boolean;
	fields: ItemCopyPreflightFields;
	warnings: ItemCopyPreflightWarnings;
}

// --- Cross-workspace copy, the MUTATION (PLAN-2357 / TASK-2365) ------------
//
//   POST /api/v1/workspaces/{ws}/items/{itemSlug}/copy
//
// Same request shape as the preflight above — send ItemCopyPreflightRequest
// to both, so a dialog can preview and then commit without rebuilding it.
// Override semantics are identical too: an undeclared key is a 400, and a
// `null` value unsets rather than writing null.
//
// ⚠ NEVER RETRY THIS CALL AUTOMATICALLY (PLAN-2357 DR-13) without the same
// `op_key` (TASK-3585): a keyless retry after a request that already committed
// creates a DUPLICATE item — and a client that timed out cannot tell which
// happened. On 500 `copy_failed` the server is explicitly telling you the
// outcome is unknown: show the message, and send the user to look at the
// destination. The shared api client only retries GET/HEAD; keep it that way.
//
// Error statuses beyond the preflight's set:
//   403 `plan_limit_exceeded`  — destination workspace at its item cap;
//                                carries {feature, limit, current, plan}
//   403 `actor_required`       — nothing to attribute the copy to
//   409 `conflict`             — unique-constraint collision in the
//                                destination (slug / title / invocation slug)
//   500 `copy_failed`          — AMBIGUOUS; see the warning above

/** Identity of the item that was copied, and whether it survived. */
export interface ItemCopyResultSource {
	/** Canonical slug, never the UUID form the URL may have used. */
	workspace_slug: string;
	collection_slug: string;
	ref?: string;
	slug: string;
	title: string;
	/** True only on the move path. A plain copy leaves the source untouched. */
	archived: boolean;
	/**
	 * The source workspace's committed seq for the ARCHIVE. Present only on
	 * a move — a plain copy does not write in the source at all and must not
	 * advance its cursor.
	 */
	seq?: number;
}

/** Where the copy landed. `workspace_slug` + `ref` is the navigation pair. */
export interface ItemCopyResultDestination {
	workspace_slug: string;
	workspace_name: string;
	collection_slug: string;
	collection_name: string;
	ref?: string;
	slug: string;
	/** The destination workspace's committed seq — never the source's. */
	seq?: number;
}

/**
 * What the copy actually dropped and cloned — the after-the-fact counterpart
 * to the preflight's warnings. Deliberately narrower: the relationship
 * counters are preview-only, because they describe the SOURCE's relatives,
 * which the copy did not touch and which the user already saw before
 * agreeing.
 */
export interface ItemCopyResultWarnings {
	schedule?: ItemCopySchedule;
	/** Destination-schema keys migration could not carry. Never null. */
	dropped_fields: string[];
	/** Which of those were dropped for colliding on a unique field, and why (BUG-2367). */
	not_unique?: NotUniqueDrop[];
	dropped_assignee: boolean;
	dropped_agent_role: boolean;
	attachment_count: number;
	attachment_bytes: number;
	unresolvable_ref_count: number;
	/**
	 * Present only when the body this copy carried was BEHIND the source item's
	 * live collaborative document (BUG-3032). Takes the one value
	 * `Item.content_state` takes; absent when the source row was current.
	 *
	 * A warning, not a refusal: a copy leaves the source untouched, so the real
	 * text is still in the source workspace's op-log and the remedy is to copy
	 * again once a tab has flushed it.
	 */
	source_content_state?: string;
}

/** The 201 response. */
export interface ItemCopyResult {
	source: ItemCopyResultSource;
	destination: ItemCopyResultDestination;
	/** Echoes the request; `source.archived` is what actually happened. */
	archive_source: boolean;
	/**
	 * The destination item as committed. Not enriched with relations — a
	 * fresh copy has none: the parent is scrubbed and no links carry.
	 */
	item: Item;
	warnings: ItemCopyResultWarnings;
}

export interface ItemIndexResponse {
	items: ItemIndexRow[];
	total: number;
	includes_unparented_metadata: boolean;
	/**
	 * Opaque fingerprint of the CALLER's effective visible set (IDEA-2898).
	 * It does not describe the data in this response; it describes what the
	 * caller was allowed to see when the server built it. A changed value
	 * means the local cache was built under a scope that no longer holds —
	 * which is the only signal a revocation that wrote no row produces.
	 *
	 * Optional on the TYPE, not on the wire: a client can meet a server that
	 * predates this field during a deploy, and `undefined` must read as "no
	 * information", never as "the set changed".
	 */
	access_epoch?: string;
	// `cursor` is the workspace-scoped monotonic `seq` cursor (TASK-1353).
	// Holds MAX(seq) across the requested scope as a decimal-encoded
	// string. When the result set is empty but the workspace has items,
	// it falls back to the workspace's current MAX(seq) so the next
	// /items-changes?since=<cursor> poll starts at the right floor.
	// Empty workspaces return `"0"`. Treat the value as opaque — the
	// encoding may change in future, and clients should not parse it
	// as an integer beyond passing it back as `since`.
	cursor: string;
}

// ─── Items changes (delta sync) ──────────────────────────────────────────────
// `ItemChangeRow` is a skinny `ItemIndexRow` with a `deleted` boolean
// flag so a delta consumer can distinguish upserts from tombstones in
// one pass. Soft-deleted rows still carry their full skinny payload
// (deleted_at is populated) — `deleted` is just the derived view of
// that timestamp.
//
// `moved_out` (BUG-1675) marks a row the caller can no longer see
// because the item moved into a collection outside their visibility.
// Unlike `deleted`, these rows carry ONLY `id` + `seq` (no title /
// collection / fields — the destination is hidden from this caller), so
// the consumer evicts the id from its local cache rather than upserting.
export type ItemChangeRow = ItemIndexRow & {
	deleted: boolean;
	moved_out?: boolean;
};

// `ItemChangesResponse` wraps a delta-fetch result from
// `GET /workspaces/{ws}/items-changes?since=<cursor>` (TASK-1354).
//
//   - changes: rows where `seq > since`, ascending by `seq`. Each row
//     includes `deleted` (true when soft-deleted) so the client can
//     apply or remove without a second roundtrip.
//   - cursor: the largest `seq` in the response, decimal-encoded.
//     When the response is empty, the server returns the caller's
//     `since` unchanged so the client doesn't lose position. Treat
//     the value as opaque (re-pass as `?since=<cursor>` on the
//     next poll).
export interface ItemChangesResponse {
	changes: ItemChangeRow[];
	cursor: string;
	includes_unparented_metadata: boolean;
	/** See `ItemIndexResponse.access_epoch` (IDEA-2898). */
	access_epoch?: string;
}

export interface ItemCreate {
	title: string;
	content?: string;
	fields?: string;
	tags?: string;
	pinned?: boolean;
	parent_id?: string;
	assigned_user_id?: string;
	agent_role_id?: string;
	created_by?: string;
	source?: string;
	/** Typed door for the reserved `convention` metadata key (BUG-3163): create's
	 *  `fields` refuses it, and the server validates and stores this instead. */
	convention?: ItemConventionMetadata;
}

/** POST /items/{ref}/patch (PLAN-3578). */
export interface ItemPatchRequest {
	edits: { old: string; new: string; line_hint?: number }[];
	/** The seq the edits were made against; a newer row is rebased over, not refused. */
	expected_seq?: number;
	/** Idempotency key (TASK-3585). */
	op_key?: string;
}

export interface ItemPatchResponse {
	ref: string;
	seq: number;
	patch_id: string;
	version_id?: string;
	rebased: boolean;
	applied_over_seq?: number;
	/** "applied_pending_flush" when an open editor applied it. */
	content_state?: string;
	intervening?: unknown;
	/** Unified diff of what the patch changed. */
	diff: string;
}

export interface ItemUpdate {
	title?: string;
	content?: string;
	/**
	 * FULL REPLACE of the stored fields blob. On an UPDATE this is almost never
	 * what a client wants: it reverts every key the caller did not include,
	 * including ones written after the caller read the item (BUG-3049 converted
	 * twelve such writers). Use `fields_patch` below for an update and keep
	 * `fields` for a CREATE, where there is no prior state to revert.
	 */
	fields?: string;
	/**
	 * Field-level SHALLOW merge (IDEA-1480 / TASK-2022): only the keys present
	 * here are written; every other stored field is left untouched. Mutually
	 * exclusive with `fields` — the server rejects a request carrying both.
	 * Sent as a JSON object (not a stringified blob, unlike `fields`), mirroring
	 * the server model's `map[string]interface{}`. Use this (paired with
	 * `expected_updated_at`) instead of a full-blob replace so two concurrent
	 * single-field edits — or a field save racing a schema migration — can't
	 * clobber each other (BUG-2273).
	 */
	fields_patch?: Record<string, unknown>;
	/**
	 * Optimistic-concurrency token (IDEA-1480 / TASK-2022, BUG-2273). Round-trip
	 * the `updated_at` you last read; the server re-reads under a write lock and
	 * rejects a stale write with a 409 `update_conflict` (details carry
	 * `{ ref, expected_updated_at, actual_updated_at }`). Omit for
	 * last-write-wins. Mirrors `CollectionUpdate.expected_updated_at`.
	 */
	expected_updated_at?: string;
	/**
	 * The STRONG optimistic-concurrency token (BUG-3037): round-trip the `seq`
	 * you last read. The server compares it against the row's current seq under
	 * the write lock and answers a 409 `update_conflict` on mismatch, with
	 * `details.conflict_type: "seq"` and `details.actual_seq` to retry with.
	 *
	 * Prefer this over `expected_updated_at`, which is second-resolution: two
	 * writes inside one second both match it, so neither conflicts and the
	 * loser's value is silently overwritten. Mutually compatible — if both are
	 * sent, seq decides.
	 */
	expected_seq?: number;
	/** BUG-3133: replace edits a tab has not saved back instead of being refused with content_pending_flush. */
	overwrite_pending_edits?: boolean;
	/** BUG-3230 U0: ask for the content_pending_flush refusal WITHOUT a version token (the pane's raw saves cannot carry one). */
	refuse_pending_edits?: boolean;
	/** BUG-3080: this tab's position in its own sequence of content writes; see ClientWriteStamp. */
	client_write?: ClientWriteStamp;
	tags?: string;
	pinned?: boolean;
	sort_order?: number;
	parent_id?: string;
	assigned_user_id?: string;
	agent_role_id?: string;
	clear_assigned_user?: boolean;
	clear_agent_role?: boolean;
	last_modified_by?: string;
	source?: string;
	comment?: string;
	/**
	 * When true, overrides the open-children guard (IDEA-1494) and the
	 * recurring schedule guard (TASK-4538), which reject non-terminal → terminal
	 * done-field transitions while the item has non-terminal children or a
	 * live recurring schedule. Mirror of the
	 * CLI's `--force` flag and `models.ItemUpdate.Force` server-side.
	 * BUG-1538 / TASK-1539.
	 */
	force?: boolean;
}

// ─── Bulk mutation (TASK-1668 / TASK-1669) ───────────────────────────────────

// The verbs the bulk endpoint accepts. One mutation applied to many items
// in a single request (POST /workspaces/{ws}/items/bulk), emitting one SSE
// event per affected collection + one webhook instead of per-item fan-out.
export type BulkItemOp =
	| 'archive'
	| 'restore'
	| 'move'
	| 'tag'
	| 'untag'
	| 'set-priority'
	| 'assign';

// `BulkItemsRequest` is a discriminated union on `op` so each verb only
// accepts (and requires) its own params. `ids` are item refs (TASK-5) or
// UUIDs. `force` overrides the open-children guard on status-bearing moves
// (status updates also skip the schedule_active guard)
// (mirrors ItemUpdate.force). `move` requires status and/or collection
// (target slug) — kept both-optional here; the server validates the
// at-least-one rule.
export type BulkItemsRequest =
	| { op: 'archive'; ids: string[]; force?: boolean }
	| { op: 'restore'; ids: string[] }
	| {
			op: 'move';
			ids: string[];
			status?: string;
			collection?: string;
			force?: boolean;
	  }
	| { op: 'set-priority'; ids: string[]; priority: string; force?: boolean }
	| { op: 'tag' | 'untag'; ids: string[]; tags: string[]; force?: boolean }
	| {
			op: 'assign';
			ids: string[];
			// Set an assignee/role by id. To CLEAR, use the clear flags —
			// the server treats JSON null as absent (mirrors ItemUpdate),
			// so `assigned_user_id: null` would be rejected, not a clear.
			assigned_user_id?: string;
			agent_role_id?: string;
			clear_assigned_user?: boolean;
			clear_agent_role?: boolean;
			force?: boolean;
	  };

// One successfully-mutated row.
export interface BulkItemOutcome {
	ref: string;
	id: string;
}

// One row that failed. `code`/`details` carry the structured server error
// when present (e.g. `open_children` with the blocking-child list); `error`
// is always the human-readable message.
export interface BulkItemFailure {
	ref: string;
	error: string;
	code?: string;
	details?: unknown;
}

// Per-row outcome envelope. The HTTP call resolves 200 even on partial
// failure — branch on `failed` to react. `total === updated + failed`.
export interface BulkItemsResponse {
	op: BulkItemOp;
	updated: BulkItemOutcome[];
	failed: BulkItemFailure[];
	total: number;
}

// ─── Versions ────────────────────────────────────────────────────────────────

export interface Version {
	id: string;
	document_id: string; // actually item_id for item versions
	content: string;
	change_summary: string;
	created_by: string;
	source: string;
	is_diff: boolean;
	created_at: string;
	/** PLAN-2348 U2 (item versions): who wrote the row. Absent on rows written
	 *  before migration 103 and on system rows (recovery). */
	user_id?: string;
	actor_name?: string;
	/** Line counts of the change this row's write recorded; absent = unknown. */
	lines_added?: number;
	lines_removed?: number;
	/** Written by item create: the body AS CREATED, not before an edit. */
	is_create?: boolean;
	/** Written by a workspace import (BUG-3379): created_by / source came from
	 *  the export and were not verified here. */
	imported?: boolean;
	/**
	 * The installed app that made this version's write (SPEC-6 U9c, TASK-3413): its install id
	 * and name (the app's bot name, else its origin; kept after uninstall).
	 * Absent for anything a person or an agent wrote.
	 */
	via_app?: string;
	via_app_name?: string;
	/**
	 * Set on a resolved version the history walk could not rebuild or verify
	 * (BUG-3815, BUG-3820). The server refuses to diff or restore it. The
	 * reason: `patch_failed` and `hash_mismatch` serve a "[patch error: ...]"
	 * placeholder as content; `unverified` serves a best-effort body that may
	 * be wrong.
	 */
	unreconstructable?: boolean;
	unreconstructable_reason?: 'patch_failed' | 'hash_mismatch' | 'unverified';
}

/** The change one item version row records (PLAN-2348 U2). */
export interface ItemVersionDiff {
	version: Version;
	before: string;
	after: string;
}

// ─── Links ───────────────────────────────────────────────────────────────────

export interface ItemLink {
	id: string;
	workspace_id: string;
	source_id: string;
	target_id: string;
	link_type: string;
	created_by: string;
	created_at: string;
	source_title?: string;
	target_title?: string;
	source_slug?: string;
	target_slug?: string;
	source_ref?: string;
	target_ref?: string;
	source_collection_slug?: string;
	target_collection_slug?: string;
	source_status?: string;
	target_status?: string;
}

export interface ItemLinkCreate {
	target_id: string;
	link_type?: string;
	created_by?: string;
}

// ─── Backlinks ──────────────────────────────────────────────────────────────

/**
 * One inbound `[[...]]` reference to the queried item. Wire shape returned by
 * `GET /api/v1/workspaces/{ws}/items/{slug}/backlinks` — populated by the
 * server-side reverse index from PLAN-1593 (Phases 1, 2a, 2b).
 *
 * Mirrors `internal/models/backlink.go`. The Phase 3 UI (TASK-1596) renders
 * these as the "Mentioned in" panel beneath an item's content.
 */
/**
 * One item that points at another through a `relation` FIELD — the
 * "Referenced by" section's data (PLAN-2857 U5).
 *
 * Deliberately not a `Backlink`. A wiki backlink is a mention in prose and
 * carries a `snippet`; this is a typed field-valued edge and carries the
 * `field_key` it points through, which is what lets the section say
 * "referenced by CAR-3 via Colour" rather than just "referenced by". There is
 * no snippet because a field value has no surrounding text to quote.
 */
export interface RelationBacklink {
	source_item_id: string;
	/** Empty on a legacy item with no item_number — render the title alone. */
	source_ref: string;
	source_title: string;
	collection_slug: string;
	/** The schema key the value sits under. */
	field_key: string;
	/** The field's human label, when the schema gives one. */
	field_label?: string;
}

/**
 * The "Referenced by" payload.
 *
 * `total` is the COUNT UNDER THE VIEWER'S VISIBILITY, not the true one — a
 * true count would tell the viewer that items they cannot see exist. So
 * "Referenced by 3" means "by 3 you can see", and the number is computed under
 * the same filters as the page it accompanies.
 */
export interface RelationBacklinksPage {
	relation_backlinks: RelationBacklink[];
	total: number;
	limit: number;
	offset: number;
}

export interface Backlink {
	source_item_id: string;
	source_ref: string;
	source_title: string;
	source_collection_slug: string;
	source_collection_icon: string;
	snippet: string;
	/**
	 * Set when the SOURCE item's stored body is behind its live collaborative
	 * document, so `snippet` above is cut from text that has moved on
	 * (BUG-3033). Same values as `Item.content_state`; omitted when the source
	 * row is current, which is the common case.
	 *
	 * It describes the SOURCE of each link, never the item the panel is about,
	 * so a list can mix marked and unmarked rows.
	 *
	 * BacklinksPanel renders it as a muted dot on the marked row only, beside
	 * the snippet (BUG-3050 U3, `lib/items/staleBody.ts`).
	 */
	content_state?: 'applied_pending_flush' | 'superseded_set_aside';
	updated_at: string;
	/**
	 * Optional `[[X|display]]` override. `null` (omitted from JSON) when
	 * the link was a bare `[[X]]`. A non-null empty string represents
	 * the editor-distinct `[[X|]]` shape.
	 */
	display_text?: string | null;
	/**
	 * Populated only for cross-workspace backlinks (PLAN-1593 Phase 2b /
	 * TASK-1597). Same-workspace rows omit this field. The renderer uses
	 * it to route links to the foreign workspace and show a small
	 * workspace badge next to the row.
	 */
	source_workspace_slug?: string;
}

// ─── Comments ───────────────────────────────────────────────────────────────

export interface Comment {
	id: string;
	item_id: string;
	workspace_id: string;
	author: string;
	/** Authenticated author's user id; empty for pre-identity / agent comments. */
	user_id?: string;
	body: string;
	created_by: string;
	source: string;
	activity_id?: string;
	parent_id?: string;
	created_at: string;
	updated_at: string;
	/** Derived server-side: the body changed after creation (TASK-2695). */
	edited?: boolean;
	/** A tombstone (BUG-3252): deleted while it had replies; body is empty and its replies are kept. */
	deleted?: boolean;
	/** Written by a workspace import (BUG-3379): the author string came from the
	 *  export and was never verified against an account here. */
	imported?: boolean;
	item_title?: string;
	item_slug?: string;
	/**
	 * The agent's self-declared display name, joined from the activity this
	 * comment links to — a `commented` row, or the `updated` row of an item
	 * update that carried the comment (TASK-2760). Present on comments the
	 * list endpoints return (timeline, comments) — top-level AND nested
	 * replies — and absent when the writer sent no name. Only meaningful
	 * when `created_by === 'agent'`; render it through the rules in
	 * `#lib/utils/agentActor.ts` (verbatim, isolated, a leaf never a fragment).
	 */
	agent_name?: string;
	replies?: Comment[];
	reactions?: Reaction[];
	/**
	 * The installed app that wrote this comment (SPEC-6 U9c, TASK-3413): its install id
	 * and name (the app's bot name, else its origin; kept after uninstall).
	 * Absent for anything a person or an agent wrote.
	 */
	via_app?: string;
	via_app_name?: string;
}

export interface CommentCreate {
	author?: string;
	body: string;
	created_by?: string;
	source?: string;
	parent_id?: string;
}

export interface Reaction {
	id: string;
	comment_id: string;
	user_id?: string;
	actor: string;
	emoji: string;
	created_at: string;
	actor_name?: string;
}

// ─── Timeline ────────────────────────────────────────────────────────────────

export interface TimelineEntry {
	id: string;
	kind: 'comment' | 'activity' | 'version' | 'note' | 'decision';
	created_at: string;
	actor: string;
	actor_name?: string;
	/**
	 * Comment-kind entries only: a copy of `comment.agent_name`, surfaced at
	 * entry level to match the `actor_name` idiom. Activity entries carry
	 * their name inside `activity.metadata` and deliberately do not get a
	 * second copy here (TASK-2760).
	 */
	agent_name?: string;
	/** A comment entry whose comment an item update carried (BUG-3437); absent for a standalone comment. */
	comment_on_update?: boolean;
	source: string;
	comment?: Comment;
	activity?: Activity;
	version?: Version;
	// `note` / `decision` entries are elements of the item's fields blob that
	// the server merges into the same paginated stream (BUG-2301). Their
	// `created_at` is server-normalized: an entry whose stored timestamp is
	// missing or malformed is anchored at the item's own creation instant, so
	// this is always a usable date.
	note?: ItemImplementationNote;
	decision?: ItemDecisionLogEntry;
	/** Set on a collab-snapshot version entry that stands for a collapsed run
	 *  of one writer's autosaves; the entry is the run's newest row
	 *  (PLAN-2348 U3). */
	autosave_run?: AutosaveRun;
}

/** The autosaves one timeline entry stands for (PLAN-2348 U3). `count`
 *  includes the entry's own row. Line counts are sums, absent when any row in
 *  the run was uncounted. */
export interface AutosaveRun {
	count: number;
	first_at: string;
	oldest_version_id: string;
	lines_added?: number;
	lines_removed?: number;
}

export interface TimelineResponse {
	entries: TimelineEntry[];
	has_more: boolean;
	/**
	 * Cursor for the next page, set by the server whenever `has_more` is true
	 * (BUG-2765). Page with THESE, not with the last entry received: the
	 * server over-fetches and drops rows that cannot render, so a page can
	 * carry fewer entries than the rows it consumed — or none at all with more
	 * history behind them. A cursor derived from the last rendered entry then
	 * either cannot be formed or does not advance, and the same window is
	 * requested forever.
	 *
	 * Optional because a server older than this field omits it; callers fall
	 * back to the last entry, which is what they did before.
	 */
	next_before?: string;
	next_before_id?: string;
}

// ─── Views ───────────────────────────────────────────────────────────────────

export interface ViewConfig {
	date_field?: string;
	end_field?: string;
	filters?: { field: string; op: string; value: any }[];
	sort?: { field: string; direction: 'asc' | 'desc' }[];
	group_by?: string;
	visible_fields?: string[];
}

export interface View {
	id: string;
	workspace_id: string;
	collection_id?: string;
	name: string;
	slug: string;
	view_type: 'list' | 'board' | 'table' | 'calendar';
	config: string;
	sort_order: number;
	is_default: boolean;
	created_at: string;
	updated_at: string;
}

// ─── Calendar ────────────────────────────────────────────────────────────────

/** One item placed on a day by the calendar read (TASK-4239). */
export interface CalendarItem {
	item: Item;
	/** The viewer's day (YYYY-MM-DD) the item is placed on. */
	day: string;
	/** Last day of a span that starts on `day` (end_field), when there is one. */
	end_day?: string;
}

export interface CalendarEntry {
 snoozed_until?: string;
 forecast?: CommitmentForecastSummary;
	type: 'schedule' | 'date';
	at: string;
	day: string;
	item_ref: string;
	/** The item's id (TASK-4678). */
	item_id?: string;
	item_title: string;
	collection: string;
	schedule_id?: string;
	all_day?: boolean;
	state?: string;
	overdue?: boolean;
	missed_count?: number;
	stale?: boolean;
 acknowledged_at?: string;
 acknowledged_by?: AcknowledgedBy;
	[key: string]: unknown;
}

export interface CalendarResponse {
 forecasts?: AgendaForecast[];
 forecasts_complete?: boolean;
	from: string;
	to: string;
	tz: string;
	timezone_note?: string;
	items: CalendarItem[];
	entries: CalendarEntry[];
	/** True when the 500-entry cap cut the answer, or a schedule could not be fully expanded. */
	truncated?: boolean;
	/** The first day (YYYY-MM-DD) not shown; ask again from the start of it. Absent when nothing is promised. */
	next_from?: string;
	/** Set only when ONE day alone is over the cap: that day shows part of its entries. */
	partial_day?: string;
	unexpanded?: { schedule_id: string; item_ref: string; item_title: string; collection: string; reason: string }[];
	unavailable?: { item_ref: string; code: string }[];
}

export interface CalendarQuery {
	date_field: string;
	end_field?: string;
	from: string;
	to: string;
	tz?: string;
	/** Any item-list filter parameter, such as status=open. */
	[filter: string]: string | undefined;
}

// ─── Activity ────────────────────────────────────────────────────────────────

export interface Activity {
	id: string;
	workspace_id: string;
	/** The referenced item's UUID. Wire name is `document_id` (the audit
	 *  trail predates the document→item rename; internal/models/activity.go
	 *  serializes it as such) — there is no `item_id` on this payload. */
	document_id?: string;
	action: string;
	actor: string;
	actor_name?: string;
	/** The account the write rode on (an agent's is the human it
	 *  authenticated as). Omitted when the row has none. */
	user_id?: string;
	/** On a `schedule_reopened` row only: the display name of the user whose
	 *  resolution was undone, when `metadata.original_actor` is `user` and
	 *  that user still exists (TASK-4580). Never set for an agent original. */
	original_actor_name?: string;
	source: string;
	metadata: string;
	created_at: string;
	item_title?: string;
	item_slug?: string;
	item_ref?: string;
	collection_slug?: string;
}

// ─── Dashboard ───────────────────────────────────────────────────────────────

export interface DashboardActiveItem {
	slug: string;
	title: string;
	collection_slug: string;
	collection_icon: string;
	priority?: string;
	status: string;
	updated_at: string;
	item_ref?: string;
}

/** One recommended-next entry — dashboard.suggested_next, and the bare-array
 *  shape returned by GET /workspaces/{ws}/next (PLAN-1888 / TASK-1894). */
export interface DashboardSuggestion {
	item_slug: string;
	item_ref?: string;
	item_title: string;
	collection: string;
	reason: string;
}

/** One line of the catch-up digest (TASK-3615; GET /workspaces/{ws}/catch-up). */
export interface CatchUpLine {
	ref: string;
	title: string;
	collection: string;
	what: string;
	actor?: string;
	agent?: string;
	at?: string;
	/** Comments-section lines only: the newest qualifying comment (TASK-5067). */
	comment_id?: string;
}

/** A catch-up section: at most 5 lines, and the total the lines were cut from. */
export interface CatchUpSection {
	total: number;
	lines: CatchUpLine[];
}

export interface CatchUpAgentGroup {
	agent: string;
	changes: number;
	items: number;
	lines: CatchUpLine[];
}

/**
 * The caller's "catch me up" digest. The window runs from
 * max(cursor, now - 14 days) to now; `has_cursor` is false until the first
 * Mark caught up, and the GET never writes one.
 */
export interface CatchUpResponse {
	window: { since: string; until: string; has_cursor: boolean; capped_at_ceiling: boolean };
	needs_you: CatchUpSection;
	finished: CatchUpSection;
	new_and_reopened: CatchUpSection;
	comments: CatchUpSection;
	agents: { total: number; groups: CatchUpAgentGroup[] };
	degraded?: string[];
}

export interface AgentActivityResponse {
	has_agent_activity: boolean;
}

export interface DashboardResponse {
	summary: {
		total_items: number;
		by_collection: Record<string, Record<string, number>>;
	};
	active_items: DashboardActiveItem[];
	starred_items?: DashboardActiveItem[];
	active_plans: {
		slug: string;
		ref?: string;
		title: string;
		progress: number;
		task_count: number;
		done_count: number;
	}[];
	attention: {
		type: string;
		item_slug: string;
		item_ref?: string;
		item_title: string;
		collection: string;
		reason: string;
	}[];
	recent_activity: {
		action: string;
		actor: string;
		actor_name?: string;
		source: string;
		created_at: string;
		item_title?: string;
		item_slug?: string;
		item_ref?: string;
		collection_slug?: string;
		metadata?: string;
		/** Set on a row standing for a whole reorder batch: how many of its rows you can see (TASK-3517). */
		reorder_count?: number;
	}[];
	suggested_next: DashboardSuggestion[];
	// has_agent_activity is true when any item in the workspace was created
	// by an agent surface (CLI or Remote MCP — both persist source='cli'
	// today; future MCP-distinct attribution lands as source='mcp', which
	// the underlying store query also matches). Drives the connect-agent
	// banner's auto-hide.
	has_agent_activity: boolean;
	// needs_onboarding mirrors AgentBootstrap.NeedsOnboarding (PLAN-1496 /
	// TASK-1504): true when the workspace has zero items with
	// source != 'template'. Drives the post-IDEA-1516 onboarding nudge
	// banner. Flips false the moment any user/agent-sourced item exists.
	needs_onboarding: boolean;
	// onboarding_seed identifies the seeded onboarding entry for the
	// workspace (e.g. IDEA-1 for `startup`, BACK-1 for `scrum`,
	// FEAT-1 for `product`). Present + active drives the
	// OnboardingIdeaBanner. Absent = no IDEA-1-style onboarding seed
	// in this workspace (empty template, hiring/interviewing example
	// items, etc.); banner stays hidden. Computed server-side.
	onboarding_seed?: {
		ref: string;
		title: string;
		slug: string;
		collection_slug: string;
		status: string;
		// active is true while the seed is still in its initial
		// (untouched) status — banner shows only when this is true.
		active: boolean;
	};
	// degraded is true when one or more best-effort dashboard sub-queries
	// failed server-side (BUG-2014). The remaining sections are still
	// returned, but a failed section is indistinguishable from a
	// genuinely-empty one, so the UI should surface a "some data couldn't
	// load" state rather than presenting the partial result as complete.
	// degraded_sections names which sections failed (e.g. "recent_activity",
	// "by_role", "active_plans"). Every failure is also logged server-side.
	degraded: boolean;
	// degraded_sections lists the section names whose sub-query failed.
	// Omitted when degraded is false.
	degraded_sections?: string[];
}

// ─── Project Intelligence: standup / changelog (PLAN-1888 / TASK-1894) ──────
//
// (next() reuses DashboardSuggestion[] directly — see above.)

/** One row in a StandupResponse list. Mirrors the Go StandupItem type. */
export interface StandupItem {
	ref: string;
	title: string;
	status?: string;
	priority?: string;
	reason?: string;
}

/** GET /workspaces/{ws}/standup response. Mirrors the Go StandupResponse type. */
export interface StandupResponse {
	date: string;
	days: number;
	completed: StandupItem[];
	in_progress: StandupItem[];
	blockers: StandupItem[];
	suggested_next: StandupItem[];
}

/** One row in a ChangelogGroup. Mirrors the Go ChangelogItem type. */
export interface ChangelogItem {
	ref: string;
	title: string;
	status: string;
}

/** One collection's bucket of completed items. Mirrors the Go ChangelogGroup type. */
export interface ChangelogGroup {
	collection: string;
	icon?: string;
	count: number;
	items: ChangelogItem[];
}

/** GET /workspaces/{ws}/changelog response. Mirrors the Go ChangelogResponse type. */
export interface ChangelogResponse {
	period: string;
	since: string;
	total: number;
	groups: ChangelogGroup[];
}

// ─── Workspace Graph (PLAN-1730 / TASK-1732) ─────────────────────────────────

/** One item in the workspace graph. Keyed by ref (e.g. "TASK-5"). */
export interface GraphNode {
	/** item UUID — correlates SSE item events (item_id) with nodes */
	id: string;
	ref: string;
	title: string;
	/** collection slug */
	collection: string;
	status?: string;
	/** true when the item is in a terminal status for its collection */
	is_terminal: boolean;
	/** number of child items (parent + implements links pointing here) */
	child_count: number;
	updated_at: string;
	/** assigned agent-role slug, when set — feeds the graph view's role filter */
	role?: string;
}

/**
 * One typed relationship between two graph nodes. Source/target are
 * refs. For 'parent', source is the child and target is the parent;
 * for 'blocks', source blocks target.
 */
export interface GraphEdge {
	source: string;
	target: string;
	type:
		| 'parent'
		| 'blocks'
		| 'implements'
		| 'related'
		| 'split-from'
		| 'supersedes'
		| 'wiki-link';
}

/** GET /workspaces/{ws}/graph — the whole workspace as {nodes, edges}. */
export interface GraphResponse {
	nodes: GraphNode[];
	edges: GraphEdge[];
	/**
	 * Focus mode only (PLAN-1780): true when the neighborhood hit the
	 * server's node cap and BFS expansion stopped early — the client
	 * should offer expand-on-click rather than treat the graph as
	 * complete. Absent (falsy) for the whole-workspace view.
	 */
	truncated?: boolean;
}

// ─── Project Report (PLAN-1628 / TASK-1630) ──────────────────────────────────

export type ReportWindow = 'day' | 'week' | '2wk' | 'month';

/** One time-series point: items created vs completed within the bucket. */
export interface ReportBucket {
	/** Sortable UTC label: "YYYY-MM-DD" (day) or "YYYY-MM-DDTHH" (hour). */
	bucket: string;
	created: number;
	completed: number;
}

export interface ReportCollectionCount {
	/** collection slug */
	collection: string;
	count: number;
}

export interface ReportStatusCount {
	collection: string;
	status: string;
	count: number;
}

export interface ReportTotals {
	created: number;
	completed: number;
	/** created - completed */
	net_flow: number;
}

/** Per-collection median duration in hours over a sample. */
export interface ReportDuration {
	collection: string;
	count: number;
	median_hours: number;
}

/** Time from item creation to a positive-terminal transition (completions in window). */
export interface ReportCycleTime {
	sample_size: number;
	median_hours: number;
	p90_hours: number;
	by_collection: ReportDuration[];
}

export interface ReportAgingBucket {
	/** "<1d" | "1-7d" | "7-30d" | ">30d" */
	label: string;
	count: number;
}

/** Point-in-time work-in-progress: open items (non-terminal), their age + distribution. */
export interface ReportWIP {
	open_count: number;
	median_age_hours: number;
	aging_buckets: ReportAgingBucket[];
	/** median_hours = median open-item age, per collection */
	by_collection: ReportDuration[];
}

/**
 * Windowed project report. "completed" counts a status change into a positive
 * terminal value (terminal options minus negative outcomes like
 * rejected/cancelled). buckets is chronological and zero-filled, so it renders
 * directly without client-side gap-filling.
 */
export interface ReportData {
	window: ReportWindow;
	/** periods back from now (0 = current); set via the period-nav controls */
	offset: number;
	granularity: 'hour' | 'day';
	/** The zone the bucket keys are in, when the request named one (TASK-3524); absent means UTC keys. */
	tz?: string;
	range_start: string; // RFC3339 UTC
	range_end: string; // RFC3339 UTC
	collections: string[]; // slugs included
	buckets: ReportBucket[];
	totals: ReportTotals;
	completed_by_collection: ReportCollectionCount[];
	status_distribution: ReportStatusCount[];
	cycle_time: ReportCycleTime;
	wip: ReportWIP;
	/** "What shipped" — present only when requested via include_items. Deduped by item, newest first. */
	completed_items?: ReportCompletedItem[];
	completed_items_overflow_count?: number;
}

/** One item that reached a positive terminal within the window (the "what shipped" list). */
export interface ReportCompletedItem {
	ref: string; // e.g. TASK-5
	title: string;
	collection: string; // slug
	completed_at: string; // RFC3339
}

/**
 * Per-user Insights personalization for one workspace (PLAN-1628 / TASK-1634).
 * hidden_cards lists toggled-off metric-card IDs:
 * 'throughput' | 'cycle_time' | 'wip' | 'completed_by_collection' | 'status_distribution'.
 * default_window/default_collections restore the view on load (empty = surface defaults / all).
 */
export interface ReportLayout {
	hidden_cards: string[];
	default_window: ReportWindow | '';
	default_collections: string[];
}

// ─── Incremental Sync ────────────────────────────────────────────────────────

export interface ChangesResponse {
	updated: Item[];
	deleted: string[];
	server_time: number;
	collections_changed: boolean;
	/**
	 * The walk continues: ask again with `cursor=next_cursor` (BUG-3791). Until
	 * a page says false, `server_time` is not a safe next `since`.
	 */
	has_more: boolean;
	next_cursor?: string;
}

// ─── Search ──────────────────────────────────────────────────────────────────

export interface SearchResult {
	item: Item;
	/**
	 * The field the match was found in, and the one `snippet` is cut from
	 * (a `ref` hit carries the title). The server always sends it.
	 */
	matched_in: 'title' | 'content' | 'tags' | 'comment' | 'note' | 'decision' | 'ref';
	/** On a `comment` match only: the best-ranked live comment that matched. */
	comment_id?: string;
	/**
	 * On a `note` or `decision` match only: the stored id of the matching
	 * implementation note or decision-log entry (TASK-4491).
	 */
	entry_id?: string;
	snippet: string;
	rank: number;
	/** The workspace the item is in, from the server's access check (TASK-3604). */
	workspace?: { slug: string; name?: string; owner_username: string };
}

export interface SearchFacets {
	collections: Record<string, number>;
	statuses: Record<string, number>;
	workspaces?: Record<string, number>;
}

export interface SearchResponse {
	results: SearchResult[];
	total: number;
	limit: number;
	offset: number;
	facets?: SearchFacets;
}

export interface SearchFilters {
	workspace?: string;
	collection?: string;
	status?: string;
	priority?: string;
	fields?: Record<string, string>;
	limit?: number;
	offset?: number;
	sort?: 'relevance' | 'created_at' | 'updated_at' | 'title';
	order?: 'asc' | 'desc';
	/** Soft-deleted items as well as live ones (TASK-2864). */
	includeArchived?: boolean;
	/** Only items not in their collection's terminal state (TASK-5111). */
	nonTerminal?: boolean;
}

// ─── Convention Library ──────────────────────────────────────────────────────

export interface LibraryConvention {
	/** Stable identity of the built-in (TASK-3462); absent from an older server. */
	key?: string;
	title: string;
	content: string;
	category: string;
	trigger: string;
	surfaces: string[];
	enforcement: string;
	commands?: string[];
}

export interface LibraryCategory {
	name: string;
	description: string;
	conventions: LibraryConvention[];
}

export interface ConventionLibraryResponse {
	categories: LibraryCategory[];
}

// ─── Playbook Library ────────────────────────────────────────────────────────

export interface LibraryPlaybookArgument {
	name: string;
	type: string;
	required?: boolean;
	default?: unknown;
	description?: string;
	enum?: string[];
}

export interface LibraryPlaybook {
	/** Stable identity of the built-in (TASK-3462); absent from an older server. */
	key?: string;
	title: string;
	content: string;
	category: string;
	trigger: string;
	scope: string;
	/** PLAN-1377 invocation surface — kebab-case slug for `/pad <slug>` routing. */
	invocation_slug?: string;
	/** Argument spec mirroring the body's `## Arguments` section. */
	arguments?: LibraryPlaybookArgument[];
}

/**
 * A built-in's state relative to Pad's current text (TASK-3462). Derived on
 * read by the server; nothing ever updates an item on its own.
 */
export type BuiltinState = 'current' | 'update_available' | 'diverged' | 'unknown_origin' | 'unknown_entry';

/** A built-in's text: the body and the fields an update writes. */
export interface BuiltinText {
	content: string;
	fields: Record<string, unknown>;
}

/** GET /workspaces/{ws}/items/{ref}/builtin. */
export interface BuiltinStateResponse {
	key: string;
	kind?: string;
	state: BuiltinState;
	seed_hash?: string;
	library_hash?: string;
	item_hash?: string;
	/** Pad's current text, present whenever an update is on offer. */
	library?: BuiltinText;
	/** The text the item was made from, when known: seed -> library is what the LIBRARY changed. */
	seed?: BuiltinText;
	/** The item's own text, from the same read as `seq` (absent from a server before it). */
	current?: BuiltinText;
	/** The item's version token at the read; the update sends it back. */
	seq: number;
}

/** One row of GET /workspaces/{ws}/builtins. */
export interface BuiltinListEntry {
	item_id: string;
	ref?: string;
	slug: string;
	title: string;
	collection_slug: string;
	key: string;
	kind?: string;
	state: BuiltinState;
}

export interface PlaybookCategory {
	name: string;
	description: string;
	playbooks: LibraryPlaybook[];
}

export interface PlaybookLibraryResponse {
	categories: PlaybookCategory[];
}

export interface OpenChildEntry {
	ref: string;
	title: string;
	status: string;
	collection_slug: string;
}

export interface OpenChildrenDetails {
	open_children: OpenChildEntry[];
	hidden_blocker_count: number;
	done_field: string;
	attempted_value: string;
	schedule_active?: ScheduleActiveDetails;
}

export interface ScheduleActiveDetails {
	schedule_id: string;
	next_at: string | null;
}

// ─── API Error ───────────────────────────────────────────────────────────────

export interface ApiError {
	code: string;
	message: string;
	/**
	 * Optional structured details supplied by the server for codes that
	 * carry recovery information. Shape varies by code — e.g.
	 * `open_children` (IDEA-1494) returns
	 * `{ open_children: [...], hidden_blocker_count: N, done_field, attempted_value }`.
	 * `schedule_active` returns `ScheduleActiveDetails`.
	 * Consumers branching on `code` cast this to the matching shape.
	 */
	details?: Record<string, unknown>;
}

export interface AdminAnalytics {
	window_days: number;
	generated_at: string;
	signups: AdminAnalyticsSignups;
	active: AdminAnalyticsActive;
	usage: AdminAnalyticsUsage;
	plans: AdminAnalyticsPlans;
}

export interface AdminDailyPoint {
	date: string;
	count: number;
}

export interface AdminRefusalPoint extends AdminDailyPoint {
	reason: string;
}

export interface AdminAnalyticsRefusals {
	totals: Record<string, number>;
	series: AdminRefusalPoint[];
}

export interface AdminUnclaimedLive {
	total: number;
	expires_within_1d: number;
	within_7d: number;
	later: number;
}

export interface AdminAnalyticsSignups {
	human: AdminDailyPoint[];
	agent: AdminDailyPoint[];
	claimed: AdminDailyPoint[];
	expired: AdminDailyPoint[];
	refusals: AdminAnalyticsRefusals;
	unclaimed_live: AdminUnclaimedLive;
	history_since: string | null;
	recording_since: string | null;
}

export interface AdminAnalyticsActive {
	dau: number;
	wau: number;
	mau: number;
	new_active: number;
	returning_active: number;
	dau_series: AdminDailyPoint[];
}

export interface AdminTopWorkspace {
	workspace_id: string;
	slug: string;
	owner_username: string;
	events: number;
	items_created: number;
}

export interface AdminAnalyticsUsage {
	workspaces_created: AdminDailyPoint[];
	items_created: AdminDailyPoint[];
	by_surface: Record<string, number>;
	mcp_calls: number;
	top_workspaces: AdminTopWorkspace[];
}

export interface AdminAnalyticsPlans {
	by_plan: Record<string, number>;
}

// ─── Admin Billing Stats (PLAN-825) ──────────────────────────────────────────

// Returned by GET /api/v1/admin/billing-stats. Merges Stripe-derived metrics
// from the pad-cloud sidecar with local users-table aggregates. Two booleans
// drive UI presentation:
//
// - `cloud_unreachable=true`  → sidecar errored; render banner, Stripe fields
//   are zero, local fields are still valid.
// - `stripe_configured=false` → sidecar reachable but no Stripe wired up yet;
//   render "Stripe not configured" placeholder on Stripe-derived cards.
//
// `cloud_unreachable=false` AND `stripe_configured=true` → fully healthy;
// render real numbers on every card. Other combinations imply a degraded
// state — see the two bullets above.
export interface AdminBillingStats {
	stripe_configured: boolean;
	cloud_unreachable: boolean;
	customers_by_plan: Record<string, number>;
	new_signups_30d: number;
	// Accounts that became Pro in the window, by upgrade time (BUG-3591).
	upgrades_30d: number;
	active_subscriptions: number;
	mrr_cents: number;
	arr_cents: number;
	currency: string;
	churn_rate_30d: number;
	cancelled_30d: number;
	computed_at: string;
	cache_age_seconds: number;
}

// ─── Attachments ─────────────────────────────────────────────────────────────
//
// Mirrors the Go internal/models/attachment.go shape for the database row,
// plus the upload-handler response shape (AttachmentUploadResult — not all
// fields overlap with the row because the response also carries derived
// metadata like category and render_mode).

/** A row in the attachments table. */
export interface Attachment {
	id: string;
	workspace_id: string;
	item_id?: string | null; // null = orphan, eligible for GC
	uploaded_by: string;
	storage_key: string;     // "<backend>:<sha256>"
	content_hash: string;
	mime_type: string;
	size_bytes: number;
	filename: string;
	width?: number | null;
	height?: number | null;
	parent_id?: string | null;
	variant?: string | null; // "original" | "thumb-sm" | "thumb-md" | null
	created_at: string;
	deleted_at?: string | null;
}

/** Body of PATCH /api/v1/workspaces/{slug}/attachments/{id}; answers the `Attachment`. */
export interface AttachmentRenameRequest {
	filename: string;
}

/** Server response from POST /api/v1/workspaces/{slug}/attachments. */
export interface AttachmentUploadResult {
	id: string;
	url: string;
	mime: string;
	size: number;
	width?: number | null;
	height?: number | null;
	filename: string;
	category: 'image' | 'video' | 'audio' | 'document' | 'text' | 'archive' | 'other';
	render_mode: 'inline' | 'chip' | 'download';
}

/**
 * Request body for POST /api/v1/workspaces/{slug}/attachments/{id}/transform
 * (TASK-879/880). Discriminated by `operation`. Per-op params live in
 * their own fields rather than a generic args bag — keeps the wire
 * format tight and lets the type checker prove the request is well-formed.
 */
export type AttachmentTransformRequest =
	| { operation: 'rotate'; degrees: 90 | 180 | 270 }
	| { operation: 'crop'; rect: { x: number; y: number; w: number; h: number } };

/** Server response shape from /transform. Subset of AttachmentUploadResult. */
export interface AttachmentTransformResult {
	id: string;
	url: string;
	mime: string;
	size: number;
	width?: number | null;
	height?: number | null;
	filename: string;
}

/**
 * Server capability profile from GET /api/v1/server/capabilities.
 * The editor reads this once at mount and gates rotate/crop UI on
 * the image processor's reach.
 */
export interface ServerCapabilities {
	image: {
		image_formats: string[];
		can_transcode: boolean;
		max_pixels: number;
	};
}

/**
 * One currently-connected agent session — a `GET /api/v1/events/stream`
 * connection the server is holding open for the calling user (PLAN-2558 S1,
 * `internal/server/session_presence.go`).
 *
 * STALENESS, restated here because this is the type a UI holds: an entry
 * means "connected as of the last time the server could tell", not
 * "connected now". A clean disconnect deregisters immediately; an ungraceful
 * one (closed laptop, dropped network) is invisible until the next keepalive
 * write fails, up to ~30s later. On a Redis-backed deployment there is a
 * SECOND, longer window: if the server INSTANCE holding the session dies, its
 * entry survives in the shared registry until that entry's ~90s TTL lapses
 * (BUG-2698). Fine for a fire-and-forget push; NOT a
 * delivery guarantee, and consumers must not word it as one — "one session
 * connected" is honest, "this will be delivered" is not.
 *
 * `label`, `pid`, `agent` and `worker` are SELF-DECLARED by the connecting client and
 * verified against nothing. That is safe only because the list is self-scoped
 * — a lying client corrupts nobody's list but its own. Never build anything
 * on them that needs them to be true.
 */
export interface LiveSession {
	/** Sanitized, self-declared agent name. */
	agent?: string;
	/** Short worker display id (wk_3f2a), never the full worker id. */
	worker?: string;
	/** Includes legacy busy reports. Otherwise state follows armed. */
	state: 'online' | 'busy' | 'connected_not_accepting';
	/** Latest unexpired short report, timestamped on receipt by the server. */
	activity?: { state: 'busy' | 'idle'; at: string; window_seconds: number };
	/** Server-generated per CONNECTION, not per client: a reconnect (including
	 *  a Last-Event-ID resume) gets a new id. Not a stable client identity. */
	id: string;
	/** Human-meaningful name, from the client's working-directory basename.
	 *  Absent means "unlabelled" — fall back to the id, never hide the row. */
	label?: string;
	/** The client process's own pid, absent when it didn't say. Disambiguates
	 *  two sessions sharing a label; not a process the server can act on. */
	pid?: number;
	/** Whether this session declared consent to receive `pad push`
	 *  notifications (PLAN-2613). Only armed sessions actually RECEIVE a
	 *  push — the server filters delivery to them — so this is the field the
	 *  composer targets and counts. Always present (`false` for an unarmed
	 *  session), never omitted, so "connected but not accepting" is a state
	 *  the UI can show rather than infer from absence. */
	armed: boolean;
	/** When the stream opened (UTC, ISO-8601). */
	connected_at: string;
}

/** Body of GET /api/v1/sessions. `count` is redundant with `sessions.length`
 *  and is sent anyway so "is anything listening?" is a one-field read. */
export interface LiveSessionsResponse {
	sessions: LiveSession[];
	count: number;
}

/**
 * Result of POST /workspaces/{ws}/items/{slug}/push (IDEA-2544 Phase 1 /
 * PLAN-2558 S5, TASK-2588).
 *
 * `pushed: true` means the request was ACCEPTED AND PROCESSED, not
 * "delivered" (TASK-2588) — it is true even for
 * a targeted push whose id matched no live session, exactly the same shape
 * broadcast-with-no-listeners has always returned. There is no separate
 * error channel for a targeted miss; `delivered_sessions` is the delivery
 * signal, `pushed` is not one and callers must not read it as one.
 *
 * `message` echoes the server's whitespace-collapsed form, which is what
 * actually went on the wire — it may differ from what the user typed.
 *
 * `delivered_sessions` counts how many of the caller's own live sessions
 * (the S1 presence registry, GET /api/v1/sessions — narrowed by
 * `target_session_id` if the request set one) matched. It is a PREDICTION
 * snapshotted from the same registry the picker itself reads, taken BEFORE
 * the notification is published — not a delivery receipt: it carries the
 * registry's own staleness windows (up to ~30s behind an ungracefully-
 * dropped CLIENT, and on a Redis-backed deployment up to ~90s behind a dead
 * SERVER INSTANCE, whose entries expire on the shared registry's TTL — see
 * `LiveSession`) and there is still no ack from the receiving side. Callers must not present a nonzero count as
 * confirmed delivery; the 0-vs-nonzero distinction is what's load-bearing
 * — a targeted push with `delivered_sessions === 0` is a GUARANTEE it
 * reached nobody (the server skips the publish entirely in that case, so
 * there is nothing to duplicate by resending), never a race.
 *
 * OPTIONAL, not always present on the wire (mixed-version
 * hazard): the server ships embedded in the binary, so a version skew
 * between the JS a tab is running and the server it talks to can only
 * exist transiently — a stale browser tab surviving a server swap — never
 * as a real, sustained multi-version topology. That's still real enough
 * to check for: a caller that sent `target_session_id` and gets back a
 * response with no `delivered_sessions` at all is talking to a server
 * that doesn't know about targeting yet (or a proxy that stripped it).
 * Treat that as UNKNOWN, never as a confirmed miss — `=== 0` must be
 * checked explicitly, never inferred from `!delivered_sessions` or a
 * falsy check that would also match `undefined`.
 *
 * NULLABLE, and null is a THIRD state distinct from both a number and the
 * absent key above (BUG-2698): the server published a BROADCAST but could
 * not read the presence registry to count it — a Redis outage. It means
 * "published, count unknown", never "zero". A targeted push in that state
 * is refused with a 503 rather than published, so a null is always a
 * broadcast that actually went out, and there is nothing for the caller to
 * correct or resend.
 *
 * Three states, three handlings, and the falsy check that would collapse
 * them is the reason they are spelled out: `number` — a real count;
 * `null` — sent, uncountable; `undefined` (key absent) — a server that
 * predates targeting.
 */
export interface ItemPushResult {
	ref: string;
	workspace: string;
	pushed: boolean;
	message: string;
	delivered_sessions?: number | null;
}

/**
 * Consolidated quota summary returned by
 * GET /api/v1/workspaces/{ws}/storage/usage.
 *
 * `limit_bytes === -1` indicates no enforced cap — the workspace
 * is on a pro / self-hosted plan (or has no owner). Render a usage
 * counter rather than a capped bar in that case.
 *
 * `override_active === true` means the workspace owner has a
 * per-user storage_bytes override configured. The flag stays true
 * for pro/self-hosted plans even though the override doesn't change
 * the effective limit there — the admin UI uses the flag to surface
 * "(custom override)" in the user-detail view.
 */
export interface WorkspaceStorageInfo {
	used_bytes: number;
	limit_bytes: number;
	plan: string;
	override_active: boolean;
	/**
	 * What used_bytes sums (TASK-3619): this workspace, or (Pro) every
	 * workspace the owner owns, including soft-deleted ones still in the
	 * restore window.
	 */
	scope?: 'workspace' | 'account';
}

/**
 * Row shape from GET /api/v1/workspaces/{ws}/attachments. Mirrors
 * the store's AttachmentListItem — base attachment columns plus
 * LEFT JOIN'd item title / slug / collection slug for the "in
 * [[Item X]]" link in the settings page. Item fields are absent
 * for orphan attachments.
 */
export interface AttachmentListItem {
	id: string;
	workspace_id: string;
	item_id?: string | null;
	uploaded_by: string;
	storage_key: string;
	content_hash: string;
	mime_type: string;
	size_bytes: number;
	filename: string;
	width?: number | null;
	height?: number | null;
	parent_id?: string | null;
	variant?: string | null;
	created_at: string;
	deleted_at?: string | null;
	item_title?: string | null;
	item_slug?: string | null;
	/**
	 * True when the parent item is soft-deleted. The attachment is
	 * still surfaced (the bytes still count toward quota) but the
	 * UI should render "(deleted)" instead of a clickable link.
	 */
	item_deleted?: boolean;
	collection_slug?: string | null;
}

export type DeletedAttachmentRestoreBlockedReason = 'needs_edit_permission' | 'needs_editor_role';

export interface DeletedAttachmentListItem extends AttachmentListItem {
	deleted_at: string;
	can_restore: boolean;
	restore_blocked_reason?: DeletedAttachmentRestoreBlockedReason;
	restore_until: string;
	purge_at: string;
}

export interface DeletedAttachmentListResponse {
	attachments: DeletedAttachmentListItem[];
	total: number;
	limit: number;
	offset: number;
	restore_window_seconds: number;
}

export type DeletedAttachmentListResult =
	| ({ available: true } & DeletedAttachmentListResponse)
	| { available: false };

export type DeletedAttachmentListFilters = Omit<AttachmentListFilters, 'sort'> & {
	sort?: AttachmentListFilters['sort'] | 'deleted_at' | 'deleted_at_desc';
};

/**
 * Paginated response from GET /api/v1/workspaces/{ws}/attachments.
 * `total` is the count of all matching rows (across all pages); the
 * UI uses it with `limit` + `offset` to render a classic paginator.
 */
export interface AttachmentListResponse {
	attachments: AttachmentListItem[];
	total: number;
	limit: number;
	offset: number;
}

/** Filters accepted by attachments.list — translated to query params. */
export interface AttachmentListFilters {
	category?: 'image' | 'video' | 'audio' | 'document' | 'text' | 'archive' | 'other';
	item?: 'attached' | 'unattached';
	/**
	 * UUID of a specific parent item — returns only that item's attachments.
	 * Mutually exclusive with `item: 'unattached'`; combining the two yields
	 * an empty result set (see handlers_storage.go's handler doc).
	 */
	item_id?: string;
	collection?: string;
	sort?:
		| 'size'
		| 'size_desc'
		| 'filename'
		| 'filename_desc'
		| 'created_at'
		| 'created_at_desc';
	limit?: number;
	offset?: number;
}

// Connected apps (TASK-954) — one OAuth grant chain the user has
// authorized via the consent flow. The `id` is the OAuth request_id
// (chain identifier preserved across refresh-token rotations) — used
// as the URL path param for revoke + audit drilldown.
//
// allowed_workspaces: nil / undefined / ["*"] all mean "any workspace
// the user belongs to"; the page renders the appropriate badge.
// Otherwise the array is the explicit slug list the user picked at
// consent time.
//
// last_used_at and calls_30d come from the MCP audit log enrichment
// (TASK-960). last_used_at is empty when no audit entries exist for
// this connection — the page renders "—" instead of a date.
export interface ConnectedApp {
	id: string;
	client_id: string;
	client_name: string;
	logo_uri?: string;
	redirect_uris?: string[];
	allowed_workspaces?: string[] | null;
	scope_string: string;
	capability_tier: 'read_only' | 'read_write' | 'full_access' | 'unknown';
	connected_at: string;
	last_used_at?: string;
	calls_30d: number;

	// PLAN-1519 / TASK-1524 / IDEA-1517 §3: connection-level state
	// surfaced for the mutation UI. `name` empty until the user names
	// the connection (backfilled rows start blank); the three scope
	// flags default ON for backfilled connections + new-grant defaults.
	name?: string;
	may_create_workspaces?: boolean;
	all_current_workspaces?: boolean;
	// Still returned; no longer a control (BUG-3338): it follows all_current_workspaces.
	include_future_workspaces?: boolean;
}

// A delegated grant a person gave an installed app (TASK-3399): the app acts
// as them, in one workspace, with the access they chose. Listed on the
// Connected apps page read-only; it can only be revoked.
export interface AppGrant {
	id: string;
	app_name: string;
	origin: string;
	workspace: { slug: string; name: string };
	access: 'read' | 'write';
	granted_at: string;
}

// ─── Installed apps (SPEC-6 U9a, TASK-3413) ─────────────────────────────────

export type AppInstallState = 'active' | 'disabling' | 'inactive' | 'uninstalling' | 'uninstalled';

/** An install's webhook as its owner sees it (U10a/U10c). */
export interface AppWebhookStatus {
	url: string;
	/** awaiting_secret: held until the app redeems a new install code.
	 *  paused: the install is disabled, so nothing delivers (TASK-3980). */
	status: 'awaiting_secret' | 'active' | 'paused' | string;
	notice?: string;
	/** Deliveries dropped undelivered after 24 h. */
	undelivered_dropped: number;
}

export interface AppInstallSummary {
	install_id: string;
	app_name: string;
	origin: string;
	version?: string;
	state: AppInstallState;
	created_at: string;
	updated_at: string;
	webhook?: AppWebhookStatus;
}

export interface AppInstallList {
	/** False when apps are off on this server: the page says "ask your admin". */
	available: boolean;
	cloud: boolean;
	installs: AppInstallSummary[];
}

export interface AppManifestEvent {
	name: string;
	collections: string[];
}

export interface AppManifestItemAction {
	key: string;
	label: string;
	collections: string[];
	path: string;
}

export interface AppPreviewCollection {
	key: string;
	slug: string;
	name: string;
	schema: unknown;
	/** An uninstalled install of this same app left it; it is adopted. */
	adopt: boolean;
	existing?: boolean;
}

export interface AppPreviewArtifact {
	key: string;
	url: string;
	kind: string;
	destination_collection: string;
	raw_sha256: string;
	raw: string;
	normalized: { title: string; content: string; fields: Record<string, unknown> };
	normalized_sha256: string;
	/** Every field the importer dropped or changed. */
	changes: string[];
}

/** One line of an upgrade's diff (U8b2). class "auto" applies without review. */
export interface AppUpgradeDiffEntry {
	kind: 'app' | 'access' | 'url' | 'event' | 'item_action' | 'collection' | 'field' | 'artifact' | 'config' | string;
	key: string;
	change: 'added' | 'removed' | 'changed' | 'widened' | 'narrowed' | 'released' | string;
	class: 'auto' | 'review' | string;
	detail?: string;
}

/** An item an install's pack provisioned (U9b): drafts until the owner activates them. */
export interface AppInstallArtifact {
	item_id: string;
	ref?: string;
	slug: string;
	title: string;
	collection_slug: string;
	status?: string;
	version: string;
}

export interface AppUpgradeConfirmResult {
	install_id: string;
	version: string;
	items: { key: string; ref: string; status?: string }[];
}

/** What the owner reviews before installing (U8a). */
export interface AppInstallPreview {
	pending_id: string;
	expires_at: string;
	origin: string;
	manifest_url: string;
	manifest_sha256: string;
	app_id: string;
	version: string;
	title: string;
	description?: string;
	publisher: string;
	homepage?: string;
	reviewed_by_pad: boolean;
	notice: string;
	service_access: string;
	delegated_access: string;
	reads_system_collections: string;
	collections: AppPreviewCollection[];
	events: AppManifestEvent[];
	webhook_url?: string;
	item_actions: AppManifestItemAction[];
	artifacts: AppPreviewArtifact[];
	redirect_uris: string[];
	docs?: string;
	upgrade?: {
		install_id: string;
		from_version: string;
		from_manifest_sha256: string;
		diff: AppUpgradeDiffEntry[];
		review_required: boolean;
		notice: string;
	};
}

/** The install code the owner hands to the app. Shown once. */
export interface AppInstallCode {
	install_id: string;
	install_code: string;
	expires_at: string;
	notice: string;
}

export interface AppInstallConfirmResult extends AppInstallCode {
	items: { key: string; ref: string; status?: string }[];
}

export interface AppInstallStateResult {
	install_id: string;
	state: AppInstallState;
	install_code?: string;
	expires_at?: string;
	notice?: string;
	webhook?: AppWebhookStatus;
	/** GET only: the items its pack provisioned. */
	artifacts?: AppInstallArtifact[];
}

// ─── Helper functions ────────────────────────────────────────────────────────

export function parseFields(item: Item): Record<string, any> {
	try {
		return JSON.parse(item.fields);
	} catch {
		return {};
	}
}

/**
 * Parse an item's `tags` JSON-array string into a clean string[]: tolerant of
 * empty/garbage (returns []), drops non-strings, and dedupes case-insensitively
 * keeping the first-typed casing. The write path doesn't enforce per-item tag
 * uniqueness, so deduping here keeps rendering keys unique and display tidy.
 */
export function parseTags(item: Pick<Item, 'tags'> | null | undefined): string[] {
	if (!item?.tags) return [];
	try {
		const parsed = JSON.parse(item.tags);
		if (!Array.isArray(parsed)) return [];
		const seen = new Set<string>();
		const out: string[] = [];
		for (const t of parsed) {
			if (typeof t !== 'string') continue;
			const key = t.toLowerCase();
			if (seen.has(key)) continue;
			seen.add(key);
			out.push(t);
		}
		return out;
	} catch {
		return [];
	}
}

const schemaDefaults = (): CollectionSchema => ({ fields: [] });

export function parseSchema(collection: Collection): CollectionSchema {
	return normalizeSchemaForRender(parseStoredSchema(collection));
}

/**
 * The schema exactly as stored, for a WRITE that sends the schema back
 * (TASK-3539): parseSchema's render normalisation must not rewrite fields or
 * options the user never touched. Render from parseSchema, never from this.
 */
export function parseStoredSchema(collection: Collection): CollectionSchema {
	try {
		return { ...schemaDefaults(), ...JSON.parse(collection.schema) };
	} catch {
		return schemaDefaults();
	}
}

/**
 * What parseSchema's normalisation removes from a stored schema, one sentence
 * each (TASK-3539), so an editor that seeds from the normalised schema can say
 * so before a save writes the repaired form back. Empty for a clean schema.
 */
export function schemaRenderRepairs(collection: Collection): string[] {
	const stored = parseStoredSchema(collection);
	if (!Array.isArray(stored.fields)) return [];
	const out: string[] = [];
	const seen = new Set<string>();
	for (const f of stored.fields) {
		if (!f || typeof f !== 'object') continue;
		if (seen.has(f.key)) {
			out.push(`Field "${f.key}" is defined more than once; only the first definition is kept.`);
			continue;
		}
		seen.add(f.key);
		if (!Array.isArray(f.options)) continue;
		if (f.options.includes('')) out.push(`Field "${f.key}" has an empty option, which is removed.`);
		const repeated = uniqueStrings(f.options.filter((o, i) => o !== '' && f.options!.indexOf(o) !== i));
		for (const o of repeated) out.push(`Field "${f.key}" lists the option "${o}" more than once; it is kept once.`);
	}
	return out;
}

/**
 * Makes a stored schema safe for the keyed lists that render it (TASK-3539):
 * a field key appears once (the first definition wins, the server's rule in
 * library_option_widen), and a select field's options are distinct and
 * non-empty. A stored schema can hold either repeat (nothing refused them
 * before), and every field list and option list on the page is keyed by
 * them, so one repeat used to throw each_key_duplicate and blank the view.
 */
export function normalizeSchemaForRender(schema: CollectionSchema): CollectionSchema {
	if (!Array.isArray(schema.fields)) return { ...schema, fields: [] };
	const fields = uniqueBy(
		schema.fields.filter((f): f is FieldDef => !!f && typeof f === 'object'),
		(f) => f.key,
	).map((f) =>
		Array.isArray(f.options)
			? { ...f, options: uniqueStrings(f.options.filter((o) => o !== '')) }
			: f,
	);
	return { ...schema, fields };
}

const settingsDefaults = (): CollectionSettings => ({ layout: 'balanced', default_view: 'board' });

/**
 * Whether a collection's items count as work (PLAN-3535): progress, parent
 * completion, Insights and open-work counts. Absent or unparseable settings
 * mean work, as the server reads them.
 */
export function collectionTracksWork(collection: Pick<Collection, 'settings'>): boolean {
	try {
		return JSON.parse(collection.settings || '{}')?.tracks_work !== false;
	} catch {
		return true;
	}
}

/**
 * Whether a collection's items are asks of a person (IDEA-3906). Absent or
 * unparseable settings mean false, as the server reads them.
 */
export function collectionAwaitsHuman(collection: Pick<Collection, 'settings'>): boolean {
	try {
		return JSON.parse(collection.settings || '{}')?.awaits_human === true;
	} catch {
		return false;
	}
}

/**
 * Where newly created parentless items land in manual order for a collection.
 * Returns 'bottom' only on an exact match; absent, invalid, or unparseable
 * settings return 'top'.
 */
export function collectionNewItems(collection: Pick<Collection, 'settings'>): 'top' | 'bottom' {
	try {
		return JSON.parse(collection.settings || '{}')?.new_items === 'bottom' ? 'bottom' : 'top';
	} catch {
		return 'top';
	}
}

/**
 * The stored settings object, WITHOUT defaults merged in: what an editor
 * starts from when it writes settings back. The server merges a settings
 * write onto the stored settings: a key not mentioned is kept, and a null
 * deletes it.
 */
export function storedSettings(collection: Pick<Collection, 'settings'>): Record<string, unknown> {
	try {
		const v = JSON.parse(collection.settings || '{}');
		return v && typeof v === 'object' && !Array.isArray(v) ? v : {};
	} catch {
		return {};
	}
}

export function parseSettings(collection: Collection): CollectionSettings {
	try {
		return { ...settingsDefaults(), ...JSON.parse(collection.settings) };
	} catch {
		return settingsDefaults();
	}
}

export function getFieldValue(item: Item, key: string): any {
	const fields = parseFields(item);
	return fields[key];
}

export function getStatusOptions(collection: Collection): string[] {
	const schema = parseSchema(collection);
	const statusField = schema.fields.find((f) => f.key === 'status');
	return statusField?.options ?? [];
}

/** Default terminal statuses used as a fallback when a collection's schema
 * doesn't declare terminal_options. Mirrors models.DefaultTerminalStatuses
 * (internal/models/terminal.go); TestTerminalListsMatchWeb keeps them equal.
 * "Won't fix" is listed in each spelling (BUG-3546). */
export const DEFAULT_TERMINAL_STATUSES = [
	'done', 'completed', 'resolved', 'cancelled', 'rejected',
	'wontfix', 'wont-fix', "won't fix", "won't-fix",
	'fixed', 'implemented', 'archived', 'disabled', 'deprecated'
];

/** Get the terminal status options for a collection. Uses the schema's
 * terminal_options if defined, otherwise falls back to defaults. */
export function getTerminalOptions(collection: Collection): string[] {
	const schema = parseSchema(collection);
	const statusField = schema.fields.find((f) => f.key === 'status');
	return statusField?.terminal_options ?? [...DEFAULT_TERMINAL_STATUSES];
}

/** Terminal values that close WITHOUT delivering, used when a field declares no
 * abandoned_options. Mirrors models.NegativeTerminals (internal/models/terminal.go);
 * TestTerminalListsMatchWeb keeps the two lists identical. */
const NEGATIVE_TERMINALS = [
	'rejected', 'cancelled', 'canceled', 'wontfix', 'wont-fix', "won't fix", "won't-fix",
	'duplicate', 'declined', 'abandoned', 'disabled'
];

const isStrOrAbsent = (v: unknown) => v === undefined || v === null || typeof v === 'string';
const isStrArrOrAbsent = (v: unknown) =>
	v === undefined || v === null || (Array.isArray(v) && v.every((x) => typeof x === 'string'));

/** Schema fields for the done-field resolvers below, validated in ONE place.
 *
 * Stored JSON can be valid and still mistyped (`{"fields":null}`, a null
 * entry, a number inside terminal_options). Every property these resolvers
 * READ is type-checked here, so none of them can throw on stored data: any
 * entry that is not an object, or whose key, type, terminal_options or
 * abandoned_options has the wrong type, makes this return no fields and the
 * resolvers use the defaults, as Go's do when its typed unmarshal fails. A
 * null entry is dropped; Go decodes it as a zero-value field, which matches
 * no key, so the answer is the same (BUG-3195).
 *
 * NOT exact parity on corrupt data, stated rather than implied: Go rejects
 * the whole schema, or the whole settings object, when ANY decoded member is
 * mistyped, including ones read nowhere here (a field's `options`, a
 * settings `layout`). This accepts those and resolves from the members it
 * reads. Matching that would mean mirroring Go's full decoder in TypeScript;
 * the server's /progress stays the authority for a parent's numbers. */
function schemaFields(collection: Collection): FieldDef[] {
	const fields: unknown = parseSchema(collection).fields;
	if (!Array.isArray(fields)) return [];
	const ok = fields.every(
		(f) =>
			f === null ||
			(typeof f === 'object' &&
				!Array.isArray(f) &&
				isStrOrAbsent((f as FieldDef).key) &&
				isStrOrAbsent((f as FieldDef).type) &&
				isStrArrOrAbsent((f as FieldDef).terminal_options) &&
				isStrArrOrAbsent((f as FieldDef).abandoned_options))
	);
	return ok ? (fields.filter((f) => f !== null) as FieldDef[]) : [];
}

/** The collection's done field: board_group_by when it names a `select`
 * field with a safe key, otherwise `status`. Mirrors models.DoneFieldKey. */
export function doneFieldKey(collection: Collection): string {
	const raw = parseSettings(collection).board_group_by;
	const candidate = typeof raw === 'string' ? raw.trim() : '';
	if (!candidate || !/^[a-zA-Z][a-zA-Z0-9_]*$/.test(candidate)) return 'status';
	const f = schemaFields(collection).find((x) => x.key === candidate && x.type === 'select');
	return f ? candidate : 'status';
}

/** Terminal values of the collection's done field, or the defaults.
 * Mirrors models.TerminalValuesForDoneField. */
export function doneFieldTerminalOptions(collection: Collection): string[] {
	const key = doneFieldKey(collection);
	const f = schemaFields(collection).find((x) => x.key === key && x.type === 'select');
	return f?.terminal_options?.length ? [...f.terminal_options] : [...DEFAULT_TERMINAL_STATUSES];
}

/** The collection's ABANDONED values: terminal values of its done field that
 * close an item without delivering it. The field's own abandoned_options when
 * it declares any, otherwise its terminal values that are in
 * NEGATIVE_TERMINALS. Mirrors models.AbandonedValuesForDoneField, which the
 * server's progress uses to leave such children out of done and total
 * (BUG-3195). */
export function getAbandonedOptions(collection: Collection): string[] {
	const key = doneFieldKey(collection);
	const f = schemaFields(collection).find((x) => x.key === key);
	const terminal = doneFieldTerminalOptions(collection);
	const declared = (f?.abandoned_options ?? []).map((v) => v.trim().toLowerCase());
	if (declared.length) return terminal.filter((v) => declared.includes(v.trim().toLowerCase()));
	return terminal.filter((v) => NEGATIVE_TERMINALS.includes(v.trim().toLowerCase()));
}

/** getAbandonedOptions for callers with no collection context. */
export const DEFAULT_ABANDONED_STATUSES = DEFAULT_TERMINAL_STATUSES.filter((v) => NEGATIVE_TERMINALS.includes(v));

/** Check if a status value is terminal (finalized) for a given collection. */
export function isTerminalStatus(status: string, collection: Collection): boolean {
	return getTerminalOptions(collection).includes(status);
}

/** Check if a status value is terminal using the default fallback list.
 * Use when no collection context is available. */
export function isTerminalStatusDefault(status: string): boolean {
	return DEFAULT_TERMINAL_STATUSES.includes(status);
}

export function formatItemRef(item: Pick<Item, 'item_number' | 'collection_prefix'>): string | null {
	if (!item.item_number) return null;
	const prefix = item.collection_prefix || '';
	return prefix ? `${prefix}-${item.item_number}` : `#${item.item_number}`;
}

/** Build the URL path segment for an item: uses PREFIX-NUMBER ref if available, falls back to slug. */
export function itemUrlId(item: Item): string {
	return formatItemRef(item) ?? item.slug;
}

/**
 * The minimal, non-`Item` description of a navigation target a content-link
 * surface hands to `ItemDetail`'s `onOpenTarget` callback (PLAN-2154
 * Architecture B). Link surfaces — relationships, breadcrumb, editor wiki-
 * links, the graph drawer — carry only href/ref/collection metadata about
 * the item they point at, NEVER a full `Item` (fetching one just to link to
 * it would defeat the point). `resolvePaneTarget`
 * (`#lib/collections/paneTarget.ts`) turns a `PaneTarget` into the canonical
 * `?item=` value the pane controller (`navigatePaneTo`) expects.
 *
 * At least one of `ref` / `slug` / `href` should be set for the target to be
 * resolvable; `ref` is preferred over `slug` over an `href`'s trailing path
 * segment, mirroring `itemUrlId`/`formatItemRef`'s own ref-over-slug
 * preference. `collectionSlug` is carried for future collection-aware
 * routing / cross-collection guards — resolution itself doesn't need it,
 * since the canonical `?item=` value is workspace-unique.
 */
export interface PaneTarget {
	/** Canonical PREFIX-NUMBER ref, e.g. "TASK-5". */
	ref?: string;
	/** Item slug, used when no `ref` is available. */
	slug?: string;
	/** A SAME-WORKSPACE internal item URL, e.g. "/alice/myws/tasks/TASK-5"
	 *  (only its trailing path segment — the ref-or-slug — is used). A
	 *  cross-workspace resolver URL (`/-/r/{workspace}/{ref}`) is NOT
	 *  resolvable through this field — `resolvePaneTarget` refuses it rather
	 *  than risk opening the wrong item; that link shape should bypass pane
	 *  interception and navigate normally. */
	href?: string;
	/** The target item's collection slug, if known. */
	collectionSlug?: string;
}

/**
 * The resolved identity of the item an `ItemDetail` has actually LOADED, once
 * its loaded item matches the requested ref/slug (the same switch boundary as
 * `itemMatchesRef` / scroll-readiness). Emitted via `ItemDetail`'s `onIdentity`
 * callback (PLAN-2154 Architecture E bullet 4 / TASK-2173) so a host can enforce
 * the `?item == master` guard even when a slug-path and a ref-query alias the
 * same item — the full-page pane host (TASK-2174) compares its `?item=` target
 * against all three fields before mounting a pane. `null` while unresolved.
 */
export interface ResolvedItemIdentity {
	/** Stable item UUID. */
	id: string;
	/** Canonical PREFIX-NUMBER ref, e.g. "TASK-5". */
	ref: string;
	/** Item slug. */
	slug: string;
}

// Decision provider settings (TASK-3121) — GET/PUT /admin/decision-provider.
// The API key is never returned, masked or otherwise: only api_key_set.
// Apps (SPEC-6; TASK-3980 item 1): GET/PUT /api/v1/admin/apps. `available`
// is `enabled` plus the https OAuth issuer apps need; on Cloud the PUT is
// operator-managed.
export interface AppsSettings {
	enabled: boolean;
	available: boolean;
	https_issuer: boolean;
	cloud: boolean;
}

// MCP over HTTP (PLAN-2310 DR-2 / DR-7): GET/PUT /api/v1/admin/mcp.
export interface MCPSettings {
	enabled: boolean;
	/** Where `enabled` comes from. `environment` and `cloud` are locked. */
	source: 'setting' | 'environment' | 'cloud';
	locked: boolean;
	readiness: {
		origin: string;
		origin_var?: string;
		mcp_url: string;
		auth_server_url: string;
		https: boolean;
		/** `["oauth","pat"]` on https, `["pat"]` on http, `[]` with no usable origin. */
		auth_methods: string[];
		/** "VARIABLE value is not usable: reason" lines. */
		problems: string[];
		state: 'on' | 'off' | 'blocked';
		blocked?: string;
		/** What would work again if MCP were turned on; turning it off revokes nothing. */
		resume: { oauth_connections: number; pats: number };
	};
}

export interface DecisionSettings {
	/** What the running server uses. */
	effective: { enabled: boolean; provider: string; model: string; api_key_set: boolean };
	/** The instance-admin setting as saved; a field the environment sets overrides it. */
	stored: { provider: string; enabled: boolean | null; model: string; api_key_set: boolean };
	/** Fields the server environment sets; the page disables those inputs. */
	env: { provider: boolean; api_key: boolean; model: boolean };
	/** Pad Cloud: the operator configures this via the environment only. */
	read_only: boolean;
	/** Why a configured provider is not running, when it is not. */
	error?: string;
	/** The saved key cannot be read; a key from the environment or config file may be in force instead. */
	stored_key_error?: string;
}

export interface DecisionSettingsInput {
	provider?: 'typesafe' | 'none';
	enabled?: boolean;
	model?: string;
	api_key?: string;
	clear_api_key?: boolean;
}

/**
 * One browser tab's position in its own sequence of content writes (BUG-3080).
 * `tab` is a random id minted per PAGE LOAD — never a session or user id — and
 * `n` only rises. The server refuses a write whose `n` is below one it already
 * applied for the same (item, tab), so an older PATCH that lands last cannot
 * put old text back. Stamped by `nextClientWrite()`.
 */
export interface ClientWriteStamp {
	tab: string;
	n: number;
}

/**
 * An installed app's item action offered on an item (SPEC-6 U11, TASK-3414):
 * GET /workspaces/{ws}/items/{ref}/app-actions. Shape frozen with U9.
 */
export interface ItemAppAction {
	install_id: string;
	app_title: string;
	action_key: string;
	label: string;
}

/**
 * An installed app's bot principal on the workspace members list
 * (`apps`, TASK-3392). Never in `members`, and not a seat.
 */
export interface WorkspaceApp {
	id: string;
	display_name: string;
	app_name?: string;
	role: string;
}

// ── In-app tutorials (TASK-3452) ─────────────────────────────────────────

export interface TutorialChapter {
	/** Seconds from the start of the video. */
	t: number;
	title: string;
}

/** A tutorial from GET /tutorials (Pad Cloud only). */
export interface TutorialEntry {
	slug: string;
	title: string;
	summary?: string;
	path?: string;
	/** null until the video is uploaded. */
	youtube_id: string | null;
	/** null for a tutorial that is planned but not made yet. */
	seconds: number | null;
	/** A same-origin poster path, or null. */
	poster: string | null;
	chapters?: TutorialChapter[];
	/** The tutorial's page on getpad.dev (it has the transcript). */
	url?: string;
	next?: string | null;
}

export interface TutorialPath {
	id: string;
	title: string;
	blurb: string;
}

export interface TutorialsResponse {
	/** false when the server could not fetch the catalog; the UI links out. */
	available: boolean;
	paths: TutorialPath[];
	tutorials: TutorialEntry[];
	demos: TutorialEntry[];
}

/** One-time UI suggestions the user dismissed (models.UIDismissalKeys). */
export type UIDismissalKey = 'tutorials.console' | 'tutorials.launchpad' | `tz-mismatch:${string}|${string}`;

/**
 * The caller's push notification settings (models.NotificationSettings).
 * PUT replaces all seven; the server refuses a body missing or adding a key.
 */
export interface NotificationSettings {
	push_enabled: boolean;
	notify_assigned: boolean;
	notify_comments: boolean;
	notify_replies: boolean;
	notify_reminders: boolean;
	notify_mentions: boolean;
	include_agent_activity: boolean;
}

export interface UIDismissalsResponse {
	dismissed: UIDismissalKey[];
}

/**
 * What became of a keyed workspace import (BUG-3475), from
 * `GET /workspaces/import-status?key=`. `workspace_*` and `owner_username`
 * are present only for `complete` and `kept`, the states with a workspace to
 * open.
 */
export interface ImportOutcome {
	state: 'running' | 'complete' | 'kept' | 'removed' | 'not_created' | 'unknown';
	workspace_slug?: string;
	workspace_name?: string;
	owner_username?: string;
}

/**
 * An archived collection, from `GET /workspaces/{ws}/archived-collections`
 * (TASK-2189). Archiving hides the collection and its items; nothing is
 * deleted, and `api.collections.restore` brings both back.
 */
/** TASK-2188: GET /collections/{slug}/field-usage. */
export interface CollectionFieldUsage {
	fields: Record<string, { items: number; values?: Record<string, number> }>;
}

export interface ArchivedCollection {
	id: string;
	name: string;
	slug: string;
	prefix: string;
	icon?: string;
	item_count: number;
	archived_at: string;
}

// ── Needs you (TASK-3923, IDEA-3906 unit A6) ───────────────────────────────
// Mirrors the Go JSON tags in internal/needs/needs.go and
// internal/server/handlers_me_needs.go.

export type NeedsSort = 'age' | 'importance' | 'simplicity';
export type NeedsView = 'active' | 'hidden';

export interface NeedsWorkspaceLabel {
	slug: string;
	name: string;
	owner_username: string;
}

export interface NeedsItemInfo {
	ref: string;
	title: string;
	collection: string;
	collection_slug: string;
	status?: string;
	priority?: string;
	created_at: string;
	updated_at: string;
	path: string;
	/** The item's seq when the list was read: sent as expected_seq on a reassignment from the row (TASK-4643). */
	seq: number;
}

export interface NeedsWhy {
	rule: 'asked' | 'mentioned' | 'assigned' | 'due' | 'admin_fallback' | string;
	text: string;
	by?: string;
	at?: string;
	comment_id?: string;
}

export interface NeedsBecause {
	kind: 'human_task' | 'mention' | 'due' | string;
	at: string;
	by?: string;
	comment_id?: string;
}

/** What the person had seen of an item; echoed back verbatim on dismiss/defer/not-mine. */
export interface NeedsSnoozeMarker {
	seen_comment_at: string;
	seen_comment_ids: string[];
	seen_transition_seq: number;
	/** Read by "not mine" only (TASK-4643): when the list was read, the item's collection, and the caller's own id when it is assigned to them. */
	seen_at?: string;
	seen_collection_id?: string;
	seen_assignee_id?: string;
}

export interface NeedsSnooze {
	item_id: string;
	workspace_id: string;
	kind: 'dismiss' | 'defer';
	defer_until?: string;
	marker: NeedsSnoozeMarker;
	created_at: string;
	holds: boolean;
}

/** The caller's "not mine" on an item (TASK-4643). `source` is how the write authenticated. */
export interface NeedsNotMine {
	item_id: string;
	workspace_id: string;
	marker: NeedsSnoozeMarker;
	source: 'web' | 'cli';
	created_at: string;
}

export interface NeedsScore {
	value: number;
	why?: string[];
}

/**
 * What the item is waiting on, as the row's person may see it (TASK-4643):
 * the kind and the rule only, never a role id or anyone else's id. A row is
 * only built for `person`, `people` or `owners`.
 */
export interface NeedsWaitingOn {
	kind: 'person' | 'people' | 'role' | 'owners' | 'none' | string;
	rule: 'asked' | 'mentioned' | 'assigned' | 'due' | 'role' | 'admin_fallback' | 'none' | string;
}

export interface NeedsRow {
	workspace: NeedsWorkspaceLabel;
	item: NeedsItemInfo;
	why: NeedsWhy;
	because: NeedsBecause[];
	waiting_on: NeedsWaitingOn;
	waiting_since: string;
	marker?: NeedsSnoozeMarker;
	snooze?: NeedsSnooze;
	/** Set only while the caller's "not mine" holds. */
	not_mine?: NeedsNotMine;
	/** The caller's own edit right on the item (absent from a server before TASK-4643). */
	can_edit?: boolean;
	importance?: NeedsScore;
	simplicity?: NeedsScore;
}

export interface NeedsWorkspaceCount extends NeedsWorkspaceLabel {
	count: number;
}

export interface NeedsResponse {
	rows: NeedsRow[];
	next_cursor?: string;
	total: number;
	hidden: number;
	workspaces: NeedsWorkspaceCount[];
	degraded?: string[];
}

export interface NeedsListParams {
	sort?: NeedsSort;
	view?: NeedsView;
	workspace?: string;
	limit?: number;
	cursor?: string;
}

export interface NeedsNotMineRequest {
	marker?: NeedsSnoozeMarker;
}

export type NeedsSnoozeRequest =
	| { kind: 'dismiss'; marker?: NeedsSnoozeMarker }
	| { kind: 'defer'; defer_until: string; marker?: NeedsSnoozeMarker };

// ── Chat (TASK-4039 / TASK-4044) ─────────────────────────────────────────────
// Wire shapes of /api/v1/me/conversations*, mirroring internal/server/handlers_chat_dto.go
// and handlers_chat_enrich.go. Chat is global (no workspace); `number` is the
// owner's namespace, not a global id.

/** `Conv`: a conversation as the create route returns it. */
export interface ChatConversation {
	id: string;
	number: number;
	kind: 'direct' | 'group';
	title: string;
	agent_key: string;
	last_seq: number;
	created_at: string;
	updated_at: string;
}

/** `ConvDetail` plus `delivered_seq` (single-conversation GET only) and the
 *  optional `last_message` (inbox rows only). */
export interface ChatConversationSummary extends ChatConversation {
	read_seq: number;
	unread: number;
	/** Present on `GET /me/conversations/{n}`; inbox rows omit it. */
	delivered_seq?: number;
	/** Inbox rows only; excerpt, never a full body. */
	last_message?: ChatLastMessage;
}

export interface ChatLastMessage {
	seq: number;
	author_agent_key: string;
	author_is_human: boolean;
	excerpt: string;
	deleted: boolean;
	created_at: string;
}

/** The store's bounded preview of the message a reply quotes. */
export interface ChatQuote {
	seq: number;
	author_agent_key: string;
	author_is_human: boolean;
	excerpt: string;
	deleted: boolean;
}

export interface ChatMessage {
	id: string;
	conversation_id: string;
	seq: number;
	author_agent_key: string;
	author_is_human: boolean;
	mine: boolean;
	source: string;
	/** Empty for a tombstone (`deleted: true`). */
	body: string;
	reply_to_seq?: number;
	reply_to?: ChatQuote;
	/** Omitted when absent or no longer visible to the reader. */
	context_workspace?: { slug: string; name: string };
	created_at: string;
	deleted: boolean;
	deleted_at?: string;
	/**
	 * TASK-4317: present only on the reader's own live messages that a monitor
	 * acknowledged printing into an agent session. Absent means unconfirmed.
	 */
	received?: ChatReceipt;
}

/**
 * A delivery receipt (TASK-4317): `at` is when Pad recorded the first
 * acknowledgement (server time), `sessions` the distinct receiving sessions,
 * a lower bound. It says "received", nothing stronger.
 */
export interface ChatReceipt {
	at: string;
	sessions: number;
}

/** `restricted` and `unresolved` carry neither title nor collection_slug. */
export interface ChatRef {
	workspace: string;
	ref: string;
	state: 'visible' | 'restricted' | 'unresolved';
	title?: string;
	collection_slug?: string;
}

export interface ChatMessagesResponse {
	messages: ChatMessage[];
	oldest_seq: number;
	newest_seq: number;
	last_seq: number;
	read_seq: number;
	has_more: boolean;
	refs: ChatRef[];
	refs_truncated: boolean;
}

export interface ChatSendResponse {
	message: ChatMessage;
	replayed: boolean;
	refs: ChatRef[];
	refs_truncated: boolean;
}

/** One row of `GET /me/chat/unread` (only rows with unread > 0). */
export interface ChatUnread {
	conversation_id: string;
	number: number;
	agent_key: string;
	unread: number;
	last_seq: number;
	read_seq: number;
	delivered_seq: number;
}

export interface ChatUnreadResponse {
	conversations: ChatUnread[];
	total: number;
}

export interface ChatConversationsResponse {
	conversations: ChatConversationSummary[];
	unread_total: number;
}

export interface AgendaForecast {
 schedule_id: string;
 item_ref: string;
 item_title: string;
 collection: string;
 day: string;
 all_day?: boolean;
 audience?: 'human' | 'agent' | 'both';
 agent_role_name?: string;
 agent_role_slug?: string;
 forecast: CommitmentForecastSummary;
 workspace?: string;
 workspace_name?: string;
 owner_username?: string;
}

/** Read-time account identity of the current occurrence acknowledgement. */
export interface AcknowledgedBy {
 user_id: string;
 name: string;
 actor: 'user' | 'agent';
 agent_name?: string;
}

export interface AgendaEntry {
 snoozed_until?: string;
 agent_role_name?: string;
 agent_role_slug?: string;
 forecast?: CommitmentForecastSummary;
	type: 'schedule' | 'date' | 'created' | 'completed';
	at: string;
	day: string;
	item_ref: string;
	/** The item's id, on every row tied to an item (TASK-4678). */
	item_id?: string;
	item_title: string;
	collection: string;
	workspace?: string;
	workspace_name?: string;
	owner_username?: string;
	wall?: string;
	all_day?: boolean;
	floating?: boolean;
	state?: 'outstanding' | 'acknowledged' | 'scheduled' | 'done' | 'skipped' | 'moved' | 'missed' | 'lapsed' | 'unrecorded';
 acknowledged_at?: string;
 acknowledged_by?: AcknowledgedBy;
	roles?: CommitmentRoles;
 occurrence_key?: string;
	roles_origin?: 'native' | 'legacy_backfill';
	audience?: 'human' | 'agent' | 'both';
	schedule_id?: string;
	field?: string;
	date?: string;
	/** On a date entry: the item's ends_on value, verbatim, when it has one (TASK-4678). */
	ends_on?: string;
	fired?: boolean;
	overdue?: boolean;
	resolved_at?: string;
	actor?: string;
	comment_id?: string;
	missed_count?: number;
	stale?: boolean;
	/** One line on the moves and snoozes of a due occurrence, plain text. Absent when it was never moved. */
	moves_summary?: string;
}

/** One local day of the /me/agenda counts series (TASK-4244). */
export interface AgendaDayCount {
	day: string;
	/** Items that reached a positive terminal value that day. */
	completed: number;
	/** Items still open at the day's end. */
	open: number;
	/** Of the items open at the window's start, how many are still open at the day's end. */
	burndown: number;
}

export type AgendaWorkEntry = Omit<AgendaEntry, 'type' | 'at' | 'day'> & {
 type: 'item' | 'schedule'; at?: string; day?: string;
 /** outstanding | target_passed | deadline_still_owed | schedule_ended (priority); unplaced (no date); waiting | blocked_needs_decision. */
 rank?: 'high' | 'normal' | 'low' | 'unranked'; reason: string;
 /** On a schedule_ended row (TASK-4537): when the open item's schedule ended. */
 ended_at?: string;
};

export interface AgendaCountsResponse {
	from: string;
	to: string;
	tz: string;
	timezone_note?: string;
	counts?: AgendaDayCount[];
	counts_truncated?: boolean;
}

export interface AgendaResponse {
 forecasts?: AgendaForecast[];
 forecasts_complete?: boolean;
 /** Present when workspace no_date is not listed without a recipient filter. */
 no_date_scope?: 'personal_only';
 window_complete: boolean;
 priority_list: AgendaWorkEntry[];
 priority_list_complete: boolean;
 waiting_on: AgendaWorkEntry[];
 waiting_on_complete: boolean;
 no_date: AgendaWorkEntry[];
 no_date_complete: boolean;
	from: string;
	to: string;
	tz: string;
	audience?: 'human' | 'agent' | 'all';
	timezone_note?: string;
	entries: AgendaEntry[];
	truncated?: boolean;
	next_from?: string;
	/** /me/agenda only. Absent when counts_truncated: a partial series is never sent. */
	counts?: AgendaDayCount[];
	counts_truncated?: boolean;
	events_truncated?: boolean;
	unavailable?: { item_ref: string; code: string; workspace?: string; owner_username?: string }[];
	unexpanded?: {
		schedule_id: string;
		item_ref: string;
		item_title: string;
		collection: string;
			audience?: 'human' | 'agent' | 'both';
		reason: 'scan_limit';
		workspace?: string;
		owner_username?: string;
	}[];
}

/** GET /me/completed. When `complete` is false the read was cut: `total` is absent, never partial. */
export interface MeCompletedResponse {
	from: string;
	to: string;
	tz: string;
	timezone_note?: string;
	complete: boolean;
	total?: number;
	/** The newest completed rows, newest first; empty unless a limit was asked for. */
	entries: AgendaEntry[];
}

export type ScheduleResolveState = 'done' | 'skip' | 'snooze' | 'move' | 'ack';

export interface CommitmentResolveRequest {
 confirm_past_deadline?: boolean;
 actual_done_at?: string;
	occurrence_at: string;
	state: ScheduleResolveState;
	comment?: string;
	until?: string;
	/** done/skip: end the schedule on its last occurrence while the item stays open (TASK-4537). */
	end_schedule?: boolean;
	/** done/skip: end the schedule on its last occurrence while the item stays open and dismiss it from Outstanding (TASK-4806). */
	dismiss_ended?: boolean;
}

/** details of a 409 item_still_open: the done or skip would end an open item's schedule (TASK-4537). */
export interface ItemStillOpenDetails {
	state: 'done' | 'skip';
	occurrence_at: string;
	done_field: string;
	item_status: string;
	/** The done field's delivering closes, in the field's option order. */
	close_options: string[];
	/** The occurrence has fired and is not acknowledged: ack is an alternative. */
	ack_available: boolean;
}

export interface CommitmentRoles {
 target: string | null;
 earliest: string | null;
 deadline: string | null;
 deadline_behavior: 'lapses' | 'stays_owed' | null;
 occupied_until: string | null;
 outcome: string;
 roles_origin: 'native' | 'legacy_backfill';
}

/** The schedule row's own stored role offsets (days + seconds from the seed wall), the base a PATCH merges against. Overrides and links never change them. */
export interface CommitmentRoleOffsets {
 target_days: number;
 target_secs: number;
 earliest_days: number | null;
 earliest_secs: number | null;
 deadline_days: number | null;
 deadline_secs: number | null;
 occupied_days: number | null;
 occupied_secs: number | null;
}

export interface CommitmentForecastSummary {
 value: string;
 set_by: string;
 set_by_name?: string;
 set_by_kind: 'user' | 'agent';
 set_at: string;
 source: string;
}
export interface ForecastEvent {
 id?: string;
 action: 'set' | 'clear';
 value: string;
 prev_value: string;
 set_by: string;
 set_by_kind: 'user' | 'agent';
 source: string;
 recorded_at: string;
}
export interface CommitmentForecast extends CommitmentForecastSummary {
 passed: boolean;
 history: ForecastEvent[];
}
export interface MilestoneChild {
 item_ref: string;
 kind: 'child' | 'waiver';
 close_state: 'open' | 'done' | 'abandoned' | 'missing';
 done_value?: string;
 counts: boolean;
 waived: boolean;
 reason?: string;
 added_by: string;
 added_at: string;
}
export interface CommitmentMilestone {
 children: MilestoneChild[];
 counted: number;
 total: number;
 waivers: number;
 result: 'completed' | 'pending' | 'unknown' | null;
 completed_at?: string;
 evidence_changed: boolean | null;
 changes: {item_ref: string; was: string; now: string; reopened?: boolean}[];
 evidence: {item_ref: string; kind: 'child' | 'waiver'; close_state: string; done_value?: string; recorded_at: string}[];
 history: {item_ref: string; kind: 'child' | 'waiver'; reason?: string; added_by: string; added_at: string; removed_by: string; removed_at: string}[];
}

export interface ScheduleLastResolution {
 resolution_id?: string;
 occurrence_key?: string;
 state?: string;
 can_reopen: boolean;
 reopen_code?: 'reopen_unavailable' | 'reopen_not_supported' | 'reopen_conflict' | 'reopen_dependency' | 'reopen_deadline_passed' | 'schedule_error';
}
export interface CommitmentReopenRequest { resolution_id: string }
export interface CommitmentReopenResult {
 commitment: ItemCommitmentView;
 reopen: { resolution_id: string; change_id: string; occurrence_key: string; previous_state: string; missed_removed: number; comment_id?: string };
}
export interface ItemCommitmentView {
 /** GET only: whether this caller may POST/PATCH this item's commitment. A display hint; mutations re-check. Absent means false. */
 editable?: boolean;
 /** Optimistic-concurrency token; send back as expected_revision. Absent on the resolve response. */
 commitment_revision?: string;
 last_resolution?: ScheduleLastResolution;
 forecast: CommitmentForecast | null;
 milestone: CommitmentMilestone;
 links: CommitmentLink[];
 gates: CommitmentGateView;
 conflicts?: CommitmentDateConflict[];
 schedule_id: string;
 item_id: string;
 item_ref: string;
 roles: CommitmentRoles;
 /** Absent once the schedule has ended (as roles are null); absent means no Edit is offered. */
 role_offsets?: CommitmentRoleOffsets;
 occurrence_key?: string;
 /** One line on the outstanding occurrence's moves and snoozes, plain text. Absent when it was never moved. */
 moves_summary?: string;
 journal: CommitmentChange[];
 /** Older `ack` rows left out of `journal`, which carries the newest 50; absent when none. */
 journal_acks_omitted?: number;
 id: string;
 dtstart: string;
 tz?: string;
 floating: boolean;
 rrule?: string;
 rdates: string[];
 exdates: string[];
 anchor: 'calendar' | 'completion';
 audience: 'human' | 'agent' | 'both';
 lead_minutes: number;
 next_occurrence?: { at: string; wall: string; state: 'outstanding' | 'acknowledged'; acknowledged_at?: string; acknowledged_by?: AcknowledgedBy };
 next_override_at?: string;
 snoozed_until?: string;
 missed_count?: number;
 missed_truncated?: boolean;
 stale?: boolean;
 ended_at?: string;
 /** When an editor dismissed the ended schedule from Outstanding (TASK-4537). */
 ended_dismissed_at?: string;
 error_code?: string;
 reminder_id?: string;
 created_at: string;
 updated_at: string;
 timezone_note?: string;
}

export interface CommitmentChange {
 reversed_by?: string;
 id: string;
 change_type: string;
 occurrence_key?: string;
 role?: string;
 before_json?: string;
 after_json?: string;
 actor: string;
 reason?: string;
 reason_source: string;
 root_change_id: string;
 parent_change_id?: string;
 recorded_at: string;
}

export interface CommitmentResolveResult {
	commitment: Omit<ItemCommitmentView, 'last_resolution'>;
	resolution: { occurrence_at: string; state: ScheduleResolveState; comment_id?: string; missed_recorded: number; warning?: 'target_after_deadline'; item_still_open?: boolean; ended_dismissed?: boolean; /** Snooze and move only. */ moves_summary?: string; /** Snooze and move without a comment only. */ reason_hint?: string };
}

export interface ItemCopySchedule {
 carried: boolean;
 history_dropped: number;
 changes_dropped: number;
 forecast_dropped: number;
 children_dropped: number;
 links_dropped: number;
 gates_dropped: number;
 skipped?: { reason: string };
}

export type CommitmentLinkRole = 'target' | 'earliest' | 'deadline' | 'occupied_until';
export type CommitmentLinkOffset =
 | { mode: 'elapsed'; elapsed_secs?: number }
 | { mode: 'civil'; days?: number; clock_secs?: number; all_day?: boolean; zone?: string };

export interface CommitmentLink {
 id: string;
 parent_item_id: string;
 parent_role: CommitmentLinkRole;
 child_item_id: string;
 child_role: CommitmentLinkRole;
 offset: CommitmentLinkOffset;
 cancel_policy: CommitmentCancelPolicy;
 created_at: string;
 updated_at: string;
}
export interface CommitmentGate {
 id: string;
 blocked_item_id: string;
 blocker_item_id: string;
 outcome: 'pending' | 'succeeded' | 'cancelled' | 'lapsed' | 'skipped';
 opened_at?: string;
 created_at: string;
}
/** POST .../commitment. Never kind, dtend, every, tz or floating: the server pins the account zone (UTC when none). */
export interface CommitmentCreateRequest {
 dtstart: string;
 rrule?: string;
 /** With a bare-date dtstart: the server places it at the caller's day start (TASK-4699). The web never sends it; its "Start of my day" button fills the time instead. */
 day_start?: boolean;
 roles: { target_days: 0; target_secs: 0 } & ({} | { deadline_days: number; deadline_secs: number; deadline_behavior: 'lapses' | 'stays_owed' });
}
/** PATCH .../commitment: only the members being changed. rrule null clears recurrence. */
export interface CommitmentUpdateRequest {
 dtstart?: string;
 /** As on CommitmentCreateRequest; never sent by the web. */
 day_start?: boolean;
 rrule?: string | null;
 roles?: Partial<{
  earliest_days: number | null; earliest_secs: number | null;
  deadline_days: number | null; deadline_secs: number | null; deadline_behavior: 'lapses' | 'stays_owed' | null;
  occupied_days: number | null; occupied_secs: number | null;
  target_days: number; target_secs: number;
 }>;
 expected_revision?: string;
}
export interface CommitmentGateView {
 /** Top level of GET .../commitment/gates only, about the path item; the nested view.gates never carries it. Absent means false. */
 editable?: boolean;
 state: 'released' | 'waiting' | 'blocked_needs_decision';
 gates: CommitmentGate[];
 unresolved?: string[];
 /** The gates this item blocks (the items its success releases); readable live ones only, absent when none. state and unresolved never describe them. */
 dependents?: CommitmentGate[];
}
export interface CommitmentDateConflict {
 role: CommitmentLinkRole;
 bound: CommitmentLinkRole;
 value: string;
 bound_value: string;
}
export interface CommitmentRenegotiateRequest {
 reason: string;
 scope?: 'occurrence' | 'series';
 deadline?: string;
 deadline_offset?: { deadline_days: number; deadline_secs: number };
 deadline_behavior?: 'lapses' | 'stays_owed';
 remove_deadline?: boolean;
 revision?: string;
 preview?: boolean;
 acknowledge_violations?: boolean;
 expected_revision?: string;
}

export type CommitmentCancelPolicy = 'waiting_on' | 'cancel_child_occurrence';
export interface CommitmentLinkCreateRequest {
 child: string;
 parent_role: CommitmentLinkRole;
 child_role: CommitmentLinkRole;
 offset: Required<CommitmentLinkOffset>;
 cancel_policy?: CommitmentCancelPolicy;
 preview?: boolean;
 reason?: string;
 revision?: string;
 acknowledge_violations?: boolean;
}
export interface CommitmentLinkUpdateRequest {
 offset?: Required<CommitmentLinkOffset>;
 cancel_policy?: CommitmentCancelPolicy;
 preview?: boolean;
 reason?: string;
 revision?: string;
 acknowledge_violations?: boolean;
}
export interface CommitmentMovePreviewRequest {
 role: CommitmentLinkRole;
 to: string;
 reason?: string;
 /** Omit for the occurrence default. series: target role only; the apply needs a series preview's revision. */
 scope?: 'occurrence' | 'series';
}
export interface CommitmentMoveRequest extends CommitmentMovePreviewRequest {
 confirm_past_deadline?: boolean;
 revision?: string;
 acknowledge_violations?: boolean;
}
export interface CommitmentMoveChange {
 item_id: string;
 role: CommitmentLinkRole;
 from?: string;
 to: string;
 root?: boolean;
}
export interface CommitmentMoveResult {
 past_deadline?: string;
 revision: string;
 changes: CommitmentMoveChange[];
 violations?: CommitmentMoveChange[];
 left_in_place?: CommitmentMoveChange[];
 renegotiates_deadline?: boolean;
 /** Series moves only: the root's target offset from applies_from (the outstanding occurrence key) onward. */
 series?: { applies_from: string; current_offset: { target_days: number; target_secs: number }; new_offset: { target_days: number; target_secs: number } };
 /** Applied target moves only: the item's one-line move history. */
 moves_summary?: string;
 /** Applied target moves without a reason only. */
 reason_hint?: string;
}
export interface CommitmentLinkWriteResult {
 link: CommitmentLink | null;
 moved: CommitmentMoveResult;
}
export interface CommitmentGateCreateRequest { blocker: string }

export interface CommitmentRenegotiationPreview {
 scope: 'occurrence' | 'series';
 occurrence_key: string;
 applies_from: string;
 current_deadline: string | null;
 new_deadline: string | null;
 current_deadline_behavior: 'lapses' | 'stays_owed' | null;
 new_deadline_behavior: 'lapses' | 'stays_owed' | null;
 current_offset: { deadline_days: number; deadline_secs: number } | null;
 new_offset: { deadline_days: number; deadline_secs: number } | null;
 miss_recorded_first: boolean;
 miss_occurrence_key: string | null;
 lapses_on_apply: boolean;
 keeps_deadline_override: boolean;
 clears_deadline_overrides: boolean;
}
export interface CommitmentRenegotiationResult {
 preview: CommitmentRenegotiationPreview;
 revision: string;
 cascade?: CommitmentMoveResult;
}

/** A live device sign-in request; the user agent is the requester's own claim. */
export interface CLIActivationLookup {
 kind: 'cli_login';
 requester_ip: string;
 requester_user_agent: string;
 created_at: string;
 expires_at: string;
}

/** Names are untrusted text chosen by the agent. Lookup does not consume a claim. */
export interface AgentClaimLookup {
 kind: 'agent_claim';
 agent_name: string;
 workspace_name: string;
 item_count: number;
 created_at: string;
 expires_at: string;
 paused_playbooks: number;
 paused_conventions: number;
 collections_reset: number;
}
export type ActivationLookup = CLIActivationLookup | AgentClaimLookup;
export interface AgentClaimResult {
 workspace_path: string;
 workspace_slug: string;
 kept_agent_access: boolean;
 paused_playbooks: number;
 paused_conventions: number;
 collections_reset: number;
}
