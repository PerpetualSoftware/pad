# Pad MCP server reference

Moved verbatim from CLAUDE.md (TASK-3485), where it had pushed the file past Claude Code's 150k-character limit. New MCP notes go here, not in CLAUDE.md.

## MCP server

Pad runs as a local Model Context Protocol server so Claude Desktop / Cursor / Windsurf can call non-interactive `pad` commands as tools. The same catalog is also served as remote MCP over HTTP at `/mcp` (Streamable HTTP): always on Pad Cloud, and on a self-hosted install off by default until an admin turns it on (`GET/PUT /api/v1/admin/mcp` above; OAuth plus PATs when the issuer URL is https, PATs only on http; operator docs in `docs/deployment.md`). The tool surface is a **hand-curated catalog** (its version is `ToolSurfaceVersion` in `internal/mcp/version.go`) in `internal/mcp/catalog_*.go` — one ToolDef per resource (`pad_item`, `pad_workspace`, `pad_collection`, `pad_project`, `pad_role`, `pad_search`, `pad_meta`, `pad_playbook`, `pad_library`, `pad_attachment`, `pad_needs`) with an `action` enum dispatching to underlying CLI commands. v0.33 (PLAN-2857 U4 / TASK-2999) adds a **`multi_relation`** field type — an ORDERED LIST of references, each element resolving through the same UUID→ref→exact-title ladder a scalar `relation` uses, declared through the DSL as `owners:multi_relation:people` (third part = target collection; a bare `owners:multi_relation` is refused at parse time rather than minting a field no write can satisfy). The TYPE is additive — every rule is reachable only through a field whose schema says `multi_relation`, which no existing schema can contain — so the bump is owed by the READ shape: `relation_targets[key]` now carries EITHER the scalar object v0.31 emitted OR a JSON **ARRAY** of those objects, in stored order and one per stored element (an `id`-only entry for an element that names nothing, so a position lines up with the same position in `fields`). A scalar entry is byte-identical to v0.31's — pinned against a literal, not against another call into the same code — so a consumer with no such fields sees nothing new, while one that acquires such a field must handle the array. ONE map, not a parallel `multi_relation_targets` key: the field's type already says which shape to expect. Value rules, all NEW rather than inherited because scalar `relation` had nothing coherent to inherit (see BUG-3028 — a required scalar relation WAS satisfied by `""`, with three stored spellings of "no target", until v0.40 converged it on this same key-absent rule): exactly ONE stored form for none, the key ABSENT, with `[]` normalizing to it at the write door; an empty or whitespace-only ELEMENT REFUSED rather than skipped, naming its index; `required` meaning >=1 RESOLVED element; order part of the value; duplicates REFUSED with a new `duplicate_referent` reason, detected AFTER resolution because two elements naming one item are usually different strings. Any failing element refuses the WHOLE write — never a partial list — and a cross-workspace copy drops the value whole, reported once, so an import can never change an element count. **0.32 is RESERVED for PR #1337**, which claims it and was opened first; this unit took 0.33 rather than contest the number, so 0.32 may be skipped if #1337 is abandoned — a gap is cheaper than a collision resolved under merge pressure. v0.31 (PLAN-2857 U6 / TASK-2996) lets a `relation` value be an EXACT TITLE, scoped to the collection that field declares, alongside the UUID and ref v0.29 accepted; adds a `relation_targets` member to reads hydrating each stored id to `{id, ref, title}`; and makes the `fields` DSL take the target collection slug as a relation's third part. The first two are additive — a title is a THIRD spelling, and `relation_targets` is `omitempty` — so the bump is owed by the DSL: `fields="owner:relation"` used to be ACCEPTED and is now REFUSED, because the old parser put the third part into `Options` for every type and therefore built a relation with NO target, a field every subsequent write refused with `target_missing`. Scoping is the point: a title unique only workspace-wide refuses and names the collection searched, and two matches inside the declared collection get their own `ambiguous` reason rather than `not_found`, which would state the opposite of what happened. The ladder is UUID, then ref, then title, so an item literally TITLED `COLO-3` is unreachable by title while the ref resolves. An id-only `relation_targets` entry means the target is GONE **or** the caller may not SEE it — the two are made indistinguishable deliberately, matching the write side's `wrong_collection`→`not_found` collapse, so no consumer may render it as either. v0.30 (BUG-2870) makes one `--field key=value` entry mean ONE thing at every door. Six sites parsed that entry independently — `item create`, `item list`, `item update`, `item move` and `item copy` in `cmd/pad`, plus `ingestFieldKVP` on the remote door — in four spellings, so `field:[" effort=l"]` stored an undeclared field literally named `" effort"` through the CLI while the remote door trimmed and wrote `effort`: the same call storing two different keys, decided by the transport. All six now call `items.SplitFieldEntry`, under two deliberately asymmetric rules — a padded KEY is REFUSED everywhere (trimming silently retargets the write to a field the caller did not type), a VALUE is carried VERBATIM everywhere (trimming reinterprets a caller's bytes, and on a text field the padding is content). The catalog's conflict pass is re-grounded on the same change, since its rules were derived from that trimming: comparisons are RAW, a padded entry is refused in the pass rather than skipped, `parseFieldArray`'s refusal is PROPAGATED rather than swallowed (it had no second owner on the no-`fields` path, where four existing refusals were landing as successes), and canonicalization and the re-emission path are gone — nothing rewrites a caller's key any more. v0.29 (PLAN-2857 / TASK-2878) makes a `relation` field value have to NAME A LIVE ITEM in the collection that field declares. `internal/items` only ever checked the SHAPE of a relation ("must be a string") because that package is DB-free, so any string at all was accepted and stored and no client could render it honestly. Every write door now refuses a value that names nothing, names an item in the WRONG collection, sits in a field declaring no target collection, or is a SLUG (deliberate divergence from `ResolveItem` — a slug is neither an ID nor stable). A CARRIED value, already on the item and asserted by nobody, is never refused: within a workspace it resolves and survives; across a boundary it is dropped without a lookup and reported in `warnings.dropped_fields`. v0.28 (IDEA-2641) adds two ADDITIVE `pad_item` actions — `remind` (arm a one-shot reminder at an RFC3339 `remind_at` instant) and `ack-reminder` (acknowledge a fired one by `reminder_id`). Agents already RECEIVED reminders, since the poll surface is `pad_project.next` / `ready`; what was missing is the other half — deferring work is exactly when an agent knows it wants to be asked again. A bare date is refused rather than read as midnight. Re-arm and disarm stay CLI-only until a listing action exists to discover an id. v0.27 (BUG-2850) typed field values server-side, carried the `fields` object with its JSON types intact, named undeclared keys back in `warnings.undeclared_fields`, and replaced the per-site conflict guards with one check that refuses two names for one target in a single call. v0.26 (IDEA-2756) makes `pad_workspace.create` REFUSE with a 403 when the calling OAuth connection's grant carries `may_create_workspaces=false` — that consent checkbox previously gated only the post-creation auto-add, so a connection whose user declined it created workspaces anyway — invisible to it when the connection carried an explicit allow-list, visible when it carried the `all_current_workspaces` wildcard; the consent mismatch is the defect in both cases. The same gate covers `POST /workspaces/import` (a second door onto `store.ImportWorkspace` → `CreateWorkspace`, with no MCP action today). No escape-hatch param, deliberately: the gate expresses the USER's consent decision, so only the user can lift it — by re-authorizing, or by enabling the flag on the existing connection at `/settings/connected-apps`. v0.25 (TASK-2657 / BUG-2702) makes `pad_library.activate` resolve its destination collection from the target's declared artifact kind rather than the literal `conventions` / `playbooks` slugs, and surfaces a lookup ERROR instead of falling back. v0.24 (#1066) makes the `pad_item` `fields` OBJECT a real write form on create/update — reads return `fields` as a native object (BUG-991 normalization), and writing that shape back was a silent no-op: not a declared param, no `additionalProperties`, so it was accepted, never mapped by `BuildCLIArgs`, and dropped while the PATCH still bumped `updated_at`. The alias merges into the same path as `field: ["key=value"]` / the dedicated params (`catalog_item_fields.go`), refusing the same key in two places with conflicting values; and input validation is now STRICT across all catalog tools — an undeclared top-level key fails with a structured `validation_failed` naming it, instead of being silently dropped (a small documented compat list survives: pad_item's v0.16 `assigned_user_id` / `agent_role_id` remote clear form). One bump covers both halves — they are one contract change. v0.23 (BUG-2627 part 2 + BUG-2675, PR #1166) refuses raw `field` setters naming system-metadata keys in `fields_patch` on every transport (`github_pr` exempt on UPDATE only — the sole remote writer, itself broken — until v0.47 closed it: BUG-2696) and adds the retry-hostile `stored_state_unreadable` error code. v0.22 (BUG-2674, PR #1165) makes reserved metadata survive a move and refuses `field` setters naming those keys on move/copy — see [mcp-changelog.md](mcp-changelog.md) for both full entries. v0.21 (BUG-2608) bounds `pad_item.action=history`, which was unbounded on every surface: the `limit` param now covers it (default 50, max 300 — the NEWEST N versions, with no `offset`, because reverse-patch storage makes only a newest-end window cheap to reconstruct), applied in the CATALOG action so it lands on both transports, and summary mode now asks the server to skip patch resolution (`?summary=true`) instead of resolving every body and discarding it. Additive param bump — `limit` already existed and nothing changed shape. v0.20 (BUG-2302 + BUG-2305, one bump) adds explicit MCP tool annotations (`readOnlyHint`/`destructiveHint`/`idempotentHint` derived from the catalog's own write-shape knowledge, fixing read-only tools that advertised `destructiveHint:true`) and makes `pad_item.list` summary-shaped on the REMOTE /mcp transport too (the hand-written `dispatchItemList` projects via `cli.ToItemSummaries`; `full=true` opts back into complete bodies) — see [mcp-changelog.md](mcp-changelog.md) for the per-version changelog. Post-0.20 without a bump (BUG-2304): `item backlinks` / `item history` / `project report` gained HTTP route coverage — they were advertised but answered "not yet implemented over HTTP transport" — and a catalog↔route parity test (`dispatch_http_parity_test.go`) now drives every catalog action and fails on any future advertised-but-unrouted action; no names, enums, or shapes changed, hence no bump. v0.19 adds a `clear_parent` boolean to `pad_item` — the canonical, schema-discoverable way to detach an item from its parent, backed by a new `--clear-parent` bareword flag on `pad item update` (BUG-2078). v0.18 adds `clear_assigned_user` / `clear_agent_role` booleans to `pad_item` — the canonical, schema-discoverable way to unassign, backed by new `--clear-assigned-user` / `--clear-agent-role` bareword flags on `pad item update` (IDEA-2584). Update-only, deliberately asymmetric with create. v0.17 carries the empty-string clear to the LOCAL STDIO transport, which shells out to the CLI — `cmd/pad/cmd_item.go` now lifts `assigned_user_id` / `agent_role_id` onto their columns instead of into the fields blob, on create and update (BUG-2583). v0.16 makes an empty-string `assigned_user_id` / `agent_role_id` CLEAR the assignment instead of being silently dropped, so an MCP agent can finally unassign an item (TASK-2571). v0.15 adds the `pad_item.list` `unparented` boolean, mutually exclusive with `parent`, for items with no parent or implements relationship (TASK-2096). v0.2 introduced the catalog (PLAN-969 / TASK-981); v0.3 added `pad_playbook`, `pad_meta.action: bootstrap`, `pad_set_workspace`'s embedded-bootstrap response, and the `pad://workspace/{ws}/bootstrap` resource (PLAN-1377 / TASK-1380); v0.4 trimmed the bootstrap payload by ~40% (PLAN-1410) — slim `BootstrapCollection` + `BootstrapRole` projections (no UUIDs/timestamps/settings; nested `schema` object; redundant labels omitted), removed top-level `recent_activity` duplicate, dropped convention `slug`, and added a `BootstrapDashboard` wrapper that caps five sub-arrays (`attention`, `recent_activity`, `active_items`, `active_plans`, `by_role`) at 5 entries each with parallel `*_overflow_count` fields. The pre-catalog v0.1 cmdhelp leaf walker is retired. A PAT minted with a `workspace_id` is pinned to that workspace over `/mcp` too (BUG-3982): tools, `pad_set_workspace` and `pad://` resources see only it, and another workspace is refused with `token_workspace_pinned`.

cmdhelp is still consumed at dispatch time — `BuildCLIArgs` reads individual command schemas to translate the catalog's snake_case input map into CLI args. cmdhelp no longer drives tool naming or count.

**When adding a new `pad` command, decide whether it belongs on the MCP surface.** If yes, add an action to the appropriate `pad_<resource>` ToolDef in `internal/mcp/catalog_<resource>.go`. The action's handler — usually `passThrough([]string{"resource", "subcommand"})` — wires it through to dispatch. Don't expose interactive (prompts the user), destructive (mutates auth / filesystem state), long-running (streaming watcher), or recursive (would spawn another MCP server) commands.

```bash
pad mcp serve                 # JSON-RPC over stdio (called by clients)
pad mcp install <client>      # Write the client's mcp.json entry
pad mcp uninstall <client>    # Remove the entry
pad mcp status                # Install state across supported clients
```

Surface:
- **Tools:** the catalog (version: `ToolSurfaceVersion`) — resource × action tools (`pad_item`, `pad_workspace`, `pad_collection`, `pad_project`, `pad_role`, `pad_search`, `pad_meta`, `pad_playbook`, `pad_library`, `pad_attachment`, `pad_chat`) plus `pad_set_workspace` (takes a `workspace` slug only — no action enum). The resource × action tools take `action: <verb>` to choose what they do. `pad_item` (v0.19) exposes `clear_parent` as the canonical parent-detach (update only); (v0.18) exposes `clear_assigned_user` / `clear_agent_role` booleans as the canonical unassign (update only); (v0.17) treats an empty-string `assigned_user_id` / `agent_role_id` as a clear on BOTH transports via `field: ["assigned_user_id="]` — the direct param form is remote-only, since it isn't schema-declared and stdio's BuildCLIArgs drops unknown keys (IDEA-2584); v0.16 fixed remote only; (v0.15) adds the `unparented` list parameter; v0.14 added `history` + `expected_updated_at`. `pad_project` (v0.13) adds `ready` (actionable backlog) + `stale` (items needing attention); `pad_project.activity` (v0.12) is the non-streaming, bounded activity feed — catch up on what other agents/users changed since you last worked. `pad_attachment` is the read-only attachment-metadata surface — `list`/`show` (upload/download/view stay CLI-only). `pad_library` is the convention+playbook library surface — `list`/`get`/`activate`. `pad_playbook` is the playbook surface from PLAN-1377 — `list`/`get`/`run` mirror the CLI's `pad playbook` subcommands; `run` is side-effect-free and returns the body + bound args for the agent to execute. v0.4 (PLAN-1410) didn't change the tool/action surface; it trimmed the bootstrap JSON those tools/resources return — see the Stability contract subsection below for details.
- **Resources:** `pad://workspace/{ws}/items/{ref}`, `pad://workspace/{ws}/items`, `pad://workspace/{ws}/dashboard`, `pad://workspace/{ws}/collections`, `pad://workspace/{ws}/attachments/{id}` (bounded base64 image via `thumb-md`; non-images and image bytes over 1 MiB (pre-base64) rejected), `pad://workspace/{ws}/bootstrap` (one-shot workspace overview — user + collections + always-on conventions + roles + playbook metadata + dashboard + recent activity), plus the server-wide `pad://_meta/version`. The items list resource (`pad://workspace/{ws}/items`) serves at most 200 items; since BUG-3793 it asks for one more and, when more exist, serves the 200 plus a second `text/plain` content block saying the list is truncated (it used to read as the whole workspace). A list that fits is unchanged. Both transports; resources are outside the tool catalog, so `ToolSurfaceVersion` does not move.
- **Prompts:** `pad_plan`, `pad_ideate`, `pad_retro`, `pad_onboard` — multi-step workflows lifted from `skills/pad/SKILL.md`.

**`pad_set_workspace`** pins the session default workspace; its response embeds the bootstrap blob so agents pin + load workspace context in one round-trip. The same payload is available on demand via `pad_meta.action: bootstrap` and the `pad://workspace/{ws}/bootstrap` resource.

**Stability contract.** Two versions live in `internal/mcp/version.go`, advertised in the handshake under `capabilities.experimental.padCmdhelp` and `capabilities.experimental.padToolSurface`:
- `CmdhelpVersion` (the constant in `internal/mcp/version.go` is the current value) — the cmdhelp CLI help-tree contract. Bump when CLI flag/arg schemas change incompatibly.
- `ToolSurfaceVersion`: the MCP tool catalog contract. History: [mcp-changelog.md](mcp-changelog.md). `+dev` means a main build with unreleased changes. To record a change, add a file in `internal/mcp/unreleased/`; its README has the format.

Both are also returned by `pad://_meta/version` and `pad_meta.action: version`.

**The wire contract is pinned as golden bytes** (TASK-2306): `cmd/pad/mcp_wire_golden_test.go` compares the `initialize` and `tools/list` results, on BOTH transports, against `cmd/pad/testdata/mcp_wire/*.json`. It uses the production bindings: the real `pad mcp serve` subcommand, and `registerRemoteMCP` behind `NewRemoteTransport`. Any catalog, annotation, schema or `instructions.md` edit moves those bytes. Regenerate with `PAD_UPDATE_MCP_GOLDEN=1 go test ./cmd/pad/ -run WireGolden`, and review the testdata diff as the contract diff it is: add a note in `internal/mcp/unreleased/` that says what it means for a client. Long strings are stored one sentence per line under `"<key>#lines"`; joined, the pieces are the exact wire text. A refactor or SDK bump that is meant to be behavior-neutral must leave the files untouched.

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

- `plan` is `{ref, title, status, terminal, archived}`. `ref` is empty for an item
  that has none; the text and the card then name the plan by title. `archived` is true for an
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
  Closed blockers keep their place, so waves do not renumber as work closes. Open
  tasks that block each other in a cycle, and the open tasks behind them, share one
  last wave, and `has_cycle` is true. A closed task holds nothing up, so a cycle
  through one is not reported: a closed task in a cycle, or behind one, is placed in
  wave 1.
- `blockers` holds `{ref, title, status, terminal, in_plan}`, closed ones included.
  A blocker outside the plan has `in_plan: false` and moves no wave. When
  `truncated` is true, a child that was cut reads `in_plan: false` too. The card
  and the text answer show only open blockers, and only on open tasks. The text
  names a blocker by ref, and adds the state and title of one that is not
  `in_plan`, since it has no line of its own. The plan itself can block a task. It
  has `in_plan: false` like any item that is not a child, and both the card and
  the text call it "this plan".
- `references` holds children of reference collections as `{id, ref, title,
  status}`. They have no wave and are in neither `counts` nor `progress`.

At most 300 children are returned, work and references together; `truncated` marks
a cut. The cut keeps open work first and then everything else, each part in the
plan's own order, and chooses from the first 1000 children. Only built-in fields
leave the tool.

Each `show` makes five existing reads through the normal authenticated request
path: the item, its progress, the graph, the children and the collections. The
graph is read with `blocking_children_of`, so it holds only the links that block
this plan's children and not the whole workspace, and the children with
`summary=true`, without their bodies. `show` changes no item. Its item read has
the one side effect any `get` has: when the item is an active playbook started at
session start, it is marked as fetched for the caller's session.

There is no change feed, so the view repeats `show`: every 60 seconds, only while
fullscreen and visible. After a repeat that fails for any reason and leaves the
card its data, it waits 120 seconds, shows the reason, and says "As of (time of
the last good answer), retrying" instead of "Live" until an answer comes. An
answer that the plan is gone or not readable for this viewer clears the card.
Inline it has a Refresh button. Without a ref to ask for, it neither repeats nor
offers Refresh.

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
  tool-surface  — catalog dump: every tool in the hand-curated catalog (the resource × action tools;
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
