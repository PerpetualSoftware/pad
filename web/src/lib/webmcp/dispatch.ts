// dispatch.ts — the `(toolName, action, args) → client.ts` router for the
// WebMCP surface (PLAN-1888 / TASK-1892 read dispatch, TASK-1893 write
// dispatch). Pure/injectable: takes the `api` client + the route `wsSlug` as
// arguments so it's unit-testable with a mocked client and no browser.
//
// Correctness constraints, all unit-tested:
//   - DR-4: the workspace is FROZEN to the route `wsSlug`. An agent-supplied
//     `workspace` arg is REJECTED (not silently overridden) so a stray /
//     malicious workspace can't slip through. Every handler receives the route
//     wsSlug, never an arg-derived one.
//   - No silent no-ops: every mutating catalog action either dispatches to a
//     real client.ts method or returns a precise, actionable error. A write
//     action with no browser mapping returns an honest "not available" error.
//
// Consent (DR-2): consent is NOT enforced here. The browser host fires
// per-invocation consent BEFORE `execute` runs, gated by the descriptor's
// `readOnlyHint`. Mutating tools (pad_item, pad_collection, pad_role,
// pad_library) carry NO readOnlyHint (they mix reads + writes — descriptors.ts
// `isAllReadOnly`), so the host prompts on every call. By the time a write
// handler below runs, the user has already consented. This dispatcher is the
// post-consent execution layer, not the gate. (A real Chrome-149 consent check
// can't run in CI — see the PR body's manual-verification note.)

import type { api as ApiClient } from '#lib/api/client.ts';
import type { ItemCreate, ItemUpdate } from '#lib/types/index.ts';

type Api = typeof ApiClient;

/** Result envelope the WebMCP host expects from `execute`. */
export type DispatchResult = ModelContextToolResult;

/** A handler: pure call into the api client. Reads and writes share the shape;
 *  the route wsSlug is injected, the agent's `workspace` arg never reaches it. */
type Handler = (
	api: Api,
	wsSlug: string,
	args: Record<string, unknown>,
) => Promise<unknown>;

// ── helpers ────────────────────────────────────────────────────────────────

/**
 * Read a string param. Absent (undefined/null) returns undefined — not an
 * error, matching strArray's absent-vs-malformed line. A present value of any
 * other type (number, boolean, object, array) throws a precise tool error
 * rather than silently dropping it. An empty string is still treated as
 * absent (existing looseness, preserved: an agent sending `title: ""` behaves
 * like the arg wasn't supplied at all).
 */
function str(args: Record<string, unknown>, key: string): string | undefined {
	const v = args[key];
	if (v === undefined || v === null) return undefined;
	if (typeof v !== 'string') {
		throw new Error(`'${key}' must be a string (got ${JSON.stringify(v)})`);
	}
	return v.length > 0 ? v : undefined;
}

/**
 * Read a number param. Absent (undefined/null) returns undefined. Accepts a
 * numeric string (the MCP transport may deliver numbers as strings) — an
 * empty/blank string is still treated as absent. Any other present value
 * (boolean, object, array, a non-numeric string like "abc", or a bare NaN —
 * reachable here since WebMCP args arrive via structured clone rather than
 * JSON.parse, which can't produce NaN) throws rather than silently dropping.
 */
/** pad_item list bounds, the Go catalog's mcpItemListDefaultLimit / MaxLimit. */
const ITEM_LIST_DEFAULT = 50;
const ITEM_LIST_MAX = 300;

function num(args: Record<string, unknown>, key: string): number | undefined {
	const v = args[key];
	if (v === undefined || v === null) return undefined;
	if (typeof v === 'number') {
		if (Number.isNaN(v)) throw new Error(`'${key}' must be a number (got NaN)`);
		return v;
	}
	if (typeof v === 'string') {
		if (v.trim() === '') return undefined;
		const n = Number(v);
		if (Number.isNaN(n)) {
			throw new Error(`'${key}' must be a number (got ${JSON.stringify(v)})`);
		}
		return n;
	}
	throw new Error(`'${key}' must be a number (got ${JSON.stringify(v)})`);
}

/**
 * Read a boolean param. Absent (undefined/null) returns undefined. Accepts
 * the literal strings "true"/"false" (transport leniency). Any other present
 * value (number, object, array, any other string) throws rather than
 * silently dropping.
 */
function bool(args: Record<string, unknown>, key: string): boolean | undefined {
	const v = args[key];
	if (v === undefined || v === null) return undefined;
	if (typeof v === 'boolean') return v;
	if (v === 'true') return true;
	if (v === 'false') return false;
	throw new Error(`'${key}' must be a boolean (got ${JSON.stringify(v)})`);
}

function requireRef(args: Record<string, unknown>): string {
	const ref = str(args, 'ref') ?? str(args, 'slug');
	if (!ref) throw new Error("missing required arg 'ref'");
	return ref;
}

function requireArg(args: Record<string, unknown>, key: string): string {
	const v = str(args, key);
	if (!v) throw new Error(`missing required arg '${key}'`);
	return v;
}

/**
 * Coerce an array<string> param (the MCP transport may also deliver a single
 * string). Returns undefined when absent/empty. Throws on a non-string element
 * rather than filtering it out, so a malformed array (e.g. `refs: ["TASK-1", 123]`,
 * `tags: [123]`) surfaces a precise tool error instead of a partial / empty
 * write — no silent param drop.
 */
function strArray(args: Record<string, unknown>, key: string): string[] | undefined {
	const v = args[key];
	if (v === undefined || v === null) return undefined;
	if (typeof v === 'string') return v.length > 0 ? [v] : undefined;
	if (!Array.isArray(v)) {
		throw new Error(`'${key}' must be an array of strings`);
	}
	const out: string[] = [];
	for (const e of v) {
		if (typeof e !== 'string') {
			throw new Error(`'${key}' must contain only strings (got ${JSON.stringify(e)})`);
		}
		if (e.length > 0) out.push(e);
	}
	return out.length > 0 ? out : undefined;
}

/**
 * Parse the catalog's `field` param (array of "key=value" strings for
 * schema-declared custom fields) into a key→value object. Throws on a
 * malformed entry (missing `=` or empty key) rather than silently dropping it,
 * so an agent that mis-shapes a field setter gets a precise tool error instead
 * of a write that quietly omits the field.
 */
function parseFieldKVP(args: Record<string, unknown>): Record<string, string> {
	const raw = args.field;
	if (raw === undefined || raw === null) return {};
	// Accept the canonical array<string> shape, or a single string (lenient,
	// matching strArray elsewhere). Anything else is malformed — throw rather
	// than coerce/drop, so a mis-shaped `field` never silently no-ops.
	const entries: unknown[] = Array.isArray(raw) ? raw : [raw];
	const out: Record<string, string> = {};
	for (const entry of entries) {
		if (typeof entry !== 'string') {
			throw new Error(
				`malformed 'field' entry ${JSON.stringify(entry)} — expected a "key=value" string`,
			);
		}
		if (entry.length === 0) continue;
		const idx = entry.indexOf('=');
		if (idx <= 0) {
			throw new Error(
				`malformed 'field' entry ${JSON.stringify(entry)} — expected "key=value"`,
			);
		}
		out[entry.slice(0, idx)] = entry.slice(idx + 1);
	}
	return out;
}

/**
 * Roll the catalog's flat item params (status / priority / category / parent
 * plus arbitrary `field` key=value entries) into the `fields` JSON string the
 * create/update endpoints persist — the browser-side mirror of the CLI's
 * field-building in cmd/pad/main.go::item create. The server resolves a
 * `parent` ref inside the fields JSON itself (handlers_items.go ~:580), so no
 * client-side parent lookup is needed.
 *
 * Returns the JSON string, or undefined when no flat fields were supplied (so
 * an update carrying only e.g. `title` doesn't blow away the item's fields).
 */
function buildFieldsJSON(args: Record<string, unknown>): string | undefined {
	const fields: Record<string, unknown> = {};
	for (const key of ['status', 'priority', 'category', 'parent']) {
		const v = str(args, key);
		if (v !== undefined) fields[key] = v;
	}
	Object.assign(fields, parseFieldKVP(args));
	if (Object.keys(fields).length === 0) return undefined;
	return JSON.stringify(fields);
}

/**
 * The UPDATE counterpart of buildFieldsJSON: the same flat params, returned as
 * an OBJECT for `fields_patch` instead of a JSON string for `fields`.
 *
 * BUG-3055 / BUG-3049. `fields` is a full REPLACE server-side
 * (internal/server/handlers_items.go: "`fields` (full replace) and
 * `fields_patch` (field-level merge)"), and this dispatcher never reads the
 * item — so sending the caller's named keys as `fields` DELETED every stored
 * field the caller did not mention. `pad_item update status=done` on an item
 * with a priority dropped the priority, with no concurrency involved. The CLI's
 * same verb has always lowered `--field` into FieldsPatch
 * (cmd/pad/cmd_item.go), so this also makes one tool name mean one thing on
 * both surfaces.
 *
 * `parent` stays in the key list: the server's fields_patch path runs
 * extractParentLink over the patch, so a parent write keeps working through
 * item_links exactly as it did on the full-blob path.
 *
 * A caller naming `implementation_notes` / `decision_log` / `convention` now
 * gets a refusal (items.PatchRefusedFieldKeysIn, BUG-2627 part 2) instead of
 * the silent undecodable-blob write the old shape performed — the intended
 * behaviour on both counts.
 */
function buildFieldsPatch(args: Record<string, unknown>): Record<string, unknown> | undefined {
	const fields: Record<string, unknown> = {};
	for (const key of ['status', 'priority', 'category', 'parent']) {
		const v = str(args, key);
		if (v !== undefined) fields[key] = v;
	}
	Object.assign(fields, parseFieldKVP(args));
	if (Object.keys(fields).length === 0) return undefined;
	return fields;
}

/** Tags: the catalog passes a JSON array of strings; ItemCreate/ItemUpdate
 *  store the canonical JSON-encoded string form. */
function buildTagsJSON(args: Record<string, unknown>): string | undefined {
	const tags = strArray(args, 'tags');
	if (!tags) return undefined;
	return JSON.stringify(tags);
}

/**
 * Resolve the catalog's `role` (slug) and `assign` (user name/email) item
 * params to the `agent_role_id` / `assigned_user_id` the create/update
 * endpoints persist — the browser mirror of the CLI's slug→ID / name→userID
 * resolution (cmd/pad/main.go::item create). Throws (surfaced as a tool error,
 * never a silent drop) when the role/user can't be resolved.
 */
async function resolveAssignment(
	api: Api,
	ws: string,
	args: Record<string, unknown>,
): Promise<{ agent_role_id?: string; assigned_user_id?: string }> {
	const out: { agent_role_id?: string; assigned_user_id?: string } = {};
	const role = str(args, 'role');
	if (role !== undefined) {
		const resolved = await api.agentRoles.get(ws, role);
		if (!resolved?.id) throw new Error(`role ${JSON.stringify(role)} not found`);
		out.agent_role_id = resolved.id;
	}
	const assign = str(args, 'assign');
	if (assign !== undefined) {
		const { members } = await api.members.list(ws);
		const match = members.find(
			(m) =>
				m.user_name?.toLowerCase() === assign.toLowerCase() ||
				m.user_email?.toLowerCase() === assign.toLowerCase(),
		);
		if (!match) throw new Error(`user ${JSON.stringify(assign)} not found in workspace members`);
		out.assigned_user_id = match.user_id;
	}
	return out;
}

/**
 * Resolve the collection `schema` param to the JSON string the create/update
 * endpoints persist. The catalog's `schema` is a structured CollectionSchema
 * object, but the MCP transport may deliver it either as a JSON-encoded string
 * or as a nested object — accept both. The `fields` compact DSL has no
 * browser-side parser (it lives only in the Go CLI), so rather than silently
 * dropping it we throw a precise error pointing the caller at `schema`.
 */
function collectionSchema(args: Record<string, unknown>): string | undefined {
	if (str(args, 'fields') !== undefined) {
		throw new Error(
			"the 'fields' DSL is not available in the browser WebMCP surface — " +
				"pass 'schema' (structured CollectionSchema JSON) instead",
		);
	}
	const schema = args.schema;
	if (schema === undefined || schema === null || schema === '') return undefined;
	if (typeof schema === 'string') return schema;
	if (typeof schema === 'object') return JSON.stringify(schema);
	throw new Error("'schema' must be a CollectionSchema object or JSON string");
}

/**
 * Roll the collection settings params (layout / default_view / board_group_by)
 * into the JSON `settings` string the endpoint persists — the browser mirror
 * of the CLI's CollectionSettings build. Returns undefined when none were
 * supplied. The server merges a settings write onto the stored settings, so
 * keys not named here are kept.
 */
function collectionSettings(args: Record<string, unknown>): string | undefined {
	const settings: Record<string, unknown> = {};
	const layout = str(args, 'layout');
	if (layout !== undefined) settings.layout = layout;
	const defaultView = str(args, 'default_view');
	if (defaultView !== undefined) settings.default_view = defaultView;
	const boardGroupBy = str(args, 'board_group_by');
	if (boardGroupBy !== undefined) settings.board_group_by = boardGroupBy;
	const newItems = str(args, 'new_items');
	if (newItems !== undefined) settings.new_items = newItems;
	if (Object.keys(settings).length === 0) return undefined;
	return JSON.stringify(settings);
}

function ok(result: unknown): DispatchResult {
	return { content: [{ type: 'text', text: JSON.stringify(result ?? null) }] };
}

function errResult(message: string): DispatchResult {
	return { content: [{ type: 'text', text: message }], isError: true };
}

// ── link/unlink routing ──────────────────────────────────────────────────
//
// Mirrors internal/mcp/catalog_item.go::itemLinkRoutes. The catalog's uniform
// (ref, target, link_type) shape maps onto the web `links` API, which is a
// lower-level graph surface: POST /items/{source}/links takes a TARGET UUID +
// a canonical graph type, and DELETE /links/{id} removes by edge id.
//
// Two translations vs. the catalog:
//   - link_type → canonical graph type. The catalog's `blocked-by` is the
//     inverse of `blocks` (no separate graph type): source/target swap and the
//     stored type becomes `blocks`. `split-from` stores as `split_from`.
//   - ref/target → ids. The path source resolves a ref/slug server-side, but
//     the target must be a UUID, so we resolve the target ref via items.get.
//     For inverted types the roles swap before resolution.

interface LinkRoute {
	/** Canonical graph link_type stored server-side. */
	graphType: string;
	/** When true, swap (ref, target) so the stored edge points the right way. */
	inverted: boolean;
}

const LINK_ROUTES: Record<string, LinkRoute> = {
	blocks: { graphType: 'blocks', inverted: false },
	// "ref blocked-by target" == "target blocks ref": swap, store as blocks.
	'blocked-by': { graphType: 'blocks', inverted: true },
	supersedes: { graphType: 'supersedes', inverted: false },
	implements: { graphType: 'implements', inverted: false },
	'split-from': { graphType: 'split_from', inverted: false },
};

function resolveLinkRoute(args: Record<string, unknown>): {
	sourceRef: string;
	targetRef: string;
	route: LinkRoute;
} {
	const ref = requireRef(args);
	const target = requireArg(args, 'target');
	const linkType = str(args, 'link_type');
	const route = linkType ? LINK_ROUTES[linkType] : undefined;
	if (!route) {
		throw new Error(
			`link_type is required (one of: ${Object.keys(LINK_ROUTES).sort().join(', ')})`,
		);
	}
	const [sourceRef, targetRef] = route.inverted ? [target, ref] : [ref, target];
	return { sourceRef, targetRef, route };
}

async function dispatchItemLink(
	api: Api,
	ws: string,
	args: Record<string, unknown>,
): Promise<unknown> {
	const { sourceRef, targetRef, route } = resolveLinkRoute(args);
	// The target must be a UUID for the web links API; resolve the ref.
	const targetItem = await api.items.get(ws, targetRef);
	return api.links.create(ws, sourceRef, {
		target_id: targetItem.id,
		link_type: route.graphType,
	});
}

async function dispatchItemUnlink(
	api: Api,
	ws: string,
	args: Record<string, unknown>,
): Promise<unknown> {
	const { sourceRef, targetRef, route } = resolveLinkRoute(args);
	const targetItem = await api.items.get(ws, targetRef);
	// The web links API deletes by edge id, so find the matching edge from the
	// source item's link list.
	const links = await api.links.list(ws, sourceRef);
	const match = links.find(
		(l) => l.link_type === route.graphType && l.target_id === targetItem.id,
	);
	if (!match) {
		throw new Error(`no ${route.graphType} link to ${targetRef} to remove`);
	}
	return api.links.delete(ws, match.id);
}

// ── dispatch table ─────────────────────────────────────────────────────────
//
// Keyed by `${toolName}:${action}`. Holds BOTH reads and writes — the read/
// write split is enforced by the served `read_only` flag + the per-invocation
// consent gate (DR-2), not by which table an action lives in. Each handler
// receives the ROUTE wsSlug — never an arg-supplied one (DR-4).
//
const HANDLERS: Record<string, Handler> = {
	// ── pad_search ──
	'pad_search:query': (api, ws, args) =>
		api.search(str(args, 'query') ?? str(args, 'q') ?? '', {
			workspace: ws,
			collection: str(args, 'collection'),
			status: str(args, 'status'),
			priority: str(args, 'priority'),
			limit: num(args, 'limit'),
		}),

	// ── pad_item reads ──
	// A collection is a PATH segment, never a query parameter (BUG-3480): the
	// workspace-wide list read `?collection=` as a filter on a field nobody
	// declares and answered [] for every collection-scoped call; it now
	// refuses the parameter outright.
	//
	// Bounded like the Go pad_item list (TASK-2000, BUG-3704): 50 by default,
	// at most 300, and one row past the limit tells whether the list was cut
	// short. Then the result says has_more instead of passing for the whole
	// set; it never pages for the agent. A list that fits is the plain array.
	'pad_item:list': async (api, ws, args) => {
		// Whole rows only: the server reads a fractional limit as invalid,
		// which means its 1000-row maximum.
		const asked = Math.floor(num(args, 'limit') ?? 0);
		const limit = Math.min(asked > 0 ? asked : ITEM_LIST_DEFAULT, ITEM_LIST_MAX);
		const filters = {
			status: str(args, 'status'),
			priority: str(args, 'priority'),
			parent: str(args, 'parent'),
			tag: str(args, 'tag'),
			limit: limit + 1,
		};
		const collection = str(args, 'collection');
		const rows = collection
			? await api.items.listByCollection(ws, collection, filters)
			: await api.items.list(ws, filters);
		if (rows.length <= limit) return rows;
		return {
			items: rows.slice(0, limit),
			has_more: true,
			note: `More items match than this list shows. Narrow the filters, or raise limit (max ${ITEM_LIST_MAX}).`,
		};
	},
	'pad_item:get': (api, ws, args) => api.items.get(ws, requireRef(args)),
	'pad_item:deps': (api, ws, args) => api.links.list(ws, requireRef(args)),
	'pad_item:list-comments': (api, ws, args) =>
		api.comments.list(ws, requireRef(args)),
	'pad_item:starred': (api, ws, args) =>
		api.items.starred(ws, {
			include_terminal: bool(args, 'all') === true ? true : undefined,
		}),
	'pad_item:backlinks': (api, ws, args) =>
		api.items.backlinks(ws, requireRef(args), {
			limit: num(args, 'limit'),
			offset: num(args, 'offset'),
		}),
	// export is read-only (side-effect-free): returns the artifact text.
	'pad_item:export': (api, ws, args) =>
		api.exportItemArtifact(ws, requireRef(args)),

	// ── pad_item writes ──
	'pad_item:create': async (api, ws, args) => {
		const collection = requireArg(args, 'collection');
		const title = requireArg(args, 'title');
		const data: ItemCreate = { title, source: 'web' };
		const content = str(args, 'content');
		if (content !== undefined) data.content = content;
		const fields = buildFieldsJSON(args);
		if (fields !== undefined) data.fields = fields;
		const tags = buildTagsJSON(args);
		if (tags !== undefined) data.tags = tags;
		// role / assign resolve to ids; throws (not a silent drop) on miss.
		const { agent_role_id, assigned_user_id } = await resolveAssignment(api, ws, args);
		if (agent_role_id !== undefined) data.agent_role_id = agent_role_id;
		if (assigned_user_id !== undefined) data.assigned_user_id = assigned_user_id;
		return api.items.create(ws, collection, data);
	},
	'pad_item:update': async (api, ws, args) => {
		const ref = requireRef(args);
		const data: ItemUpdate = { source: 'web' };
		const title = str(args, 'title');
		if (title !== undefined) data.title = title;
		const content = str(args, 'content');
		if (content !== undefined) data.content = content;
		// Field-level merge, never a full replace (BUG-3055).
		const fieldsPatch = buildFieldsPatch(args);
		if (fieldsPatch !== undefined) data.fields_patch = fieldsPatch;
		const tags = buildTagsJSON(args);
		if (tags !== undefined) data.tags = tags;
		const comment = str(args, 'comment');
		if (comment !== undefined) data.comment = comment;
		// Optimistic concurrency (BUG-3037). This surface dropped
		// BOTH tokens, so an agent driving the page had no way to say "only write
		// if the item is still as I read it" — the catalog advertises the params
		// and this dispatcher silently discarded them, which is the same shape of
		// defect as BUG-3055 one parameter over.
		//
		// `expected_seq` is the strong token; `expected_updated_at` stays
		// accepted for a caller that has not moved. A non-integer seq is
		// REFUSED rather than rounded: 42.7 truncated to 42 is a different row
		// state and might match, turning a malformed token into a silent accept.
		const expectedSeq = num(args, 'expected_seq');
		if (expectedSeq !== undefined) {
			if (!Number.isInteger(expectedSeq)) {
				throw new Error(`expected_seq must be a whole number, got ${expectedSeq}`);
			}
			data.expected_seq = expectedSeq;
		}
		const expectedUpdatedAt = str(args, 'expected_updated_at');
		if (expectedUpdatedAt !== undefined) data.expected_updated_at = expectedUpdatedAt;
		if (bool(args, 'force') === true) data.force = true;
		// BUG-3133: lifts content_pending_flush — a token-guarded content write
		// refused because a tab holds edits not yet saved back. Forwarded only
		// when true, like force.
		if (bool(args, 'overwrite_pending_edits') === true) data.overwrite_pending_edits = true;
		const { agent_role_id, assigned_user_id } = await resolveAssignment(api, ws, args);
		if (agent_role_id !== undefined) data.agent_role_id = agent_role_id;
		if (assigned_user_id !== undefined) data.assigned_user_id = assigned_user_id;
		return api.items.update(ws, ref, data);
	},
	'pad_item:delete': (api, ws, args) => api.items.delete(ws, requireRef(args)),
	'pad_item:restore': (api, ws, args) => api.items.restore(ws, requireRef(args)),
	'pad_item:move': (api, ws, args) => {
		// The catalog's `field` param maps to the move endpoint's
		// field_overrides (mirrors the CLI's `pad item move --field`).
		const overrides = parseFieldKVP(args);
		return api.items.move(
			ws,
			requireRef(args),
			requireArg(args, 'target_collection'),
			Object.keys(overrides).length > 0 ? overrides : undefined,
			{ force: bool(args, 'force') === true ? true : undefined },
		);
	},
	'pad_item:link': (api, ws, args) => dispatchItemLink(api, ws, args),
	'pad_item:unlink': (api, ws, args) => dispatchItemUnlink(api, ws, args),
	'pad_item:star': (api, ws, args) => api.items.star(ws, requireRef(args)),
	'pad_item:unstar': (api, ws, args) => api.items.unstar(ws, requireRef(args)),
	'pad_item:comment': (api, ws, args) =>
		api.comments.create(ws, requireRef(args), {
			body: requireArg(args, 'message'),
			parent_id: str(args, 'reply_to'),
			source: 'web',
		}),
	// TASK-2695: item-scoped, so a comment_id not on `ref` is refused here
	// exactly as on the CLI and /mcp. Delete mirrors their JSON result.
	'pad_item:edit-comment': (api, ws, args) =>
		api.comments.updateOnItem(ws, requireRef(args), requireArg(args, 'comment_id'), {
			body: requireArg(args, 'message'),
		}),
	'pad_item:delete-comment': async (api, ws, args) => {
		const ref = requireRef(args);
		const commentId = requireArg(args, 'comment_id');
		await api.comments.deleteOnItem(ws, ref, commentId);
		return { deleted: true, ref, comment_id: commentId };
	},
	'pad_item:bulk-update': (api, ws, args) => {
		const ids = strArray(args, 'refs');
		if (!ids || ids.length === 0) {
			throw new Error('refs is required (array of item references)');
		}
		const status = str(args, 'status');
		const priority = str(args, 'priority');
		if (status === undefined && priority === undefined) {
			throw new Error('bulk-update requires at least one of status / priority');
		}
		// The web bulk endpoint applies ONE verb per call (handlers_items_bulk.go):
		// status rides the `move` verb, priority the `set-priority` verb. Mirror
		// that one-verb-per-request shape (the MCP/CLI bulk-update sets both in a
		// single command, but the web endpoint is split — surface the limit
		// honestly rather than silently dropping one).
		if (status !== undefined && priority !== undefined) {
			throw new Error(
				'bulk-update accepts status OR priority per call in the browser, not both',
			);
		}
		const force = bool(args, 'force') === true ? true : undefined;
		if (status !== undefined) {
			return api.items.bulk(ws, { op: 'move', ids, status, force });
		}
		return api.items.bulk(ws, { op: 'set-priority', ids, priority: priority!, force });
	},
	// import ingests a portable artifact (YAML frontmatter + body). The
	// catalog passes the full artifact text in `artifact` (NOT `content`).
	'pad_item:import': (api, ws, args) =>
		api.importArtifact(ws, requireArg(args, 'artifact')),

	// ── pad_project reads ──
	'pad_project:dashboard': (api, ws) => api.dashboard.get(ws),
	'pad_project:next': (api, ws) => api.next(ws),
	'pad_project:standup': (api, ws, args) => api.standup(ws, { days: num(args, 'days') }),
	// since takes precedence over days when both are given — matches the
	// CLI's silent since-wins (cmd/pad/main.go changelogCmd) and the MCP
	// HTTP transport's dispatchProjectChangelog. A malformed since/parent
	// type throws via str() (caught by dispatch()'s try/catch); a malformed
	// server-side since VALUE (e.g. not a real date) surfaces as a 400 →
	// thrown client error, also caught.
	'pad_project:changelog': (api, ws, args) =>
		api.changelog(ws, {
			days: num(args, 'days'),
			since: str(args, 'since'),
			parent: str(args, 'parent'),
		}),

	// ── pad_collection ──
	'pad_collection:list': (api, ws) => api.collections.list(ws),
	'pad_collection:create': (api, ws, args) =>
		api.collections.create(ws, {
			name: requireArg(args, 'name'),
			slug: str(args, 'slug'),
			prefix: str(args, 'prefix'),
			icon: str(args, 'icon'),
			description: str(args, 'description'),
			schema: collectionSchema(args),
			settings: collectionSettings(args),
		}),
	'pad_collection:update': (api, ws, args) =>
		api.collections.update(ws, requireArg(args, 'slug'), {
			name: str(args, 'name'),
			prefix: str(args, 'prefix'),
			icon: str(args, 'icon'),
			description: str(args, 'description'),
			schema: collectionSchema(args),
			settings: collectionSettings(args),
			sort_order: num(args, 'sort_order'),
		}),
	'pad_collection:delete': (api, ws, args) =>
		api.collections.delete(ws, requireArg(args, 'slug')),

	// ── pad_role ──
	'pad_role:list': (api, ws) => api.agentRoles.list(ws),
	'pad_role:create': (api, ws, args) =>
		api.agentRoles.create(ws, {
			name: requireArg(args, 'name'),
			slug: str(args, 'slug'),
			description: str(args, 'description'),
			icon: str(args, 'icon'),
			tools: str(args, 'tools'),
		}),
	'pad_role:update': (api, ws, args) =>
		api.agentRoles.update(ws, requireArg(args, 'slug'), {
			name: str(args, 'name'),
			// catalog `new_slug` is the rename target; the web update body's
			// `slug` field IS the new slug (the URL path carries the current one).
			slug: str(args, 'new_slug'),
			description: str(args, 'description'),
			icon: str(args, 'icon'),
			tools: str(args, 'tools'),
			sort_order: num(args, 'sort_order'),
		}),
	'pad_role:delete': (api, ws, args) =>
		api.agentRoles.delete(ws, requireArg(args, 'slug')),

	// ── pad_playbook ──
	'pad_playbook:list': (api, ws) => api.playbooks.list(ws),
	'pad_playbook:get': (api, ws, args) => api.playbooks.get(ws, requireRef(args)),
	// run is side-effect-free server-side (parses + binds, the agent executes),
	// classified read_only in the catalog.
	'pad_playbook:run': (api, ws, args) =>
		api.playbooks.run(ws, requireRef(args), {
			args: (args.args as Record<string, unknown> | undefined) ?? undefined,
			raw_args: strArray(args, 'raw_args'),
			// Draft-gate escape hatch (BUG-2020): the server refuses a
			// non-active playbook unless allow_draft is set.
			allow_draft: bool(args, 'allow_draft') === true ? true : undefined,
		}),

	// ── pad_library ──
	'pad_library:list': (api) => api.library.get(),
	'pad_library:get': (api) => api.library.get(),
	'pad_library:activate': (api, ws, args) =>
		api.library.activateByTitle(ws, requireArg(args, 'title')),

	// ── pad_workspace reads ──
	'pad_workspace:list': (api) => api.workspaces.list(),

	// ── pad_meta ──
	// bootstrap → GET /workspaces/{ws}/agent/bootstrap (scope addition,
	// TASK-1893 comment). Read-only one-shot workspace context.
	'pad_meta:bootstrap': (api, ws) => api.agentBootstrap(ws),
};

// ── dispatcher ─────────────────────────────────────────────────────────────

/**
 * Route a WebMCP tool invocation to the api client.
 *
 * @param api      the singleton api client (injected for testability)
 * @param wsSlug   the ROUTE workspace slug — the only workspace authority
 * @param isReadOnlyAction  `(toolName, action) → boolean` from the descriptor's
 *                          action map (the Go read set, served over the wire).
 *                          Retained for parity / future per-read-write
 *                          branching; the route table itself is the source of
 *                          truth for what's wired.
 * @param toolName e.g. "pad_item"
 * @param args     the raw args object from the agent (includes `action`)
 *
 * DR-4 rejection: a non-empty agent-supplied `workspace` arg is rejected
 * outright. The route wsSlug is always used.
 */
export async function dispatch(
	api: Api,
	wsSlug: string,
	_isReadOnlyAction: (toolName: string, action: string) => boolean | undefined,
	toolName: string,
	args: Record<string, unknown>,
): Promise<DispatchResult> {
	// DR-4: the workspace is route-bound. Reject any attempt to set it — even
	// when it equals the route slug, so the contract is unambiguous and a
	// future route mismatch can't slip through.
	if ('workspace' in args && args.workspace !== undefined && args.workspace !== '') {
		return errResult(
			"the 'workspace' argument is not accepted — WebMCP tools always " +
				`operate on the current workspace (${wsSlug})`,
		);
	}

	if (!wsSlug) {
		return errResult('no active workspace');
	}

	// The action read (str() can now throw on a malformed `action`, e.g.
	// `action: 1`) is inside this try/catch — along with everything else that
	// touches `args` — so a malformed scalar anywhere in the dispatch path
	// returns an error envelope rather than rejecting the promise. Callers
	// (register.ts) expect `dispatch()` to always resolve to a DispatchResult.
	let action: string | undefined;
	try {
		action = str(args, 'action');
		if (!action) {
			return errResult(`missing required arg 'action' for ${toolName}`);
		}

		const key = `${toolName}:${action}`;
		const handler = HANDLERS[key];
		if (!handler) {
			// A catalog action with no browser mapping (e.g. pad_project.standup,
			// pending TASK-1894). Honest error, never a fake result or silent
			// no-op.
			return errResult(
				`${toolName}.${action} is not available in the browser WebMCP surface`,
			);
		}

		const result = await handler(api, wsSlug, args);
		return ok(result);
	} catch (e) {
		const message = e instanceof Error ? e.message : String(e);
		return errResult(
			action
				? `${toolName}.${action} failed: ${message}`
				: `${toolName} dispatch failed: ${message}`,
		);
	}
}
