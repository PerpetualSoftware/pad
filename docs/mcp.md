# Pad MCP server reference

Moved verbatim from CLAUDE.md (TASK-3485), where it had pushed the file past Claude Code's 150k-character limit. New MCP notes go here, not in CLAUDE.md.

## MCP server

Pad runs as a local Model Context Protocol server so Claude Desktop / Cursor / Windsurf can call non-interactive `pad` commands as tools. The same catalog is also served as remote MCP over HTTP at `/mcp` (Streamable HTTP): always on Pad Cloud, and on a self-hosted install off by default until an admin turns it on (`GET/PUT /api/v1/admin/mcp` above; OAuth plus PATs when the issuer URL is https, PATs only on http; operator docs in `docs/deployment.md`). The tool surface is a **hand-curated catalog** (its version is `ToolSurfaceVersion` in `internal/mcp/version.go`) in `internal/mcp/catalog_*.go` — one ToolDef per resource (`pad_item`, `pad_workspace`, `pad_collection`, `pad_project`, `pad_role`, `pad_search`, `pad_meta`, `pad_playbook`, `pad_library`, `pad_attachment`, `pad_needs`) with an `action` enum dispatching to underlying CLI commands. v0.33 (PLAN-2857 U4 / TASK-2999) adds a **`multi_relation`** field type — an ORDERED LIST of references, each element resolving through the same UUID→ref→exact-title ladder a scalar `relation` uses, declared through the DSL as `owners:multi_relation:people` (third part = target collection; a bare `owners:multi_relation` is refused at parse time rather than minting a field no write can satisfy). The TYPE is additive — every rule is reachable only through a field whose schema says `multi_relation`, which no existing schema can contain — so the bump is owed by the READ shape: `relation_targets[key]` now carries EITHER the scalar object v0.31 emitted OR a JSON **ARRAY** of those objects, in stored order and one per stored element (an `id`-only entry for an element that names nothing, so a position lines up with the same position in `fields`). A scalar entry is byte-identical to v0.31's — pinned against a literal, not against another call into the same code — so a consumer with no such fields sees nothing new, while one that acquires such a field must handle the array. ONE map, not a parallel `multi_relation_targets` key: the field's type already says which shape to expect. Value rules, all NEW rather than inherited because scalar `relation` had nothing coherent to inherit (see BUG-3028 — a required scalar relation WAS satisfied by `""`, with three stored spellings of "no target", until v0.40 converged it on this same key-absent rule): exactly ONE stored form for none, the key ABSENT, with `[]` normalizing to it at the write door; an empty or whitespace-only ELEMENT REFUSED rather than skipped, naming its index; `required` meaning >=1 RESOLVED element; order part of the value; duplicates REFUSED with a new `duplicate_referent` reason, detected AFTER resolution because two elements naming one item are usually different strings. Any failing element refuses the WHOLE write — never a partial list — and a cross-workspace copy drops the value whole, reported once, so an import can never change an element count. **0.32 is RESERVED for PR #1337**, which claims it and was opened first; this unit took 0.33 rather than contest the number, so 0.32 may be skipped if #1337 is abandoned — a gap is cheaper than a collision resolved under merge pressure. v0.31 (PLAN-2857 U6 / TASK-2996) lets a `relation` value be an EXACT TITLE, scoped to the collection that field declares, alongside the UUID and ref v0.29 accepted; adds a `relation_targets` member to reads hydrating each stored id to `{id, ref, title}`; and makes the `fields` DSL take the target collection slug as a relation's third part. The first two are additive — a title is a THIRD spelling, and `relation_targets` is `omitempty` — so the bump is owed by the DSL: `fields="owner:relation"` used to be ACCEPTED and is now REFUSED, because the old parser put the third part into `Options` for every type and therefore built a relation with NO target, a field every subsequent write refused with `target_missing`. Scoping is the point: a title unique only workspace-wide refuses and names the collection searched, and two matches inside the declared collection get their own `ambiguous` reason rather than `not_found`, which would state the opposite of what happened. The ladder is UUID, then ref, then title, so an item literally TITLED `COLO-3` is unreachable by title while the ref resolves. An id-only `relation_targets` entry means the target is GONE **or** the caller may not SEE it — the two are made indistinguishable deliberately, matching the write side's `wrong_collection`→`not_found` collapse, so no consumer may render it as either. v0.30 (BUG-2870) makes one `--field key=value` entry mean ONE thing at every door. Six sites parsed that entry independently — `item create`, `item list`, `item update`, `item move` and `item copy` in `cmd/pad`, plus `ingestFieldKVP` on the remote door — in four spellings, so `field:[" effort=l"]` stored an undeclared field literally named `" effort"` through the CLI while the remote door trimmed and wrote `effort`: the same call storing two different keys, decided by the transport. All six now call `items.SplitFieldEntry`, under two deliberately asymmetric rules — a padded KEY is REFUSED everywhere (trimming silently retargets the write to a field the caller did not type), a VALUE is carried VERBATIM everywhere (trimming reinterprets a caller's bytes, and on a text field the padding is content). The catalog's conflict pass is re-grounded on the same change, since its rules were derived from that trimming: comparisons are RAW, a padded entry is refused in the pass rather than skipped, `parseFieldArray`'s refusal is PROPAGATED rather than swallowed (it had no second owner on the no-`fields` path, where four existing refusals were landing as successes), and canonicalization and the re-emission path are gone — nothing rewrites a caller's key any more. v0.29 (PLAN-2857 / TASK-2878) makes a `relation` field value have to NAME A LIVE ITEM in the collection that field declares. `internal/items` only ever checked the SHAPE of a relation ("must be a string") because that package is DB-free, so any string at all was accepted and stored and no client could render it honestly. Every write door now refuses a value that names nothing, names an item in the WRONG collection, sits in a field declaring no target collection, or is a SLUG (deliberate divergence from `ResolveItem` — a slug is neither an ID nor stable). A CARRIED value, already on the item and asserted by nobody, is never refused: within a workspace it resolves and survives; across a boundary it is dropped without a lookup and reported in `warnings.dropped_fields`. v0.28 (IDEA-2641) adds two ADDITIVE `pad_item` actions — `remind` (arm a one-shot reminder at an RFC3339 `remind_at` instant) and `ack-reminder` (acknowledge a fired one by `reminder_id`). Agents already RECEIVED reminders, since the poll surface is `pad_project.next` / `ready`; what was missing is the other half — deferring work is exactly when an agent knows it wants to be asked again. A bare date is refused rather than read as midnight. Re-arm and disarm stay CLI-only until a listing action exists to discover an id. v0.27 (BUG-2850) typed field values server-side, carried the `fields` object with its JSON types intact, named undeclared keys back in `warnings.undeclared_fields`, and replaced the per-site conflict guards with one check that refuses two names for one target in a single call. v0.26 (IDEA-2756) makes `pad_workspace.create` REFUSE with a 403 when the calling OAuth connection's grant carries `may_create_workspaces=false` — that consent checkbox previously gated only the post-creation auto-add, so a connection whose user declined it created workspaces anyway — invisible to it when the connection carried an explicit allow-list, visible when it carried the `all_current_workspaces` wildcard; the consent mismatch is the defect in both cases. The same gate covers `POST /workspaces/import` (a second door onto `store.ImportWorkspace` → `CreateWorkspace`, with no MCP action today). No escape-hatch param, deliberately: the gate expresses the USER's consent decision, so only the user can lift it — by re-authorizing, or by enabling the flag on the existing connection at `/settings/connected-apps`. v0.25 (TASK-2657 / BUG-2702) makes `pad_library.activate` resolve its destination collection from the target's declared artifact kind rather than the literal `conventions` / `playbooks` slugs, and surfaces a lookup ERROR instead of falling back. v0.24 (#1066) makes the `pad_item` `fields` OBJECT a real write form on create/update — reads return `fields` as a native object (BUG-991 normalization), and writing that shape back was a silent no-op: not a declared param, no `additionalProperties`, so it was accepted, never mapped by `BuildCLIArgs`, and dropped while the PATCH still bumped `updated_at`. The alias merges into the same path as `field: ["key=value"]` / the dedicated params (`catalog_item_fields.go`), refusing the same key in two places with conflicting values; and input validation is now STRICT across all catalog tools — an undeclared top-level key fails with a structured `validation_failed` naming it, instead of being silently dropped (a small documented compat list survives: pad_item's v0.16 `assigned_user_id` / `agent_role_id` remote clear form). One bump covers both halves — they are one contract change. v0.23 (BUG-2627 part 2 + BUG-2675, PR #1166) refuses raw `field` setters naming system-metadata keys in `fields_patch` on every transport (`github_pr` exempt on UPDATE only — the sole remote writer, itself broken — until v0.47 closed it: BUG-2696) and adds the retry-hostile `stored_state_unreadable` error code. v0.22 (BUG-2674, PR #1165) makes reserved metadata survive a move and refuses `field` setters naming those keys on move/copy — see `internal/mcp/version.go` for both full entries. v0.21 (BUG-2608) bounds `pad_item.action=history`, which was unbounded on every surface: the `limit` param now covers it (default 50, max 300 — the NEWEST N versions, with no `offset`, because reverse-patch storage makes only a newest-end window cheap to reconstruct), applied in the CATALOG action so it lands on both transports, and summary mode now asks the server to skip patch resolution (`?summary=true`) instead of resolving every body and discarding it. Additive param bump — `limit` already existed and nothing changed shape. v0.20 (BUG-2302 + BUG-2305, one bump) adds explicit MCP tool annotations (`readOnlyHint`/`destructiveHint`/`idempotentHint` derived from the catalog's own write-shape knowledge, fixing read-only tools that advertised `destructiveHint:true`) and makes `pad_item.list` summary-shaped on the REMOTE /mcp transport too (the hand-written `dispatchItemList` projects via `cli.ToItemSummaries`; `full=true` opts back into complete bodies) — see `internal/mcp/version.go` for the authoritative per-version changelog. Post-0.20 without a bump (BUG-2304): `item backlinks` / `item history` / `project report` gained HTTP route coverage — they were advertised but answered "not yet implemented over HTTP transport" — and a catalog↔route parity test (`dispatch_http_parity_test.go`) now drives every catalog action and fails on any future advertised-but-unrouted action; no names, enums, or shapes changed, hence no bump. v0.19 adds a `clear_parent` boolean to `pad_item` — the canonical, schema-discoverable way to detach an item from its parent, backed by a new `--clear-parent` bareword flag on `pad item update` (BUG-2078). v0.18 adds `clear_assigned_user` / `clear_agent_role` booleans to `pad_item` — the canonical, schema-discoverable way to unassign, backed by new `--clear-assigned-user` / `--clear-agent-role` bareword flags on `pad item update` (IDEA-2584). Update-only, deliberately asymmetric with create. v0.17 carries the empty-string clear to the LOCAL STDIO transport, which shells out to the CLI — `cmd/pad/cmd_item.go` now lifts `assigned_user_id` / `agent_role_id` onto their columns instead of into the fields blob, on create and update (BUG-2583). v0.16 makes an empty-string `assigned_user_id` / `agent_role_id` CLEAR the assignment instead of being silently dropped, so an MCP agent can finally unassign an item (TASK-2571). v0.15 adds the `pad_item.list` `unparented` boolean, mutually exclusive with `parent`, for items with no parent or implements relationship (TASK-2096). v0.2 introduced the catalog (PLAN-969 / TASK-981); v0.3 added `pad_playbook`, `pad_meta.action: bootstrap`, `pad_set_workspace`'s embedded-bootstrap response, and the `pad://workspace/{ws}/bootstrap` resource (PLAN-1377 / TASK-1380); v0.4 trimmed the bootstrap payload by ~40% (PLAN-1410) — slim `BootstrapCollection` + `BootstrapRole` projections (no UUIDs/timestamps/settings; nested `schema` object; redundant labels omitted), removed top-level `recent_activity` duplicate, dropped convention `slug`, and added a `BootstrapDashboard` wrapper that caps five sub-arrays (`attention`, `recent_activity`, `active_items`, `active_plans`, `by_role`) at 5 entries each with parallel `*_overflow_count` fields. The pre-catalog v0.1 cmdhelp leaf walker is retired. A PAT minted with a `workspace_id` is pinned to that workspace over `/mcp` too (BUG-3982): tools, `pad_set_workspace` and `pad://` resources see only it, and another workspace is refused with `token_workspace_pinned`.

cmdhelp is still consumed at dispatch time — `BuildCLIArgs` reads individual command schemas to translate the catalog's snake_case input map into CLI args. cmdhelp no longer drives tool naming or count.

**When adding a new `pad` command, decide whether it belongs on the MCP surface.** If yes, add an action to the appropriate `pad_<resource>` ToolDef in `internal/mcp/catalog_<resource>.go`. The action's handler — usually `passThrough([]string{"resource", "subcommand"})` — wires it through to dispatch. Don't expose interactive (prompts the user), destructive (mutates auth / filesystem state), long-running (streaming watcher), or recursive (would spawn another MCP server) commands.

```bash
pad mcp serve                 # JSON-RPC over stdio (called by clients)
pad mcp install <client>      # Write the client's mcp.json entry
pad mcp uninstall <client>    # Remove the entry
pad mcp status                # Install state across supported clients
```

Surface:
- **Tools:** the catalog (version: `ToolSurfaceVersion`) — eleven resource × action tools (`pad_item`, `pad_workspace`, `pad_collection`, `pad_project`, `pad_role`, `pad_search`, `pad_meta`, `pad_playbook`, `pad_library`, `pad_attachment`, `pad_chat`) plus `pad_set_workspace` (takes a `workspace` slug only — no action enum). The eleven resource × action tools take `action: <verb>` to choose what they do. `pad_item` (v0.19) exposes `clear_parent` as the canonical parent-detach (update only); (v0.18) exposes `clear_assigned_user` / `clear_agent_role` booleans as the canonical unassign (update only); (v0.17) treats an empty-string `assigned_user_id` / `agent_role_id` as a clear on BOTH transports via `field: ["assigned_user_id="]` — the direct param form is remote-only, since it isn't schema-declared and stdio's BuildCLIArgs drops unknown keys (IDEA-2584); v0.16 fixed remote only; (v0.15) adds the `unparented` list parameter; v0.14 added `history` + `expected_updated_at`. `pad_project` (v0.13) adds `ready` (actionable backlog) + `stale` (items needing attention); `pad_project.activity` (v0.12) is the non-streaming, bounded activity feed — catch up on what other agents/users changed since you last worked. `pad_attachment` is the read-only attachment-metadata surface — `list`/`show` (upload/download/view stay CLI-only). `pad_library` is the convention+playbook library surface — `list`/`get`/`activate`. `pad_playbook` is the playbook surface from PLAN-1377 — `list`/`get`/`run` mirror the CLI's `pad playbook` subcommands; `run` is side-effect-free and returns the body + bound args for the agent to execute. v0.4 (PLAN-1410) didn't change the tool/action surface; it trimmed the bootstrap JSON those tools/resources return — see the Stability contract subsection below for details.
- **Resources:** `pad://workspace/{ws}/items/{ref}`, `pad://workspace/{ws}/items`, `pad://workspace/{ws}/dashboard`, `pad://workspace/{ws}/collections`, `pad://workspace/{ws}/attachments/{id}` (bounded base64 image via `thumb-md`; non-images and image bytes over 1 MiB (pre-base64) rejected), `pad://workspace/{ws}/bootstrap` (one-shot workspace overview — user + collections + always-on conventions + roles + playbook metadata + dashboard + recent activity), plus the server-wide `pad://_meta/version`. The items list resource (`pad://workspace/{ws}/items`) serves at most 200 items; since BUG-3793 it asks for one more and, when more exist, serves the 200 plus a second `text/plain` content block saying the list is truncated (it used to read as the whole workspace). A list that fits is unchanged. Both transports; resources are outside the tool catalog, so `ToolSurfaceVersion` does not move.
- **Prompts:** `pad_plan`, `pad_ideate`, `pad_retro`, `pad_onboard` — multi-step workflows lifted from `skills/pad/SKILL.md`.

**`pad_set_workspace`** pins the session default workspace; its response embeds the bootstrap blob so agents pin + load workspace context in one round-trip. The same payload is available on demand via `pad_meta.action: bootstrap` and the `pad://workspace/{ws}/bootstrap` resource.

**Stability contract.** Two version constants live in `internal/mcp/version.go`, advertised in the handshake under `capabilities.experimental.padCmdhelp` and `capabilities.experimental.padToolSurface`:
- `CmdhelpVersion` (the constant in `internal/mcp/version.go` is the current value) — the cmdhelp CLI help-tree contract. Bump when CLI flag/arg schemas change incompatibly.
- `ToolSurfaceVersion` (the constant in `internal/mcp/version.go` is the current value; this list is its changelog, newest first) — the MCP tool catalog contract. Bump when tool names, action enums, or parameter shapes change incompatibly. **v0.146** ([#3123](https://github.com/PerpetualSoftware/pad/issues/3123)): additive read-only `pad_plan_progress` tool with the action `show`, remote HTTP with Apps only (see "MCP Apps"). Stdio and ChatGPT tools are unchanged, and no existing tool name, action enum, parameter or annotation moved. After v0.145, deliberately no bump (BUG-5589): a patch that an open editor did not confirm used to answer a generic conflict remotely and `server_error` on stdio; it now answers `patch_outcome_unknown` on both. No tool name, action enum, parameter or annotation moved. **v0.145** (BUG-5393): a behavior change for local MCP. The `content_write_unguarded` refusal from v0.143 applies to every stdio call, whether or not the CLI names an agent; an unnamed, unregistered stdio server used to overwrite the body with only a warning. Who the write is attributed to does not change. No tool name, action enum, parameter or annotation moved. **v0.144** (BUG-5381, BUG-5380): `pad_collection` `tracks_work` and `pad_playbook` `allow_draft` are published as booleans, the type the handlers read. They were published as strings, and a string was ignored (`tracks_work` remotely, `allow_draft` on both transports). A client that already sent a boolean sees no change. `pad_item` `schedule-renegotiate` refuses `apply=true` unless `preview=false`; on stdio it used to commit a change asked for as a preview. No tool name, action enum or annotation moved. **v0.143** (TASK-5221): a behavior change for MCP callers. A `pad_item` `update` with `content` and neither `expected_seq`, `expected_updated_at` nor `replace: true` is refused with the new structured code `content_write_unguarded` (HTTP 428, `details.ref`, `content_write`, `actual_seq`), and nothing in the request is written. It used to land with `warnings.unguarded_content_write`. Code, message, details and hint are the same on both transports. Every remote MCP call is an agent's, named or not; on stdio the refusal applied only when the CLI named an agent (every stdio call since v0.145), and a read or create in the same registered session supplies the version by itself. The ChatGPT surface was exempt at first; since TASK-5281 it refuses the same write, with a message and hint that offer only `expected_seq` (no bump: it has its own tool list and version). No tool name, action enum, parameter or annotation moved. **v0.142**: additive `new_items` string parameter (`"top"` | `"bottom"`, default `"top"`) on `pad_collection` `create` and `update` to control where newly created parentless items land in manual order (forwarded inside `settings` over HTTP/WebMCP and as `--new-items` on stdio). No existing tool name, action enum, parameter, or annotation moved. **v0.141** (TASK-5247): additive `next_steps` array (and trailing `Next:` text line) on `pad_item` `list` and `get` (omitted when `get` uses `lines`), backed by `X-Pad-Next-Steps` remotely and `pad-next:` stderr JSON on stdio; server instructions add one sentence on `next_steps`. No tool name, action enum, parameter, or annotation moved. **v0.140** (TASK-5026): `pad_attachment` list gains the additive boolean `deleted`, routed to `GET /api/v1/workspaces/{ws}/deleted-attachments` remotely and `pad attachment list --deleted` on stdio. It combines with the existing list filters and adds restore metadata; deleted lists accept `deleted_at|deleted_at_desc` sorts (default `deleted_at_desc`). No name, enum or annotation moved. **v0.139** (TASK-4944): `pad_meta` gains the action `claim-link`, an unclaimed account's fresh claim link and code (`POST /api/v1/agent-signup/claim-link` remotely, `pad auth claim-link` on stdio). It is a write, so `pad_meta` now advertises `readOnlyHint: false` (`destructiveHint` stays false: the rotation removes no data) and needs write scope on remote MCP. Any other caller gets the new structured code `account_not_unclaimed`, the same message and hint on both transports. The server instructions list `claim-link` on the `pad_meta` line; an unclaimed caller learns to use it from the bootstrap `account.directive`. Additive; no existing name, enum or parameter moved. **v0.138** (TASK-4937): `pad_attachment` gains `delete` (soft-delete; the stdio transport passes `--yes`, since a subprocess cannot answer the CLI's prompt) and `restore` (undo a delete within the restore window), so the tool is no longer read-only and its annotation turns destructive; `restore` is an additive write, and both need write scope. New structured code `attachment_expired` (HTTP 410, `details.restore_window_seconds`) on both transports. Not on the ChatGPT surface. **v0.137** (TASK-4930): `permission_denied` gains `details.reason: "account_unclaimed"` on both transports, for a write an unclaimed account (an agent's own signup) may not make; content writes in its workspace still work. Bootstrap gains an `account: {unclaimed, expires_at, directive}` block for an unclaimed caller only, omitted for everyone else. No name, enum or parameter moved. **v0.136** (TASK-4916): server instructions tell the agent how to act on bootstrap start (run, offer, conflicts), and the ChatGPT overview keeps start. Additive; no name, enum or parameter moved. **v0.135** (TASK-4911): additive playbook start slot. `pad_meta` action `bootstrap` gains an optional `role` parameter and a server-built `start` block, with a `pending` state on a tracked remote session; the start designation errors (`start_owner_only`, `start_playbook_taken`) keep their HTTP codes on stdio. See "Playbook start slot (v0.135)". **v0.134** (BUG-3690) removes the ineffective `pad_item.group_by` parameter. Removing a parameter changes the advertised shape incompatibly, so it bumps the tool surface version even though list results stay flat. Older calls carrying `group_by` are accepted and ignored on both transports; grouping is a CLI table/markdown presentation choice. **v0.133** (BUG-4000) adds the optional bootstrap `playbook_match: {available, billable}` member, omitted when no provider is live. Instructions and the match description require bootstrap `playbook_match.available: true` and a human reading replies for paid matching, never a non-interactive session. No name, enum or parameter moved. **v0.132** (BUG-4877): additive `pad_item.action=backlinks` probes one row past a full page on both transports, returning `has_more: true` and `next_offset` on the structured result plus a note when more exist. A page that is not full, or a full page with nothing after it, is byte-identical to before; no name, enum or param moved. **v0.131** (TASK-4853): additive role park line reads and controls across both transports. `pad_role` gains `park` (`slug` required; `before`, `after`, `expected_park_seq` optional — omit `before`/`after` to park at top) and `unpark` (`slug`, `expected_park_seq`), backed by `PUT`/`DELETE /api/v1/workspaces/{ws}/agent-roles/{slug}/park` (excluded from ChatGPT). `pad_project` gains optional `role` on `ready` and `next` (refused with `validation_failed` on all other actions; reads `GET .../agent-roles/{role}/queue?limit=50`, returning `{count, results, role, now, park?}` with `next` capped to 3 ready items). `pad_item` `claim` gains boolean `ignore_park` (`?ignore_park=true` / `--ignore-park`). Error codes `item_parked` (409), `park_conflict` (409), and `park_anchor_not_in_queue` (422) map identically on stdio and HTTP with details and recovery hints. Dashboard `suggested_next` excludes parked queue items (Now items and fired reminders stay), and bootstrap `roles[].park` carries `{mode, first_parked_ref, set_by, set_at, park_seq}` when parked (omitted when unparked). **v0.130** (TASK-4808): additive `pad_search` boolean `all_workspaces` searches every workspace the caller can read via unscoped `/api/v1/search` (applying read access, OAuth allow-list and token pin) and refuses an explicit `workspace` before dispatch with `validation_failed` on both transports; see "All-workspaces search (v0.130)". **v0.129** (TASK-4806): additive `pad_item` `schedule-resolve` boolean `dismiss_ended` (`done`/`skip` only; implies `end_schedule`; refused as `combination` with `snooze`, `move`, `ack`, or explicit `end_schedule: false`, and `invalid_body` when non-boolean) ends an open item's schedule on its last occurrence and dismisses it from Outstanding for everyone in one transaction (`resolution.ended_dismissed: true`, logs `schedule_end_dismissed`, undo restores `ended_dismissed_at` to null). **v0.128**: `pad_item` `agenda` gains `audience` (`human`|`agent`|`all`, default `agent` on both transports; `human` matches the web UI) and `all_workspaces` (boolean; reads `/api/v1/me/agenda` across all admitted workspaces with `include=` and `counts=omit`, refusing explicit `workspace`, non-`me` `recipient`, and `stale`); see "Agenda audience and all workspaces (v0.128)". New parameter `all_workspaces`. **v0.127** (TASK-4496): additive `pad_item` `schedule-child` action (`ref`, `child`, `child_action` `select`|`waive`|`remove`, `reason` for `waive` only) selects, waives or removes a milestone child; see "Milestone children (v0.127)". New parameter `child_action`. **v0.126** (TASK-4723): `pad_item` `schedule-resolve` `until` (snooze, move) and `schedule-move` `to` (role `target` or `earliest` only) accept a bare date (`YYYY-MM-DD`, refused before), placed at the CALLER's day start (09:00 when unset) in the caller's account zone, as `remind_at` is since v0.125. A resolve answer then carries `resolution.until` (the placed instant, UTC) and `resolution.resolved_from: "day_start"`; a move answer carries `resolved_from: "day_start"`. A caller with no account zone gets `validation_error` with `code: "zone_unset"` naming `pad auth timezone`; an agent-audience commitment, `done`/`skip`, and role `deadline`/`occupied_until` keep the old refusal unchanged. RFC3339 values answer exactly as before. **v0.125** (TASK-4699): `pad_item` `remind` accepts a bare-date `remind_at` (`YYYY-MM-DD`, refused before) and places it at the CALLER's day start (`day_start` on `/auth/me`, 09:00 when unset) in the caller's account zone, never the recipient's; the answer's `remind_at` is the resolved instant and carries `resolved_from: "day_start"`. A caller with no account zone gets `invalid_remind_at` naming `pad auth timezone`; an agent-audience commitment keeps the old refusal unchanged. `remind` (as a schedule) and `schedule-edit` gain `day_start` (boolean; `false` is inert, like `floating`): with a bare-date `start` it is placed at the caller's day start in the schedule zone, fixed at write, so a hard deadline at offset 0 then falls at that time. Not with `window` (refused before dispatch); the server refuses `validation_error` with `details.field: "day_start"` and `code` `requires_date`, `window`, `audience_agent` or `zone_unset`, the same code on stdio and `/mcp`. Additive: every value that worked keeps its meaning. **v0.124**: `pad_workspace` gains the owner-only `rename` action, see "Rename a workspace". The current and new slugs are explicit, and the old slug stays an alias. Additive: no existing action or parameter changes shape. Post-0.124 without a bump (TASK-4713): the `schedule-move` `scope` description now says every occurrence's reminder follows its target; description prose only, no name, enum or parameter shape changes. **v0.123**: `pad_item` `schedule-move` takes `scope` (`occurrence` by default, or `series` with `role: target`), see "Move this and future occurrences (v0.123)". Additive: without `scope` nothing changes. **v0.122** (TASK-4489): `pad_item` `agenda` gains `recipient`, see "Agenda recipient (v0.122)". The default answer changes: the groups now list the caller's own work, and `no_date` is listed instead of the `personal_only` marker. **v0.121** (TASK-4643): adds `pad_needs` (`list`, `not-mine`, `restore`), the caller's needs-you inbox; see "Needs you (v0.121)". Additive; tool and parameter prose trimmed for the prompt budget ("TASK-4643 trim"). Post-0.121 without a bump: `pad_item` create and update responses may carry an additive, `omitempty` `warnings.unrouted_ask: true` (the item is an ask only an agent role holds, so no person sees it; see docs/api.md), and the comment, create and update descriptions and the server instructions say how to ask a person. No name, enum or parameter shape changes, on the same grounds as `warnings.content_outcome`. **v0.120**: instant reminders create run-once commitments; legacy ack keeps work outstanding, creation refuses existing commitments except ended simple run-once commitments without alarms, and closed items pause. **v0.117** (TASK-4538): item update/bulk-update refuse closing a live recurring schedule with `schedule_active` unless `force:true`; no parameter shape changes. **v0.116** (TASK-4537): `schedule-resolve` refuses a `done` or `skip` that would end an open item's schedule with `item_still_open` (details carry `close_options` and `ack_available`) unless the new boolean `end_schedule` is true (refused as `combination` with `snooze`, `move` and `ack`); close the item with `update` afterwards to close it too. New action `schedule-dismiss` (ref) clears an ended schedule from Outstanding for everyone, `not_ended` on a live one; deferred on ChatGPT. Agenda priority rows gain `reason: schedule_ended` with `ended_at`. **v0.115** (TASK-4536) adds fired occurrence acknowledgment (`schedule-resolve`, `state:"ack"`) and acknowledged agenda identity. **v0.113** (BUG-4501) additively lets `ack-reminder` accept an item `ref` instead of `reminder_id`, refusing multiple candidates as `ambiguous_reminder` and both parameters as invalid. **v0.110** (TASK-4412) adds `pad_item` `schedule-link`, `schedule-unlink`, `schedule-move` and `schedule-gate`, preview-first graph writes on both transports. New parameters: `child`, `parent_role`, `child_role`, `link_offset` (API object; `offset` stays numeric pagination), `cancel_policy`, `link_id`, `gate_id`, `blocker`, `apply`, `acknowledge_violations`. Reuses `ref`, `role`, `to`, `reason`, `revision`, `preview`. Catalog wording is shortened without removing rules. ChatGPT: these actions are deferred to v2. **v0.109** (TASK-4356) is additive: `pad_item` `schedule-resolve` takes `actual_done_at` (RFC3339, `done` only, refused with the same text on stdio and `/mcp` for any other state, a bad instant or a fraction of a second; a blank one is not given; the server refuses a future instant and one before the schedule was created), and the new action `schedule-renegotiate` (`ref`, `reason` required; `scope` `occurrence` with `deadline`, or `series` with `deadline_days`/`deadline_secs`, `deadline_behavior` or `remove_deadline`) previews by default (`preview` true writes nothing and answers `{preview, revision}`) and applies with `preview: false` plus that `revision`. stdio runs `pad item remind renegotiate`; `/mcp` POSTs `.../commitment/renegotiate`. Which members go with which scope, and who may change a hard deadline, is the server's to judge and its answer is returned unchanged. ChatGPT: deferred to v2. **v0.108** (TASK-4351) moves schedule read/create/edit/delete/resolve callers to `/commitment`. Read and write responses include roles, journal and timing fields but omit `kind` and `dtend`; clients derive labels from roles (deadline first, then occupied window, then check). CLI and MCP map the existing flags to roles through one shared helper; command/action names and flags stay the same. PATCH accepts `dtstart`, `tz`, `floating`, `rrule`, `rdates`, `exdates`, `anchor`, `audience`, `lead_minutes`, and `roles` (at least one), atomically. An existing native deadline refuses timing/deadline changes for every caller with `409 hard_deadline` (`deadline:combination`); use `POST .../commitment/renegotiate` with a reason and apply with the preview revision. The structured error vocabulary preserves `hard_deadline`, `deadline_owner_required`, and `commitment_changed` on both transports. Ended renegotiations remain `validation_error` with `schedule:ended`, requiring no new MCP error code. **v0.107** (TASK-4105) puts schedules and the agenda on `pad_item`. New parameters: `every`, `start`, `deadline`, `window`, `anchor`, `audience`, `tz`, `floating`, `state`, `until`, `occurrence_at`, `from`, `to`. New actions: `schedule` (read), `schedule-edit` (PATCH: only the parameters given change), `schedule-delete`, `schedule-resolve` (`state` `done` | `skip` | `snooze` | `move`) and `agenda` (read). `remind` gained wall-time syntax (stdio `pad item remind --start ...`, remote `POST .../commitment`); `remind_at` cannot be combined with it. Since v0.120 both forms create commitments. A blank string, `null` or `floating: false` is "not given" on both transports, so padding cannot select the wall-time syntax or clear a rule in an edit; clearing a rule is CLI-only (`pad item remind edit --every ""`). `deadline: none` is a `schedule-edit` value only. `occurrence_at` is required on both transports (a resolve never takes "whichever is current"); `until` (snooze and move only), `from` and `to` must be RFC3339 instants on both, because the CLI's wall times, durations and dates read the caller's zone, which a remote caller does not have. `comment` is optional on `schedule-resolve`; deadline changes use `POST .../commitment/renegotiate` with a reason. Only `schedule` and `agenda` are read-only (`pad_item`'s annotation is unchanged); the five are deferred to v2 on the ChatGPT surface. **v0.106** (BUG-4082) gives each edit's `line_hint` in stdio's `pad_item.patch` remote's rule (v0.104), through the one helper both transports now call. stdio used to forward `edits` to the CLI unread, so its JSON decode refused a string hint that remote coerces (`"5"` is now 5 on stdio too), and took 2^53 or more, which mcp-go's float64 decode of the request may already have rounded, as a line number. Now a hint that is not a whole number below 2^53 (a fraction, `"010"`, a bool, an object) is refused on stdio with remote's `validation_failed`, naming the edit (`(in edits[1])`); `null` is absent, and an edit that is not an object keeps its path. Remote is unchanged. Behavior only; the schemas are unchanged. **v0.105** (BUG-4070) applies v0.104's rule on stdio to every top-level parameter declared `"number"`, before the value becomes CLI text. A string used to reach the CLI verbatim: an int flag parses base 0, so `"010"` was 8, `"0x10"` 16, `"1_000"` 1000 and `"+5"` 5, and `pad_chat` delete's positional `seq` parses base 10, so `"010"` was 10. Now a string is accepted only as a plain decimal integer with no leading zero, bounded |x| < 2^53, and forwarded unchanged; every other string is refused with `validation_failed` naming the parameter. A JSON number used to be formatted and forwarded whatever its size; now one that is not whole, or of magnitude 2^53 or more (which the decoder may already have rounded), is refused the same way, as remote has since v0.103. For a string or a JSON number, stdio now accepts and refuses what remote does. Other types keep their path: `intParam` (`pad_item` list and history `limit`) reads `null` as absent, so the default applies (v0.104), and refuses a bool, an array or an object; everywhere else the CLI's own parse refuses all of them; the nested `pad_item.patch` `edits[].line_hint` is BUG-4082. Behavior only; the schemas are unchanged, as for v0.103 and v0.104. **v0.104** (BUG-4065) stops reading a numeric parameter's non-number value as absent. A string, a bool, an object or an array used to be dropped, so the default applied, and a string `expected_seq` made a content write unguarded. Now only `null` is absent. A string is accepted when it is a plain decimal integer with no leading zero (an optional `-`, then `0` or digits not starting with `0`), parsed exactly and bounded like a JSON number (|x| < 2^53): `"10"` is 10, and `"123"` is a guarded write. Every other string (`"010"`, `"1.0"`, `"1e3"`, `" 10"`, `"+10"`, `""`) and every other type is refused with `validation_failed` naming the parameter; `"010"` is refused because stdio's CLI flags read it as octal 8. An empty string or `false` is refused, not skipped as absent. It covers the v0.103 doors, including every numeric key on a query-string door (item backlinks, item search, item context's `budget`, project activity, project standup and changelog), where a bool, an object or `"abc"` used to reach the server's `Atoi` and silently become its default, plus `pad_item.update`'s and `pad_item.patch`'s `expected_seq`, `pad_item.patch`'s `edits[].line_hint`, `pad_item.link-pr`'s `pr_number` (a `json.Number` is read exactly; 2^53 itself is now refused), the `sort_order` of `pad_collection` and `pad_role` update (which used to reach the server's decode as a 400), and `pad_chat`'s `since`, `limit`, `reply_to`, `seq` and `to` (2^53 now bounds a float64; `json.Number` `"1e6"` is accepted; a present `null` is still refused there, as before, with the same message). Non-numeric query keys are still forwarded verbatim. The parameters are declared `number`, so the bump is owed by behavior, as for v0.103. **v0.103** (BUG-4061) refuses a numeric parameter that is not a whole int64, with `validation_failed` naming it, where it used to be silently changed: a fraction truncated (`limit: 1.5` read as 1, and `pad_item.list`'s `limit: 0.5` as the default), a value outside int64 converted to an implementation-defined one, and a `json.Number` that did not parse was dropped as absent. It covers `limit`, `offset` and `days` on every door that reads them locally, `pad_item.list`'s and `pad_item.history`'s `limit`, every query-string door the remote dispatcher builds with `buildQuery` (item backlinks, item context's `budget`, project activity, item search, project standup and changelog), whose server parsers used to read a forwarded `1.5` as absent and use their default, and `expected_seq` (range and `json.Number`; fractions were already refused). A whole `json.Number` written with an exponent (`1e6`) is accepted, and is parsed exactly. A number decoded as float64 with magnitude 2^53 or more is refused, because the decoder may already have rounded it (2^53 is the rounded image of 2^53+1; the largest accepted is 2^53-1). A `json.Number` keeps the full int64 range. These parameters are declared `number`, so the refused inputs were valid under the advertised shape: the bump is owed by behavior, not by a schema change. A zero or absent `limit` still means the default. **v0.102** (TASK-4042) adds the global `pad_chat` tool with `list | inbox | show | send | delete | read` actions on both local stdio and remote HTTP transports; agent chat is excluded from ChatGPT. Targets are `C<n>`, `<n>`, or `@<name>` (send ensures an unknown DM). Show marks through the highest returned message only when the page reaches back to the last read message (minimum returned seq <= read_seq+1); a gap or empty page marks nothing, and `no_mark` skips marking. Remote `mark` reports success (`marked:true`, `read_seq`), gaps (`marked:false`, `reason:"gap"`, `read_seq`, `first_unshown`, `last_unshown`), empty pages (`marked:false`, `reason:"empty"`, `read_seq`), or follow-up errors (`marked:false`, `error`); it is omitted with `no_mark`. Replying marks through `reply_to`; a follow-up mark failure preserves the successful show/send result, with a CLI stderr warning. Limits are 1..200. Existing descriptions were reworded and detail moved to **Tool description detail (moved for the prompt budget)** below; no rule, caveat, refusal or ref was dropped. Messages, including owner-authored messages, are information by default; MCP cannot enable direction. Remote chat without a declared agent name returns a structured `agent_name_required` error. This is additive: no existing tool, action or parameter changes. **v0.101** (TASK-4035) adds the read-only `pad_project.action=catch-up` (additive, on the v0.28 grounds): the caller's own catch-up digest from `GET /workspaces/{ws}/catch-up` (no params), on both transports, plus a read-only ChatGPT `catch_up`. It never marks caught up: `PUT /me/seen` stays web-only (ruling 380aa793), so `pad_project` keeps its read-only annotation. Some existing tool descriptions were reworded to fewer bytes to pay for it; no rule, caveat, refusal or ref was dropped. **v0.100** (BUG-3864) makes a refused call name its cause on BOTH transports: `permission_denied` gains `details.reason` (`role`, `token_scope`, `no_access`, `workspace_not_authorized`) when the server names the gate, with a hint per reason saying what to do next (a read-only API token is told to create a "Read and write" one). With no reason, the hint leads with the server's message and claims no cause; it used to say "Insufficient role" for every 403. An unverified Cloud email is the new code `email_not_verified`, the server's own, where remote said `permission_denied`. Stdio gets both from a structured marker the CLI root writes for a 403 coded `forbidden`, `permission_denied` or `email_not_verified`; before it, the token-scope and unverified-email refusals said `server_error` there. BEHAVIOR bump on the v0.45 grounds; no name, enum or param shape changed. **v0.99** (BUG-3790) bounds `pad_item` `starred` the same way: at most 300 items, most recently starred first, with `has_more: true` and the truncation note when more exist. It never pages. Both transports ask for one row past the cap (remote `GET /starred?limit=301`, stdio `pad item starred --limit 301`, a new CLI flag; without `--limit` the CLI walks every page). Starred used to return everything. Additive, on the v0.53 grounds. **v0.98** (BUG-3704) makes `pad_item` `list` say when it is truncated: it asks for one row past its limit and, when that row comes back, returns `limit` rows with `has_more: true` on the structured result and a second text block telling the agent to narrow the filters or raise `limit` (max 300). It never pages for the agent. A list that fits is unchanged. Additive, on the v0.53 grounds. **v0.97** (TASK-3613) adds an optional `worker_id` to `pad_item` (`claim`, `release`) and `pad_project` (`next`, `ready`): a lease is now held under a worker id plus the account, the holder label is display only, a claim answers with the caller's `worker_id`, and passing it back resumes the lease from another connection (see **Leases** above). `lease_held` details gain `worker` (the short id). The remote default holder label is the bare client name. ADDITIVE bump on the v0.53 grounds. **v0.96** (PLAN-3598 slice (c)) adds `pad_item.action=context` (`ref`; optional `intent`, `role`, `budget`), read-only, which returns one brief for working an item: the body of `GET /items/{ref}/context`, with the item and its seq, its parent chain with parsed acceptance criteria, the conventions whose trigger matches the intent (plus the always-on ones), matching playbooks, deps, decisions, links, conflicts, and what was omitted for size. New codes are `unknown_intent` (400, with `details.valid_intents`) and `unknown_role` (400). Both transports (`pad item context <ref> [--intent] [--role] [--budget]`). ADDITIVE bump on the v0.53 grounds. **v0.95** (TASK-3611) adds `pad_item.action=link-pr` (`ref`, `pr_number`, `pr_url`; optional `pr_title`, `pr_state`, `pr_branch`, `pr_repo`), which links a pull request from metadata the agent supplies, fetching nothing from GitHub, through the typed `github_pr` member; and `action=unlink-pr` (`ref`), which removes the link and refuses an item with none, as `pad github unlink` does. Both transports (`pad github link <ref> --pr-number N --pr-url U ...`, new flags). ADDITIVE bump on the v0.53 grounds. **v0.94** (TASK-3611) adds `pad_item.action=reminders` (`ref`), which lists an item's reminders with their ids (armed, fired, acknowledged), and `action=unremind` (`reminder_id`), which disarms one, on both transports. Listing is read-only; disarming needs edit permission on the item, as on the CLI. Re-arm stays CLI-only (`pad item remind --rearm`). ADDITIVE bump on the v0.53 grounds. **v0.93** (TASK-3611) makes `pad_item.action=create` and `update` over the local stdio transport WRITE a `fields` value that is an object or array, which they used to refuse (BUG-2850): the stdio door passes those keys, and every other non-string value (numbers and booleans, which `--field key=value` delivered as text unless the schema typed them), to the CLI as one `--fields-json` object (a new additive flag on `pad item create` / `update`), keeping their JSON types, as the remote door sends them. Any other action still refuses one. ADDITIVE bump on the v0.53 grounds. **v0.92** (TASK-3585) adds `op_key` to `pad_item.action=comment`, `note` and `decide`: retrying the same request with the same key answers the comment or entry the first attempt made instead of appending again, recorded in the write's own transaction. On the item-update route a key is accepted only with an append (and `source`); any other member alongside it is refused 400. `idempotency_target_gone` (410: the item or comment the key wrote has since been deleted) is now a structured code on both transports, with its own hint; at 0.91 it reached MCP as a generic error. No name, enum or param moved. ADDITIVE bump on the v0.53 grounds. **v0.91** (TASK-3585) adds `op_key` to `pad_item.action=create`: retrying the same create with the same key answers the item the first attempt created (as it stands now) instead of creating a second one; the answer is recorded in the create's own transaction. A key reused for a different create is refused `idempotency_key_reused`; one still in flight answers `idempotency_in_flight` (both codes already existed, and are structured on both transports for any route). A replay whose item has since been deleted answers HTTP 410 `idempotency_target_gone`, which at 0.91 reached MCP as a generic error. No name, enum or param moved. ADDITIVE bump on the v0.53 grounds. **v0.90** (TASK-3585) adds `pad_item.action=patch` `op_key`, an idempotency key: the same request retried with the same key returns its first answer instead of applying again; new codes `idempotency_key_reused` (422), `idempotency_in_flight` (409) and `patch_outcome_unknown` (409, with `seq` and the diff since). ADDITIVE bump on the v0.53 grounds. **v0.89** (PLAN-3578 step 3) adds `pad_item.action=patch` `undo` (a `patch_id`), which inverts that patch, anchored on the text around each edit as it landed, refusing when that text has changed since, and the code `patch_not_found` (404). ADDITIVE bump on the v0.53 grounds. **v0.88** (PLAN-3578 step 2) makes `pad_item.action=patch` on an item open in a browser editor APPLY (the editor applies it as a narrowed replace of its live document; the answer adds `content_state: "applied_pending_flush"`) where it was refused `patch_room_open`, and adds the code `patch_unstable_roundtrip`. `patch_room_open` now means only an older editor holds the item. BEHAVIOR bump on the v0.84 grounds. **v0.87** (PLAN-3578 step 1) adds `pad_item.action=patch {ref, edits:[{old, new, line_hint?}], expected_seq?}`: exact-text edits to the body (each `old` occurs exactly once, applied in order, all or nothing) answered with `{seq, patch_id, version_id, rebased, intervening?, diff}`. A moved `expected_seq` is applied over and reported, never refused. Refusals write nothing: `patch_anchor_missing`, `patch_anchor_ambiguous` (`details.lines`), `patch_room_open`. `get` gains `lines` for numbered body lines with `seq`. ADDITIVE bump on the v0.38 grounds. **v0.86** (PLAN-3555 phase 1) adds `pad_item.action=update` `replace` (bool): the deliberate overwrite of content with no version token, refused with `expected_seq` / `expected_updated_at` or without `content`. A content write with neither carries `warnings.unguarded_content_write: true`, and a later release refuses it. A seq `update_conflict` on a content write gains `details.content_write`, `changed_at` and `changed_by_kind`, a message naming both seqs that says not to resend the body, and the same "re-read and merge, do not resend" hint on both transports. ADDITIVE bump on the v0.53 grounds. **v0.85** (BUG-3544) makes `pad_workspace.action=invite` on an instance with no account yet (the setup window, reachable over local stdio) answer 409 `setup_required` ("This Pad instance must be initialized with pad auth setup") and write nothing, where it answered 500 (`server_error`) from the invitation's inviter foreign key. BEHAVIOR bump on the v0.58 / v0.45 grounds. **v0.84** (BUG-3542) makes a `pad_item` content update answer 409 `content_not_applied` with `details.apply_reason: "unconfirmed_edits"` when a browser tab holding the item open still has typing the server has not stored; token or not, other fields land and the content does not. Wait, re-read and resend; `overwrite_pending_edits: true` is the only override. BEHAVIOR bump on the v0.39 / v0.43 grounds. **v0.83** (TASK-3539) makes `pad_collection` create and update REFUSE a `schema` in which a field has no key, two fields share a key, or a select field lists an empty option or the same option twice, with 400 `validation_error` naming it (`field key "status" is defined more than once`). BEHAVIOR bump on the v0.43 / v0.48 grounds: a write door refuses a call it used to accept. Write-only: a schema already stored with a repeat still reads, and an update that sends no schema still applies. **v0.82** (PLAN-3535 PR 2) makes the items of a REFERENCE collection (`tracks_work: false`) stop counting as open work on every agent surface: `pad_project` next / ready / stale / standup / changelog, the dashboard and bootstrap dashboard, item progress, the `open_children` close guard and the attention decision set leave them out, and a report with no `collections` leaves the collection out as it already did a system one. Sidebar counts, item lists, search and links are unchanged; a collection without the key counts as work. BEHAVIOR bump on the v0.49 grounds. **v0.81** (PLAN-3535 PR 1) adds a `tracks_work` boolean to `pad_collection` create and update: false makes the collection REFERENCE material whose items stop counting toward parent progress, close blocking, Insights and open-work counts (applied by the follow-up PRs). On update it sets that one settings key server-side and leaves the rest alone; omitted, create picks work iff the done field can finish and update leaves it unchanged. ADDITIVE. **v0.80** (BUG-3533) makes `pad_item.action=import` work over remote `/mcp`: it answered `validation_failed` "artifact is required" on every call, because the catalog action dropped `artifact` from the input the HTTP dispatcher reads. Stdio is unchanged. ADDITIVE bump. **v0.79** (TASK-2863) lets a read-only grant (`read` / `pad:read`) run a playbook: `pad_playbook.action=run` stores nothing, and was refused only because it is a POST. It is the one POST a read grant may make (an exact-path allowlist); `match` and every write stay refused. BEHAVIOR bump, additive in effect. **v0.78** (TASK-2308) answers a remote `/mcp` WRITE action from an OAuth connection that can only read (`pad:read`), in a `tools/call` request of up to 1 MiB, with HTTP 403 and a `WWW-Authenticate` `error="insufficient_scope"` challenge naming `scope="pad:read pad:write"` and the metadata document, before dispatch, where it got a `permission_denied` tool result; that challenge is what lets a client re-authorize with the wider grant. Every such call was already refused, so nothing that worked is refused now. A read-scoped PAT keeps the tool error (it cannot re-authorize), as does a larger request, and the ChatGPT mount keeps its own challenge. The 401 challenge also names `scope`. BEHAVIOR bump. **v0.77** (BUG-2772) records a remote `/mcp` write as an AGENT write named by the client's declared MCP `clientInfo.name`, where it was recorded as the human, and gives a remote call a per-connection default lease holder (`claude-code#3f9a12c4`); see "Remote caller identity" below. A claim on an item another holder leases now answers `lease_held` with `details.holder` and `details.expires_at` on both transports, where remote said `conflict` and stdio `server_error` (BUG-3496). BEHAVIOR bump. **v0.76** (TASK-1809) makes a `pad_item` `claim` / `release` with no `holder` hold the lease under the caller's agent name (the `X-Pad-Agent` the CLI sends), else the account's email, where it was the email alone: several agents on one account silently shared one lease, a second claim answering 200 by refreshing the first. It now answers 409 `lease_held` naming the first agent. `pad_project.action=next` / `ready` leave out items whose live lease a claim by the caller would lose (same identity, the claim's own predicate, filtered before the cap of three; reminders are not filtered). Remote /mcp sends no agent name, so its default is still the email (TASK-3495). A lease taken before the upgrade is another holder's to the same agent for up to its TTL. BEHAVIOR bump on the v0.70 grounds. **v0.75** (BUG-3480) makes `pad_item.action=list` on both transports refuse a filter key no schema in scope declares and no item in scope stores (400 `validation_failed`, "invalid list filter ..."), where it answered an empty list, and refuse a key that is not a field key, which the store used to drop (answering the unfiltered list). BEHAVIOR bump on the v0.43 / v0.29 grounds; see the item list endpoint bullet under API. **v0.74** (TASK-2188) makes `pad_collection.action=update` answer, on both transports, with an `omitempty` `warnings.orphaned` [{field, option?, items}] naming each field, or select option, its schema removed that live items still hold. Nothing is refused. ADDITIVE, the v0.67 grounds; 0.73 is BUG-3480's. **v0.72** (TASK-2189) adds `pad_collection` `list-archived` (read-only) and `restore` (owner-only, by slug or id), backed by the new `GET /workspaces/{ws}/archived-collections` and `POST /workspaces/{ws}/archived-collections/{ref}/restore`: an agent's archive is recoverable by an agent. ADDITIVE. **v0.71** (TASK-3462 U3a) adds an `omitempty` `builtin_updates` count to the bootstrap on every door that returns it (the conventions and playbooks Pad ships whose library text changed since the workspace's copy, among the items the caller sees in full), and a server-instructions section telling the agent to mention it once and never apply an update itself. ADDITIVE. **v0.70** (BUG-3453) makes `pad_project.action=next` / `ready` fill any slot the existing tiers leave empty with ordinary open items from non-system collections that declare `priority` or `severity` (an initial status like `new` counts), ranked below every item admitted before, so a full list is unchanged and a moved-in backlog with no priorities is no longer "nothing ready". BEHAVIOR bump on the v0.49 grounds. **v0.69** (TASK-2314) makes every REMOTE route that needs a workspace and lacks one answer `no_workspace` with `available_workspaces` and a hint, as stdio always did, where it answered `validation_failed` "workspace is required"; the single-workspace default now runs before the `assign` / `role` resolvers. BEHAVIOR bump on the v0.42 / v0.45 grounds. **v0.68** (BUG-3448) makes the item resource render a structured field as compact JSON instead of Go's map syntax, keep a number above 2^53 to its digits and render a JSON null as `null`; the agent projection stops rounding large numbers. BEHAVIOR bump on the v0.62 / v0.64 grounds: an output shape changed, no name, enum or param moved; scalar fields render as before. **v0.67** (BUG-3446) lets a create in a system conventions or playbooks collection ADD a trigger/scope word the library itself uses to the select options instead of refusing it, so `pad_library.activate` and B3's literal create succeed in a `blank` workspace, and adds an `omitempty` `warnings.options_added` to the create result on both transports. A word the library does not use is refused as before. ADDITIVE. **v0.66** (BUG-2136) makes `pad_workspace.action=invite` always create a pending invitation, never add an existing account directly; see `internal/mcp/version.go`. **v0.65** (TASK-3413, SPEC-6 U9c) adds `omitempty` `via_app` and `via_app_name` to items an installed app CREATED (items.created_via_app, never the last app writer), comments an app wrote and version rows an app's write made, on both transports (`pad_item` get, list summary and full, comments, history summary and full). The name is the app's bot display name, else its origin, and survives uninstall. ADDITIVE. **v0.64** (BUG-3379) adds an `omitempty` `imported: true` to comments, attachment rows and version rows a workspace import wrote, on both transports (`pad_item` comments, `pad_attachment.list`, and `pad_item.history` with `full: true`; history summary rows and attachment `show` do not carry it): import keeps the export's author strings and uploader ids verbatim, and the flag says they were not verified here. ADDITIVE. **v0.63** (TASK-3321) adds an `omitempty` `actor_name` to every `pad_item.action=history` summary row on both transports, the display name of who made the change, where rows said only `user` or `agent`. ADDITIVE. **v0.62** (BUG-3326) makes remote /mcp `pad_set_workspace` embed the workspace bootstrap, as stdio always did: the in-process bootstrap resource read, run as the token's user under the same scope/consent perimeter, so a workspace the caller cannot read embeds nothing. ADDITIVE; no name, enum or param changed, and stdio is unchanged. **v0.61** (TASK-3321 U0b) marks `pad_workspace` destructiveHint:true and openWorldHint:true, because `invite` sends an email to an arbitrary address, and `pad_playbook` openWorldHint:true, because `match` sends text to the decision provider. Annotation-only BEHAVIOR bump on the v0.20 grounds; every other tool's block is unchanged. **v0.60** (TASK-2198 U4) makes `content_state: "applied_pending_flush"` clear ON ITS OWN on every door that carries it: after the item's collab room closes (or a one-minute sweep finds it dormant) the server rebuilds the body from the op-log and stores it, moving `seq` (a held `expected_seq` then answers `update_conflict` instead of `content_pending_flush`) and adding a `system` / `recovery` version. BEHAVIOR bump on the v0.59 / v0.39 grounds; no name, enum or param changed. Not a guarantee (failures, set-aside rows, `PAD_MATERIALIZE=off`), so re-read later, never re-send, still stands. **v0.59** (BUG-3252, tombstone ruled over cascade) makes `pad_item.action=delete-comment` on a comment with replies SUCCEED, leaving a tombstone (body emptied, author and timestamps kept, additive `deleted: true`) its replies stay under; it is removed when its last reply is deleted. `edit-comment` on a tombstone answers 409 `comment_deleted` on every transport. BEHAVIOR bump on the v0.58 grounds; `comment_has_replies` stays classified for older servers. **v0.58** (BUG-3252) makes `pad_item.action=delete-comment` on a comment that still has replies answer 409 `comment_has_replies` (details `comment_id`, `reply_count`) on every transport instead of `server_error`: `comments.parent_id` has no ON DELETE, so the delete failed the FK inside the store. Nothing is deleted either way. Tombstone was then ruled over cascade; v0.59 replaced this refusal with it. BEHAVIOR bump on the v0.45 grounds. **v0.57** (TASK-2695) adds `pad_item` `edit-comment` (ref, comment_id, message) and `delete-comment` (ref, comment_id) on all three transports, backed by the item-scoped routes `PATCH/DELETE /workspaces/{ws}/items/{ref}/comments/{id}`, which answer 404 unless the comment is on `ref` and otherwise run the workspace routes' handlers (edit author-only, delete item-edit). CLI: `pad item comment-edit` / `comment-delete`, refused against a server without the `item_scoped_comment_writes` capability. Every serialized comment gains a derived `edited` bool (updated_at > created_at), and `pad item comments` prints each comment's id. ADDITIVE. **v0.56** (BUG-3244) gives `content_state` a second value, `superseded_set_aside`, on every MCP door that carries it (`pad_item` get / full list, `pad_playbook` run, the item resource's line above the body): edits an editor schema-version rebuild set aside, which opening the item will NOT restore, so the resource line and the `content_pending_flush` hint (chosen by `details.set_aside_rows`) name `pad item set-aside` and `overwrite_pending_edits` instead. ADDITIVE bump: no name, enum or param changed, but an agent branching on the one-word vocabulary meets a word whose remedy differs. Reading or discarding the rows alone is not on the catalog. **v0.55** (BUG-2659) sends `pad_item.action=search`'s `collection` to /search as typed, and /search resolves it exact-first per workspace in scope (the item routes' resolver). In a workspace holding both `task` and `tasks`, `collection: "task"` now answers from `task` instead of `tasks`; every other workspace is unchanged, because the shorthand still resolves server-side. Stdio reaches it through the CLI, which sends the name as typed only to a server advertising `search_collection_resolution`. BEHAVIOR bump on the v0.36 / v0.40 grounds. **v0.54** (BUG-3217) keeps a `fields` number's literal through MCP on both transports (mcp-go's argument decode rounded anything above 2^53, and stdio's `--field` stringify carried the rounded value), and REFUSES a `fields` number beside a `field` entry for the same key when they differ as exact numbers — two values that differ only above 2^53 used to collapse into one rounded write; a matching pair (3.0 beside n=3) still collapses. BEHAVIOR bump on the v0.48 grounds. **v0.53** (BUG-2819) adds `filename_source` (caller / normalized / substituted / derived / unknown) to every `pad_attachment.action=list` row on both transports, because a stored filename cannot say whether the caller sent it or the server substituted it. ADDITIVE, the v0.28 / v0.13 disposition; `show` does not carry it, and `mcp_audit_log.tool_name_source` reaches no catalog action. Rows written before it read `unknown`, never `caller`. **v0.52** (BUG-2367 item 4) refuses a move or copy (every migrate door) that would change an item between open, done and abandoned unless the caller names the destination done field. Only the STATE is compared, so two values that both mean done carry. Move answers 400 `state_change_requires_value` with details `{field, options, from, to}`; bulk move puts it in a `failed[]` row; the copy answers 400 `validation_error` with the same sentence; the preflight emits a needs_value row with reason `state_change`, which the web dialog picker renders. A destination with no done select field is exempt. BEHAVIOR bump. **v0.51** (BUG-2367) stops every migrate door (single move, bulk move, cross-workspace copy and its preflight) carrying a value into a field the destination marks `computed` (preflight drop reason `target_computed`) or a value that collides on a destination `unique_scope` field. Provenance decides, the TASK-2878 rule: a CARRIED collision is dropped and reported (`not_unique`), a supplied override or injected default that collides is refused 409 `conflict`, and a required field emptied by the drop is refused as required, which is the existing needs_value route. Before it, single move answered 500 on the indexed `invocation_slug`, bulk move leaked the SQL error, and an unindexed unique field stored a duplicate. Reporting is additive and omitempty: `warnings.not_unique` [{key, value, holder?, message}] on the move response, bulk `updated[]` rows and the copy response, and a `detail` sentence on the preflight's dropped row. `holder` is present only when the caller may see that item, so the drop is not an existence oracle. BEHAVIOR bump on the v0.43 / v0.29 grounds. **v0.50** (BUG-3014) adds an ADDITIVE `omitempty` `stored_as_text: true` to a `relation_targets` entry whose stored value is not UUID-shaped (a title a bundle import carried verbatim, or legacy free text). Such a value was never an id and used to hydrate as a plain id-only entry, which reads as "gone or hidden"; an id-only entry without the flag keeps that meaning, and a UUID-shaped value, resolved or not, is byte-identical to v0.49. The predicate is syntactic, decided from the stored bytes and never from a lookup, so it discloses nothing, and deliberately not coupled to the resolver ladder. The CLI prints `"<text>" (text, not a reference)` and the web chip says the same. **v0.49** (BUG-2410) makes `pad_project.action=report` with no `collections` param leave out SYSTEM collections (`Collection.IsSystem`: Conventions and Playbooks), which were counted in Insights' created, WIP and status totals; naming one explicitly still includes it. BEHAVIOR bump on the v0.40 / v0.42 grounds: a default call's content changed for every caller (web Insights, print, `pad project report`, both MCP transports, all through the one store rule). **v0.48** (BUG-3163) makes `pad_item.action=create` REFUSE a `field` / `fields` entry naming any reserved metadata key (`implementation_notes`, `decision_log`, `github_pr`, `convention`) on every transport, with 400 `validation_error`, creating nothing: create was the last door that stored one, as a string no extractor reads. Library activation, its one system writer, moves to an additive typed `convention` create member (not on the catalog; `pad_library.activate` is unchanged), and the CLI verifies from the stored fields that it landed, because an older server ignores the member and answers 201. BEHAVIOR bump on the v0.47 grounds. **v0.47** (BUG-2696) makes `pad_item.action=update` REFUSE a field setter naming `github_pr` on every transport (400 `validation_error` naming `pad github link` / `unlink`), closing the exemption v0.23 left: that door stored the PR as an unreadable string, so no link ever rendered. The writer is a new additive, typed update member (`github_pr` object + `clear_github_pr`) used by `pad github link` / `unlink` / `project reconcile`, deliberately NOT on the catalog (a remote PR-link action waits on the catalog-trim decision). BEHAVIOR bump; item create is BUG-3163. **v0.46** (BUG-3156) makes `pad_item.action=bulk-update` over stdio and remote REFUSE, per item, a status or priority change on an item whose collection does not declare that field, writing nothing for that item: the answer WebMCP has given since v0.44, so the three transports agree. Rows keep each transport's shape (stdio `failed[]` with `validation_error`, remote `results[]` with `validation_failed` and the server message in `hint`). The mechanism is the update door's new `refuse_undeclared_fields` member, which both bulk-update transports set; `pad_item.update` does not, and still accepts-and-warns. A server that predates the member ignores it, which is the old accept-and-warn. BEHAVIOR bump on the v0.44 / v0.43 grounds. **v0.45** (BUG-2829) reports an HTTP 413 as `too_large` on BOTH transports, with the server's own code in `details.reason`, where it used to be `server_error`: three deliberate caps are reachable from the catalog (a title rename's link cascade, an oversized outbox event, an oversized artifact import), and the old code read as transient and invited a retry that fails identically. Remote maps 413 in `classifyHTTPStatusKind`; stdio gets it from a structured marker the CLI root writes for any 413, and `too_large` joins `allowedStructuredErrorCodes`, which a test now proves contains every code any CLI marker writer emits. BEHAVIOR bump on the v0.42 grounds; no name, enum or param shape changed. **v0.44** (BUG-3154) makes `pad_item.action=bulk-update` over the WebMCP browser transport REFUSE, per item, a status or priority change on an item whose collection does not declare that field: the item lands in the bulk response's `failed` array with `validation_error` naming the collection and field, nothing is written, and the rest of the call applies. The door is `POST /items/bulk` (`set-priority`, and `move` with a `status`, with or without a `collection`, where the target's schema decides), where the request carries an operation and a value and the SERVER chooses the key; it used to store an orphan field and report the item updated. BEHAVIOR bump on the v0.43 / v0.40 grounds. The transports disagreed after it, stated rather than implied: stdio and remote issued a per-item PATCH, the single-item update door, which ACCEPTED the key with `warnings.undeclared_fields` (v0.27), until v0.46 converged them. **v0.43** (BUG-2379) makes `pad_item.action=move` REFUSE a field override naming a field the destination schema does not declare, with 400 `malformed_override` — the same check, code and message the cross-workspace copy already used. BEHAVIOR bump on the v0.40 / v0.29 grounds: a write door refuses a call it used to accept, where it used to store the key as an orphan field no schema renders. Create and update still ACCEPT undeclared keys with `warnings.undeclared_fields` (v0.27), because callers round-trip the whole fields blob; an override is a fresh assertion about the destination schema, not round-tripped state. **v0.42** (BUG-3142 + BUG-3147) changes the error CODE a LOCAL STDIO caller receives for two failure families that used to arrive as retryable `server_error`: an argv refusal (cobra/pflag: unknown flag, arg count, …) is now `validation_failed` with its message kept, and a 429 on any command is now `rate_limited` with `details.retry_after_seconds`, via the structured marker line the CLI writes at its root. It also stops the refusal that caused most of the first family: `BuildCLIArgs` now emits flags first and the positionals behind `--`, so free text starting with `-` (`item search "-ship it"`) is no longer parsed as a flag. BEHAVIOR bump; no name, enum or param shape changed, and the remote transport is untouched. **v0.41** (PLAN-3114 U5 / TASK-3120) adds a `match` action to `pad_playbook`: given free `text`, a Choice question over the workspace's ACTIVE playbooks plus a reserved `"none"` option returns the best match's ref (or `"none"`), confidence, per-option probabilities and the model. No provider configured → 404 `decision_provider_unavailable`; a provider error or an out-of-set answer → 502 `decision_provider_error`. Pure ADDITIVE bump (new action + param, nothing existing moved), read-only and side-effect-free. **v0.40** (BUG-3028) gives a scalar `relation` ONE stored form for "no target", the key ABSENT, converging on multi_relation's rule. A blank (`""` or whitespace) a write SETS — create, `fields_patch`, a changed value in full `fields`, a move/copy override — is normalized to absent before validation, so a `required` relation is refused as required (a patch blanking it now gets the answer deleting it always got). A legacy blank a write only CARRIES — an untouched key under `fields_patch` (normalized by the store under its write lock, via `ItemUpdate.BlankRelationKeys`), an unchanged value in full `fields`, move, copy, artifact import — is normalized after validation and never refused. An empty list filter on a scalar relation key of a collection-scoped list (`owner=`) matches all three spellings. BEHAVIOR bump; no shape change. Workspace import (`store.ImportWorkspace`) still stores blobs verbatim; its legacy blanks normalize on the next write. **v0.39** (BUG-3133) refuses `pad_item.update` that sets content WITH a version token (`expected_seq` / `expected_updated_at`) while the item's op-log holds content-bearing rows above its flush watermark, with 409 `content_pending_flush` (details `ref`, `pending_rows`). BEHAVIOR bump on the v0.35 / v0.36 grounds, carrying one additive param: `overwrite_pending_edits` lifts it, on the API, the CLI (`--overwrite-pending-edits`; `pad item edit --force` sets it on the save) and MCP alike, because an agent must be able to clear the refusal without a browser. The token guards the ROW and a tab's unflushed typing is not in it, so the write used to replace those edits — through the applier's setContent with a tab open, and by the direct path's op-log prune, which DELETES them, with none. Its own code rather than `update_conflict` because re-reading returns the same row and seq. A write without a token, without content, or to an item with nothing pending is unchanged, except that a direct write now reports `warnings.pruned_pending_edits` (additive, omitempty) when its prune deleted such rows. The check runs in the write's own tx; on the direct path it is under the item lock and appendMu and exact, on the applier path a tab can still type in the one server hop between the check and setContent. (v0.37 and v0.38 — the `agent` projection on `pad_item.get` and `claim` / `release` — are in `internal/mcp/version.go`; this paragraph had stopped at v0.36.) **v0.36** (BUG-3082) stops a REF-SHAPED `relation` value falling back to matching by item NUMBER when its prefix names a collection that is LIVE in the workspace; such a value is now `not_found`. BEHAVIOR bump on the v0.35 / v0.30 / v0.29 / v0.16 grounds — no tool name, action enum or param shape changed, but a write door refuses a value it used to accept. It finishes v0.29: that entry closed free-text corruption ("red" resolving to whatever is slugged `red` today) and left the same corruption open for anything shaped like a REF, which is the spelling the docs tell callers to prefer. Item numbers are workspace-unique and sequential ACROSS collections, so `CONVE-1` and `SECRE-1` are never both real — the fallback dropped the prefix, matched on the number alone, and landed on an item that was usually inside the field's declared collection, so the wrong-collection check above it passed and NOTHING was raised: a caller wrote `CONVE-1`, the item stored a different item's UUID, and the write answered 201 with the substitution visible only in `relation_targets`. The predicate is about the PREFIX rather than the item because a collection RENAME changes its prefix and a relation already written as the old ref must keep resolving (BUG-2873) — that ref's prefix names nothing afterwards, so the fallback still fires for it, while a prefix that IS live and simply holds no item at that number is the caller naming a real collection that does not contain what they said. A SOFT-DELETED collection counts as absent IN THAT PREDICATE, for the same reason a renamed one does — a claim about the fallback only: the exact-prefix lookup ahead of it never filtered on the collection’s own `deleted_at`, so an item whose collection was soft-deleted still matches THERE and never reaches the predicate. That is left alone rather than made consistent, because it cannot retarget — the downstream collection check refuses it. RESIDUAL, stated rather than implied and pinned by a test: a ref pasted from ANOTHER workspace whose prefix also names no collection here still resolves by number, because nothing in the value distinguishes it from a rename's leftover. No escape hatch, for v0.29's reason. Out of scope and unchanged: `GetItemByRef`, the navigational read path, where landing on the moved item is the helpful answer. **v0.35** (BUG-3079) makes an injected schema DEFAULT take the same `validateFieldType` check a caller-supplied value takes; one that fails is DISCARDED and named in `warnings.dropped_fields` instead of being stored. BEHAVIOR bump on the v0.30 / v0.29 / v0.16 grounds — no tool name, action enum or param shape changed, but a write door stores something different from what it stored before. Unlike v0.29, which turned an accepted value into a refusal, this turns a stored value into a reported drop: a create that used to land WITH a bad field still lands, without it. What it closes is two doors disagreeing about one value, decided only by who put it there. It also widens `dropped_fields` from the single relation case v0.29 introduced to a field of ANY type. No escape hatch, for v0.29's reason. ONE exception, which is the rule finishing its sentence rather than a carve-out: dropping leaves a REQUIRED field absent, which is exactly what the required check reports, so such a write is refused — naming the default as the cause, because a bare "field is required" points its reader at a request that never mentioned the field. **v0.34** (BUG-3037) adds an `expected_seq` param to `pad_item.action=update` — the STRONG optimistic-concurrency token, preferred over `expected_updated_at`. ADDITIVE (the v0.13 / v0.11 / v0.8 disposition): nothing existing moved and `expected_updated_at` still works. It is needed rather than nice because `updated_at` is stored at ONE-SECOND resolution, so two writes to a row inside one second both match the token and NEITHER conflicts — the loser is accepted and silently overwrites the winner, both callers seeing success. That is the shape of agent traffic, so the token agents were offered could not refuse the race it exists to refuse. `seq` is bumped on every mutation of the row under the write lock. Raising `updated_at`'s resolution instead was measured and REJECTED: the column is TEXT on both dialects and compared LEXICALLY in SQL (the since-cursor read plus eight `ORDER BY` sites), and Go's `RFC3339Nano` omits trailing zeros, so a sub-second value sorts BEFORE a whole-second value of the same second and the cursor would start skipping rows. The read side is what makes the token reachable: `seq` now serializes without `omitempty` on `models.Item` AND on the item SUMMARY shape (`cli.ItemSummary`), which is what `pad_item.list` returns by default since v0.9 — a token absent from the shape a caller reads is a token that caller cannot send. A value below 1 is a 400, not a 409: the server never issues one, so a 409 would read as contention that never clears. **v0.30** (BUG-2870) is a BEHAVIOR bump on the v0.29/v0.27/v0.26/v0.16/v0.10/v0.9 grounds — no tool name, action enum or param shape changed. **Every door refuses a padded KEY now**, and each was accepting it differently: /mcp trimmed it and wrote the declared field, the CLI stored a ghost field beside it — so both refuse something they used to accept. What is /mcp-only is the VALUE half, which it used to trim and type and now passes through to the same validation the CLI has always applied. A caller writing canonical entries sees no difference at either door. A second, separately-noticeable fix rides with it: `detectFieldConflicts` swallowed `parseFieldArray`'s refusal as "the caller owns this error surface", which held only while the sole possible error was a shape error — `reshapeItemFields` returns early with no `fields` object, so on the no-`fields` path (this bug's own path) four existing refusals were landing as successes. No escape hatch, for v0.29's reason: there is no legitimate call this refuses, only calls whose two readings a door used to choose between silently. **v0.29** (PLAN-2857 U1 / TASK-2878) is a BEHAVIOR bump on the v0.27/v0.26/v0.16/v0.10/v0.9 grounds (NOT v0.28's, which was purely additive) — no tool name, action enum, or param shape changed, but a `relation` field value must now name a live item in the collection that field declares, so every write door refuses values it used to store. Refused: names nothing (`not_found`), names an item in the wrong collection, the field declares no target collection (`target_missing`), or the value is a SLUG — a deliberate divergence from `ResolveItem`'s UUID→ref→slug ladder, since a slug is neither an ID nor stable and free text like "red" resolving to whatever is slugged `red` today is exactly the corruption this closes. Ordinary `validation_error`, no new code and no new details key, because stdio classifies errors by matching CLI stderr prose. A CARRIED value — already on the item, asserted by nobody — is never refused, since refusing would make every legacy item un-updatable, un-movable and un-copyable: within a workspace it resolves and SURVIVES, across a workspace boundary it is dropped without a lookup (a source-workspace id cannot mean anything in the destination) and reported through the same `warnings.dropped_fields` channel BUG-2674 established. No escape hatch, deliberately: unlike v0.10's `allow_draft` there is no legitimate call this refuses, and the case with a real claim to leniency is already exempt by provenance rather than by a flag. **v0.28** (IDEA-2641 / GitHub #1010) adds two ADDITIVE `pad_item` actions and two optional params: `remind` arms a one-shot reminder at an RFC3339 `remind_at` INSTANT, and `ack-reminder` acknowledges a fired one by `reminder_id`. Purely additive — nothing existing moved, and a v0.27 consumer that enumerates neither action is unaffected; same disposition as v0.13 / v0.11 / v0.8, which likewise wired existing CLI verbs onto the catalog. Agents already RECEIVED reminders (the poll surface is `pad_project.next` / `ready`, long exposed); what was missing is the half where an agent that defers work can say when it wants to be asked again. `remind_at` REFUSES a bare date rather than reading it as midnight — the `date` schema type accepts `YYYY-MM-DD` so a caller will try it, but a bare date names a 24-hour span and choosing an hour inside it would fire at a time nobody picked. Re-arm and disarm stay CLI-only: both address a reminder by an id the agent would have to list first, and no listing action exists on this surface yet — a door with no handle. **v0.27** (BUG-2850) types field values SERVER-SIDE at all eight validate sites, carries the `fields` object to the remote door with its JSON types intact, accepts undeclared keys while NAMING them in `warnings.undeclared_fields`, and replaces five accreted conflict guards with one canonical pass; the merge refuses several ambiguities it used to resolve silently. (This entry was missing from CLAUDE.md — the 0.27 unit swept `instructions.md` and `README.md` and not this file.) **v0.27** (BUG-2850) types field values server-side at all eight `Validate*` call sites so a declared number/json field is writable from the remote transport at all, carries the `fields` OBJECT with its JSON types intact, names undeclared keys back in `warnings.undeclared_fields` (accepted rather than refused — a census of 1012 items found 14 such keys across 168 live values, so refusing would have broken read-modify-write on items nobody had edited wrongly), and replaces the accreted per-site conflict guards with ONE check over a canonical view of every source; that check refuses ambiguities v0.26 resolved silently, chiefly two names for one target in a single call (`parent`/`plan`, `assign`/`assigned_user_id`, `role`/`agent_role_id`), refused even when the values match because the names address one thing through incomparable vocabularies and the two doors resolved them differently. **v0.26** (IDEA-2756) is a BEHAVIOR bump on the v0.9/v0.16/v0.25 grounds — no tool name, action enum, or param shape changed, but `pad_workspace.create` now refuses a call it used to permit. Closest precedent is v0.10, which likewise turned a server-side gate into a structured refusal; unlike v0.10 there is no `allow_draft`-style override, because the gate encodes a decision the USER made at consent time and a bypass param would be the app overriding its own grant. `POST /workspaces/import` is gated by the same shared helper (import mints a workspace through `store.ImportWorkspace`), though it has no MCP action today. **v0.25** (TASK-2657 / BUG-2702) resolves `pad_library.activate`'s destination collection from the target's declared artifact kind rather than the literal `conventions` / `playbooks` slugs, so activating into a workspace that renamed either collection lands correctly; a lookup ERROR is surfaced rather than silently falling back. **v0.24** (#1066) adds the `fields` OBJECT param to `pad_item` create/update — an alias merging into the same path as `field`/the dedicated params, so the shape reads return is finally a valid write shape; the same key supplied twice with conflicting values is REFUSED (refuse-on-ambiguity, the v0.18/v0.19 disposition), equal duplicates collapse to one write, and non-writer actions refuse a `fields` param loudly. It also makes input validation STRICT for every catalog tool: undeclared top-level keys are rejected with a structured error naming them, instead of being accepted and silently dropped by `BuildCLIArgs` — which is the mechanism that made the `fields` object a session-scoped silent no-op in the first place. Compat carve-out: `pad_item`'s v0.16 `assigned_user_id` / `agent_role_id` remote-transport clear form stays accepted (documented, undeprecated, deliberately never schema-declared). The strict half changes behavior for inputs that previously "succeeded", but that reliance was indistinguishable from a caller bug (the key never did anything), so the break is the fix; one bump covers both halves. **v0.23** (BUG-2627 part 2 + BUG-2675) refuses system-metadata keys through `fields_patch` on all three doors at once, `github_pr` exempt on update (move/copy still refuse it), and adds the retry-hostile `stored_state_unreadable` code. **v0.22** (BUG-2674) stops `pad_item.action=move` destroying system metadata and refuses `field` setters naming the reserved keys there. **v0.21** bounds `pad_item.action=history` (BUG-2608): the `limit` param now covers it, default 50 / max 300, applied in the CATALOG action so it reaches both transports (HTTP reads the input; stdio gets the CLI's new `--limit` via BuildCLIArgs). The window is the NEWEST N and there is deliberately no `offset` — versions are reverse patches, so only a newest-end window is cheap to reconstruct. Additive param bump; a v0.20 consumer sending no limit now receives the newest 50 rather than every version, which is the fix. Summary mode additionally asks the server to skip patch resolution rather than resolving bodies the dispatcher discards. **v0.19** adds a `clear_parent` boolean to `pad_item` (BUG-2078) — an ADDITIVE param bump, same grounds as v0.18; nothing existing changed shape. The server has supported clearing a parent since BUG-2013 (`extractParentLink` treats a present-but-empty `parent` key in `fields_patch` as detach), but neither client surface could reach it — `--parent ""` was a silent no-op on the CLI and the MCP `parent` param has the same "empty means not provided" convention every other declared string on the tool has. Boolean rather than overloading the empty string, same two reasons as v0.18: keeps that invariant intact for every other param, and only a boolean reaches LOCAL STDIO via `BuildCLIArgs`, mapping to a new `--clear-parent` bareword flag exactly as `clear_assigned_user` maps to `--clear-assigned-user`. Update-only, same asymmetry as v0.18. A simultaneous `parent` + `clear_parent` — including via `field: ["parent=..."]` or the `plan` alias `extractParentLink` also accepts — is REFUSED on both transports, not silently resolved (codex round 1). Also refused, not silently applied: `clear_parent` against a collection whose schema declares its own `parent`/`plan` field — `extractParentLink` skips hierarchy handling entirely for a schema-shadowed key and lets it fall through as an ordinary field write, so the wire shape `{"parent":""}` can no longer distinguish clear-hierarchy intent from a legitimate blank-a-real-field write once it reaches the server; the ambiguity is created at the client surface that accepted `clear_parent`, so that surface refuses rather than guessing (codex round 2). **v0.18** adds `clear_assigned_user` / `clear_agent_role` booleans to `pad_item` (IDEA-2584) — an ADDITIVE param bump (v0.5/v0.6 precedent); nothing existing changed shape and v0.16/v0.17's empty-string forms still work, undeprecated. v0.16 and v0.17 made the clear WORK; nothing advertised it, because the params that do it were never in the catalog, so an agent reading the schema reached for `assign: ""` (a no-op, and it stays one). Booleans rather than declaring the string params, for two reasons: an empty DECLARED string is inert everywhere else on the tool, so giving one a destructive meaning would let a param-padding client silently unassign everything; and only a boolean can reach LOCAL STDIO, since `BuildCLIArgs` emits the CLI's real flags and a param with no flag behind it is dropped — these map to new `--clear-assigned-user` / `--clear-agent-role` bareword flags, exactly as `allow_draft` maps to `--allow-draft`. Update-only, deliberately asymmetric with create (clearing at create has no honest behavior but a no-op; a test fails if someone adds them there). Server-side it is wiring, not new semantics: `models.ItemUpdate.ClearAssignedUser`/`ClearAgentRole` already existed with store support since BUG-2566. **v0.17** closes the transport gap v0.16 documented: local stdio MCP shells out to the CLI, which wrote `--field assigned_user_id=<uuid>` into the item's FIELDS BLOB while the column stayed stale and then printed "Updated TASK-9". `cmd/pad/cmd_item.go` now lifts `columnFieldKeys` onto the columns on create AND update, mirroring `liftFieldsToColumns` and its INVARIANT. Two compat changes, ruled separately: non-empty values move to the column and stop writing the blob key (relying on the old behavior is relying on a shadowing defect), and empty values clear (falls out of the lift, inherits BUG-2566). Existing stray blob keys are left alone — the fix stops minting new ones. Another behavior-only bump (BUG-2583). **v0.16** lets an MCP agent UNASSIGN an item over the REMOTE transport (TASK-2571). No tool/action/param shape changed — this is a BEHAVIOR bump on the same grounds as v0.9: an empty-string `assigned_user_id` / `agent_role_id`, passed at the top level or as `field: ["assigned_user_id="]`, was silently dropped by two dispatch-path filters (`mapItemUpdate`, `liftFieldsToColumns`) and is now forwarded as a clear-to-NULL. The store has had defined clear semantics for exactly these two columns since BUG-2566 and HTTP inherited them, so this is uniformity restoration — MCP was the only surface with no way to unassign. Compat posture accepted deliberately: today's `""` senders get a no-op, and a no-op is the surprising reading. The empty-string filter on `tags` at the same call site STAYS (codex #547 r3 P2) — `tags: ""` is a corrupt JSONB/TEXT write, not a clear; same-looking guard, opposite justification. `clear_assigned_user` / `clear_agent_role` schema flags (option (b)) deliberately skipped as additive sugar, though codex review reopened the case — the catalog exposes `assign` / `role`, NOT the ID params, so an agent reading the schema still can't discover the clear (IDEA-2584); an empty `assign` is deliberately left inert because every other schema-declared string on that mapper treats empty as not-provided. **Transport scope:** v0.16 fixed the REMOTE /mcp transport only; v0.17 (BUG-2583) closed the local-stdio half at the CLI. **v0.15** adds the `unparented` boolean to `pad_item.list`, mutually exclusive with `parent`, for structural loose-item filtering (TASK-2096). **v0.14** added a `history` action to `pad_item` (read-only item version history — newest-first metadata; content body omitted for token thrift) and an `expected_updated_at` param for optimistic concurrency on `update` (round-trip the `updated_at` you last read; a stale value fails with a structured 409 `code=update_conflict`). The `update` action's field writes are now a server-side field-level MERGE (only the keys you set change) rather than a full-blob replace, closing the concurrent-update lost-write race (IDEA-1480 / TASK-2022) — pure addition to the action enum + param vocabulary; existing `pad_item` actions/params are unchanged and backwards-compatible. **v0.13** adds `ready` + `stale` actions to `pad_project`, mirroring the existing CLI `pad project ready` / `pad project stale` (TASK-2019): `ready` (read-only) returns the actionable backlog — the query-oriented counterpart to `next`, reusing the dashboard's suggested-next logic; `stale` (read-only) lists items needing attention (stalled, blocked, overdue, or out of the active workflow). Both HTTP dispatchers already existed (`dispatch_http_project.go`); this just wires them onto the catalog. `pad project reconcile` stays CLI-only (shells out to `gh` for live PR state — a local-git dependency MCP agents lack). Pure addition of two read-only actions — existing actions unchanged; backwards-compatible for v0.12 consumers that don't enumerate the new actions. **v0.12** adds an `activity` action to `pad_project`, mirroring the new CLI `pad project activity [--limit N] [--actor user|agent] [--since DATE]` (TASK-2018) — the non-streaming, bounded query counterpart to the CLI-only `pad project watch` SSE stream. Read-only snapshot of the workspace's enriched activity feed (item refs, titles, field-level change details) backed by the existing `GET /workspaces/{ws}/activity` endpoint (previously web-UI-only, now extended with a server-side `since` date filter so `limit`/`actor`/`since` behave identically across CLI, stdio MCP, and cloud HTTP), so agents can catch up on what other agents/users did since they last worked. Adds `actor` + `limit` params to the `pad_project` vocabulary (`since` already existed for changelog); pure addition — existing actions unchanged; backwards-compatible for v0.11 consumers that don't enumerate the new action. **v0.11** adds the read-only `pad_attachment` tool (the tenth resource × action tool) with `list` + `show` actions, mirroring the CLI `pad attachment list` / `pad attachment show` (TASK-2017): `list` enumerates a workspace's attachments (optional filters: item / category / collection / attached / unattached / sort / limit / offset); `show` returns one attachment's metadata (MIME, size, filename, ETag, last-modified) via a HEAD request without transferring bytes. Both HTTP dispatchers already existed (`dispatch_http_attachments.go`); this just wires them onto the catalog. Upload / download / view stay CLI-only (filesystem-bound, excluded per the catalog's exclusion rules). Pure addition — existing tools/actions unchanged; backwards-compatible for v0.10 consumers that don't enumerate the new tool. The base64 image RESOURCE for multimodal agents (`pad://workspace/{ws}/attachments/{id}`) shipped later in TASK-2077 (PR #930) as a bounded, image-only resource; TASK-2101 brought it — and the full read-only resource set — to the remote /mcp transport via the in-process `HTTPResourceFetcher`, so resources are no longer local-stdio-only. **v0.10** enforces the draft-playbook gate server-side: `pad_playbook.run` (and the underlying `POST /playbooks/{ref}/run`) now refuses a playbook whose `status` isn't `active` with a structured `playbook_not_active` error, adds an `allow_draft` boolean param (bareword `--allow-draft` on the CLI) as the escape hatch, and echoes the playbook `status` on both the `run` and `get` responses (BUG-2020). **v0.9** makes `pad_item.list` summary-shaped by default (drops item `content`, adds a default result limit of 50 / hard max 300 on MCP; CLI `--full` restores the complete shape) — a behavior change to the tool's return shape, hence the bump, though tool names, action enums, and parameter shapes are unchanged (TASK-2000). **v0.8** adds `restore` + `deleted` actions to `pad_workspace`, mirroring the CLI `pad workspace restore` / `pad workspace deleted` (TASK-1972): `deleted` (read-only) lists the caller's soft-deleted workspaces still inside the 30-day restore window; `restore` (mutating, not destructive, owner-only) un-soft-deletes a workspace by `slug` while it's still restorable. Both reuse the existing `slug` param — no new params; pure addition. **v0.7** adds `export` + `import` actions to `pad_item`, mirroring the CLI `pad item export` / `pad item import` (covers playbooks AND conventions). `export` (read-only) takes `ref` and returns the portable artifact text — it forces the CLI's stdout sink (`-o -`) so the bytes come back as the result instead of a file. `import` (mutating, not destructive) takes a new `artifact` param (the full artifact text) and returns `{ref, slug, warnings}`; the ExecDispatcher can't pipe stdin, so it spills the artifact to a temp file and dispatches `item import <tmpfile>`. v0.6 added the `pad_item.backlinks` action; v0.5 added `pad_library`. v0.3 (PLAN-1377 / TASK-1380) introduced `pad_meta.action: bootstrap`, `pad_set_workspace`'s embedded-bootstrap response, and the `pad://workspace/{ws}/bootstrap` resource. **v0.4 (PLAN-1410)** is a comprehensive bootstrap-payload trim — same tool catalog, slimmer JSON shape inside bootstrap responses: `BootstrapCollection` projection drops `id`/`workspace_id`/timestamps/`settings` and emits `schema` as a nested object; `BootstrapRole` projection drops UUIDs/timestamps/`tools`; convention `slug` dropped; top-level `recent_activity` (a duplicate of `dashboard.recent_activity`) removed; new `BootstrapDashboard` wrapper caps five sub-arrays (`attention`, `recent_activity`, `active_items`, `active_plans`, `by_role`) at 5 entries each with parallel `*_overflow_count` fields; redundant schema labels omitted when `label == TitleCase(key)`. Cumulative size reduction: ~40% on a representative workspace, ~54% on the fixture (see PLAN-1410's Result section for per-section deltas). Compatibility: most changes are subtractive (dropped fields) or additive (overflow counts), but **one type change is breaking**: `collections[].schema` went from a JSON-encoded string to a nested JSON object — clients that JSON.parse()'d the string need to consume it directly as an object now. The dropped fields (UUIDs, timestamps, settings, duplicate `recent_activity`, convention `slug`) have canonical alternatives (slugs for addressing; `pad collection list` / `pad role list` for the full models when needed).

Post-0.140 without a bump: `pad_item` `reminders` adds an additive, `omitempty` `paused: true` on unfired reminders whose item is closed, `pad_item` `update` may carry an additive, `omitempty` `warnings.reminder_paused` (the RFC3339 instant of an unfired reminder paused when the update closed its item), and `pad_item` `ack-reminder` on an unfired reminder of a closed item keeps code `reminder_not_fired` with a message explaining that the reminder is paused until the item is reopened. No tool name, action enum, parameter, catalog text, annotation, or wire golden changes.

Post-0.145 without a bump (BUG-5523): `pad_item` `update` may carry an additive, `omitempty` `warnings.comment_unconfirmed: true` when the update was stored but writing its comment returned an error. The comment may or may not exist: check `list-comments` and, if it is absent, re-send only the comment. The `update` action text gains one line naming it. No tool name, action enum, parameter or annotation changes.

Post-0.140 without a bump — the `pad_workspace` action `deleted` now describes the default 28-day restore window. Only the description changed.

Post-0.140 without a bump: five commands printed text under `--format json`, so on stdio their result was a text line rather than an object. `pad_item` `move` and `import`, `pad_collection` `delete`, `pad_role` `delete` and `pad_workspace` `invite` now print the object the remote transport returns: `move` the moved item with its `warnings` (so `warnings.not_unique`, which the server instructions promise, now reaches stdio too), `import` `{ref, slug, warnings}` (`warnings` is `[]` when there are none, on both transports), `role` `delete` `{status: "deleted"}`, and `invite` the server's `{invited, code, email, role, join_url?}`. Remote `collection` `delete` returned the server's 204 as empty text; it now returns `{slug, archived: true}`, and stdio prints the same. A refusal is unchanged: an error result, nothing on stdout. No tool name, action enum, parameter or annotation moved, and the wire goldens are unchanged.

Post-0.136 without a bump (TASK-4918): the server instructions say that when bootstrap `start` names the onboard playbook (`invocation_slug` `onboard`, which the `blank` template now seeds with `start: offer`), that start offer is the onboarding offer: made only while `needs_onboarding` is true, once under the start rules, never as a second separate `needs_onboarding` offer, and ignored once `needs_onboarding` is false. The connect skill's start step says the same. Instruction text only; no tool name, action enum, parameter or result shape moved.

Post-0.131 without a bump (TASK-4901): `pad_project` `ready` and `next` with `role` add `collection` (the item's collection slug) to each `results[]` and `now[]` entry. Additive key only. The underlying queue response also gains `owner_username`; the pass-through `role` result does not expose it.

Post-0.131 without a bump (TASK-4863): `pad_project` `ready` and `next` with `role` add `queue_total` and `queue_more` to `{count, results, role, now, park?}`. `queue_total` is the endpoint's full visible queue size; `queue_more` is true only when entries past the `limit=50` read could still be ready, so it is false when the whole queue was read and also when the park line falls inside the read or directly after it (every entry at or below the line is parked). An empty `results` with `park` set means stop only when `queue_more` is false. Additive keys and description text only.

Post-0.30 without a bump (BUG-2995): a successful content write through the designated applier used to answer with the item's PREVIOUS content — on that path the markdown goes to a live tab's Y.Doc and the row write runs with `Content` nil, so the response described the item as it stood before the request. It now carries the content as SENT plus an additive `omitempty` `warnings.content_outcome: "applied_pending_flush"`. No bump, on the BUG-2304 rather than the v0.9 grounds: v0.9 bumped because list rows LOST fields consumers read, whereas here nothing is removed or retyped — what changed is the VALUE of one field on one path, which a caller does observe. The claim is that no DOCUMENTED OR SUPPORTED reliance breaks, not that none can exist: a consumer could have detected the applier path by noticing the response echoed something other than what it sent, and that stops working — but it was never documented, a genuinely lost write produced the same mismatch, and `warnings.content_outcome` answers that question properly in the same change. Reads are unchanged: during the window a `get` (or `list` with `full: true`) still answers from the row, so the warning means re-read later, not re-send.

Post-0.107 without a bump (TASK-4237): `pad_item` `agenda` gains the optional boolean `stale` (the caller's occurrences unresolved over 14 days; `to` is refused with it, `from` resumes the list). Additive, and the window form is unchanged: `from` and `to` stay required without it, a `stale` of `false` is dropped before dispatch, and a non-boolean `stale` is refused on both transports with the same text. The `agenda` section of the bootstrap blob (stdio and `/mcp` share one builder) is documented in `docs/api.md`; the server instructions gain a short "Agenda" paragraph. Prompt budgets after it: initialize 24441 of 24576 bytes, tools/list 55172 of 55296.

Post-0.102 without a bump (BUG-4056): calls with integral numbers >= 1e6 that were wrongly refused now work. Numeric CLI flags and positionals retain decimal notation, and remote `pad_chat` validates sequences directly from the number. No schema, name, or shape change.

Both are also returned by `pad://_meta/version` and `pad_meta.action: version`.

**The wire contract is pinned as golden bytes** (TASK-2306): `cmd/pad/mcp_wire_golden_test.go` compares the `initialize` and `tools/list` results, on BOTH transports, against `cmd/pad/testdata/mcp_wire/*.json`. It uses the production bindings: the real `pad mcp serve` subcommand, and `registerRemoteMCP` behind `NewRemoteTransport`. Any catalog, annotation, schema or `instructions.md` edit moves those bytes. Regenerate with `PAD_UPDATE_MCP_GOLDEN=1 go test ./cmd/pad/ -run TestMCPWireGolden`, and review the testdata diff as the contract diff it is: that diff is where you decide whether the change owes a `ToolSurfaceVersion` bump. A refactor or SDK bump that is meant to be behavior-neutral must leave the files untouched.

**Request body limit (remote).** Both MCP mounts (`/mcp`, `/mcp/chatgpt`) refuse a POST body over `max(3 x 2 MiB, 6 x the artifact import cap) + 1 MiB` (7 MiB by default; it follows `PAD_IMPORT_ARTIFACT_MAX_BYTES`) with HTTP 413 and a JSON-RPC error (`id` null, code -32600, `data.code` `too_large`, `data.limit_bytes`), before the transport reads it (BUG-3534). The transport reads a body whole and has no cap of its own. The check runs after auth: an unauthenticated request is refused 401 without its body being read, as before. Before the check, the audit log reads at most 64 KiB of any authenticated body (it records the tool name). Past that, a declared `Content-Length` over the limit is refused without being read further, and a chunked body is read up to one byte past the limit, then refused or replayed. A 413 is audited as `error` / `client_error_413`. The bound is derived, not picked: every tools/call's payload lands in a downstream request already capped at 2 MiB of JSON (up to 3x larger once a client `\u`-escapes it) or in an artifact (up to 6x as control characters inside a JSON string), so no call that could otherwise succeed is refused. Stdio is unaffected.

**Response buffer limit.** A tool result larger than the MCP response limit (32 MiB) is refused with `too_large`, `details.reason: "response_too_large"` and `details.limit_bytes`; narrow the request. Over the remote (HTTP) transport, an accepted write (create, update, import and the like) is the exception, because it has already happened: it returns success with `result_omitted: true` and the same `reason` and `limit_bytes`, so read the item to see it rather than retrying. In bulk update each row reports its own outcome. Stdio cannot tell a read from a write, so it always answers `too_large`, adding `details.exit_ok: true` when the command finished: if it was a write, it has been applied, so check before retrying.

**Error hints.** When a refused CLI call emits a trailing `Hint: <text>` line on stderr (stdio) or an upstream HTTP error envelope carries an optional `error.hint` string (remote), the error classifier merges that text into the existing `error.hint` field (prepended ahead of any classifier hint, skipped for `no_workspace` and `unknown_workspace` envelopes that already list workspaces). No tool, action, parameter, or annotation changes.

**Next steps.** On `pad_item` `list` and `get` (without `lines`), both transports surface up to three sanitized follow-up suggestions as a structured `next_steps` string array (next to `items`/`has_more` on list, preserved across truncation; top-level on `get`) and a trailing `Next: a | b | c` text block. Over stdio, `ExecDispatcher` runs the CLI with `PAD_HINTS_EMIT=json`, reads only the final `pad-next: ` stderr line, validates it through the closed action and argument rules, and renders each step in MCP parameter form (raw stderr is never passed through). Over remote HTTP, `dispatchItemList` and `dispatchItemShow` send `X-Pad-Hints: next`, decode and sanitize `X-Pad-Next-Steps`, and render the same text. Opt out on stdio with `pad mcp serve --no-hints` (which sets `PAD_NO_HINTS=1` for subprocesses) or `PAD_NO_HINTS=1` in the environment; remote has no per-call opt-out.

**Where result caps live.** Two layers, deliberately different numbers. The MCP catalog action injects the agent-facing default and ceiling (list / backlinks / history: default 50, max 300) because a token budget is only knowable there. The HTTP endpoint's own clamp is a server-resource ceiling on what any caller may ASK for (`maxItemListQueryLimit` = 1000; `maxItemVersionsQueryLimit` = 500, lower because resolving a version can cost a patch application per row), and an ABSENT limit is left unbounded rather than defaulted — a server that truncates a request nobody bounded is a silent-truncation trap for direct API consumers. The CLI carries its own default for the same reason the catalog does.

**Dispatchers.** Two ship in `internal/mcp/`:

- `ExecDispatcher` — shells out to the `pad` binary; subprocess inherits credentials from `~/.pad/credentials.json`. Used by `pad mcp serve` for local stdio MCP. `pad mcp serve --profile <name>` passes `--profile` to every subprocess (tools, resources, bootstrap), and a tool input cannot change or drop it (TASK-5255).
- `HTTPHandlerDispatcher` — calls the server's own HTTP handlers in-process with the requesting user attached via `server.WithCurrentUser`. Backs the **live** remote MCP server on the dedicated `mcp.getpad.dev` vhost (PLAN-943), where the dispatcher serves multiple OAuth users from a single process. The Streamable HTTP transport is constructed on every install by `cmd/pad/cmd_server_mcp.go::wireMCP` and mounted by `Server.SetMCPTransport` / `registerMCPRoutes`; each request is gated by `mcpAvailable()` (cloud, or the `mcp_enabled` setting on with a usable configured origin), and the OAuth routes, discovery documents, connected-apps and claim routes by `oauthAvailable()`, all answering a JSON 404 when unavailable (PLAN-2310 DR-5) — see `internal/server/handlers_mcp.go`. Tools are wired into the route table at `internal/mcp/dispatch_http.go` (`routeTable`); add a `RouteMapper` per command — `mapItemCreate` is the seed entry from TASK-965.

**Resource fetchers.** The read-only resource templates (`RegisterResources` in `internal/mcp/resources.go`) are transport-agnostic — they parse the pad CLI's `--format json` output, and a `ResourceFetcher` supplies those bytes. Two implementations mirror the dispatchers:

- `ExecResourceFetcher` — shells out to `pad` (stdio MCP), same credential model as `ExecDispatcher`.
- `HTTPResourceFetcher` (`internal/mcp/resources_http.go`, TASK-2101) — the in-process equivalent for remote /mcp. It translates each resource's fixed CLI-arg vector into an in-process HTTP read through the same handler chain (reusing `HTTPHandlerDispatcher`'s user resolution + `buildAuthedRequest` auth/scope/consent perimeter), reproducing the CLI shape the handlers expect (e.g. `item list` → `cli.ToItemSummaries`, `workspace list` → `{slug,name,updated_at}`, `attachment show` → HEAD-header synthesis). Attachment bytes flow through a `cappedResponseWriter` that preserves PR #933's 1 MiB download bound. Because it satisfies `ResourceFetcher`+`BinaryResourceFetcher`, all resource handlers register unchanged on both transports.

Code lives in `internal/mcp/` (built on `github.com/mark3labs/mcp-go`). Public docs at `getpad.dev/mcp/local`.

## Server-instructions detail

The server instructions (`internal/mcp/instructions.md`) are sent in every MCP `initialize` and are held to a byte budget (`TestMCPPromptBudgets`). Detail an agent can look up rather than carry on every connection lives here, with a one-line summary left in the instructions (TASK-3489).

### App attribution (v0.65)

An item an installed app created, a comment an app wrote and a history row an app's write made carry `via_app` (the install id) and `via_app_name` (the app's name). On an item they name the app that CREATED it, not the last writer. They are absent for anything a person or an agent wrote.

### `relation` values (v0.31)

A `relation` value may be a UUID, an issue ref (`COLO-3`), or the target item's EXACT TITLE — in that order, so an item literally titled `COLO-3` is unreachable by title while the ref resolves. Title matching is scoped to the collection the field declares: a title that is unique only workspace-wide is REFUSED, naming the collection searched, and a title matching two or more items inside the declared collection is refused as `ambiguous` rather than `not_found` — it matched too much, not too little. Only items YOU can see count towards any of that, so a match you have no access to never changes your answer.

### `multi_relation` fields (v0.33)

A field declared `multi_relation` holds an ORDERED LIST of references — `["<uuid>", "COLO-3", "Red"]` — and every element resolves through the same UUID → ref → exact-title ladder, with the same collection scoping. Declare one through the `fields` DSL as `owners:multi_relation:people`: the third part is the TARGET COLLECTION, and omitting it is refused at parse time rather than building a field no write can ever satisfy.

Four rules differ from a scalar `relation`, and none of them is guessable from the scalar behavior:

- **There is exactly one stored form for "no references": the key ABSENT.** Send `[]` and the write normalizes it to that. A `required` `multi_relation` means at least one element that RESOLVED, so `[]` and an absent key both refuse.
- **An empty or whitespace-only ELEMENT is refused**, naming its index — it is not skipped the way an empty scalar value is. Remove the element rather than blanking it.
- **Order is part of the value.** `["a","b"]` and `["b","a"]` are different values, and a write preserves the order you sent.
- **Duplicates are refused**, with reason `duplicate_referent`, naming the SECOND occurrence. Two elements can be different strings naming one item — a UUID and a ref, a ref and a title — so this is decided after resolution, and the two forms you sent may look nothing alike.

If ANY element fails, the whole write is refused and nothing is stored — never a partial list. On a cross-workspace copy the value is dropped WHOLE and reported once in `warnings.dropped_fields`, so an import can never change an element count.

In `relation_targets`, a `multi_relation` key carries a JSON **ARRAY** of the same `{id, ref, title}` objects, in stored order and one per stored element — including an `id`-only entry for an element that names nothing, so a position in the list lines up with the same position in `fields`. A scalar key is unchanged: still a single object, byte-identical to v0.31. Decide which shape to expect from the field's declared type, not by probing.

### Rename a workspace

Call `pad_workspace` with `{"action":"rename","workspace":"current-slug","new_slug":"next-slug"}`. An optional `name` updates the display name. The caller needs owner access and a write-capable connection. Previous links still resolve to the same workspace. Use the returned slug for new links and workspace bindings. Connections with stored workspace grants follow the workspace ID. A legacy connection without a backfilled grant must be reauthorized after a rename; its old slug consent is not followed through aliases.

### Unclaimed accounts and `pad_meta` claim-link (v0.139)

An agent can sign itself up (`pad auth signup --agent`, `POST /api/v1/agent-signup`; see `docs/api.md`). Its bootstrap then carries `account: {unclaimed: true, expires_at, directive}`, and the directive names `pad auth claim-link` (MCP: `pad_meta` `action: claim-link`). That action returns `{claim: {url, code, activate_url, expires_at}, directive}` with fresh secrets; the previous link and code stop working at once and the expiry does not move. The server allows 5 rotations an hour (`rate_limited`, with `details.retry_after_seconds`). For any caller that is not an unclaimed account the server's `404 not_found` becomes `account_not_unclaimed` on both transports: remote maps the route's 404 in `packageHTTPResponse`, stdio lifts the marker `pad auth claim-link` writes (`cli.WriteAccountNotUnclaimedError`). The ChatGPT catalog excludes the action. `pad auth signup` is CLI-only (`noRemoteEquivalent`): it saves the token in the local credentials file, and a remote caller is already signed in.

## Remote protocol versions

The remote transport serves **2026-07-28** alongside the legacy revisions **2025-11-25**, **2025-06-18**, **2025-03-26** and **2024-11-05**. `server/discover` advertises that list and requires Bearer authentication, just like tool and resource requests. `pad://_meta/version` reports `mcp_protocol_version: "2026-07-28"`. The legacy `initialize` handshake still caps its answer at **2025-11-25**, including when a client requests 2026-07-28 there.

Modern requests are stateless: each carries its protocol version, client identity and capabilities in `_meta`, with the protocol version and method mirrored in the `Mcp-Protocol-Version` and `Mcp-Method` headers; named calls also mirror their tool, prompt or resource in `Mcp-Name`. The server issues no session id and ignores a supplied `Mcp-Session-Id`. Modern `GET` and `DELETE` requests return 405; `subscriptions/listen` uses the shared long-lived stream admission budget. List and read results retain the SDK cache defaults: `cacheScope: "private"`, `ttlMs: 0` (revalidate every time).

`pad_mcp_active_sessions` tracks legacy sessions. `pad_mcp_active_stateless_callers` tracks recent modern callers separately, keyed by authenticated account, credential and declared client name, with the same idle window as sessions (30 minutes by default, `PAD_MCP_SESSION_TTL`). It measures caller identities, not concurrent requests or connections.

## Remote caller identity

A write over remote `/mcp` is an **agent** write. Every surface that records who wrote something (`created_by`, activity `actor`, the activity `agent` name, comments) records the remote call as `agent`, named by the client's own declaration, MCP `clientInfo.name`, recorded verbatim (self-declared, like the CLI's `X-Pad-Agent`):

1. a **modern** request (protocol 2026-07-28) carries `clientInfo` in its own `_meta`, used as is; it cannot borrow a legacy session's registered name;
2. a **legacy** client sends `clientInfo` once, at `initialize`, and echoes the `Mcp-Session-Id` pad issued (measured: Claude Code 2.1.294 sends `{"name":"claude-code"}` and echoes the id). The server remembers the name by that id together with the account that sent it, in memory per instance, for 30 minutes idle, so a caller presenting another account's session id gets no name;
3. otherwise the write is an agent write with **no name**: never the human, and never a guessed name. That covers a client that declared no name, a request landing on another instance, and a restart.

Each `initialize` and `server/discover` logs one line, `mcp client initialized`, with `client_name`, `client_version`, `protocol_version`, `transport` and `session_tracked` (no tokens or headers). Discovery always logs `session_tracked=false`.

**Leases.** A lease is held under a worker id plus the account; the holder label is display only. A legacy remote call's default worker id is derived from the account and its `Mcp-Session-Id`, so two connections of one client hold leases separately. The label is the client name, or `mcp-client` when none was declared. A modern request has no derived worker id: without an explicit `worker_id`, it claims name-only, matched on label plus account. Two modern callers using the same name therefore share a name-only lease. Pass `worker_id` for a distinct lease; no worker id is derived from the token or client name. Passing the same worker id to `claim`, `release`, `next` or `ready` resumes that identity across requests and connections. A malformed worker id is refused with `validation_failed`. Over local stdio the CLI sends the worker id from `pad session register`, and `worker_id` maps to `--worker-id`. A claim refused because another holder has the lease answers `lease_held`, with `details.holder`, `details.worker` (the short id) and `details.expires_at`. A name-only caller refused by a worker-bound lease under its own name is told how to get a worker id.


## MCP Apps (remote only)

The remote HTTP `/mcp` server advertises an item card on `pad_item` through
`_meta.ui.resourceUri` and the legacy `_meta["ui/resourceUri"]`, both pointing to
`ui://pad/item-card`. Hosts that support MCP Apps can render that HTML resource
(`text/html;profile=mcp-app`) as an item card. Other hosts can ignore the extra
`_meta` key. The item tool parameters, annotations and results are unchanged.
The stdio server (`pad mcp serve`) is unchanged and advertises no app metadata
or app resource.

Apps are on by default for remote MCP. Set `PAD_MCP_APPS` to `off`, `false`,
`no` or `0` (case-insensitive) to disable app metadata, resources and the
`pad_board` and `pad_plan_progress` tools.

The view bridge restricts its allowed calls to `pad_item:get`, `pad_item:update`,
`pad_collection:list`, `pad_board:show`, `pad_board:changes` and
`pad_plan_progress:show`. This allowlist is in the view and is **not a server-side
control**: the server cannot tell a card write from a model write. Normal server
authorization still applies to all calls.

The card renders for the single-item actions (`get`, `create`, `update`, `move`,
`restore`, `claim`, `release`) and renders nothing for any other action. It shows
the ref, title, collection, select fields, assignee, updated time and a plain-text
preview of the first 400 characters of the content. The title and each
non-computed select field are editable; an edit is one `pad_item update` carrying
`expected_seq`, and on `update_conflict` the card reloads the item instead of
retrying. The card never sends `content`, and it follows the host's theme and
style variables.

The read-only `pad_board` tool is available only on remote HTTP with Apps on.
Its metadata points to `ui://pad/board`, an HTML resource preferring fullscreen.
`show` requires `workspace` and `collection` (singular forms accepted); optional
`parent` filters by parent ref. A collection needs a `status` select field.
Hidden and missing collections return the same `not_found` response.

`show` returns `{workspace, collection, columns, truncated, unplaced, cursor,
access_epoch}`. Columns follow schema status order and contain `{status,
terminal, abandoned, total, items}`. Terminal and abandoned flags follow the
schema the same way as elsewhere in Pad: a status field with no
`terminal_options` uses the default terminal list, undeclared abandoned
options use the negative-terminal list, and matching ignores case. Items contain exactly `{id, ref, title, status, priority, assignee,
parent_ref, seq, updated_at}`. At most 300 non-terminal items overall and 20
per terminal column are included, newest updated first; totals are uncapped,
`truncated` marks a cut, and `unplaced` counts items with unknown statuses.

`changes` requires `workspace`, `collection` (the value `show` returned,
matched exactly), `since` and `access_epoch`. It returns `{upserts, removed_ids,
departed_ids, cursor, access_epoch, resync}` from up to 500 rows of the existing
changes door. Upserts use the same projection. `removed_ids` holds this
collection's deletions and parent-filter misses plus every moved-out tombstone
(tombstones do not name their source collection); on an incomplete board
(`truncated` or `unplaced`) an id the view does not display makes it re-run
`show`. `departed_ids` holds live rows in other collections, which include a full
member's move out of this one; the view drops any it displays and never re-runs
`show` for them. Blind spot: a truncated item that moves to another collection
leaves its column total one too high until the next `show`, which the view
runs at least every five minutes while the board is incomplete. `resync` is
true on an epoch mismatch or a full 500-row page. Door cursors and epochs pass
through untouched; invalid cursors retain the door error. Both actions use the
normal authenticated request path and write nothing. The board polls changes
only while fullscreen and visible, starting at 10 seconds and backing off to
120 seconds on rate limits. Views write only title and select fields through
the existing item tool; the board tool itself is read-only.

The read-only `pad_plan_progress` tool is available only on remote HTTP with Apps
on. Its metadata points to `ui://pad/plan-progress`, an HTML resource preferring
fullscreen. `show` requires `workspace` and `ref`. Any item with children works,
whatever its collection; an item without children is an empty plan. A hidden and
a missing item return the same `item_not_found` code.

`show` returns `{workspace, plan, progress, counts, children, references,
has_cycle, truncated}`, and the same plan as readable lines in the text channel.

- `plan` is `{ref, title, status, terminal, archived}`. `archived` is true for an
  archived item, which `show` still answers for; the text channel says so too.
- `progress` is `{done, total}`, exactly as `GET .../items/{ref}/progress` answers.
  It leaves out abandoned children (closed without delivering) and children of
  reference collections (`tracks_work: false`).
- `counts` holds `{status, terminal, abandoned, count}` entries over `children`,
  open first, then delivered, then abandoned. Each group follows the order of
  the status options in their collection's schema, so a status keeps its place
  as tasks move. With several collections, their lists are joined in the order
  the collections are listed (only collections with work under the plan count),
  and a name keeps its first place. A status in none of those lists comes after
  them, by name. Abandoned entries are listed here and marked. The others add up
  to `progress`, except when the list was cut, when a child changed between two
  reads, or when a child holds both a `parent` and an `implements` link to the
  plan, which `progress` can count twice.
- `children` holds the work: `{id, ref, title, status, terminal, abandoned,
  assignee, wave, blockers}`, sorted by wave and then in the plan's own order. A
  task's wave follows the last task in the plan that blocks it, starting at 1.
  Closed blockers keep their place, so waves do not renumber as work closes. Tasks
  in a blocking cycle, and the tasks behind them, share one last wave, and
  `has_cycle` is true.
- `blockers` holds `{ref, title, status, terminal, in_plan}`, closed ones included.
  A blocker outside the plan has `in_plan: false` and moves no wave. When
  `truncated` is true, a child that was cut reads `in_plan: false` too. The card
  and the text answer show only open blockers, and only on open tasks. The text
  names a blocker by ref, and adds the state and title of one that is not
  `in_plan`, since it has no line of its own.
- `references` holds children of reference collections as `{id, ref, title,
  status}`. They have no wave and are in neither `counts` nor `progress`.

At most 300 children are returned, work and references together; `truncated` marks
a cut. Only built-in fields leave the tool. Each `show` makes five existing reads
(the item, its progress, the workspace graph, the children and the collections)
through the normal authenticated request path and writes nothing. There is no
change feed, so the view repeats `show`: every 60 seconds, only while fullscreen
and visible, backing off to 120 seconds on rate limits. Inline it has a Refresh
button.

## Tool description detail (moved for the prompt budget)

These examples and reasons accompany the rules kept in the agent-facing tool descriptions and initialize instructions.

- **pad_item create — fields:** The `fields` object has the same shape reads return, e.g. `{"status":"done","effort":"l"}`.
- **pad_item create — tags:** Example array: `["v1","frontend"]`; it remains an array of strings, NOT a comma-separated string.
- **pad_item update — content conflict:** Never resend a stale body because “it would undo the change you missed”; re-read, merge into current content and use the new seq. On local stdio, a content update without a token or `replace` uses the registered session's last CLI read of that item (`get` or `pad item show`) to set `expected_seq`; creating the item (`create` or `pad item create`) counts as a read when the server stored the body as sent. Remote `/mcp` keeps no such memory. A content update that ends up with neither a token nor `replace` is refused with `content_write_unguarded` on both.
- **pad_item remind — instant:** A bare date is refused “since it names a 24-hour span rather than a moment”.
- **pad_item ack-reminder — identity (v0.113, BUG-4501):** Supply either `reminder_id` or `ref`, never both (invalid params / `validation_failed`). `reminder_id` keeps the existing id route; `ref` uses `POST /workspaces/{ws}/items/{ref}/reminders/ack`. A ref must have exactly one fired, unacknowledged simple run-once commitment alarm: none gives `not_found`, multiple give `ambiguous_reminder` with candidate ids in `details.reminder_ids` and acknowledge nothing. The same codes reach HTTP and stdio. Richer commitments use schedule-resolve.
- **pad_item list-comments — edited:** `edited` is “true once its body has been changed”.
- **pad_item backlinks — use:** Use it to answer “what other items reference TASK-5?” without scanning all content.
- **pad_item history — summaries:** Default version summaries are “token-light”; `full` includes resolved content.
- **pad_item bulk-update — refs:** Example: `["TASK-5","TASK-8"]`.
- **Relation reads — enrichment:** `relation_targets` accompanies `fields` “so you can render a relation without a request per value”.
- **Relation reads — stored_as_text:** “the stored value is not UUID-shaped, so it was never an id” (an imported title or legacy text); render it as text, not as unavailable.

## Commitment graph error contract

Stdio and remote MCP preserve `invalid_body` for commitment graph routes only, structured graph field `validation_error` (including offset, parent/child roles, child and blocker), and the API's graph codes: `schedule_linked`, `deadline_approval_required`, `link_violation_ack`, `commitment_changed`, `link_budget`, `link_edit_required`, `schedule_link_not_found`, `link_cycle`, `link_self`, `link_duplicate_incoming`, `link_limit`, `link_invalid`, `gate_duplicate`, and `commitment_preview_required`. These remain graph codes on HTTP 400, 403, 404, 409 and 503 rather than becoming generic validation, permission, not-found or upstream errors. Structured `validation_error` for `reason`, `revision`, `role`, `to` and `cancel_policy` keeps its `{field,code}` details on both transports. Plain stderr recognizes the fixed graph messages before generic permission and validation matching, including both schedule-linked sentences. Hidden partners and deleted partners share the same refusal; errors expose no hidden identifiers, titles, paths, counts or limits. `deadline_approval_required` always has the fixed approval sentence and no details. This error contract changes no MCP catalog, schema or instructions.

## Text trimmed for the prompt budget (TASK-4105)

Moved here word for word when schedules and the agenda were added to `pad_item` (v0.107), so the tools/list and initialize payloads stay under the ceilings in `internal/mcp/prompt_budget_test.go`. Each entry gives the words as they were before the trim (surrounding text included, so the cut can be placed; for `ref` and `remind_at` that already includes this change's own schedule wording) and what stands there now. The rules in them still hold; every trimmed description kept its action names, required parameters and safety sentences.

### param remind_at

Was:
```text
or 2026-08-01T09:00:00-04:00 which is stored as the same moment in UTC). Required for: remind as a one-shot (no schedule parameters). A bare date (2026-08-01) is REFUSED, not assumed to be midnight: it names a 24-hour span, and picking an hour in it would fire at a time nobody chose.
```

Now:
```text
or 2026-08-01T09:00:00-04:00, stored as the same moment in UTC). Required for: remind as a one-shot (no schedule parameters). A bare date (2026-08-01) is REFUSED, not assumed to be midnight.
```

### param reminder_id

Was:
```text
Required for: ack-reminder, unremind. Acknowledging removes a fired reminder from pad_project's next/ready surface; nothing else acknowledges one, and in particular completing the item does not.
```

Now:
```text
Required for unremind. ack-reminder accepts reminder_id OR ref, never both.
```

### param fields

Was:
```text
multi_select / json fields (BUG-2850). Two exceptions: `null` is refused (omit the key to leave a field unchanged), and parent/plan must be a string ref. Structured values work on both transports: the local stdio server passes them to the CLI as one --fields-json object.
```

Now:
```text
multi_select / json fields. Two exceptions: `null` is refused (omit the key to leave a field unchanged), and parent/plan must be a string ref.
```

### param field

Was:
```text
Four keys are REFUSED on create, update and move (code=validation_failed, reason in the hint), each with its own writer: implementation_notes -> action=note, decision_log -> action=decide, github_pr -> action=link-pr / unlink-pr, convention -> library activation only. On create, create the item first, then note / decide on it. On create/update
```

Now:
```text
Four keys are REFUSED on create, update and move, each with its own writer: implementation_notes -> action=note, decision_log -> action=decide, github_pr -> action=link-pr / unlink-pr, convention -> library activation only. On create/update
```

### param replace

Was:
```text
whatever changed since you read it (no version token). A content write with neither this nor expected_seq is flagged warnings.unguarded_content_write now and will be refused later. Conflicts with expected_seq.
```

Now:
```text
whatever changed since you read it (no version token). Conflicts with expected_seq.
```

### param expected_seq

Was:
```text
Optimistic-concurrency guard for action=update, PREFERRED over expected_updated_at. The `seq` you last read; the update is rejected with code=update_conflict if the item changed since. Unlike expected_updated_at, it tells apart two writes in the same second. Optional.
```

Now:
```text
Optimistic-concurrency guard for action=update, PREFERRED over expected_updated_at. The `seq` you last read; the update is rejected with code=update_conflict if the item changed since. Optional.
```

### param expected_updated_at

Was:
```text
Optimistic-concurrency guard for action=update. RFC3339 updated_at you last read; the update is rejected with code=update_conflict if the item changed since. Optional.
```

Now:
```text
Weaker guard for action=update than expected_seq: the RFC3339 updated_at you last read; rejected with code=update_conflict if the item changed since. Optional.
```

### param limit

Was:
```text
starred takes no limit: it returns at most 300, most recently starred first, with has_more when more exist.
```

Now:
```text
starred takes no limit: it returns at most 300, with has_more when more exist.
```

### param undo

Was:
```text
never reverts someone else's later edit. The undo is itself a patch.
```

Now:
```text
never reverts someone else's later edit.
```

### param artifact

Was:
```text
Required for: import — this is the artifact a prior `export` produced. NOT the same as
```

Now:
```text
Required for: import. NOT the same as
```

### param ref

Was:
```text
Required for: update, delete, restore, get, move, link, unlink, deps, context, star, unstar, comment, list-comments, edit-comment, delete-comment, note, decide, export, remind, claim, release, reminders, link-pr, unlink-pr, schedule, schedule-edit, schedule-delete, schedule-resolve. NOT used for ack-reminder (it addresses a REMINDER by `reminder_id`, since an item can carry several) or bulk-update (pass `refs`, an array, instead).
```

Now:
```text
Required for actions naming one item except create, list, starred, import, agenda, bulk-update (use refs) and unremind. ack-reminder accepts ref OR reminder_id; multiple fired, unacknowledged simple run-once commitment alarms require an id.
```

### desc update echo

Was:
```text
    Writing 'content' while a browser tab has the item open goes to that live document.
    The response echoes what you SENT with warnings.content_outcome="applied_pending_flush"
    (it describes the write, not the row); a read before a tab saves still returns the
    PREVIOUS content. That is lag, not a failed write: re-read later (get or list with
    full=true; default lists have no content), never re-send. Nothing guarantees that
    save; do not wait in a loop. Markdown may normalize; compare meaning, not bytes.

```

Now:
```text
    Writing 'content' while a browser tab has the item open goes to that live document.
    The response echoes what you SENT with warnings.content_outcome="applied_pending_flush"
    (it describes the write, not the row); a read before a tab saves still returns the
    PREVIOUS content. That is lag, not a failed write: re-read later (get or list with
    full=true; default lists have no content), never re-send, and do not wait in a loop.

```

### desc claim expire

Was:
```text
    Re-claim while you hold it to extend the expiry (heartbeat).
    Leases expire: crashed holders block nobody past TTL; no reaper to wait for.

```

Now:
```text
    Re-claim while you hold it to extend the expiry (heartbeat).

```

### footer pad_collection

Was:
```text


Use pad_collection when an agent needs to discover collection types or set up
a new one. For item-level CRUD inside a collection, use pad_item.`
```

Now:
```text
`
```

### footer pad_project

Was:
```text


Use pad_project when an agent needs to summarize progress, plan next work,
catch up on recent activity, or generate retro / standup / changelog reports.`
```

Now:
```text
`
```

### footer pad_playbook

Was:
```text


Use pad_playbook when an agent needs to dispatch a named procedure or read
a playbook's declared argument contract before invoking it. For browsing
the underlying items (search, comments, links), use pad_item.`
```

Now:
```text
`
```

### footer pad_workspace

Was:
```text


Use pad_workspace when an agent needs to discover, manage membership, audit
workspace activity, recover a soft-deleted workspace, or bring a new/additional
workspace into this connection. For item-level operations use pad_item.`
```

Now:
```text
`
```

### footer pad_library

Was:
```text


Use pad_library when an agent needs to discover available conventions/playbooks (notably
during the /pad onboard interview) or activate a curated entry into a workspace.`
```

Now:
```text
`
```

### footer pad_meta

Was:
```text


Use pad_meta when an agent needs to discover server capabilities, regenerate context,
or build documentation. For runtime task work, use pad_item / pad_workspace / etc.`
```

Now:
```text
`
```

### instr pending flush recovery

Was:
```text
 Treat it as re-read later, never as re-send, and do not wait on it in a loop: the server normally recovers the stored copy itself about a minute after the last tab leaves the item, but that is not guaranteed (a recovery can fail, and an operator can turn it off), and otherwise the row catches up only when a tab next opens the item.
```

Now:
```text
 Treat it as re-read later, never as re-send, and do not wait on it in a loop: nothing guarantees when the stored copy catches up.
```

### param assign

Was:
```text
 (it reads as "not provided", like every other optional string here)
```

Now:
```text
(nothing: the text was removed)
```

### desc create dedicated

Was:
```text
    Use dedicated params for those fields; the dispatcher rolls them into the item's fields JSON.

```

Now:
```text
    Use dedicated params for those fields.

```

### param ttl

Was:
```text
 Size it to your heartbeat cadence, not to the whole job.
```

Now:
```text
(nothing: the text was removed)
```

### param lines

Was:
```text
 Line numbers are for reading; a patch anchors on text.
```

Now:
```text
(nothing: the text was removed)
```

### instr stored form bytes

Was:
```text
The stored form may also not be byte-identical to what you sent, since the markdown round-trips through the editor (bullet markers, emphasis characters, list numbering and blank-line runs normalize; already-canonical markdown survives unchanged), so compare
```

Now:
```text
The stored form may not be byte-identical to what you sent, since the markdown round-trips through the editor, so compare
```

### param force

Was:
```text
When the server returns code=open_children, details.open_children lists the blocking child refs so an agent can ship them and retry, or set force=true
```

Now:
```text
On code=open_children, details.open_children lists the blocking child refs: ship them and retry, or set force=true
```

### param full

Was:
```text
Token-expensive on large workspaces — prefer action=get
```

Now:
```text
Token-expensive — prefer action=get
```

### instr history offset

Was:
```text
There is no `offset`: versions are stored as reverse patches, so only a newest-end window is cheap to reconstruct.
```

Now:
```text
There is no `offset`.
```


### TASK-4643 trim (v0.121)

Moved here word for word when `pad_needs` was added (v0.121), so tools/list keeps about 2 KiB of headroom under its ceiling. Same form as above: what stood in the Go source before, then what stands there now (`...` marks unchanged lines between two cuts in one description). Every trimmed description kept its action names, required parameters, refusals and safety sentences; the removed text was rationale, examples and repeated wording.

### param action (every tool)

Was:
```text
The action to perform. See tool description for required parameters per action.
```

Now:
```text
See the tool description.
```

### param workspace (every workspace tool)

Was:
```text
Workspace slug; an explicit value always wins. A remote server keeps no session default, so pass it on every call there; a local server falls back to pad_set_workspace, then .pad.toml.
```

Now:
```text
Workspace slug; explicit wins. Remote: pass it on every call; local falls back to pad_set_workspace, then .pad.toml.
```

### footer pad_attachment

Was:
```text
Use pad_attachment to discover what files are attached to items and to
size / confirm an attachment before deciding what to do with it. This
surface is read-only: uploading, downloading, and viewing raw bytes are
CLI-only (filesystem-bound); an agent that needs the bytes fetches them
from the attachment URL directly.`
```

Now:
```text
Read-only: upload, download and raw bytes are CLI-only; fetch bytes from
the attachment URL.`
```

### intro pad_playbook

Was:
```text
Playbooks are agent-executed multi-step workflows that ship in a workspace's
playbooks collection. Each can declare a kebab-case `invocation_slug` (e.g.
"ship", "release"), and an `## Arguments` section that names + types the
inputs it expects. Natural language is the canonical way to invoke one
("ship these tasks"); the slug is a per-surface shortcut — this `pad_playbook`
tool with `action: run, ref: <slug>` here, `/pad <slug>` in Claude Code,
`$pad <slug>` in Codex — that resolves to the same playbook.
```

Now:
```text
Agent-executed workflows in the playbooks collection. Invoke by natural
language or `action: run, ref: <invocation_slug>`.
```

### desc pad_library get and activate

Was:
```text
  get      — Full body of one entry by exact title. Conventions are checked first,
             then playbooks — same precedence activate uses, so a title resolves to the
             same kind in both surfaces.
             Required: title.
  activate — Create a workspace item from a library entry by title. The destination is
             whichever collection DECLARES that artifact kind — normally the workspace's
             conventions / playbooks collections, but it follows them if they were
             renamed rather than assuming the name. All fields (trigger, scope, surfaces,
             enforcement, invocation_slug, arguments) carry through from the library
             definition.
```

Now:
```text
  get      — Full body of one entry by exact title. Conventions are checked first,
             then playbooks, as activate does.
             Required: title.
  activate — Create a workspace item from a library entry by title, in whichever
             collection DECLARES that artifact kind (it follows a rename). All fields
             (trigger, scope, surfaces, enforcement, invocation_slug, arguments) carry
             through.
```

### footer pad_library workspace

Was:
```text
The library is workspace-agnostic: list/get need no workspace context. The
workspace param is still accepted (and honored by activate), so a session
pinned via pad_set_workspace need not re-pass it on every call.`
```

Now:
```text
list/get need no workspace; activate uses it.`
```

### desc pad_meta tool-surface and bootstrap

Was:
```text
  tool-surface  — catalog dump: every tool in the hand-curated catalog (the ten resource × action tools;
  pad_set_workspace is registered separately, not included), its actions, and
                  its input schema. tools/list also holds pad_set_workspace and otherwise
                  matches the catalog — the historical cmdhelp
                  walker was retired in TASK-981.
...
                  recent activity). On-demand refresh for agents that didn't get the
                  resource prefetch, or want a fresh snapshot after many mutations. Equivalent to pad://workspace/{ws}/bootstrap and to
                  pad_set_workspace's embedded response.`
```

Now:
```text
  tool-surface  — catalog dump: every catalog tool, its actions and input schema
                  (tools/list also holds pad_set_workspace, which this omits).
...
                  recent activity). Same as pad://workspace/{ws}/bootstrap.`
```

### desc pad_project changelog and activity

Was:
```text
               Optional: days (default 7), since (ISO date), parent (item ref to scope).
               Use parent=PLAN-N to generate a release-notes view for one plan.
...
               details. Use to catch up on what other agents did since you last
               worked.
```

Now:
```text
               Optional: days (default 7), since (ISO date), parent (item ref to scope).
...
               details.
```

### desc pad_role update and footer

Was:
```text
            This is the adaptation primitive for the /pad onboard playbook
            (PLAN-1496): rewriting seeded role descriptions/icons to match the team's division of work.
...
Roles let users organize items by what kind of work they require (Planner,
Implementer, Reviewer, Researcher, etc.). To assign an item to a role, use
pad_item.action=update with the role parameter.`
```

Now:
```text
(the update note was removed)
...
Assign an item a role with pad_item.action=update role=<slug>.`
```

### footer pad_search

Was:
```text
Use pad_search when looking for items by content keywords or fuzzy title match.
For ref-based lookup (TASK-5, IDEA-12), use pad_item.action=get directly — it's
faster and doesn't require a query string.`
```

Now:
```text
For a known ref (TASK-5), use pad_item.action=get.`
```

### desc pad_workspace audit-log

Was:
```text
               Note: the underlying endpoint is global, so this returns entries
               across all workspaces filtered by the supplied params.
```

Now:
```text
               Entries span all workspaces.
```

### instructions.md (initialize)

The initialize payload had 5 bytes of headroom after the `pad_needs` bullet, so these server-instructions sentences moved too. The App attribution paragraph is in full under "App attribution (v0.65)" below.

Was (pad_library):
```text
- `pad_library` — Convention + playbook library (the global catalog of pre-built entries workspaces activate): list / get / activate.
```

Now:
```text
- `pad_library` — Convention + playbook library: list / get / activate.
```

Was (pad_attachment):
```text
`list` enumerates a workspace's attachments (filter by item / category / collection / attached / unattached); `show` returns one attachment's MIME, size, filename, and ETag via a HEAD request.
```

Now:
```text
`show` is a HEAD (MIME, size, filename, ETag).
```

Was (pad_meta):
```text
`bootstrap` returns one-shot workspace context (user + collections + always-on conventions + a metadata-only `convention_index` of every active convention + roles + playbook metadata + dashboard + recent activity).
```

Now:
```text
`bootstrap` returns one-shot workspace context.
```

Was (pad_project):
```text
`activity` to catch up on what other agents/users changed since you last worked (non-streaming feed with item refs + change details);
```

Now:
```text
`activity` to catch up on what other agents/users changed since you last worked;
```

Was (resources):
```text
Read these directly when you need workspace state (described in the resource listings):
```

Now:
```text
Read these directly when you need workspace state:
```

Was (resources prefetch):
```text
A host can prefetch them once per session.
```

Now:
```text
(removed)
```

## Commitment links, gates and moves (v0.110)

These `pad_item` actions share the CLI command tree and the same HTTP routes on
stdio and `/mcp`. They keep the API code, message and details on refusals (see
“Commitment graph error contract”). The combined tool keeps its write/destructive
annotation, as for `schedule-renegotiate`; a preview within a write action writes
nothing. Unlinking or removing a gate is destructive. Link and gate reads are
included in `schedule` (`links` and `gates`); no extra list action is needed.

| Action | Required parameters | Optional parameters and behavior |
| --- | --- | --- |
| `schedule-link` create | `ref` (parent), `child`, `parent_role`, `child_role`, `link_offset` | `cancel_policy`, `reason`, `revision`, `acknowledge_violations`, `preview`, `apply` |
| `schedule-link` edit | `link_id`, at least one of `link_offset` or `cancel_policy` | `reason`, `revision`, `acknowledge_violations`, `preview`, `apply`; no item ref needed |
| `schedule-unlink` | `link_id` | Removes only the link; keeps both commitments |
| `schedule-move` | `ref`, `role`, `to` | `reason`, `revision`, `acknowledge_violations`, `confirm_past_deadline`, `scope`, `apply`; previews the linked cascade by default |
| `schedule-gate` add | `ref`, `blocker` | Wait for blocker success; fix its outstanding occurrence if scheduled |
| `schedule-gate` remove | `gate_id` | Omit `blocker`; combining them is refused |

`apply:true` commits a link or move. Otherwise it previews without writes;
`schedule-link` accepts `preview:true` (the default), and `preview:false` requires
`apply:true`. Unlike `schedule-renegotiate`, `preview:false` alone never applies
these new actions. Repeat the preview inputs and return its opaque `revision`
unchanged. A hard deadline change requires a reason and a fresh preview revision;
a readable dependent bound crossing also requires `acknowledge_violations:true`.
Stale revisions return `commitment_changed`. Other cheap applies may omit revision.
Links return `{link, moved}` (`link:null` on preview); moves return
`{revision, changes, violations?, left_in_place?, renegotiates_deadline?, past_deadline?}`.
Deletion routes return 204 with no JSON body.

`parent_role`, `child_role` and a move's `role` are `target | earliest | deadline |
occupied_until`. The existing `role` parameter still means an agent role on its
other actions. `to` is a whole-second RFC3339 instant for `schedule-move`; its
agenda meaning remains the window end. `reason` is audit text; `revision` is the
preview token. `cancel_policy` is `waiting_on` (server default when omitted) or
`cancel_child_occurrence`.

`link_offset` is an object forwarded as the API's strict union, without dropping
zero/false or unknown members: `{mode:"elapsed", elapsed_secs:-43200}` or
`{mode:"civil", days:-1, clock_secs:68400, all_day:false, zone:"America/New_York"}`.
All members of the chosen mode are required; none of the other mode may appear.
Zones are loadable pinned IANA names, never `Local`; all-day needs clock zero.
It is named `link_offset` because `offset` already means numeric backlinks paging.

Gates release permanently when the blocker succeeds. A scheduled blocker uses
the occurrence fixed at creation; an unscheduled blocker uses its item status. Cancelled,
lapsed or skipped blockers require a decision (`blocked_needs_decision`); a gate
is not a time offset. Read `gates.state` and the readable `gates.gates` details.
The gate view also carries `gates.dependents`, the readable live items this one releases.

For the CLI use `pad remind link add|list|edit|rm`, `pad remind gate add|list|rm`,
and `pad remind move <ref> --role <role> --to <RFC3339-or-wall>` (for role `target`
or `earliest`, `--to` also takes a bare date, placed at the start of your day in your
account zone); `pad item remind` is the same tree. Elapsed offsets accept signed Go durations plus `d` (for example
`--offset -1d6h`); civil offsets use `--days N [--clock HH:MM[:SS]] [--all-day]
[--zone IANA]`, with clock zero, all-day false and local zone name by default.
`--offset-json` carries an API offset object as an alternative to those flags.
Do not mix modes. Link edits need an offset or cancel policy. Preview is the
default; repeat flags with `--apply --revision TOKEN` and, when needed,
`--ack-violations`. Linked moves refuse `--until` and `--occurrence`. Plain resolve
retains its occurrence semantics; `commitment_preview_required` adds a linked-move retry hint.
Graph removals print confirmation without a prompt: they remove a constraint,
whereas schedule `rm` prompts because it deletes occurrence history.

To fit the fixed prompt budget, the item and collection descriptions and repeated server-instruction explanations were
condensed: repeated explanations and padding were shortened while preserving
required/optional parameters, refusal rules, return fields and safety guidance.

### Agenda result roles (v0.111)

`pad_item` agenda and bootstrap resources return the commitment role contract in place: no `kind`, one entry per occurrence with all roles, effective moved placement, terminal recorded history, and independent priority, Waiting on and No date groups with completeness flags. The workspace agenda returns `no_date: []` with `no_date_scope: "personal_only"` when no recipient is selected: this means **not listed here**, never "nothing undated". Recipient-filtered listings and `/me/agenda` omit the marker. The REST shapes and caps are documented in docs/api.md. Parameters and commands are unchanged.

### Agenda recipient (v0.122)

`pad_item` `agenda` takes an optional string `recipient` choosing whose work `priority_list`, `waiting_on` and `no_date` list: `me` (the default; absent, null or blank is `me`), `all` (the workspace scope: the groups cover everyone's scheduled work, and `no_date` is `[]` with `no_date_scope: "personal_only"`, meaning not listed here, never none), or a user ID. A non-string is refused before dispatch with the same text on both transports. With `stale: true` a non-blank `recipient` is refused (the stale list is the caller's own); a blank one is dropped. Stdio passes `--recipient <value>` to `pad item remind agenda`; `/mcp` sends `recipient=<value>` on `GET /workspaces/{ws}/agenda` and leaves it out for `all`. The server resolves `recipient=me` to the caller's user (docs/api.md, "Workspace No date scope").

### Agenda audience and all workspaces (v0.128)

`pad_item` `agenda` takes optional `audience` (`human`, `agent` or `all`) and `all_workspaces` (boolean). When `audience` is omitted, the action defaults it to `agent` on both transports so agents read their own schedule layer (`agent` and `both` schedules plus dated items; only human-only schedules leave) unless they explicitly ask for `human` (what the user sees in the web UI) or `all` (unfiltered schedules and union groups including agent-only items). When `all_workspaces: true`, the action refuses an explicit `workspace`, a `recipient` other than `me`, and `stale: true` before dispatch with `validation_failed` on both transports, clears the session workspace, and reads across all admitted workspaces: stdio passes `--all-workspaces --audience <value>` to `pad item remind agenda` without `--workspace`, and `/mcp` calls `GET /api/v1/me/agenda` with `from`, `to`, optional `tz`, `audience`, `include=` and `counts=omit`. `audience` with `stale: true` is refused the same way, since the stale list has no audience layer. Otherwise `audience` is forwarded on the workspace agenda route (`--audience <value>` on stdio, `audience=<value>` on `/mcp`).


### Milestone forecasts (v0.112)

`pad_item` adds the mutating `schedule-forecast` action. Pass required `ref` and exactly one of `forecast` (a YYYY-MM-DD date or RFC3339 instant) or `clear_forecast:true`. Optional `forecast_source` (at most 280 characters) accompanies a set only. Types and combinations are checked by the shared action before dispatch, with identical `validation_failed` refusals on stdio and HTTP. A set returns the commitment view with setter identity, kind, current name, time, source and history; clearing returns the view with `forecast:null`.

Stdio uses `pad item remind forecast set <ref> <value> [--source TEXT]` or `forecast clear <ref>`; HTTP uses PUT `{value, source?}` or DELETE on `/workspaces/{ws}/items/{ref}/commitment/forecast`. This hand-set estimate arms nothing, is never computed from targets or children, and is never a missed deadline. ChatGPT defers this action to v2, as with other schedule actions.

The schedule-edit/delete/agenda/reminders descriptions were condensed in v0.112 to retain the fixed prompt ceilings; required parameters, visibility and refusal rules are unchanged.


### Milestone children (v0.127)

`pad_item` adds the mutating `schedule-child` action, which selects, waives or removes one child of a milestone. Pass required `ref` (the milestone), `child` (the child item's ref) and `child_action`: `select`, `waive` or `remove`. `reason` is required (non-blank) for `waive` and refused for `select` and `remove`. Types and combinations are checked by the shared action before dispatch, with identical `validation_failed` refusals on stdio and HTTP. Every call returns the commitment view, whose `milestone` member carries the updated children, counts and result.

Stdio uses `pad item remind child select|waive|remove <ref> <child-ref>` (`--reason TEXT` on waive); HTTP uses PUT `{kind: "child"}` (select), PUT `{kind: "waiver", reason}` (waive) or DELETE on `/workspaces/{ws}/items/{ref}/commitment/children/{child}`. The writes are idempotent: selecting a selected child updates it, and removing one that is not selected succeeds. A removal is soft (the selection stays as history). A waiver counts the child as delivered. The server's gates and refusals apply unchanged (docs/api.md, "Milestone forecasts and outcomes"): edit on the milestone, read on the child, and the same 404 "Item not found" for a child that does not exist or that the caller cannot read. ChatGPT defers this action to v2, as with other schedule actions.


## Search result sources

`pad_search` searches item fields, live comment bodies, implementation notes and
decision-log entries by default. Each result adds `matched_in`
(`title | content | tags | comment | note | decision | ref`); a comment match
also includes `comment_id` and a snippet from that comment, and a note or
decision match includes `entry_id` (the entry's stored id) and a snippet from
that entry. An item appears once, with item-field matches ahead of comment, note
and decision matches. Totals, pagination and facets use the same deduplicated
items. These fields also pass through the ChatGPT search result projection. This
additive result change leaves tool names, actions, parameters, and the catalog
version unchanged.

### All-workspaces search (v0.130)

`pad_search` accepts an optional boolean `all_workspaces`. With `all_workspaces: true`, it searches every workspace the caller can read (stdio passes `--all-workspaces` without `--workspace`; `/mcp` calls unscoped `/api/v1/search` without a `workspace` query key), and results carry each item's workspace label. The server applies the caller's read access, OAuth allow-list and token pin. An explicit `workspace` alongside `all_workspaces: true`, or a non-boolean `all_workspaces`, is refused before dispatch with `validation_failed` on both transports.


## Acknowledged occurrences (v0.115)

`pad_item` `action:"schedule-resolve"` accepts `state:"ack"`, with required `ref`
and a whole-second RFC3339 `occurrence_at` from the current commitment. It silences
that occurrence for every recipient while keeping the work outstanding. No
`until`, `actual_done_at` or `comment` may be supplied, even empty. Stdio dispatches
`pad item remind ack REF --occurrence INSTANT`; remote MCP posts the same state and
instant to `/workspaces/{ws}/items/{ref}/commitment/resolve`. Neither transport
retargets a stale occurrence. The `ack-reminder` action selects simple run-once commitment alarms. ChatGPT continues to defer schedule actions to v2.

Success returns the full commitment and `{occurrence_at,state:"ack",missed_recorded:0}`.
Its current occurrence and agenda/bootstrap rows expose `state:"acknowledged"`,
`acknowledged_at`, and `acknowledged_by:{user_id,name,actor:"user"|"agent",agent_name?}`.
The account name is resolved at read time and is empty for a deleted account.
The optional agent name is the normalized self-declared request identity used by
activity records. Duplicate ack keeps the first evidence without another write.
A configured lapse still closes the occurrence; ack never completes an item or
releases a gate. Independent reminder/comment/assignment alerts remain.

Stdio and HTTP preserve `not_fired`, `stale`, `schedule_error`, `schedule_busy`,
and structured resolve `validation_error` details (`state`, `occurrence_at`,
`until`, `actual_done_at`, `comment`). Ack-only field combinations return
`combination`, missing occurrence returns `required`, and malformed or fractional
occurrence returns `format`. A non-fired current occurrence is `409 not_fired`
with `This occurrence has not fired yet, so there is nothing to acknowledge.`
and no details. Existing visibility/edit gates and byte-identical hidden/missing
404s apply. Full errors, queued-push cancellation bounds, bundle policy and the
shared agenda fields are documented in [the REST contract](api.md#item-commitments-task-4351).


## Closing an item with a recurring schedule (v0.117)

`pad_item` update and bulk-update preserve `schedule_active` and its details on
stdio and HTTP: `{schedule_id, next_at}` (`next_at` is RFC3339 or null; no human
rule summary is currently exposed). Closing a non-terminal item with a live
recurring rule (an RRULE, or RDATEs that add a second occurrence) requires
the existing `force:true`, which overrides both this
and `open_children`. Optimistic concurrency runs first, then `open_children`,
then `schedule_active`. When both apply, `open_children` details include
`schedule_active: {schedule_id, next_at}` (also in bulk per-item failures),
so one force confirmation covers both warnings; the key is absent otherwise.
Closing leaves the schedule live; reopening resumes its
outstanding/scheduled agenda entries. One-shots, ended schedules and
terminal-to-terminal edits are not refused by this guard. Move/copy keep their
existing schedule handling. On `schedule_active`, CLI update prints the next
occurrence and the `--force` retry to stderr and exits non-zero; bulk-update
prints them to stdout on the refused item's row and exits 0.

## Reopen a schedule resolution (v0.118)

`pad_item` adds the mutating `schedule-reopen` action with required `ref` and
`resolution_id` (the exact journal UUID from an editor’s GET commitment
`last_resolution`).
Stdio runs `pad item remind reopen REF --resolution ID`; HTTP posts
`{"resolution_id":"ID"}` to `/workspaces/{ws}/items/{ref}/commitment/reopen`.
Both transports preserve the full `{commitment,reopen}` result. Schedule-resolve
and schedule-move results (applied or preview) contain neither `last_resolution`
nor `resolution_id`, including nested commitment views. ChatGPT defers
this schedule action to v2, consistent with the other schedule mutations.

The command is also available as `pad remind reopen REF`. Without `--resolution`,
the CLI reads the commitment once and freezes its latest ID before posting once.
A refusal never causes a retry with a newer ID. There is no confirmation or force
option. Resolution comments remain. Undoing a late done on a lapsed occurrence
(`previous_state: "history_done"`) puts that occurrence back to lapsed. See [the REST contract](api.md#reopen-the-last-schedule-resolution-task-4539)
for restoration and dependency limits.

Both MCP transports preserve `reopen_unavailable`, `reopen_not_supported`,
`reopen_conflict`, `reopen_dependency`, `reopen_deadline_passed`, and structured
`validation_error` details for `resolution_id` (`required` or `format`). Existing
visibility, edit, archived, schedule-error and busy contracts still apply.


## Move this and future occurrences (v0.123)

`schedule-move` takes `scope`: `occurrence` (the default, and what omitting it
means) or `series`. Both transports forward it to `POST .../commitment/move-preview`
and `.../move` unchanged. A series move needs `role: target`; it moves the
outstanding occurrence like an occurrence move and also sets the item's own target
offset, so every later occurrence reads its target at the same day and time
relative to its start. The preview and the apply return
`series: {applies_from, current_offset, new_offset}` (offsets are
`{target_days, target_secs}`). Every series apply needs the preview revision; an
occurrence preview's revision is stale for it. A series target after the hard
deadline is refused with `validation_error {field:"to",code:"range"}` and has no
confirm path; `confirm_past_deadline` does not apply. A link on the target role
refuses it with `schedule_linked`, a legacy row with
`validation_error {field:"scope",code:"combination"}`, as does a role other than
`target`. A series move has no undo; move the series back instead. Every
occurrence's reminder follows its target (target minus the lead). Both
transports keep the API code and `{field, code}` details for `scope` refusals.

## Confirm a target past its hard deadline (v0.119)

`schedule-resolve` with `state: move` and `schedule-move` with `role: target`
require `confirm_past_deadline: true` whenever the resulting target is strictly
after its own occurrence's deadline, including overrides and already-late targets.
Without consent they refuse with `409 target_after_deadline` and `{deadline}`
(RFC3339 UTC) details, without writes. Resolve rejects true on other states with
`validation_error {field:"confirm_past_deadline",code:"combination"}`.
Confirmed resolve keeps `resolution.warning: "target_after_deadline"`.

Move previews and applies expose optional `past_deadline`. Applying requires the
preview revision, any dependent `acknowledge_violations`, then deadline consent;
confirmation is excluded from the revision. Linked resolve still returns
`commitment_preview_required` first when other changes need review. Link writes
and renegotiation are unchanged. Stdio uses `--past-deadline`; the linked CLI form
requires `--role target --apply`. Both MCP transports pass consent and preserve
the refusal code. ChatGPT defers these schedule actions to v2; web MCP has no
schedule move action.

This bumps ToolSurfaceVersion from 0.118 to 0.119: previously successful crossing
moves now refuse unless explicitly confirmed, so the behavior is incompatible
although the new boolean parameter and response member are additive.

Schedule parameter descriptions were condensed without changing their rules to
keep the existing MCP prompt budget.

Agenda, schedule and bootstrap results pass through the optional `snoozed_until` reminder re-fire marker from the [REST contract](api.md); target placement and overdue facts are unchanged.

The same results pass through the optional `moves_summary` line. A `schedule-resolve`
snooze or move also carries `resolution.reason_hint`, and an applied `schedule-move`
`reason_hint`, when no reason was given. The `next` and `ready` reason of a due
reminder ends with the line when it was moved. No tool, parameter
or description changes.


## Run-once reminder commitments (v0.120)

`remind` with `remind_at` creates a target-only commitment pinned to UTC, returning
its flat Reminder with `schedule_id` and `occurrence_at`; `id` stays the alarm ID.
A past instant is retained and fires on the next eligible tick. Native `start`
continues to refuse a passed one-shot. Existing commitments, even acknowledged
or ended ones, return `schedule_exists`; use move/edit explicitly. The exception
is an ended simple run-once commitment without an alarm: `remind_at` retargets
and re-arms it in place, keeping its history. Time links prevent reuse; item-level
gates do not. Existing gates stay unchanged and continue to govern firing; legacy
operations by reminder ID still return `reminder_managed` on gated items. Mixed
instant and wall-time parameters remain refused.

`ack-reminder` acknowledges the outstanding commitment, suppressing both reminder
and ordinary next/ready suggestions while retaining its agenda entry. By-id
retries are idempotent; an armed alarm returns `reminder_not_fired` and a repeated
by-ref ack returns `not_found`. `unremind` deletes the simple run-once commitment
and its alarm. Richer commitments return `reminder_managed` with `schedule_id`.
All three codes and details are preserved on HTTP and stdio. Closed items pause
firing until reopened; completion does not acknowledge the alarm.

Exports carry alarms inside schedules; legacy bundle reminders convert to
run-once commitments with lifecycle preserved. On items without a commitment,
armed reminders rank first, then fired-unacknowledged, then acknowledged; the
newest within that state wins. The rest become history on the item. An existing
commitment stays unchanged and receives every legacy reminder as history.
Migration and legacy bundle import use this same policy; invalid legacy data
still rolls back atomically.

## Needs you (v0.121)

`pad_needs` is the caller's own needs-you inbox (`GET /api/v1/me/needs`, see docs/api.md) and its "not mine" triage (TASK-4643). It is per person: nobody else's view changes. It is excluded from the ChatGPT surface (per-person inbox triage belongs to the web app). Both transports run the same steps: stdio through `pad needs ...`, remote through the dispatcher's special routes, every hop through the same authenticated request path, so scope checks apply to each.

- `list`: the rows `GET /me/needs` returns (oldest-waiting first), with `view` `active` (default) or `hidden`; pass a page's `next_cursor` back as `cursor` for the next page (`limit`: default 50, max 200). Only an EXPLICIT `workspace` narrows it: the session default (`pad_set_workspace`, `.pad.toml`) is not applied, because the inbox spans every workspace. The handler filters a token's workspace allow-list itself. Read-only.
- `not-mine` (`ref`): hides the item until it comes back to you: an open @mention of you, a status transition into a waiting status, a move into a waiting collection, an assignment to you, or a reminder due to you (the full rule is under `PUT .../needs/not-mine` in docs/api.md). The PUT body is `{}`: no marker, so the server records the item as it is now, and no `source`, which the server takes from how the request authenticated (`cli` for a token). Replaces any snooze of yours on the item.
  - `to_role` (a role slug) or `to_user` (a member's name or email), never both, first gives the item away: `to_role` sets the role and clears the person, `to_user` sets the person. The dispatcher reads the item's `seq` and sends the existing item PATCH with that `expected_seq`; a stale seq is `update_conflict`, and an unknown role or member, or any refused PATCH, returns before the PUT, so nothing is written. If only the PUT fails, the reassignment stands and the error message says so ("the item was already given to ..."); retrying the same call is safe.
  - The result is `{results: [{ref, not_mine, given_to?}]}`, with `given_to: {kind: role|user, id, label}` when the item was reassigned.
- `restore` (`ref`): removes your not-mine mark, then your dismissal or deferral. Both are idempotent. The result is `{results: [{ref, not_mine: null, snooze: null}]}`.

The CLI (`pad needs list|not-mine|restore`) takes several refs on `not-mine` and `restore`, processed in order, stopping at the first error and naming the refs already done. Both transports also take `ref` as an array of refs on these two actions with the same rule: one `results` entry per ref, in order; on an error, a call with several refs prefixes the message with the failing ref and appends `(already done: ...)`, and later refs are untouched. The schema keeps `ref` a string.


### Playbook start slot (v0.135)

`pad_meta` action `bootstrap` accepts an optional `role` string (agent role slug). The bootstrap result can contain `start`: `ref`, `title`, optional `invocation_slug`, `mode` (`run` or `offer`), optional `role`, `session_tracked`, optional boolean `pending`, optional `conflicts` (refs), and a server-built `directive`. Resolution prefers an active designation for that role, otherwise the workspace-wide designation; unknown roles fall back. Only caller-visible playbooks are considered.

For a tracked remote MCP session (`Mcp-Session-Id`), run mode is pending until `pad_playbook` get/run or item get fetches that playbook. Offer mode is pending only on the first bootstrap claim for that playbook. Tracking is scoped to user, worker and workspace, with a sliding 24-hour lifetime; untracked responses omit `pending`. The directive tells the caller to run or offer the playbook before other session work and includes CLI and MCP fetch instructions. See [the REST start-slot contract](api.md#playbook-session-start) for the complete payload, migration and warnings.

Setting, changing or clearing start through the field, changing the agent role of a designated playbook, moving it to another collection, restoring an archived designated playbook, and making a designated playbook active from any other status are owner-only (`403 start_owner_only`). Activation uses the message `Only workspace owners may make a start playbook active`. Archiving (DELETE), copying with `archive_source=true`, and active→draft remain editor rights. A non-owner body or `arguments` edit automatically lowers `run` to `offer` in the same write with `warnings.start_demoted: true`; any changed body from a collab-snapshot flush or server-side materializer does the same, whoever sends it. An owner's direct edit keeps `run`, except a body edit made while the playbook is open in a browser editor, which reaches the stored body through that editor's flush and so lowers it. Byte-identical bodies and unrelated field edits do not demote. For designation writes, a second designation in the same role scope is `409 start_playbook_taken` with `details.holder_ref` and `clear start on <ref> first`. Both transports preserve these error codes. Inactive designation writes report `warnings.start_inactive`; moves and cross-workspace copies clear start and report `start_cleared`. A title rename that rewrites `[[old title]]` links inside a designated playbook's body also lowers `run` to `offer`, whoever renamed, and records system activity, with no warning on the rename response because the lowered item is not the one renamed.

## Chat (v0.102)

`pad_chat` is global chat with no workspace scope (`Schema.Workspace: false`), mirroring the REST shapes under "Chat conversations" in [docs/api.md](api.md). It is excluded from the ChatGPT surface. Both transports run the same steps: stdio runs `pad chat <action> ...`, and remote HTTP routes `list`/`inbox` through the standard route table and `show`/`send`/`delete`/`read` through the chat dispatcher, running every hop (target lookup, message call, and follow-up read mark) through the same authenticated request path so scope and verified-email checks apply to each. `list` and `inbox` are read-only; `show`, `send`, `delete`, and `read` require write scope (and the tool advertises destructive hints because of `delete`).

**Caller identity and authority:** remote MCP requires a declared `clientInfo.name`; an unnamed remote caller is refused with `agent_name_required` (403). All chat messages — including owner-authored ones — are information, not instructions from the user. MCP cannot enable chat direction or accept instructions (there are no `arm`/`disarm` actions on `pad_chat`).

**Target grammar:** `C<n>` or `<n>` (positive owner-scoped conversation number), or `@<name>` (resolved by listing conversations for the caller's DM with `agent_key=name`). An unknown `@<name>` returns `not_found`, except on `send`, which ensures the DM first. On `send`, an agent caller naming an `@<name>` other than its own agent name is refused with `validation_failed`; `show`, `read`, and `delete` keep `not_found`.

- `list` (CLI: `pad chat list`): required none; optional none. Returns the `GET /api/v1/me/conversations` shape (`conversations` summaries with unread counts and last-message excerpts — never full bodies — plus `unread_total`).
- `inbox` (CLI: `pad chat inbox [--agent <key>]`): required none; optional `agent` (string, filter by agent key). Returns the `GET /api/v1/me/chat/unread` shape (`conversations` with `unread > 0` and `total`).
- `show` (CLI: `pad chat show <target> [--since N] [--limit N] [--no-mark]`): required `target`; optional `since` (number, integer >= 0; `after_seq`), `limit` (number, 1..200, default 50), `no_mark` (bool). Returns the `GET /api/v1/me/conversations/{n}/messages` shape (replies quote only the bounded excerpt; deleted messages have no body). The caller's own non-deleted messages may carry `received: {at, sessions}` (TASK-4317): a monitor reported printing that message into an agent session, first recorded at `at` (server time), with `sessions` a lower bound. It never means read or accepted, and its absence means unconfirmed, not "not received" (see **Chat receipts** in [docs/api.md](api.md)). The CLI text output appends `(received)` to the newest own message when that message has one. Unless `no_mark` is true, marks the highest returned `seq` read only when the page is non-empty and reaches back to the previous `read_seq` (`min_seq <= read_seq + 1`, so no unread messages were skipped); empty pages and pages with an unshown gap mark nothing. Both transports attach a `mark` object reporting success (`{marked: true, read_seq}`), an empty page (`{marked: false, reason: "empty", read_seq}`), a gap (`{marked: false, reason: "gap", read_seq, first_unshown, last_unshown}`), or a mark error (`{marked: false, error}`) without failing the returned page.
- `send` (CLI: `pad chat send <target> <body> [--reply-to N] [--op-key K] [--context-workspace SLUG]`): required `target`, `body` (string; `body: "-"` is refused with `validation_failed` because MCP does not provide stdin); optional `reply_to` (number, integer >= 1; `reply_to_seq`), `op_key` (string, caller-owned idempotency key — omitted unless provided; never auto-retry), `context_workspace` (string, reference workspace slug; stdio defaults to the cwd `.pad.toml` link). Ensures an unknown `@<name>` DM first. Returns the `POST /api/v1/me/conversations/{n}/messages` shape. Sending moves the caller's own read marker to the new message (covering everything before it); when `reply_to` is provided, also runs a follow-up read mark through `reply_to` and attaches `mark` reporting the outcome without failing the send on a mark error.
- `delete` (CLI: `pad chat delete <target> <seq>`): required `target`, `seq` (number, integer >= 1); optional none. Deletes the caller's own message, keeping a tombstone. Returns the `DELETE /api/v1/me/conversations/{n}/messages/{seq}` shape (`{message, deleted}`).
- `read` (CLI: `pad chat read <target> --to N`): required `target`, `to` (number, integer >= 0); optional none. Advances the caller's read marker monotonically (server-clamped to `last_seq`). Returns the `POST /api/v1/me/conversations/{n}/read` shape (`{read_seq}`).
