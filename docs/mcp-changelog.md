# MCP tool surface changelog

What changed in the MCP tool catalog, by surface number. Clients read the number as `tool_surface_version`; a main build with unreleased changes adds `+dev`. Those changes are in [`internal/mcp/unreleased/`](../internal/mcp/unreleased/), and its README says how to record one.

<!-- newest first; written by make mcp-release, never by hand -->

## 0.147 (Pad 0.32.0)

### Behavior

- `pad_plan_progress` reports `has_cycle` only when open tasks block each other in
  a cycle, and a plan with more than 300 children keeps its open work and cuts
  closed work first. Its text names a blocker that is the plan itself "this plan".
  It reads only the links and children of the plan, without item bodies. (TASK-5597)

### No new number

- `patch` on an item open in an editor now answers `patch_outcome_unknown`, and
  records nothing, when the item is restored, redacted or has its text replaced
  after the patch was sent and before it is recorded. Re-read the item before
  sending the patch again. (BUG-5605)
- The server instructions no longer state the tool surface number or the number of
  tools, and each tool's actions are listed in alphabetical order. The number is
  still in the initialize handshake, `pad://_meta/version` and `pad_meta`. (TASK-5606)

## Before per-change notes

Two histories, moved here as they were. They overlap, and each has entries the other lacks.

### From docs/mcp.md, newest first

**v0.146** ([#3123](https://github.com/PerpetualSoftware/pad/issues/3123)): additive read-only `pad_plan_progress` tool with the action `show`, remote HTTP with Apps only (see "MCP Apps"). Stdio and ChatGPT tools are unchanged, and no existing tool name, action enum, parameter or annotation moved. After v0.145, deliberately no bump (BUG-5589): a patch that an open editor did not confirm used to answer a generic conflict remotely and `server_error` on stdio; it now answers `patch_outcome_unknown` on both. No tool name, action enum, parameter or annotation moved.

**v0.145** (BUG-5393): a behavior change for local MCP. The `content_write_unguarded` refusal from v0.143 applies to every stdio call, whether or not the CLI names an agent; an unnamed, unregistered stdio server used to overwrite the body with only a warning. Who the write is attributed to does not change. No tool name, action enum, parameter or annotation moved.

**v0.144** (BUG-5381, BUG-5380): `pad_collection` `tracks_work` and `pad_playbook` `allow_draft` are published as booleans, the type the handlers read. They were published as strings, and a string was ignored (`tracks_work` remotely, `allow_draft` on both transports). A client that already sent a boolean sees no change. `pad_item` `schedule-renegotiate` refuses `apply=true` unless `preview=false`; on stdio it used to commit a change asked for as a preview. No tool name, action enum or annotation moved.

**v0.143** (TASK-5221): a behavior change for MCP callers. A `pad_item` `update` with `content` and neither `expected_seq`, `expected_updated_at` nor `replace: true` is refused with the new structured code `content_write_unguarded` (HTTP 428, `details.ref`, `content_write`, `actual_seq`), and nothing in the request is written. It used to land with `warnings.unguarded_content_write`. Code, message, details and hint are the same on both transports. Every remote MCP call is an agent's, named or not; on stdio the refusal applied only when the CLI named an agent (every stdio call since v0.145), and a read or create in the same registered session supplies the version by itself. The ChatGPT surface was exempt at first; since TASK-5281 it refuses the same write, with a message and hint that offer only `expected_seq` (no bump: it has its own tool list and version). No tool name, action enum, parameter or annotation moved.

**v0.142**: additive `new_items` string parameter (`"top"` | `"bottom"`, default `"top"`) on `pad_collection` `create` and `update` to control where newly created parentless items land in manual order (forwarded inside `settings` over HTTP/WebMCP and as `--new-items` on stdio). No existing tool name, action enum, parameter, or annotation moved.

**v0.141** (TASK-5247): additive `next_steps` array (and trailing `Next:` text line) on `pad_item` `list` and `get` (omitted when `get` uses `lines`), backed by `X-Pad-Next-Steps` remotely and `pad-next:` stderr JSON on stdio; server instructions add one sentence on `next_steps`. No tool name, action enum, parameter, or annotation moved.

**v0.140** (TASK-5026): `pad_attachment` list gains the additive boolean `deleted`, routed to `GET /api/v1/workspaces/{ws}/deleted-attachments` remotely and `pad attachment list --deleted` on stdio. It combines with the existing list filters and adds restore metadata; deleted lists accept `deleted_at|deleted_at_desc` sorts (default `deleted_at_desc`). No name, enum or annotation moved.

**v0.139** (TASK-4944): `pad_meta` gains the action `claim-link`, an unclaimed account's fresh claim link and code (`POST /api/v1/agent-signup/claim-link` remotely, `pad auth claim-link` on stdio). It is a write, so `pad_meta` now advertises `readOnlyHint: false` (`destructiveHint` stays false: the rotation removes no data) and needs write scope on remote MCP. Any other caller gets the new structured code `account_not_unclaimed`, the same message and hint on both transports. The server instructions list `claim-link` on the `pad_meta` line; an unclaimed caller learns to use it from the bootstrap `account.directive`. Additive; no existing name, enum or parameter moved.

**v0.138** (TASK-4937): `pad_attachment` gains `delete` (soft-delete; the stdio transport passes `--yes`, since a subprocess cannot answer the CLI's prompt) and `restore` (undo a delete within the restore window), so the tool is no longer read-only and its annotation turns destructive; `restore` is an additive write, and both need write scope. New structured code `attachment_expired` (HTTP 410, `details.restore_window_seconds`) on both transports. Not on the ChatGPT surface.

**v0.137** (TASK-4930): `permission_denied` gains `details.reason: "account_unclaimed"` on both transports, for a write an unclaimed account (an agent's own signup) may not make; content writes in its workspace still work. Bootstrap gains an `account: {unclaimed, expires_at, directive}` block for an unclaimed caller only, omitted for everyone else. No name, enum or parameter moved.

**v0.136** (TASK-4916): server instructions tell the agent how to act on bootstrap start (run, offer, conflicts), and the ChatGPT overview keeps start. Additive; no name, enum or parameter moved.

**v0.135** (TASK-4911): additive playbook start slot. `pad_meta` action `bootstrap` gains an optional `role` parameter and a server-built `start` block, with a `pending` state on a tracked remote session; the start designation errors (`start_owner_only`, `start_playbook_taken`) keep their HTTP codes on stdio. See "Playbook start slot (v0.135)".

**v0.134** (BUG-3690) removes the ineffective `pad_item.group_by` parameter. Removing a parameter changes the advertised shape incompatibly, so it bumps the tool surface version even though list results stay flat. Older calls carrying `group_by` are accepted and ignored on both transports; grouping is a CLI table/markdown presentation choice.

**v0.133** (BUG-4000) adds the optional bootstrap `playbook_match: {available, billable}` member, omitted when no provider is live. Instructions and the match description require bootstrap `playbook_match.available: true` and a human reading replies for paid matching, never a non-interactive session. No name, enum or parameter moved.

**v0.132** (BUG-4877): additive `pad_item.action=backlinks` probes one row past a full page on both transports, returning `has_more: true` and `next_offset` on the structured result plus a note when more exist. A page that is not full, or a full page with nothing after it, is byte-identical to before; no name, enum or param moved.

**v0.131** (TASK-4853): additive role park line reads and controls across both transports. `pad_role` gains `park` (`slug` required; `before`, `after`, `expected_park_seq` optional — omit `before`/`after` to park at top) and `unpark` (`slug`, `expected_park_seq`), backed by `PUT`/`DELETE /api/v1/workspaces/{ws}/agent-roles/{slug}/park` (excluded from ChatGPT). `pad_project` gains optional `role` on `ready` and `next` (refused with `validation_failed` on all other actions; reads `GET .../agent-roles/{role}/queue?limit=50`, returning `{count, results, role, now, park?}` with `next` capped to 3 ready items). `pad_item` `claim` gains boolean `ignore_park` (`?ignore_park=true` / `--ignore-park`). Error codes `item_parked` (409), `park_conflict` (409), and `park_anchor_not_in_queue` (422) map identically on stdio and HTTP with details and recovery hints. Dashboard `suggested_next` excludes parked queue items (Now items and fired reminders stay), and bootstrap `roles[].park` carries `{mode, first_parked_ref, set_by, set_at, park_seq}` when parked (omitted when unparked).

**v0.130** (TASK-4808): additive `pad_search` boolean `all_workspaces` searches every workspace the caller can read via unscoped `/api/v1/search` (applying read access, OAuth allow-list and token pin) and refuses an explicit `workspace` before dispatch with `validation_failed` on both transports; see "All-workspaces search (v0.130)".

**v0.129** (TASK-4806): additive `pad_item` `schedule-resolve` boolean `dismiss_ended` (`done`/`skip` only; implies `end_schedule`; refused as `combination` with `snooze`, `move`, `ack`, or explicit `end_schedule: false`, and `invalid_body` when non-boolean) ends an open item's schedule on its last occurrence and dismisses it from Outstanding for everyone in one transaction (`resolution.ended_dismissed: true`, logs `schedule_end_dismissed`, undo restores `ended_dismissed_at` to null).

**v0.128**: `pad_item` `agenda` gains `audience` (`human`|`agent`|`all`, default `agent` on both transports; `human` matches the web UI) and `all_workspaces` (boolean; reads `/api/v1/me/agenda` across all admitted workspaces with `include=` and `counts=omit`, refusing explicit `workspace`, non-`me` `recipient`, and `stale`); see "Agenda audience and all workspaces (v0.128)". New parameter `all_workspaces`.

**v0.127** (TASK-4496): additive `pad_item` `schedule-child` action (`ref`, `child`, `child_action` `select`|`waive`|`remove`, `reason` for `waive` only) selects, waives or removes a milestone child; see "Milestone children (v0.127)". New parameter `child_action`.

**v0.126** (TASK-4723): `pad_item` `schedule-resolve` `until` (snooze, move) and `schedule-move` `to` (role `target` or `earliest` only) accept a bare date (`YYYY-MM-DD`, refused before), placed at the CALLER's day start (09:00 when unset) in the caller's account zone, as `remind_at` is since v0.125. A resolve answer then carries `resolution.until` (the placed instant, UTC) and `resolution.resolved_from: "day_start"`; a move answer carries `resolved_from: "day_start"`. A caller with no account zone gets `validation_error` with `code: "zone_unset"` naming `pad auth timezone`; an agent-audience commitment, `done`/`skip`, and role `deadline`/`occupied_until` keep the old refusal unchanged. RFC3339 values answer exactly as before.

**v0.125** (TASK-4699): `pad_item` `remind` accepts a bare-date `remind_at` (`YYYY-MM-DD`, refused before) and places it at the CALLER's day start (`day_start` on `/auth/me`, 09:00 when unset) in the caller's account zone, never the recipient's; the answer's `remind_at` is the resolved instant and carries `resolved_from: "day_start"`. A caller with no account zone gets `invalid_remind_at` naming `pad auth timezone`; an agent-audience commitment keeps the old refusal unchanged. `remind` (as a schedule) and `schedule-edit` gain `day_start` (boolean; `false` is inert, like `floating`): with a bare-date `start` it is placed at the caller's day start in the schedule zone, fixed at write, so a hard deadline at offset 0 then falls at that time. Not with `window` (refused before dispatch); the server refuses `validation_error` with `details.field: "day_start"` and `code` `requires_date`, `window`, `audience_agent` or `zone_unset`, the same code on stdio and `/mcp`. Additive: every value that worked keeps its meaning.

**v0.124**: `pad_workspace` gains the owner-only `rename` action, see "Rename a workspace". The current and new slugs are explicit, and the old slug stays an alias. Additive: no existing action or parameter changes shape. Post-0.124 without a bump (TASK-4713): the `schedule-move` `scope` description now says every occurrence's reminder follows its target; description prose only, no name, enum or parameter shape changes.

**v0.123**: `pad_item` `schedule-move` takes `scope` (`occurrence` by default, or `series` with `role: target`), see "Move this and future occurrences (v0.123)". Additive: without `scope` nothing changes.

**v0.122** (TASK-4489): `pad_item` `agenda` gains `recipient`, see "Agenda recipient (v0.122)". The default answer changes: the groups now list the caller's own work, and `no_date` is listed instead of the `personal_only` marker.

**v0.121** (TASK-4643): adds `pad_needs` (`list`, `not-mine`, `restore`), the caller's needs-you inbox; see "Needs you (v0.121)". Additive; tool and parameter prose trimmed for the prompt budget ("TASK-4643 trim"). Post-0.121 without a bump: `pad_item` create and update responses may carry an additive, `omitempty` `warnings.unrouted_ask: true` (the item is an ask only an agent role holds, so no person sees it; see docs/api.md), and the comment, create and update descriptions and the server instructions say how to ask a person. No name, enum or parameter shape changes, on the same grounds as `warnings.content_outcome`.

**v0.120**: instant reminders create run-once commitments; legacy ack keeps work outstanding, creation refuses existing commitments except ended simple run-once commitments without alarms, and closed items pause.

**v0.117** (TASK-4538): item update/bulk-update refuse closing a live recurring schedule with `schedule_active` unless `force:true`; no parameter shape changes.

**v0.116** (TASK-4537): `schedule-resolve` refuses a `done` or `skip` that would end an open item's schedule with `item_still_open` (details carry `close_options` and `ack_available`) unless the new boolean `end_schedule` is true (refused as `combination` with `snooze`, `move` and `ack`); close the item with `update` afterwards to close it too. New action `schedule-dismiss` (ref) clears an ended schedule from Outstanding for everyone, `not_ended` on a live one; deferred on ChatGPT. Agenda priority rows gain `reason: schedule_ended` with `ended_at`.

**v0.115** (TASK-4536) adds fired occurrence acknowledgment (`schedule-resolve`, `state:"ack"`) and acknowledged agenda identity.

**v0.113** (BUG-4501) additively lets `ack-reminder` accept an item `ref` instead of `reminder_id`, refusing multiple candidates as `ambiguous_reminder` and both parameters as invalid.

**v0.110** (TASK-4412) adds `pad_item` `schedule-link`, `schedule-unlink`, `schedule-move` and `schedule-gate`, preview-first graph writes on both transports. New parameters: `child`, `parent_role`, `child_role`, `link_offset` (API object; `offset` stays numeric pagination), `cancel_policy`, `link_id`, `gate_id`, `blocker`, `apply`, `acknowledge_violations`. Reuses `ref`, `role`, `to`, `reason`, `revision`, `preview`. Catalog wording is shortened without removing rules. ChatGPT: these actions are deferred to v2.

**v0.109** (TASK-4356) is additive: `pad_item` `schedule-resolve` takes `actual_done_at` (RFC3339, `done` only, refused with the same text on stdio and `/mcp` for any other state, a bad instant or a fraction of a second; a blank one is not given; the server refuses a future instant and one before the schedule was created), and the new action `schedule-renegotiate` (`ref`, `reason` required; `scope` `occurrence` with `deadline`, or `series` with `deadline_days`/`deadline_secs`, `deadline_behavior` or `remove_deadline`) previews by default (`preview` true writes nothing and answers `{preview, revision}`) and applies with `preview: false` plus that `revision`. stdio runs `pad item remind renegotiate`; `/mcp` POSTs `.../commitment/renegotiate`. Which members go with which scope, and who may change a hard deadline, is the server's to judge and its answer is returned unchanged. ChatGPT: deferred to v2.

**v0.108** (TASK-4351) moves schedule read/create/edit/delete/resolve callers to `/commitment`. Read and write responses include roles, journal and timing fields but omit `kind` and `dtend`; clients derive labels from roles (deadline first, then occupied window, then check). CLI and MCP map the existing flags to roles through one shared helper; command/action names and flags stay the same. PATCH accepts `dtstart`, `tz`, `floating`, `rrule`, `rdates`, `exdates`, `anchor`, `audience`, `lead_minutes`, and `roles` (at least one), atomically. An existing native deadline refuses timing/deadline changes for every caller with `409 hard_deadline` (`deadline:combination`); use `POST .../commitment/renegotiate` with a reason and apply with the preview revision. The structured error vocabulary preserves `hard_deadline`, `deadline_owner_required`, and `commitment_changed` on both transports. Ended renegotiations remain `validation_error` with `schedule:ended`, requiring no new MCP error code.

**v0.107** (TASK-4105) puts schedules and the agenda on `pad_item`. New parameters: `every`, `start`, `deadline`, `window`, `anchor`, `audience`, `tz`, `floating`, `state`, `until`, `occurrence_at`, `from`, `to`. New actions: `schedule` (read), `schedule-edit` (PATCH: only the parameters given change), `schedule-delete`, `schedule-resolve` (`state` `done` | `skip` | `snooze` | `move`) and `agenda` (read). `remind` gained wall-time syntax (stdio `pad item remind --start ...`, remote `POST .../commitment`); `remind_at` cannot be combined with it. Since v0.120 both forms create commitments. A blank string, `null` or `floating: false` is "not given" on both transports, so padding cannot select the wall-time syntax or clear a rule in an edit; clearing a rule is CLI-only (`pad item remind edit --every ""`). `deadline: none` is a `schedule-edit` value only. `occurrence_at` is required on both transports (a resolve never takes "whichever is current"); `until` (snooze and move only), `from` and `to` must be RFC3339 instants on both, because the CLI's wall times, durations and dates read the caller's zone, which a remote caller does not have. `comment` is optional on `schedule-resolve`; deadline changes use `POST .../commitment/renegotiate` with a reason. Only `schedule` and `agenda` are read-only (`pad_item`'s annotation is unchanged); the five are deferred to v2 on the ChatGPT surface.

**v0.106** (BUG-4082) gives each edit's `line_hint` in stdio's `pad_item.patch` remote's rule (v0.104), through the one helper both transports now call. stdio used to forward `edits` to the CLI unread, so its JSON decode refused a string hint that remote coerces (`"5"` is now 5 on stdio too), and took 2^53 or more, which mcp-go's float64 decode of the request may already have rounded, as a line number. Now a hint that is not a whole number below 2^53 (a fraction, `"010"`, a bool, an object) is refused on stdio with remote's `validation_failed`, naming the edit (`(in edits[1])`); `null` is absent, and an edit that is not an object keeps its path. Remote is unchanged. Behavior only; the schemas are unchanged.

**v0.105** (BUG-4070) applies v0.104's rule on stdio to every top-level parameter declared `"number"`, before the value becomes CLI text. A string used to reach the CLI verbatim: an int flag parses base 0, so `"010"` was 8, `"0x10"` 16, `"1_000"` 1000 and `"+5"` 5, and `pad_chat` delete's positional `seq` parses base 10, so `"010"` was 10. Now a string is accepted only as a plain decimal integer with no leading zero, bounded |x| < 2^53, and forwarded unchanged; every other string is refused with `validation_failed` naming the parameter. A JSON number used to be formatted and forwarded whatever its size; now one that is not whole, or of magnitude 2^53 or more (which the decoder may already have rounded), is refused the same way, as remote has since v0.103. For a string or a JSON number, stdio now accepts and refuses what remote does. Other types keep their path: `intParam` (`pad_item` list and history `limit`) reads `null` as absent, so the default applies (v0.104), and refuses a bool, an array or an object; everywhere else the CLI's own parse refuses all of them; the nested `pad_item.patch` `edits[].line_hint` is BUG-4082. Behavior only; the schemas are unchanged, as for v0.103 and v0.104.

**v0.104** (BUG-4065) stops reading a numeric parameter's non-number value as absent. A string, a bool, an object or an array used to be dropped, so the default applied, and a string `expected_seq` made a content write unguarded. Now only `null` is absent. A string is accepted when it is a plain decimal integer with no leading zero (an optional `-`, then `0` or digits not starting with `0`), parsed exactly and bounded like a JSON number (|x| < 2^53): `"10"` is 10, and `"123"` is a guarded write. Every other string (`"010"`, `"1.0"`, `"1e3"`, `" 10"`, `"+10"`, `""`) and every other type is refused with `validation_failed` naming the parameter; `"010"` is refused because stdio's CLI flags read it as octal 8. An empty string or `false` is refused, not skipped as absent. It covers the v0.103 doors, including every numeric key on a query-string door (item backlinks, item search, item context's `budget`, project activity, project standup and changelog), where a bool, an object or `"abc"` used to reach the server's `Atoi` and silently become its default, plus `pad_item.update`'s and `pad_item.patch`'s `expected_seq`, `pad_item.patch`'s `edits[].line_hint`, `pad_item.link-pr`'s `pr_number` (a `json.Number` is read exactly; 2^53 itself is now refused), the `sort_order` of `pad_collection` and `pad_role` update (which used to reach the server's decode as a 400), and `pad_chat`'s `since`, `limit`, `reply_to`, `seq` and `to` (2^53 now bounds a float64; `json.Number` `"1e6"` is accepted; a present `null` is still refused there, as before, with the same message). Non-numeric query keys are still forwarded verbatim. The parameters are declared `number`, so the bump is owed by behavior, as for v0.103.

**v0.103** (BUG-4061) refuses a numeric parameter that is not a whole int64, with `validation_failed` naming it, where it used to be silently changed: a fraction truncated (`limit: 1.5` read as 1, and `pad_item.list`'s `limit: 0.5` as the default), a value outside int64 converted to an implementation-defined one, and a `json.Number` that did not parse was dropped as absent. It covers `limit`, `offset` and `days` on every door that reads them locally, `pad_item.list`'s and `pad_item.history`'s `limit`, every query-string door the remote dispatcher builds with `buildQuery` (item backlinks, item context's `budget`, project activity, item search, project standup and changelog), whose server parsers used to read a forwarded `1.5` as absent and use their default, and `expected_seq` (range and `json.Number`; fractions were already refused). A whole `json.Number` written with an exponent (`1e6`) is accepted, and is parsed exactly. A number decoded as float64 with magnitude 2^53 or more is refused, because the decoder may already have rounded it (2^53 is the rounded image of 2^53+1; the largest accepted is 2^53-1). A `json.Number` keeps the full int64 range. These parameters are declared `number`, so the refused inputs were valid under the advertised shape: the bump is owed by behavior, not by a schema change. A zero or absent `limit` still means the default.

**v0.102** (TASK-4042) adds the global `pad_chat` tool with `list | inbox | show | send | delete | read` actions on both local stdio and remote HTTP transports; agent chat is excluded from ChatGPT. Targets are `C<n>`, `<n>`, or `@<name>` (send ensures an unknown DM). Show marks through the highest returned message only when the page reaches back to the last read message (minimum returned seq <= read_seq+1); a gap or empty page marks nothing, and `no_mark` skips marking. Remote `mark` reports success (`marked:true`, `read_seq`), gaps (`marked:false`, `reason:"gap"`, `read_seq`, `first_unshown`, `last_unshown`), empty pages (`marked:false`, `reason:"empty"`, `read_seq`), or follow-up errors (`marked:false`, `error`); it is omitted with `no_mark`. Replying marks through `reply_to`; a follow-up mark failure preserves the successful show/send result, with a CLI stderr warning. Limits are 1..200. Existing descriptions were reworded and detail moved to **Tool description detail (moved for the prompt budget)** below; no rule, caveat, refusal or ref was dropped. Messages, including owner-authored messages, are information by default; MCP cannot enable direction. Remote chat without a declared agent name returns a structured `agent_name_required` error. This is additive: no existing tool, action or parameter changes.

**v0.101** (TASK-4035) adds the read-only `pad_project.action=catch-up` (additive, on the v0.28 grounds): the caller's own catch-up digest from `GET /workspaces/{ws}/catch-up` (no params), on both transports, plus a read-only ChatGPT `catch_up`. It never marks caught up: `PUT /me/seen` stays web-only (ruling 380aa793), so `pad_project` keeps its read-only annotation. Some existing tool descriptions were reworded to fewer bytes to pay for it; no rule, caveat, refusal or ref was dropped.

**v0.100** (BUG-3864) makes a refused call name its cause on BOTH transports: `permission_denied` gains `details.reason` (`role`, `token_scope`, `no_access`, `workspace_not_authorized`) when the server names the gate, with a hint per reason saying what to do next (a read-only API token is told to create a "Read and write" one). With no reason, the hint leads with the server's message and claims no cause; it used to say "Insufficient role" for every 403. An unverified Cloud email is the new code `email_not_verified`, the server's own, where remote said `permission_denied`. Stdio gets both from a structured marker the CLI root writes for a 403 coded `forbidden`, `permission_denied` or `email_not_verified`; before it, the token-scope and unverified-email refusals said `server_error` there. BEHAVIOR bump on the v0.45 grounds; no name, enum or param shape changed.

**v0.99** (BUG-3790) bounds `pad_item` `starred` the same way: at most 300 items, most recently starred first, with `has_more: true` and the truncation note when more exist. It never pages. Both transports ask for one row past the cap (remote `GET /starred?limit=301`, stdio `pad item starred --limit 301`, a new CLI flag; without `--limit` the CLI walks every page). Starred used to return everything. Additive, on the v0.53 grounds.

**v0.98** (BUG-3704) makes `pad_item` `list` say when it is truncated: it asks for one row past its limit and, when that row comes back, returns `limit` rows with `has_more: true` on the structured result and a second text block telling the agent to narrow the filters or raise `limit` (max 300). It never pages for the agent. A list that fits is unchanged. Additive, on the v0.53 grounds.

**v0.97** (TASK-3613) adds an optional `worker_id` to `pad_item` (`claim`, `release`) and `pad_project` (`next`, `ready`): a lease is now held under a worker id plus the account, the holder label is display only, a claim answers with the caller's `worker_id`, and passing it back resumes the lease from another connection (see **Leases** above). `lease_held` details gain `worker` (the short id). The remote default holder label is the bare client name. ADDITIVE bump on the v0.53 grounds.

**v0.96** (PLAN-3598 slice (c)) adds `pad_item.action=context` (`ref`; optional `intent`, `role`, `budget`), read-only, which returns one brief for working an item: the body of `GET /items/{ref}/context`, with the item and its seq, its parent chain with parsed acceptance criteria, the conventions whose trigger matches the intent (plus the always-on ones), matching playbooks, deps, decisions, links, conflicts, and what was omitted for size. New codes are `unknown_intent` (400, with `details.valid_intents`) and `unknown_role` (400). Both transports (`pad item context <ref> [--intent] [--role] [--budget]`). ADDITIVE bump on the v0.53 grounds.

**v0.95** (TASK-3611) adds `pad_item.action=link-pr` (`ref`, `pr_number`, `pr_url`; optional `pr_title`, `pr_state`, `pr_branch`, `pr_repo`), which links a pull request from metadata the agent supplies, fetching nothing from GitHub, through the typed `github_pr` member; and `action=unlink-pr` (`ref`), which removes the link and refuses an item with none, as `pad github unlink` does. Both transports (`pad github link <ref> --pr-number N --pr-url U ...`, new flags). ADDITIVE bump on the v0.53 grounds.

**v0.94** (TASK-3611) adds `pad_item.action=reminders` (`ref`), which lists an item's reminders with their ids (armed, fired, acknowledged), and `action=unremind` (`reminder_id`), which disarms one, on both transports. Listing is read-only; disarming needs edit permission on the item, as on the CLI. Re-arm stays CLI-only (`pad item remind --rearm`). ADDITIVE bump on the v0.53 grounds.

**v0.93** (TASK-3611) makes `pad_item.action=create` and `update` over the local stdio transport WRITE a `fields` value that is an object or array, which they used to refuse (BUG-2850): the stdio door passes those keys, and every other non-string value (numbers and booleans, which `--field key=value` delivered as text unless the schema typed them), to the CLI as one `--fields-json` object (a new additive flag on `pad item create` / `update`), keeping their JSON types, as the remote door sends them. Any other action still refuses one. ADDITIVE bump on the v0.53 grounds.

**v0.92** (TASK-3585) adds `op_key` to `pad_item.action=comment`, `note` and `decide`: retrying the same request with the same key answers the comment or entry the first attempt made instead of appending again, recorded in the write's own transaction. On the item-update route a key is accepted only with an append (and `source`); any other member alongside it is refused 400. `idempotency_target_gone` (410: the item or comment the key wrote has since been deleted) is now a structured code on both transports, with its own hint; at 0.91 it reached MCP as a generic error. No name, enum or param moved. ADDITIVE bump on the v0.53 grounds.

**v0.91** (TASK-3585) adds `op_key` to `pad_item.action=create`: retrying the same create with the same key answers the item the first attempt created (as it stands now) instead of creating a second one; the answer is recorded in the create's own transaction. A key reused for a different create is refused `idempotency_key_reused`; one still in flight answers `idempotency_in_flight` (both codes already existed, and are structured on both transports for any route). A replay whose item has since been deleted answers HTTP 410 `idempotency_target_gone`, which at 0.91 reached MCP as a generic error. No name, enum or param moved. ADDITIVE bump on the v0.53 grounds.

**v0.90** (TASK-3585) adds `pad_item.action=patch` `op_key`, an idempotency key: the same request retried with the same key returns its first answer instead of applying again; new codes `idempotency_key_reused` (422), `idempotency_in_flight` (409) and `patch_outcome_unknown` (409, with `seq` and the diff since). ADDITIVE bump on the v0.53 grounds.

**v0.89** (PLAN-3578 step 3) adds `pad_item.action=patch` `undo` (a `patch_id`), which inverts that patch, anchored on the text around each edit as it landed, refusing when that text has changed since, and the code `patch_not_found` (404). ADDITIVE bump on the v0.53 grounds.

**v0.88** (PLAN-3578 step 2) makes `pad_item.action=patch` on an item open in a browser editor APPLY (the editor applies it as a narrowed replace of its live document; the answer adds `content_state: "applied_pending_flush"`) where it was refused `patch_room_open`, and adds the code `patch_unstable_roundtrip`. `patch_room_open` now means only an older editor holds the item. BEHAVIOR bump on the v0.84 grounds.

**v0.87** (PLAN-3578 step 1) adds `pad_item.action=patch {ref, edits:[{old, new, line_hint?}], expected_seq?}`: exact-text edits to the body (each `old` occurs exactly once, applied in order, all or nothing) answered with `{seq, patch_id, version_id, rebased, intervening?, diff}`. A moved `expected_seq` is applied over and reported, never refused. Refusals write nothing: `patch_anchor_missing`, `patch_anchor_ambiguous` (`details.lines`), `patch_room_open`. `get` gains `lines` for numbered body lines with `seq`. ADDITIVE bump on the v0.38 grounds.

**v0.86** (PLAN-3555 phase 1) adds `pad_item.action=update` `replace` (bool): the deliberate overwrite of content with no version token, refused with `expected_seq` / `expected_updated_at` or without `content`. A content write with neither carries `warnings.unguarded_content_write: true`, and a later release refuses it. A seq `update_conflict` on a content write gains `details.content_write`, `changed_at` and `changed_by_kind`, a message naming both seqs that says not to resend the body, and the same "re-read and merge, do not resend" hint on both transports. ADDITIVE bump on the v0.53 grounds.

**v0.85** (BUG-3544) makes `pad_workspace.action=invite` on an instance with no account yet (the setup window, reachable over local stdio) answer 409 `setup_required` ("This Pad instance must be initialized with pad auth setup") and write nothing, where it answered 500 (`server_error`) from the invitation's inviter foreign key. BEHAVIOR bump on the v0.58 / v0.45 grounds.

**v0.84** (BUG-3542) makes a `pad_item` content update answer 409 `content_not_applied` with `details.apply_reason: "unconfirmed_edits"` when a browser tab holding the item open still has typing the server has not stored; token or not, other fields land and the content does not. Wait, re-read and resend; `overwrite_pending_edits: true` is the only override. BEHAVIOR bump on the v0.39 / v0.43 grounds.

**v0.83** (TASK-3539) makes `pad_collection` create and update REFUSE a `schema` in which a field has no key, two fields share a key, or a select field lists an empty option or the same option twice, with 400 `validation_error` naming it (`field key "status" is defined more than once`). BEHAVIOR bump on the v0.43 / v0.48 grounds: a write door refuses a call it used to accept. Write-only: a schema already stored with a repeat still reads, and an update that sends no schema still applies.

**v0.82** (PLAN-3535 PR 2) makes the items of a REFERENCE collection (`tracks_work: false`) stop counting as open work on every agent surface: `pad_project` next / ready / stale / standup / changelog, the dashboard and bootstrap dashboard, item progress, the `open_children` close guard and the attention decision set leave them out, and a report with no `collections` leaves the collection out as it already did a system one. Sidebar counts, item lists, search and links are unchanged; a collection without the key counts as work. BEHAVIOR bump on the v0.49 grounds.

**v0.81** (PLAN-3535 PR 1) adds a `tracks_work` boolean to `pad_collection` create and update: false makes the collection REFERENCE material whose items stop counting toward parent progress, close blocking, Insights and open-work counts (applied by the follow-up PRs). On update it sets that one settings key server-side and leaves the rest alone; omitted, create picks work iff the done field can finish and update leaves it unchanged. ADDITIVE.

**v0.80** (BUG-3533) makes `pad_item.action=import` work over remote `/mcp`: it answered `validation_failed` "artifact is required" on every call, because the catalog action dropped `artifact` from the input the HTTP dispatcher reads. Stdio is unchanged. ADDITIVE bump.

**v0.79** (TASK-2863) lets a read-only grant (`read` / `pad:read`) run a playbook: `pad_playbook.action=run` stores nothing, and was refused only because it is a POST. It is the one POST a read grant may make (an exact-path allowlist); `match` and every write stay refused. BEHAVIOR bump, additive in effect.

**v0.78** (TASK-2308) answers a remote `/mcp` WRITE action from an OAuth connection that can only read (`pad:read`), in a `tools/call` request of up to 1 MiB, with HTTP 403 and a `WWW-Authenticate` `error="insufficient_scope"` challenge naming `scope="pad:read pad:write"` and the metadata document, before dispatch, where it got a `permission_denied` tool result; that challenge is what lets a client re-authorize with the wider grant. Every such call was already refused, so nothing that worked is refused now. A read-scoped PAT keeps the tool error (it cannot re-authorize), as does a larger request, and the ChatGPT mount keeps its own challenge. The 401 challenge also names `scope`. BEHAVIOR bump.

**v0.77** (BUG-2772) records a remote `/mcp` write as an AGENT write named by the client's declared MCP `clientInfo.name`, where it was recorded as the human, and gives a remote call a per-connection default lease holder (`claude-code#3f9a12c4`); see "Remote caller identity" below. A claim on an item another holder leases now answers `lease_held` with `details.holder` and `details.expires_at` on both transports, where remote said `conflict` and stdio `server_error` (BUG-3496). BEHAVIOR bump.

**v0.76** (TASK-1809) makes a `pad_item` `claim` / `release` with no `holder` hold the lease under the caller's agent name (the `X-Pad-Agent` the CLI sends), else the account's email, where it was the email alone: several agents on one account silently shared one lease, a second claim answering 200 by refreshing the first. It now answers 409 `lease_held` naming the first agent. `pad_project.action=next` / `ready` leave out items whose live lease a claim by the caller would lose (same identity, the claim's own predicate, filtered before the cap of three; reminders are not filtered). Remote /mcp sends no agent name, so its default is still the email (TASK-3495). A lease taken before the upgrade is another holder's to the same agent for up to its TTL. BEHAVIOR bump on the v0.70 grounds.

**v0.75** (BUG-3480) makes `pad_item.action=list` on both transports refuse a filter key no schema in scope declares and no item in scope stores (400 `validation_failed`, "invalid list filter ..."), where it answered an empty list, and refuse a key that is not a field key, which the store used to drop (answering the unfiltered list). BEHAVIOR bump on the v0.43 / v0.29 grounds; see the item list endpoint bullet under API.

**v0.74** (TASK-2188) makes `pad_collection.action=update` answer, on both transports, with an `omitempty` `warnings.orphaned` [{field, option?, items}] naming each field, or select option, its schema removed that live items still hold. Nothing is refused. ADDITIVE, the v0.67 grounds; 0.73 is BUG-3480's.

**v0.72** (TASK-2189) adds `pad_collection` `list-archived` (read-only) and `restore` (owner-only, by slug or id), backed by the new `GET /workspaces/{ws}/archived-collections` and `POST /workspaces/{ws}/archived-collections/{ref}/restore`: an agent's archive is recoverable by an agent. ADDITIVE.

**v0.71** (TASK-3462 U3a) adds an `omitempty` `builtin_updates` count to the bootstrap on every door that returns it (the conventions and playbooks Pad ships whose library text changed since the workspace's copy, among the items the caller sees in full), and a server-instructions section telling the agent to mention it once and never apply an update itself. ADDITIVE.

**v0.70** (BUG-3453) makes `pad_project.action=next` / `ready` fill any slot the existing tiers leave empty with ordinary open items from non-system collections that declare `priority` or `severity` (an initial status like `new` counts), ranked below every item admitted before, so a full list is unchanged and a moved-in backlog with no priorities is no longer "nothing ready". BEHAVIOR bump on the v0.49 grounds.

**v0.69** (TASK-2314) makes every REMOTE route that needs a workspace and lacks one answer `no_workspace` with `available_workspaces` and a hint, as stdio always did, where it answered `validation_failed` "workspace is required"; the single-workspace default now runs before the `assign` / `role` resolvers. BEHAVIOR bump on the v0.42 / v0.45 grounds.

**v0.68** (BUG-3448) makes the item resource render a structured field as compact JSON instead of Go's map syntax, keep a number above 2^53 to its digits and render a JSON null as `null`; the agent projection stops rounding large numbers. BEHAVIOR bump on the v0.62 / v0.64 grounds: an output shape changed, no name, enum or param moved; scalar fields render as before.

**v0.67** (BUG-3446) lets a create in a system conventions or playbooks collection ADD a trigger/scope word the library itself uses to the select options instead of refusing it, so `pad_library.activate` and B3's literal create succeed in a `blank` workspace, and adds an `omitempty` `warnings.options_added` to the create result on both transports. A word the library does not use is refused as before. ADDITIVE.

**v0.66** (BUG-2136) makes `pad_workspace.action=invite` always create a pending invitation, never add an existing account directly; see `internal/mcp/version.go`.

**v0.65** (TASK-3413, SPEC-6 U9c) adds `omitempty` `via_app` and `via_app_name` to items an installed app CREATED (items.created_via_app, never the last app writer), comments an app wrote and version rows an app's write made, on both transports (`pad_item` get, list summary and full, comments, history summary and full). The name is the app's bot display name, else its origin, and survives uninstall. ADDITIVE.

**v0.64** (BUG-3379) adds an `omitempty` `imported: true` to comments, attachment rows and version rows a workspace import wrote, on both transports (`pad_item` comments, `pad_attachment.list`, and `pad_item.history` with `full: true`; history summary rows and attachment `show` do not carry it): import keeps the export's author strings and uploader ids verbatim, and the flag says they were not verified here. ADDITIVE.

**v0.63** (TASK-3321) adds an `omitempty` `actor_name` to every `pad_item.action=history` summary row on both transports, the display name of who made the change, where rows said only `user` or `agent`. ADDITIVE.

**v0.62** (BUG-3326) makes remote /mcp `pad_set_workspace` embed the workspace bootstrap, as stdio always did: the in-process bootstrap resource read, run as the token's user under the same scope/consent perimeter, so a workspace the caller cannot read embeds nothing. ADDITIVE; no name, enum or param changed, and stdio is unchanged.

**v0.61** (TASK-3321 U0b) marks `pad_workspace` destructiveHint:true and openWorldHint:true, because `invite` sends an email to an arbitrary address, and `pad_playbook` openWorldHint:true, because `match` sends text to the decision provider. Annotation-only BEHAVIOR bump on the v0.20 grounds; every other tool's block is unchanged.

**v0.60** (TASK-2198 U4) makes `content_state: "applied_pending_flush"` clear ON ITS OWN on every door that carries it: after the item's collab room closes (or a one-minute sweep finds it dormant) the server rebuilds the body from the op-log and stores it, moving `seq` (a held `expected_seq` then answers `update_conflict` instead of `content_pending_flush`) and adding a `system` / `recovery` version. BEHAVIOR bump on the v0.59 / v0.39 grounds; no name, enum or param changed. Not a guarantee (failures, set-aside rows, `PAD_MATERIALIZE=off`), so re-read later, never re-send, still stands.

**v0.59** (BUG-3252, tombstone ruled over cascade) makes `pad_item.action=delete-comment` on a comment with replies SUCCEED, leaving a tombstone (body emptied, author and timestamps kept, additive `deleted: true`) its replies stay under; it is removed when its last reply is deleted. `edit-comment` on a tombstone answers 409 `comment_deleted` on every transport. BEHAVIOR bump on the v0.58 grounds; `comment_has_replies` stays classified for older servers.

**v0.58** (BUG-3252) makes `pad_item.action=delete-comment` on a comment that still has replies answer 409 `comment_has_replies` (details `comment_id`, `reply_count`) on every transport instead of `server_error`: `comments.parent_id` has no ON DELETE, so the delete failed the FK inside the store. Nothing is deleted either way. Tombstone was then ruled over cascade; v0.59 replaced this refusal with it. BEHAVIOR bump on the v0.45 grounds.

**v0.57** (TASK-2695) adds `pad_item` `edit-comment` (ref, comment_id, message) and `delete-comment` (ref, comment_id) on all three transports, backed by the item-scoped routes `PATCH/DELETE /workspaces/{ws}/items/{ref}/comments/{id}`, which answer 404 unless the comment is on `ref` and otherwise run the workspace routes' handlers (edit author-only, delete item-edit). CLI: `pad item comment-edit` / `comment-delete`, refused against a server without the `item_scoped_comment_writes` capability. Every serialized comment gains a derived `edited` bool (updated_at > created_at), and `pad item comments` prints each comment's id. ADDITIVE.

**v0.56** (BUG-3244) gives `content_state` a second value, `superseded_set_aside`, on every MCP door that carries it (`pad_item` get / full list, `pad_playbook` run, the item resource's line above the body): edits an editor schema-version rebuild set aside, which opening the item will NOT restore, so the resource line and the `content_pending_flush` hint (chosen by `details.set_aside_rows`) name `pad item set-aside` and `overwrite_pending_edits` instead. ADDITIVE bump: no name, enum or param changed, but an agent branching on the one-word vocabulary meets a word whose remedy differs. Reading or discarding the rows alone is not on the catalog.

**v0.55** (BUG-2659) sends `pad_item.action=search`'s `collection` to /search as typed, and /search resolves it exact-first per workspace in scope (the item routes' resolver). In a workspace holding both `task` and `tasks`, `collection: "task"` now answers from `task` instead of `tasks`; every other workspace is unchanged, because the shorthand still resolves server-side. Stdio reaches it through the CLI, which sends the name as typed only to a server advertising `search_collection_resolution`. BEHAVIOR bump on the v0.36 / v0.40 grounds.

**v0.54** (BUG-3217) keeps a `fields` number's literal through MCP on both transports (mcp-go's argument decode rounded anything above 2^53, and stdio's `--field` stringify carried the rounded value), and REFUSES a `fields` number beside a `field` entry for the same key when they differ as exact numbers — two values that differ only above 2^53 used to collapse into one rounded write; a matching pair (3.0 beside n=3) still collapses. BEHAVIOR bump on the v0.48 grounds.

**v0.53** (BUG-2819) adds `filename_source` (caller / normalized / substituted / derived / unknown) to every `pad_attachment.action=list` row on both transports, because a stored filename cannot say whether the caller sent it or the server substituted it. ADDITIVE, the v0.28 / v0.13 disposition; `show` does not carry it, and `mcp_audit_log.tool_name_source` reaches no catalog action. Rows written before it read `unknown`, never `caller`.

**v0.52** (BUG-2367 item 4) refuses a move or copy (every migrate door) that would change an item between open, done and abandoned unless the caller names the destination done field. Only the STATE is compared, so two values that both mean done carry. Move answers 400 `state_change_requires_value` with details `{field, options, from, to}`; bulk move puts it in a `failed[]` row; the copy answers 400 `validation_error` with the same sentence; the preflight emits a needs_value row with reason `state_change`, which the web dialog picker renders. A destination with no done select field is exempt. BEHAVIOR bump.

**v0.51** (BUG-2367) stops every migrate door (single move, bulk move, cross-workspace copy and its preflight) carrying a value into a field the destination marks `computed` (preflight drop reason `target_computed`) or a value that collides on a destination `unique_scope` field. Provenance decides, the TASK-2878 rule: a CARRIED collision is dropped and reported (`not_unique`), a supplied override or injected default that collides is refused 409 `conflict`, and a required field emptied by the drop is refused as required, which is the existing needs_value route. Before it, single move answered 500 on the indexed `invocation_slug`, bulk move leaked the SQL error, and an unindexed unique field stored a duplicate. Reporting is additive and omitempty: `warnings.not_unique` [{key, value, holder?, message}] on the move response, bulk `updated[]` rows and the copy response, and a `detail` sentence on the preflight's dropped row. `holder` is present only when the caller may see that item, so the drop is not an existence oracle. BEHAVIOR bump on the v0.43 / v0.29 grounds.

**v0.50** (BUG-3014) adds an ADDITIVE `omitempty` `stored_as_text: true` to a `relation_targets` entry whose stored value is not UUID-shaped (a title a bundle import carried verbatim, or legacy free text). Such a value was never an id and used to hydrate as a plain id-only entry, which reads as "gone or hidden"; an id-only entry without the flag keeps that meaning, and a UUID-shaped value, resolved or not, is byte-identical to v0.49. The predicate is syntactic, decided from the stored bytes and never from a lookup, so it discloses nothing, and deliberately not coupled to the resolver ladder. The CLI prints `"<text>" (text, not a reference)` and the web chip says the same.

**v0.49** (BUG-2410) makes `pad_project.action=report` with no `collections` param leave out SYSTEM collections (`Collection.IsSystem`: Conventions and Playbooks), which were counted in Insights' created, WIP and status totals; naming one explicitly still includes it. BEHAVIOR bump on the v0.40 / v0.42 grounds: a default call's content changed for every caller (web Insights, print, `pad project report`, both MCP transports, all through the one store rule).

**v0.48** (BUG-3163) makes `pad_item.action=create` REFUSE a `field` / `fields` entry naming any reserved metadata key (`implementation_notes`, `decision_log`, `github_pr`, `convention`) on every transport, with 400 `validation_error`, creating nothing: create was the last door that stored one, as a string no extractor reads. Library activation, its one system writer, moves to an additive typed `convention` create member (not on the catalog; `pad_library.activate` is unchanged), and the CLI verifies from the stored fields that it landed, because an older server ignores the member and answers 201. BEHAVIOR bump on the v0.47 grounds.

**v0.47** (BUG-2696) makes `pad_item.action=update` REFUSE a field setter naming `github_pr` on every transport (400 `validation_error` naming `pad github link` / `unlink`), closing the exemption v0.23 left: that door stored the PR as an unreadable string, so no link ever rendered. The writer is a new additive, typed update member (`github_pr` object + `clear_github_pr`) used by `pad github link` / `unlink` / `project reconcile`, deliberately NOT on the catalog (a remote PR-link action waits on the catalog-trim decision). BEHAVIOR bump; item create is BUG-3163.

**v0.46** (BUG-3156) makes `pad_item.action=bulk-update` over stdio and remote REFUSE, per item, a status or priority change on an item whose collection does not declare that field, writing nothing for that item: the answer WebMCP has given since v0.44, so the three transports agree. Rows keep each transport's shape (stdio `failed[]` with `validation_error`, remote `results[]` with `validation_failed` and the server message in `hint`). The mechanism is the update door's new `refuse_undeclared_fields` member, which both bulk-update transports set; `pad_item.update` does not, and still accepts-and-warns. A server that predates the member ignores it, which is the old accept-and-warn. BEHAVIOR bump on the v0.44 / v0.43 grounds.

**v0.45** (BUG-2829) reports an HTTP 413 as `too_large` on BOTH transports, with the server's own code in `details.reason`, where it used to be `server_error`: three deliberate caps are reachable from the catalog (a title rename's link cascade, an oversized outbox event, an oversized artifact import), and the old code read as transient and invited a retry that fails identically. Remote maps 413 in `classifyHTTPStatusKind`; stdio gets it from a structured marker the CLI root writes for any 413, and `too_large` joins `allowedStructuredErrorCodes`, which a test now proves contains every code any CLI marker writer emits. BEHAVIOR bump on the v0.42 grounds; no name, enum or param shape changed.

**v0.44** (BUG-3154) makes `pad_item.action=bulk-update` over the WebMCP browser transport REFUSE, per item, a status or priority change on an item whose collection does not declare that field: the item lands in the bulk response's `failed` array with `validation_error` naming the collection and field, nothing is written, and the rest of the call applies. The door is `POST /items/bulk` (`set-priority`, and `move` with a `status`, with or without a `collection`, where the target's schema decides), where the request carries an operation and a value and the SERVER chooses the key; it used to store an orphan field and report the item updated. BEHAVIOR bump on the v0.43 / v0.40 grounds. The transports disagreed after it, stated rather than implied: stdio and remote issued a per-item PATCH, the single-item update door, which ACCEPTED the key with `warnings.undeclared_fields` (v0.27), until v0.46 converged them.

**v0.43** (BUG-2379) makes `pad_item.action=move` REFUSE a field override naming a field the destination schema does not declare, with 400 `malformed_override` — the same check, code and message the cross-workspace copy already used. BEHAVIOR bump on the v0.40 / v0.29 grounds: a write door refuses a call it used to accept, where it used to store the key as an orphan field no schema renders. Create and update still ACCEPT undeclared keys with `warnings.undeclared_fields` (v0.27), because callers round-trip the whole fields blob; an override is a fresh assertion about the destination schema, not round-tripped state.

**v0.42** (BUG-3142 + BUG-3147) changes the error CODE a LOCAL STDIO caller receives for two failure families that used to arrive as retryable `server_error`: an argv refusal (cobra/pflag: unknown flag, arg count, …) is now `validation_failed` with its message kept, and a 429 on any command is now `rate_limited` with `details.retry_after_seconds`, via the structured marker line the CLI writes at its root. It also stops the refusal that caused most of the first family: `BuildCLIArgs` now emits flags first and the positionals behind `--`, so free text starting with `-` (`item search "-ship it"`) is no longer parsed as a flag. BEHAVIOR bump; no name, enum or param shape changed, and the remote transport is untouched.

**v0.41** (PLAN-3114 U5 / TASK-3120) adds a `match` action to `pad_playbook`: given free `text`, a Choice question over the workspace's ACTIVE playbooks plus a reserved `"none"` option returns the best match's ref (or `"none"`), confidence, per-option probabilities and the model. No provider configured → 404 `decision_provider_unavailable`; a provider error or an out-of-set answer → 502 `decision_provider_error`. Pure ADDITIVE bump (new action + param, nothing existing moved), read-only and side-effect-free.

**v0.40** (BUG-3028) gives a scalar `relation` ONE stored form for "no target", the key ABSENT, converging on multi_relation's rule. A blank (`""` or whitespace) a write SETS — create, `fields_patch`, a changed value in full `fields`, a move/copy override — is normalized to absent before validation, so a `required` relation is refused as required (a patch blanking it now gets the answer deleting it always got). A legacy blank a write only CARRIES — an untouched key under `fields_patch` (normalized by the store under its write lock, via `ItemUpdate.BlankRelationKeys`), an unchanged value in full `fields`, move, copy, artifact import — is normalized after validation and never refused. An empty list filter on a scalar relation key of a collection-scoped list (`owner=`) matches all three spellings. BEHAVIOR bump; no shape change. Workspace import (`store.ImportWorkspace`) still stores blobs verbatim; its legacy blanks normalize on the next write.

**v0.39** (BUG-3133) refuses `pad_item.update` that sets content WITH a version token (`expected_seq` / `expected_updated_at`) while the item's op-log holds content-bearing rows above its flush watermark, with 409 `content_pending_flush` (details `ref`, `pending_rows`). BEHAVIOR bump on the v0.35 / v0.36 grounds, carrying one additive param: `overwrite_pending_edits` lifts it, on the API, the CLI (`--overwrite-pending-edits`; `pad item edit --force` sets it on the save) and MCP alike, because an agent must be able to clear the refusal without a browser. The token guards the ROW and a tab's unflushed typing is not in it, so the write used to replace those edits — through the applier's setContent with a tab open, and by the direct path's op-log prune, which DELETES them, with none. Its own code rather than `update_conflict` because re-reading returns the same row and seq. A write without a token, without content, or to an item with nothing pending is unchanged, except that a direct write now reports `warnings.pruned_pending_edits` (additive, omitempty) when its prune deleted such rows. The check runs in the write's own tx; on the direct path it is under the item lock and appendMu and exact, on the applier path a tab can still type in the one server hop between the check and setContent. (v0.37 and v0.38 — the `agent` projection on `pad_item.get` and `claim` / `release` — are in `internal/mcp/version.go`; this paragraph had stopped at v0.36.)

**v0.36** (BUG-3082) stops a REF-SHAPED `relation` value falling back to matching by item NUMBER when its prefix names a collection that is LIVE in the workspace; such a value is now `not_found`. BEHAVIOR bump on the v0.35 / v0.30 / v0.29 / v0.16 grounds — no tool name, action enum or param shape changed, but a write door refuses a value it used to accept. It finishes v0.29: that entry closed free-text corruption ("red" resolving to whatever is slugged `red` today) and left the same corruption open for anything shaped like a REF, which is the spelling the docs tell callers to prefer. Item numbers are workspace-unique and sequential ACROSS collections, so `CONVE-1` and `SECRE-1` are never both real — the fallback dropped the prefix, matched on the number alone, and landed on an item that was usually inside the field's declared collection, so the wrong-collection check above it passed and NOTHING was raised: a caller wrote `CONVE-1`, the item stored a different item's UUID, and the write answered 201 with the substitution visible only in `relation_targets`. The predicate is about the PREFIX rather than the item because a collection RENAME changes its prefix and a relation already written as the old ref must keep resolving (BUG-2873) — that ref's prefix names nothing afterwards, so the fallback still fires for it, while a prefix that IS live and simply holds no item at that number is the caller naming a real collection that does not contain what they said. A SOFT-DELETED collection counts as absent IN THAT PREDICATE, for the same reason a renamed one does — a claim about the fallback only: the exact-prefix lookup ahead of it never filtered on the collection’s own `deleted_at`, so an item whose collection was soft-deleted still matches THERE and never reaches the predicate. That is left alone rather than made consistent, because it cannot retarget — the downstream collection check refuses it. RESIDUAL, stated rather than implied and pinned by a test: a ref pasted from ANOTHER workspace whose prefix also names no collection here still resolves by number, because nothing in the value distinguishes it from a rename's leftover. No escape hatch, for v0.29's reason. Out of scope and unchanged: `GetItemByRef`, the navigational read path, where landing on the moved item is the helpful answer.

**v0.35** (BUG-3079) makes an injected schema DEFAULT take the same `validateFieldType` check a caller-supplied value takes; one that fails is DISCARDED and named in `warnings.dropped_fields` instead of being stored. BEHAVIOR bump on the v0.30 / v0.29 / v0.16 grounds — no tool name, action enum or param shape changed, but a write door stores something different from what it stored before. Unlike v0.29, which turned an accepted value into a refusal, this turns a stored value into a reported drop: a create that used to land WITH a bad field still lands, without it. What it closes is two doors disagreeing about one value, decided only by who put it there. It also widens `dropped_fields` from the single relation case v0.29 introduced to a field of ANY type. No escape hatch, for v0.29's reason. ONE exception, which is the rule finishing its sentence rather than a carve-out: dropping leaves a REQUIRED field absent, which is exactly what the required check reports, so such a write is refused — naming the default as the cause, because a bare "field is required" points its reader at a request that never mentioned the field.

**v0.34** (BUG-3037) adds an `expected_seq` param to `pad_item.action=update` — the STRONG optimistic-concurrency token, preferred over `expected_updated_at`. ADDITIVE (the v0.13 / v0.11 / v0.8 disposition): nothing existing moved and `expected_updated_at` still works. It is needed rather than nice because `updated_at` is stored at ONE-SECOND resolution, so two writes to a row inside one second both match the token and NEITHER conflicts — the loser is accepted and silently overwrites the winner, both callers seeing success. That is the shape of agent traffic, so the token agents were offered could not refuse the race it exists to refuse. `seq` is bumped on every mutation of the row under the write lock. Raising `updated_at`'s resolution instead was measured and REJECTED: the column is TEXT on both dialects and compared LEXICALLY in SQL (the since-cursor read plus eight `ORDER BY` sites), and Go's `RFC3339Nano` omits trailing zeros, so a sub-second value sorts BEFORE a whole-second value of the same second and the cursor would start skipping rows. The read side is what makes the token reachable: `seq` now serializes without `omitempty` on `models.Item` AND on the item SUMMARY shape (`cli.ItemSummary`), which is what `pad_item.list` returns by default since v0.9 — a token absent from the shape a caller reads is a token that caller cannot send. A value below 1 is a 400, not a 409: the server never issues one, so a 409 would read as contention that never clears.

**v0.30** (BUG-2870) is a BEHAVIOR bump on the v0.29/v0.27/v0.26/v0.16/v0.10/v0.9 grounds — no tool name, action enum or param shape changed. **Every door refuses a padded KEY now**, and each was accepting it differently: /mcp trimmed it and wrote the declared field, the CLI stored a ghost field beside it — so both refuse something they used to accept. What is /mcp-only is the VALUE half, which it used to trim and type and now passes through to the same validation the CLI has always applied. A caller writing canonical entries sees no difference at either door. A second, separately-noticeable fix rides with it: `detectFieldConflicts` swallowed `parseFieldArray`'s refusal as "the caller owns this error surface", which held only while the sole possible error was a shape error — `reshapeItemFields` returns early with no `fields` object, so on the no-`fields` path (this bug's own path) four existing refusals were landing as successes. No escape hatch, for v0.29's reason: there is no legitimate call this refuses, only calls whose two readings a door used to choose between silently.

**v0.29** (PLAN-2857 U1 / TASK-2878) is a BEHAVIOR bump on the v0.27/v0.26/v0.16/v0.10/v0.9 grounds (NOT v0.28's, which was purely additive) — no tool name, action enum, or param shape changed, but a `relation` field value must now name a live item in the collection that field declares, so every write door refuses values it used to store. Refused: names nothing (`not_found`), names an item in the wrong collection, the field declares no target collection (`target_missing`), or the value is a SLUG — a deliberate divergence from `ResolveItem`'s UUID→ref→slug ladder, since a slug is neither an ID nor stable and free text like "red" resolving to whatever is slugged `red` today is exactly the corruption this closes. Ordinary `validation_error`, no new code and no new details key, because stdio classifies errors by matching CLI stderr prose. A CARRIED value — already on the item, asserted by nobody — is never refused, since refusing would make every legacy item un-updatable, un-movable and un-copyable: within a workspace it resolves and SURVIVES, across a workspace boundary it is dropped without a lookup (a source-workspace id cannot mean anything in the destination) and reported through the same `warnings.dropped_fields` channel BUG-2674 established. No escape hatch, deliberately: unlike v0.10's `allow_draft` there is no legitimate call this refuses, and the case with a real claim to leniency is already exempt by provenance rather than by a flag.

**v0.28** (IDEA-2641 / GitHub #1010) adds two ADDITIVE `pad_item` actions and two optional params: `remind` arms a one-shot reminder at an RFC3339 `remind_at` INSTANT, and `ack-reminder` acknowledges a fired one by `reminder_id`. Purely additive — nothing existing moved, and a v0.27 consumer that enumerates neither action is unaffected; same disposition as v0.13 / v0.11 / v0.8, which likewise wired existing CLI verbs onto the catalog. Agents already RECEIVED reminders (the poll surface is `pad_project.next` / `ready`, long exposed); what was missing is the half where an agent that defers work can say when it wants to be asked again. `remind_at` REFUSES a bare date rather than reading it as midnight — the `date` schema type accepts `YYYY-MM-DD` so a caller will try it, but a bare date names a 24-hour span and choosing an hour inside it would fire at a time nobody picked. Re-arm and disarm stay CLI-only: both address a reminder by an id the agent would have to list first, and no listing action exists on this surface yet — a door with no handle.

**v0.27** (BUG-2850) types field values SERVER-SIDE at all eight validate sites, carries the `fields` object to the remote door with its JSON types intact, accepts undeclared keys while NAMING them in `warnings.undeclared_fields`, and replaces five accreted conflict guards with one canonical pass; the merge refuses several ambiguities it used to resolve silently. (This entry was missing from CLAUDE.md — the 0.27 unit swept `instructions.md` and `README.md` and not this file.)

**v0.27** (BUG-2850) types field values server-side at all eight `Validate*` call sites so a declared number/json field is writable from the remote transport at all, carries the `fields` OBJECT with its JSON types intact, names undeclared keys back in `warnings.undeclared_fields` (accepted rather than refused — a census of 1012 items found 14 such keys across 168 live values, so refusing would have broken read-modify-write on items nobody had edited wrongly), and replaces the accreted per-site conflict guards with ONE check over a canonical view of every source; that check refuses ambiguities v0.26 resolved silently, chiefly two names for one target in a single call (`parent`/`plan`, `assign`/`assigned_user_id`, `role`/`agent_role_id`), refused even when the values match because the names address one thing through incomparable vocabularies and the two doors resolved them differently.

**v0.26** (IDEA-2756) is a BEHAVIOR bump on the v0.9/v0.16/v0.25 grounds — no tool name, action enum, or param shape changed, but `pad_workspace.create` now refuses a call it used to permit. Closest precedent is v0.10, which likewise turned a server-side gate into a structured refusal; unlike v0.10 there is no `allow_draft`-style override, because the gate encodes a decision the USER made at consent time and a bypass param would be the app overriding its own grant. `POST /workspaces/import` is gated by the same shared helper (import mints a workspace through `store.ImportWorkspace`), though it has no MCP action today.

**v0.25** (TASK-2657 / BUG-2702) resolves `pad_library.activate`'s destination collection from the target's declared artifact kind rather than the literal `conventions` / `playbooks` slugs, so activating into a workspace that renamed either collection lands correctly; a lookup ERROR is surfaced rather than silently falling back.

**v0.24** (#1066) adds the `fields` OBJECT param to `pad_item` create/update — an alias merging into the same path as `field`/the dedicated params, so the shape reads return is finally a valid write shape; the same key supplied twice with conflicting values is REFUSED (refuse-on-ambiguity, the v0.18/v0.19 disposition), equal duplicates collapse to one write, and non-writer actions refuse a `fields` param loudly. It also makes input validation STRICT for every catalog tool: undeclared top-level keys are rejected with a structured error naming them, instead of being accepted and silently dropped by `BuildCLIArgs` — which is the mechanism that made the `fields` object a session-scoped silent no-op in the first place. Compat carve-out: `pad_item`'s v0.16 `assigned_user_id` / `agent_role_id` remote-transport clear form stays accepted (documented, undeprecated, deliberately never schema-declared). The strict half changes behavior for inputs that previously "succeeded", but that reliance was indistinguishable from a caller bug (the key never did anything), so the break is the fix; one bump covers both halves.

**v0.23** (BUG-2627 part 2 + BUG-2675) refuses system-metadata keys through `fields_patch` on all three doors at once, `github_pr` exempt on update (move/copy still refuse it), and adds the retry-hostile `stored_state_unreadable` code.

**v0.22** (BUG-2674) stops `pad_item.action=move` destroying system metadata and refuses `field` setters naming the reserved keys there.

**v0.21** bounds `pad_item.action=history` (BUG-2608): the `limit` param now covers it, default 50 / max 300, applied in the CATALOG action so it reaches both transports (HTTP reads the input; stdio gets the CLI's new `--limit` via BuildCLIArgs). The window is the NEWEST N and there is deliberately no `offset` — versions are reverse patches, so only a newest-end window is cheap to reconstruct. Additive param bump; a v0.20 consumer sending no limit now receives the newest 50 rather than every version, which is the fix. Summary mode additionally asks the server to skip patch resolution rather than resolving bodies the dispatcher discards.

**v0.19** adds a `clear_parent` boolean to `pad_item` (BUG-2078) — an ADDITIVE param bump, same grounds as v0.18; nothing existing changed shape. The server has supported clearing a parent since BUG-2013 (`extractParentLink` treats a present-but-empty `parent` key in `fields_patch` as detach), but neither client surface could reach it — `--parent ""` was a silent no-op on the CLI and the MCP `parent` param has the same "empty means not provided" convention every other declared string on the tool has. Boolean rather than overloading the empty string, same two reasons as v0.18: keeps that invariant intact for every other param, and only a boolean reaches LOCAL STDIO via `BuildCLIArgs`, mapping to a new `--clear-parent` bareword flag exactly as `clear_assigned_user` maps to `--clear-assigned-user`. Update-only, same asymmetry as v0.18. A simultaneous `parent` + `clear_parent` — including via `field: ["parent=..."]` or the `plan` alias `extractParentLink` also accepts — is REFUSED on both transports, not silently resolved (codex round 1). Also refused, not silently applied: `clear_parent` against a collection whose schema declares its own `parent`/`plan` field — `extractParentLink` skips hierarchy handling entirely for a schema-shadowed key and lets it fall through as an ordinary field write, so the wire shape `{"parent":""}` can no longer distinguish clear-hierarchy intent from a legitimate blank-a-real-field write once it reaches the server; the ambiguity is created at the client surface that accepted `clear_parent`, so that surface refuses rather than guessing (codex round 2).

**v0.18** adds `clear_assigned_user` / `clear_agent_role` booleans to `pad_item` (IDEA-2584) — an ADDITIVE param bump (v0.5/v0.6 precedent); nothing existing changed shape and v0.16/v0.17's empty-string forms still work, undeprecated. v0.16 and v0.17 made the clear WORK; nothing advertised it, because the params that do it were never in the catalog, so an agent reading the schema reached for `assign: ""` (a no-op, and it stays one). Booleans rather than declaring the string params, for two reasons: an empty DECLARED string is inert everywhere else on the tool, so giving one a destructive meaning would let a param-padding client silently unassign everything; and only a boolean can reach LOCAL STDIO, since `BuildCLIArgs` emits the CLI's real flags and a param with no flag behind it is dropped — these map to new `--clear-assigned-user` / `--clear-agent-role` bareword flags, exactly as `allow_draft` maps to `--allow-draft`. Update-only, deliberately asymmetric with create (clearing at create has no honest behavior but a no-op; a test fails if someone adds them there). Server-side it is wiring, not new semantics: `models.ItemUpdate.ClearAssignedUser`/`ClearAgentRole` already existed with store support since BUG-2566.

**v0.17** closes the transport gap v0.16 documented: local stdio MCP shells out to the CLI, which wrote `--field assigned_user_id=<uuid>` into the item's FIELDS BLOB while the column stayed stale and then printed "Updated TASK-9". `cmd/pad/cmd_item.go` now lifts `columnFieldKeys` onto the columns on create AND update, mirroring `liftFieldsToColumns` and its INVARIANT. Two compat changes, ruled separately: non-empty values move to the column and stop writing the blob key (relying on the old behavior is relying on a shadowing defect), and empty values clear (falls out of the lift, inherits BUG-2566). Existing stray blob keys are left alone — the fix stops minting new ones. Another behavior-only bump (BUG-2583).

**v0.16** lets an MCP agent UNASSIGN an item over the REMOTE transport (TASK-2571). No tool/action/param shape changed — this is a BEHAVIOR bump on the same grounds as v0.9: an empty-string `assigned_user_id` / `agent_role_id`, passed at the top level or as `field: ["assigned_user_id="]`, was silently dropped by two dispatch-path filters (`mapItemUpdate`, `liftFieldsToColumns`) and is now forwarded as a clear-to-NULL. The store has had defined clear semantics for exactly these two columns since BUG-2566 and HTTP inherited them, so this is uniformity restoration — MCP was the only surface with no way to unassign. Compat posture accepted deliberately: today's `""` senders get a no-op, and a no-op is the surprising reading. The empty-string filter on `tags` at the same call site STAYS (codex #547 r3 P2) — `tags: ""` is a corrupt JSONB/TEXT write, not a clear; same-looking guard, opposite justification. `clear_assigned_user` / `clear_agent_role` schema flags (option (b)) deliberately skipped as additive sugar, though codex review reopened the case — the catalog exposes `assign` / `role`, NOT the ID params, so an agent reading the schema still can't discover the clear (IDEA-2584); an empty `assign` is deliberately left inert because every other schema-declared string on that mapper treats empty as not-provided. **Transport scope:** v0.16 fixed the REMOTE /mcp transport only; v0.17 (BUG-2583) closed the local-stdio half at the CLI.

**v0.15** adds the `unparented` boolean to `pad_item.list`, mutually exclusive with `parent`, for structural loose-item filtering (TASK-2096).

**v0.14** added a `history` action to `pad_item` (read-only item version history — newest-first metadata; content body omitted for token thrift) and an `expected_updated_at` param for optimistic concurrency on `update` (round-trip the `updated_at` you last read; a stale value fails with a structured 409 `code=update_conflict`). The `update` action's field writes are now a server-side field-level MERGE (only the keys you set change) rather than a full-blob replace, closing the concurrent-update lost-write race (IDEA-1480 / TASK-2022) — pure addition to the action enum + param vocabulary; existing `pad_item` actions/params are unchanged and backwards-compatible.

**v0.13** adds `ready` + `stale` actions to `pad_project`, mirroring the existing CLI `pad project ready` / `pad project stale` (TASK-2019): `ready` (read-only) returns the actionable backlog — the query-oriented counterpart to `next`, reusing the dashboard's suggested-next logic; `stale` (read-only) lists items needing attention (stalled, blocked, overdue, or out of the active workflow). Both HTTP dispatchers already existed (`dispatch_http_project.go`); this just wires them onto the catalog. `pad project reconcile` stays CLI-only (shells out to `gh` for live PR state — a local-git dependency MCP agents lack). Pure addition of two read-only actions — existing actions unchanged; backwards-compatible for v0.12 consumers that don't enumerate the new actions.

**v0.12** adds an `activity` action to `pad_project`, mirroring the new CLI `pad project activity [--limit N] [--actor user|agent] [--since DATE]` (TASK-2018) — the non-streaming, bounded query counterpart to the CLI-only `pad project watch` SSE stream. Read-only snapshot of the workspace's enriched activity feed (item refs, titles, field-level change details) backed by the existing `GET /workspaces/{ws}/activity` endpoint (previously web-UI-only, now extended with a server-side `since` date filter so `limit`/`actor`/`since` behave identically across CLI, stdio MCP, and cloud HTTP), so agents can catch up on what other agents/users did since they last worked. Adds `actor` + `limit` params to the `pad_project` vocabulary (`since` already existed for changelog); pure addition — existing actions unchanged; backwards-compatible for v0.11 consumers that don't enumerate the new action.

**v0.11** adds the read-only `pad_attachment` tool (the tenth resource × action tool) with `list` + `show` actions, mirroring the CLI `pad attachment list` / `pad attachment show` (TASK-2017): `list` enumerates a workspace's attachments (optional filters: item / category / collection / attached / unattached / sort / limit / offset); `show` returns one attachment's metadata (MIME, size, filename, ETag, last-modified) via a HEAD request without transferring bytes. Both HTTP dispatchers already existed (`dispatch_http_attachments.go`); this just wires them onto the catalog. Upload / download / view stay CLI-only (filesystem-bound, excluded per the catalog's exclusion rules). Pure addition — existing tools/actions unchanged; backwards-compatible for v0.10 consumers that don't enumerate the new tool. The base64 image RESOURCE for multimodal agents (`pad://workspace/{ws}/attachments/{id}`) shipped later in TASK-2077 (PR #930) as a bounded, image-only resource; TASK-2101 brought it — and the full read-only resource set — to the remote /mcp transport via the in-process `HTTPResourceFetcher`, so resources are no longer local-stdio-only.

**v0.10** enforces the draft-playbook gate server-side: `pad_playbook.run` (and the underlying `POST /playbooks/{ref}/run`) now refuses a playbook whose `status` isn't `active` with a structured `playbook_not_active` error, adds an `allow_draft` boolean param (bareword `--allow-draft` on the CLI) as the escape hatch, and echoes the playbook `status` on both the `run` and `get` responses (BUG-2020).

**v0.9** makes `pad_item.list` summary-shaped by default (drops item `content`, adds a default result limit of 50 / hard max 300 on MCP; CLI `--full` restores the complete shape) — a behavior change to the tool's return shape, hence the bump, though tool names, action enums, and parameter shapes are unchanged (TASK-2000).

**v0.8** adds `restore` + `deleted` actions to `pad_workspace`, mirroring the CLI `pad workspace restore` / `pad workspace deleted` (TASK-1972): `deleted` (read-only) lists the caller's soft-deleted workspaces still inside the 30-day restore window; `restore` (mutating, not destructive, owner-only) un-soft-deletes a workspace by `slug` while it's still restorable. Both reuse the existing `slug` param — no new params; pure addition.

**v0.7** adds `export` + `import` actions to `pad_item`, mirroring the CLI `pad item export` / `pad item import` (covers playbooks AND conventions). `export` (read-only) takes `ref` and returns the portable artifact text — it forces the CLI's stdout sink (`-o -`) so the bytes come back as the result instead of a file. `import` (mutating, not destructive) takes a new `artifact` param (the full artifact text) and returns `{ref, slug, warnings}`; the ExecDispatcher can't pipe stdin, so it spills the artifact to a temp file and dispatches `item import <tmpfile>`. v0.6 added the `pad_item.backlinks` action; v0.5 added `pad_library`. v0.3 (PLAN-1377 / TASK-1380) introduced `pad_meta.action: bootstrap`, `pad_set_workspace`'s embedded-bootstrap response, and the `pad://workspace/{ws}/bootstrap` resource.

**v0.4 (PLAN-1410)** is a comprehensive bootstrap-payload trim — same tool catalog, slimmer JSON shape inside bootstrap responses: `BootstrapCollection` projection drops `id`/`workspace_id`/timestamps/`settings` and emits `schema` as a nested object; `BootstrapRole` projection drops UUIDs/timestamps/`tools`; convention `slug` dropped; top-level `recent_activity` (a duplicate of `dashboard.recent_activity`) removed; new `BootstrapDashboard` wrapper caps five sub-arrays (`attention`, `recent_activity`, `active_items`, `active_plans`, `by_role`) at 5 entries each with parallel `*_overflow_count` fields; redundant schema labels omitted when `label == TitleCase(key)`. Cumulative size reduction: ~40% on a representative workspace, ~54% on the fixture (see PLAN-1410's Result section for per-section deltas). Compatibility: most changes are subtractive (dropped fields) or additive (overflow counts), but **one type change is breaking**: `collections[].schema` went from a JSON-encoded string to a nested JSON object — clients that JSON.parse()'d the string need to consume it directly as an object now. The dropped fields (UUIDs, timestamps, settings, duplicate `recent_activity`, convention `slug`) have canonical alternatives (slugs for addressing; `pad collection list` / `pad role list` for the full models when needed).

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

### From internal/mcp/version.go

  - "0.1" — historical. cmdhelp-derived ~85 flat verb tools
    (PLAN-942). Lived from PLAN-942 through TASK-980 of PLAN-969's
    3-stage rollout; never bumped during rollout because the
    user-visible surface was a transitional mix of v0.1 walker
    output + the partial v0.2 catalog.

  - "0.2" — historical. Hand-curated resource × action catalog
    (PLAN-969, TASK-981). The cmdhelp leaf walker retired; tools/list
    advertises only the catalog (~7 tools + pad_set_workspace).

  - "0.3" — historical. PLAN-1377 / TASK-1380:

  - pad_meta gains an action: bootstrap that returns the
    AgentBootstrap blob (and pad_meta.Schema.Workspace flipped
    to true so the workspace param is available to that action).

  - pad_set_workspace's response shape extends from
    {workspace, status} to {workspace, status, bootstrap?} —
    the embedded blob lets one call hand the agent full session
    context. Purely additive; older clients that ignore unknown
    keys keep working.

  - pad://workspace/{ws}/bootstrap resource added.

  - "0.5" — historical. PLAN-1560 / TASK-1563: adds `pad_library` to
    the catalog as the ninth resource × action tool. Three actions —
    list / get / activate — surface the global convention + playbook
    library (previously CLI-only) to MCP callers. Pure addition; no
    existing tool/action/param/bootstrap shapes changed. Backwards-
    compatible for any v0.4 consumer that doesn't enumerate the new
    tool.

  - "0.6" — historical. PLAN-1593 / TASK-1596: adds `backlinks` action
    to `pad_item` so MCP callers can answer "what mentions X?"
    without scanning the full content corpus. Adds `offset` to the
    param vocabulary, extends `limit` to cover the backlinks
    pagination. Pure addition; existing pad_item actions unchanged.
    Backwards-compatible for v0.5 consumers that don't enumerate
    the new action.

  - "0.7" — historical. Artifact export/import (Phase 5): adds two
    actions to `pad_item` mirroring the CLI `pad item export` /
    `pad item import`. `export` (read-only) takes `ref` and returns
    the portable artifact TEXT (YAML frontmatter + Markdown body) —
    it forces the CLI's stdout sink (`-o -`) so the bytes come back
    as the tool result rather than being written to a file the MCP
    host can't see. `import` (mutating, not destructive — creates a
    draft like create) takes a new `artifact` param (the full
    artifact text) and returns {ref, slug, warnings}; because the
    ExecDispatcher doesn't pipe stdin, it spills the artifact to a
    temp file and dispatches `item import <tmpfile>`. Both cover
    playbooks AND conventions (the server gates by collection). Adds
    the `artifact` param to the vocabulary. Pure addition; existing
    pad_item actions unchanged. Backwards-compatible for v0.6
    consumers that don't enumerate the new actions.

  - "0.21" — BUG-2608: bounds `pad_item.action=history`, which
    was unbounded on every surface. Extends the `limit` param's
    vocabulary to cover history (default 50, max 300 — the same pair
    list and backlinks already use, so an agent has no third set of
    numbers to remember) and applies it in the CATALOG action rather
    than either dispatcher, so it lands on BOTH transports: the HTTP
    path reads it off the input, the exec path receives it as the
    CLI's new --limit through BuildCLIArgs.

    ADDITIVE param bump on the v0.6/v0.18/v0.19 pattern: `limit`
    already existed, no tool, action enum, or param SHAPE changed,
    and a v0.20 consumer that sends no limit keeps working — it now
    receives the newest 50 versions instead of all of them, which is
    the point of the fix rather than a break in it.

    The window is the NEWEST N and there is deliberately no `offset`.
    Versions are stored as REVERSE patches, so reconstructing any
    version means walking back from the item's current content
    through everything newer: a newest-end window is the cheap prefix
    of that walk, while an older window would still pay for
    everything above it. Offering an offset would advertise a
    pagination whose later pages cost the same as no bound at all.

    Behaviour change worth stating even though the shape is stable:
    summary mode now asks the SERVER to skip patch resolution
    (`?summary=true`) instead of resolving every body and discarding
    it in the dispatcher. Same result payload, minus a full chain
    walk per call.

  - "0.20" — BUG-2302: every advertised tool now carries an
    EXPLICIT annotation block derived from readOnlyActions (the same
    single source the tool-surface serializer uses) instead of
    inheriting mcp-go's NewTool defaults, which stamped
    ReadOnlyHint:false + DestructiveHint:true + OpenWorldHint:true on
    every tool — including pure reads like pad_search and pad_project,
    training users to click through host confirmation prompts.
    Policy: fully-read-only tools (every action in readOnlyActions)
    advertise ReadOnlyHint:true, DestructiveHint:false,
    IdempotentHint:true; tools whose writes are all purely ADDITIVE
    (additiveWriteActions — pad_workspace's invite/create/claim/
    restore, pad_library's activate) advertise ReadOnlyHint:false +
    DestructiveHint:false; tools with any overwrite/delete-capable
    action (pad_item, pad_collection, pad_role) keep the
    conservative ReadOnlyHint:false + DestructiveHint:true —
    unchanged on the wire from the old defaults for exactly those;
    OpenWorldHint:false everywhere (pad tools are closed-world).
    pad_set_workspace gets its own block (write, non-destructive,
    idempotent, closed-world). Also adds the missing `history` entry
    to readOnlyActions — pad_item.history was documented read-only
    since v0.14 but reported read_only:false on the tool-surface
    descriptor and would have kept `pad_item` annotations honest but
    the descriptor wrong. BEHAVIOR bump (v0.9/v0.16 precedent): no
    tool names, action enums, or parameter shapes changed — the
    advertised annotation metadata and one read_only flag did.

    Also in 0.20 (BUG-2305, same window — one bump, appended entry):
    `pad_item.list` is summary-shaped on the REMOTE HTTP transport
    too. The exec path always projected through cli.ToItemSummaries
    (the CLI default TASK-2000 relied on); the HTTP path forwarded
    raw handler responses, so a bare list returned up to 50 FULL
    content bodies. A hand-written dispatchItemList (routeTable
    can't transform responses; the server has no projection param)
    now applies the same projection, and a new declared `full`
    boolean on pad_item is the discoverable opt-in for complete
    bodies on BOTH transports (stdio forwards it as the CLI's
    --full). Additive param + a shape fix restoring transport
    symmetry (v0.16/v0.17 precedent).

    Post-0.20, deliberately NO bump (BUG-2304): `item backlinks`,
    `item history`, and `project report` gained HTTP transport
    routes — they were advertised in the catalog on both transports
    but answered "not yet implemented over HTTP transport" on the
    remote /mcp path. No tool names, action enums, or parameter
    shapes changed; advertised actions now behave as already
    documented, which is a defect fix inside the existing contract,
    not a contract change. `history` defaults to the CLI's
    itemVersionSummary projection over HTTP too (full=true opts
    into complete rows, mirroring stdio's --full). A catalog↔route
    parity test (dispatch_http_parity_test.go) now fails on any
    future advertised-but-unrouted action.

  - "0.19" — BUG-2078: adds a `clear_parent` boolean to
    `pad_item`, the canonical and DISCOVERABLE way to detach an item from
    its parent. Additive param bump, same grounds as v0.18 — no existing
    tool, action, or param changed shape.

    What this closes: the server has supported clearing a parent since
    BUG-2013 (extractParentLink treats a PRESENT-but-empty "parent" key in
    fields_patch as "detach"), but neither client surface could reach it.
    `pad item update --parent ""` was a silent no-op (the CLI's
    `if parentRef != ""` guard drops it before it ever becomes a key), and
    the MCP `parent` param — a plain string — has the same ambiguity every
    other schema-declared string on this tool has: empty reads as "not
    provided", so `parent: ""` cannot be given a destructive meaning
    without becoming a trap for a client that pads unused params with "".

    Same two reasons as `clear_assigned_user` / `clear_agent_role` (v0.18)
    for using a boolean rather than overloading the empty string:
    1. Keeps the "empty declared string = not provided" invariant intact
    for every other param on this tool.
    2. Only a boolean reaches LOCAL STDIO — BuildCLIArgs emits the CLI's
    real flags, so a catalog param with no flag behind it is dropped
    before dispatch. `clear_parent` maps to a new `--clear-parent`
    bareword flag on `pad item update`, exactly as `clear_assigned_user`
    maps to `--clear-assigned-user`.

    UPDATE ONLY, same asymmetry as v0.18 and for the same reason: an item
    has no parent unless one is given at create, so a create-time clear
    would be a no-op teaching a wrong affordance.

    A simultaneous set-and-clear (`parent` + `clear_parent`, including via
    `field: ["parent=..."]`) is REFUSED on both transports, not silently
    resolved — mirrors the v0.18 conflict checks.

    Also refused, not silently applied: `clear_parent` against a collection
    whose schema declares its own "parent"/"plan" field — extractParentLink
    skips hierarchy handling entirely for a schema-shadowed key and lets it
    fall through as an ordinary field write, so the wire shape
    {"parent":""} can no longer distinguish clear-hierarchy intent from a
    legitimate blank-a-real-field write once it reaches the server; the
    ambiguity is created at the client surface that accepted `clear_parent`,
    so that surface refuses rather than guessing.

  - "0.18" — historical. IDEA-2584: `clear_assigned_user` / `clear_agent_role`
    booleans on `pad_item`, the canonical and DISCOVERABLE way to unassign.
    Additive param bump, v0.5 / v0.6 precedent — no existing tool, action or
    param changed shape, and v0.16/v0.17's empty-string forms keep working
    and are NOT deprecated.

    What this closes: v0.16 and v0.17 made the clear WORK, but the params
    that do it (`assigned_user_id` / `agent_role_id`) were never in the
    catalog. An agent reading the schema to find out how to unassign saw
    only `assign` (a name) and reached for `assign: ""`, which is a no-op
    and stays one. The capability existed; nothing advertised it.

    WHY BOOLEANS, not the empty-string params declared as-is. Two reasons,
    and the second is decisive:
    1. An empty DECLARED string is inert everywhere else on this tool
    (title, content, comment, tags), so a client that pads optional
    params with "" is harmless today. Giving one a destructive meaning
    would turn that client into one that silently unassigns everything
    it touches. A boolean carries its meaning in its name.
    2. Only a boolean can reach LOCAL STDIO. BuildCLIArgs emits the CLI's
    REAL flags, so a catalog param with no flag behind it is dropped
    before dispatch — declaring `assigned_user_id` would have left the
    direct form remote-only, i.e. would not have closed the gap it
    exists to close. These map to `--clear-assigned-user` /
    `--clear-agent-role`, new bareword flags on `pad item update`,
    exactly as `allow_draft` maps to `--allow-draft`.

    UPDATE ONLY, deliberately asymmetric with create: clearing at create is
    a request to not-set something never set, so the only honest behaviour
    is a no-op — which teaches a wrong affordance and pads every create
    call's schema. `item create` has no such flags and a test fails if
    someone adds them. An item is created unassigned unless `assign` is
    given.

    A simultaneous set-and-clear is REFUSED on both transports rather than
    silently resolved: the store's branch order sets before it clears, so
    sending both would make the clear a no-op and the assignment win. The
    check runs AFTER --field lifting, since that is a second route to a
    competing value.

    Server-side this is WIRING, not new semantics:
    models.ItemUpdate.ClearAssignedUser / ClearAgentRole already existed and
    the store has honoured them since BUG-2566, on the same branch as the
    empty-string form.

  - "0.17" — historical. BUG-2583: unassign now works on the LOCAL STDIO
    transport too, closing the gap v0.16 documented. No tool, action, or
    parameter shape changed — another BEHAVIOUR bump, same grounds as
    v0.16 and v0.9.

    THE FORM MATTERS, and only one works everywhere:
    `field: ["assigned_user_id="]` clears on BOTH transports. The direct
    `assigned_user_id: ""` param clears on REMOTE ONLY — it is not
    declared in the pad_item schema, so it survives to the remote mapper
    by riding the verbatim input map, while BuildCLIArgs drops it on
    stdio (verified: the stdio call is a clean no-op, not a corrupting
    one). IDEA-2584 tracks declaring the params properly; until then the
    `field` form is the one to document.

    v0.16 fixed the two filters in the remote dispatcher. Local stdio MCP
    goes nowhere near them: ExecDispatcher shells out to the `pad` CLI,
    and the CLI wrote `--field assigned_user_id=<uuid>` into the item's
    FIELDS JSON BLOB while the column stayed stale — then printed
    "Updated TASK-9". A success message for a write that did nothing the
    caller asked for, and a blob key shadowing a real column's name.
    `cmd/pad/cmd_item.go` now lifts columnFieldKeys onto the columns on
    both create and update, mirroring liftFieldsToColumns (and its
    INVARIANT) on the MCP side, so the two surfaces stop diverging.

    TWO compat changes, judged separately: (1) NON-empty
    `--field assigned_user_id=<uuid>` now writes the COLUMN and no longer
    writes the blob key — accepted on the grounds that relying on the old
    behaviour is relying on a shadowing defect; (2) EMPTY clears the
    column, which falls out of the lift and inherits BUG-2566's store
    semantics. `agent_role_id` gets identical treatment. Existing stray
    blob keys are left alone — this stops minting new ones; a cleanup
    sweep would be its own change.

    Still true from v0.16: an empty `assign` / `role` does NOT clear on
    either transport, deliberately (IDEA-2584) — see resolveAssignName.

  - "0.16" — historical. TASK-2571: an MCP agent can now UNASSIGN an item.
    No tool, action, or parameter shape changes — this is a BEHAVIOUR
    change, bumped on the same grounds as v0.9 (which moved for a return
    shape with an unchanged signature): an empty-string
    `assigned_user_id` / `agent_role_id`, whether passed at the top level
    or via `field: ["assigned_user_id="]`, was silently dropped by the
    dispatcher and is now forwarded as a clear-to-NULL.

    Compat posture: ACCEPTED, not worked around. A caller sending `""`
    today gets a no-op; after this they get a clear. That is the correct
    reading of the input — nobody sends an empty assignment ID meaning
    "leave it alone" — and the no-op was the surprising half. The store
    has had defined clear-to-NULL semantics for exactly these two columns
    since BUG-2566 and the HTTP surface inherited them, so this is
    uniformity restoration: MCP was the only surface with no way to
    unassign.

    Deliberately NOT changed: the empty-string filter on `tags` at the
    same call site. `tags: ""` is not a clear, it is a
    corrupt write into a JSONB/TEXT column. Same-looking guard, opposite
    justification.

    Also not done: `clear_assigned_user` / `clear_agent_role` schema flags
    mirroring the HTTP body (option (b) on the task) — deferred
    as additive sugar, then reopened and filed as
    IDEA-2584: the catalog exposes `assign` / `role`, NOT the ID params,
    so an agent reading the schema still cannot discover the clear.

    TRANSPORT SCOPE, verified live rather than assumed. This fixes the
    REMOTE /mcp transport (HTTPHandlerDispatcher), which is where both
    filters lived. LOCAL STDIO MCP — `pad mcp serve`, i.e. Claude
    Desktop / Cursor / Windsurf — still cannot clear an assignment,
    because ExecDispatcher shells out to the CLI and the CLI has no
    unassign at all: `--assign` / `--role` skip on empty, and
    `--field assigned_user_id=` lands in the item's fields JSON blob
    (observed: fields became {"assigned_user_id":"",...} while the
    column stayed set) instead of being lifted onto the column the way
    liftFieldsToColumns does for HTTP. That is a separate defect with a
    CLI-wide blast radius, tracked as BUG-2583 — do not read this
    entry as covering it. CLOSED IN v0.17 BELOW; this paragraph
    describes v0.16 only. The schema-declared `assign` / `role`
    aliases also still no-op on both transports (IDEA-2584); see
    resolveAssignName for why an empty alias is deliberately NOT a
    clear.

  - "0.15" — historical. TASK-2096: adds the `unparented` boolean parameter
    to `pad_item.list`, mutually exclusive with `parent`, and forwards it
    through both local exec and remote HTTP dispatchers. The parameter
    selects items with neither the legacy parent_id column nor an outgoing
    parent/implements relationship.

  - "0.14" — historical. TASK-2022: adds a `history` action to `pad_item`
    (read-only item version history — newest-first metadata: id,
    created_at, created_by, source, change_summary; the resolved
    content body is omitted for token thrift). Also adds an
    `expected_updated_at` param to `pad_item` for optimistic-
    concurrency on `update`: round-trip the updated_at you last read
    and the update fails with a structured 409 (code=update_conflict)
    if the item changed since. The `update` action's field writes are
    now a server-side field-level MERGE (only the keys you set change)
    rather than a full-blob replace, closing the concurrent-update
    lost-write race (IDEA-1480) — a behavior change to the update
    path plus a new action and a new param, hence the version bump.
    Pure addition to the action enum + param vocabulary; existing
    pad_item actions/params are unchanged and backwards-compatible.

  - "0.13" — TASK-2019: agent-oriented backlog queries.
    Adds `ready` + `stale` actions to `pad_project`, mirroring the
    existing CLI `pad project ready` / `pad project stale`. `ready`
    (read-only) returns the current actionable backlog — the
    query-oriented counterpart to `pad project next`, reusing the
    dashboard's suggested-next logic. `stale` (read-only) lists items
    needing attention (stalled, blocked, overdue, or otherwise out of
    the active workflow). Both HTTP dispatchers already existed
    (dispatch_http_project.go); this bump wires them onto the catalog
    surface. `pad project reconcile` stays CLI-only — it shells out to
    `gh` to compare stored PR metadata against live GitHub state, a
    local-git dependency an MCP agent lacks. Pure addition of two
    read-only actions; existing pad_project actions unchanged.
    Backwards-compatible for v0.12 consumers that don't enumerate the
    new actions.

  - "0.12" — TASK-2018: agent-accessible activity feed.
    Adds an `activity` action to `pad_project` mirroring the new CLI
    `pad project activity [--limit N] [--actor user|agent] [--since DATE]`.
    It's the non-streaming, bounded query counterpart to
    `pad project watch` (the live SSE stream, which stays CLI-only):
    a read-only snapshot of the workspace's enriched activity feed —
    item refs, titles, and field-level change details — so an agent
    can catch up on what OTHER agents/users did since it last worked.
    Backed by the existing `GET /workspaces/{ws}/activity` endpoint
    (previously web-UI-only), extended with a server-side `since`
    date filter so `limit`, `actor`, and `since` behave identically
    across the CLI, local stdio MCP, and cloud HTTP transports. Adds
    `actor` + `limit` params to the pad_project vocabulary (`since`
    already existed for changelog). Pure addition of one action +
    params; existing pad_project actions unchanged. Backwards-
    compatible for v0.11 consumers that don't enumerate the new
    action.

  - "0.11" — TASK-2017: read-only attachments surface.
    Adds a new `pad_attachment` tool (the tenth resource × action
    tool) with two read-only actions — `list` and `show` — mirroring
    the CLI `pad attachment list` / `pad attachment show`. `list`
    (read-only) enumerates a workspace's attachments with optional
    filters (item, category, collection, attached/unattached, sort,
    limit, offset); `show` (read-only) returns one attachment's
    metadata (MIME, size, filename, ETag, last-modified) via a HEAD
    request without transferring bytes. Both HTTP dispatchers already
    existed (dispatch_http_attachments.go, TASK-871 era); this bump
    just wires them onto the catalog surface. Upload / download / view
    stay CLI-only (filesystem-bound) and are NOT exposed. Pure
    addition of one tool + two read actions; existing tools/actions
    unchanged. Backwards-compatible for v0.10 consumers that don't
    enumerate the new tool. The base64 image RESOURCE for multimodal
    agents was tracked separately (TASK-2076/2077) and shipped later
    in PR #930; it was not part of this bump.

  - "0.10" — BUG-2020: server-side draft-playbook gate.
    `pad_playbook.run` now refuses a playbook whose status isn't
    "active" (a draft still being authored) with a structured
    `playbook_not_active` error, and adds an `allow_draft` boolean
    param (escape hatch) that runs a draft anyway. Both the `run` and
    `get` responses now echo the playbook's `status`. Pure addition of
    one param + one echoed field + a new refusal path; existing active
    playbooks run unchanged. Backwards-compatible for v0.9 consumers
    that don't set allow_draft — except that running a draft (which
    the skill already told agents not to do) now errors instead of
    silently returning the body.

  - "0.9" — TASK-2000: `pad_item.list` is now summary-shaped
    and bounded. Two changes for agent-token thrift:

  - The `list` action injects a default `limit` (50) and clamps an
    oversized one (max 300), mirroring the backlinks default/max, so
    a bare agent list can't dump the whole workspace into context.

  - The list RESULT shape changed: `pad item list` (which the
    ExecDispatcher shells out to) now defaults to a token-light
    SUMMARY projection — the rich `content` body is replaced by a
    short `content_preview`, UUID plumbing (id, workspace_id,
    collection_id, *_user_id, parent_id, agent_role_id) and the
    duplicate collection/parent join fields are dropped, and
    `fields`/`tags` are emitted as nested JSON rather than escaped
    strings. This is a BREAKING result-shape change for consumers
    that read `content` or the dropped fields off a list row; the
    full former shape is available via the CLI `--full` flag (at
    v0.9 not yet surfaced as an MCP param; v0.20 declared it as the
    `full` boolean and closed the HTTP transport's shape gap —
    BUG-2305). No action-enum or param
    removals; `limit` semantics unchanged for callers that pass one
    under the max.

  - "0.8" — historical. TASK-1973: workspace soft-delete recovery.
    Adds two actions to `pad_workspace` mirroring the CLI
    `pad workspace deleted` / `pad workspace restore` (TASK-1972):
    `deleted` (read-only) lists the caller's soft-deleted workspaces
    still inside the 30-day restore window; `restore` (mutating, not
    destructive) un-soft-deletes a workspace by `slug` while it's
    still restorable (owner-only). Both non-interactive. Reuses the
    existing `slug` param (now also required for action=restore); no
    new params. Pure addition; existing pad_workspace actions
    unchanged. Backwards-compatible for v0.7 consumers that don't
    enumerate the new actions.

  - "0.4" — PLAN-1410: comprehensive bootstrap-payload
    trim, cutting ~40% of bytes off the AgentBootstrap response.
    Same tool catalog (still eight resource × action tools +
    pad_set_workspace); the shape changes are entirely inside the
    bootstrap JSON those tools/resources return:

  - Slim BootstrapCollection projection (TASK-1412): drops `id`,
    `workspace_id`, `created_at`, `updated_at`, `settings`;
    `schema` is now a nested JSON object rather than an
    escaped JSON-encoded string.

  - Slim BootstrapRole projection (TASK-1423): drops `id`,
    `workspace_id`, `tools`, `created_at`, `updated_at`.

  - Convention `slug` dropped (TASK-1413) — agent addresses by ref.

  - Top-level `recent_activity` removed (TASK-1413) — was a
    bit-for-bit duplicate of `dashboard.recent_activity`.

  - BootstrapDashboard wrapper caps five dashboard sub-arrays
    (attention, recent_activity, active_items, active_plans,
    by_role) at 5 entries each, with parallel
    `<name>_overflow_count` fields surfaced when truncation
    fired. TASK-1413 added the first two; TASK-1422 added the
    remaining three. suggested_next deliberately excluded —
    already capped to 3 upstream in buildDashboardResponse.

  - Schema field `label` omitted when label == TitleCase(key)
    (TASK-1424); custom labels preserved.

Compatibility note: most v0.4 changes are subtractive (dropped
fields) or additive (overflow counts), but ONE field had its
JSON type change — collections[].schema went from a
JSON-encoded string ("schema":"{\"fields\":[...]}") to a nested
JSON object ("schema":{"fields":[...]}). This is a breaking
change for any v0.3 consumer that read schema as a string and
JSON.parse()'d it themselves. Agents now read it as a parsed
object directly. Clients that relied on the dropped fields
(UUIDs, timestamps, settings, the duplicate recent_activity,
convention.slug) need to switch to the canonical alternatives
(slugs for addressing; pad collection list / pad role list for
the full models when needed).

Discovery surfaces:

  - result.capabilities.experimental.padToolSurface.version (handshake).
  - pad://_meta/version resource (queryable JSON document).
  - pad_meta.action: tool-surface (full catalog introspection).
  - "0.22" — BUG-2674: `pad_item.action=move` no longer
    destroys an item's system metadata, and now REFUSES a `field`
    setter naming one of those keys.

    BEHAVIOR bump on the v0.9/v0.16/v0.17 grounds — no tool, action
    enum, or param shape changed. Two observable differences:

    A move used to drop implementation_notes / decision_log /
    github_pr / convention outright, because MigrateFields matched
    every key against the destination schema and no schema declares
    those. They now carry, and any field the target schema HAS no
    home for is reported in the move's activity entry rather than
    vanishing. github_pr is the one exception and only across
    WORKSPACES (the copy path), where the repository it names
    belongs to the source project — reported there as
    `referent_not_portable`.

    `field: ["implementation_notes=..."]` on a move or copy now
    answers `malformed_override` instead of writing the key. That
    write was never legitimate: it bypassed the append guard
    (BUG-2627) and, on a cross-workspace copy, could reintroduce the
    github_pr the migration had just dropped. Agents write these
    through `action=note` / `action=decide` and the GitHub link flow.

    Compat posture, stated deliberately: today's callers passing such
    a setter get a 400 where they previously got a silent corrupt
    write. Relying on the old behaviour is relying on a defect, the
    same reading v0.17 took for the fields-blob shadowing.

  - "0.23" — BUG-2627 part 2 + BUG-2675, one bump for two
    changes at the same door. BEHAVIOR bump on the v0.9/v0.16/v0.17/
    v0.22 grounds — no tool, action enum, or param shape changed.

    (1) `pad_item.action=update` REFUSES a `field` setter naming
    implementation_notes, decision_log or convention, where it
    previously wrote it. HTTP answers 400 `validation_error`; MCP
    clients see that as `validation_failed`, which is the code the
    catalog and instructions.md name, since that is the one an agent
    branches on.

    `github_pr` is deliberately NOT refused, and the exception is
    load-bearing rather than a soft edge. The rule being applied is
    "a raw write is refused where a real writer exists"; for the
    other three that writer reaches every surface, and for github_pr
    it does not — `pad github link` needs a local git checkout and
    the `gh` CLI, so it is excluded from remote MCP by name, and
    noRemoteEquivalent points remote agents at
    `item update --field github_pr=...` as the alternative. Refusing
    it would have deleted the only door those agents have and
    answered with a message naming a command they cannot run.

    That door does not actually work: a `field`
    value is stored as a STRING on every surface, so the PR data
    lands double-encoded and no link appears — the BUG-2627 shape one
    key over, filed as BUG-2696. That does not change the exemption
    (refusing would leave remote agents with strictly less), but it
    does change what the catalog and instructions.md may PROMISE, so
    both now say the door is open and broken rather than advertising
    a capability that isn't there. v0.22 closed the same door on move/copy field
    OVERRIDES; this closes it on the ordinary update, which is the
    door agents actually reach for. Server-side in the fields_patch
    gate, so it lands on BOTH transports at once — remote posts
    fields_patch directly, and stdio's CLI (`pad item update
    --field`) lowers into the same key. That was verified at both
    call sites rather than assumed, because a fix that reaches one
    transport is the shape v0.16 shipped and v0.17 had to finish.

    Compat posture, same as v0.22's: today's callers passing such a
    setter get a 400 where they previously got a write that made the
    entries unreadable everywhere AND disabled `action=note` /
    `action=decide` on that item until the row was repaired. Relying
    on the old behaviour is relying on a defect.

    Item CREATE is deliberately NOT covered: its full-`fields` door
    is shared with Pad's own writers (convention activation lowers
    into it), so it needs a different rule, tracked in BUG-2685.

    (2) NEW ERROR CODE `stored_state_unreadable` (BUG-2675) — the
    first addition to the closed ErrorCode set since v0.14's
    update_conflict. Fires when an operation is refused because the
    ITEM'S STORED value cannot be decoded: today, `action=note` /
    `action=decide` against a field whose stored value is not a list
    of entries (the v0.22-era guard from BUG-2627 part 3).

    It replaces `server_error` for exactly that condition, which was
    wrong in both halves — not our fault, and not transient. The
    defining property is RETRY-HOSTILITY: the refusal is fully
    deterministic, so an agent that backs off and retries burns
    round-trips against a state only a repair can clear. Both
    transports emit it: HTTP classifies the sentinel error directly,
    stdio via the `pad-structured-error/v1:` marker the CLI now
    writes for its own local refusal.

    ADDITIVE for consumers that switch on code — an unknown code was
    always possible and the envelope shape is unchanged — but a
    client that pattern-matched `server_error` to detect this
    condition would stop matching. That client was retrying a
    permanent failure.

  - "0.26" — IDEA-2756: `pad_workspace.action=create` is now
    REFUSED with a 403 when the calling OAuth connection's grant has
    `may_create_workspaces=false`. Previously that flag gated only the
    post-creation auto-add, so the create succeeded — and on a
    connection with an EXPLICIT workspace allow-list the agent was
    handed a workspace it could not then see. (Not universal: a
    connection with `all_current_workspaces=true` is not gated per
    slug, so it could see what it made. The consent mismatch is the
    constant across both; the invisibility was only its most visible
    symptom.)

    BEHAVIOR bump, not a shape one — no tool name, action enum, or
    parameter changed. Same grounds as v0.25 (activation destination),
    v0.16 (empty-string clear) and v0.10, which is the closest
    precedent: a server-side gate that starts refusing a call it used
    to permit, with the refusal surfaced as a structured error.

    Unlike v0.10 there is no `allow_draft`-style escape hatch, and
    deliberately so: the gate expresses a decision the USER made on
    the consent screen, so a parameter that let the caller bypass it
    would be the app overriding its own grant. Both remedies are the
    USER's and neither is the app's: re-authorize, or enable the flag
    on the existing connection via PATCH /connected-apps/{id}/flags
    (the console page). The refusal message names both, and
    instructions.md tells the agent not to retry and not to reach for
    the claim flow (there is nothing to claim when nothing was
    created).

    IDEA-2756: the consent checkbox is a permission
    on whether the connected token may CREATE, and has to be true to
    what a user would honestly expect from the option. Applied to
    `POST /workspaces/import` as well as `POST /workspaces` — import
    mints a workspace through store.ImportWorkspace, so it is the
    same permission at a second door — though import has no MCP
    action today and so is invisible from this surface.

  - "0.25" — TASK-2657: `pad_library.activate` resolves its
    DESTINATION collection from the target's declared artifact kind
    (SPEC-5 collection traits) rather than from the literal slugs
    "conventions" / "playbooks".

    BEHAVIOR bump, not a shape one — no tool name, action enum, or
    parameter changed. Same grounds as v0.9 (list return shape) and
    v0.16 (empty-string clear semantics): what the tool DOES changed
    while its signature did not, and a consumer reasoning about where
    an activation lands needs to know.

    Before: activation posted to the literal slug, so a workspace that
    had renamed either collection got a not-found with the collection
    sitting right there (BUG-2702). After: it posts to whichever
    collection declares that artifact kind, falling back to the
    canonical slug ONLY when the lookup SUCCEEDS and finds no
    declaration — the genuine pre-backfill case. A lookup ERROR is now
    surfaced rather than silently falling back, because falling back on
    an error means writing to a slug nothing was confirmed about.

    Also in this change, not itself a surface bump: `pad_item.list`
    against a renamed conventions/playbooks collection still needs the
    current slug — the trait moves the KERNEL behaviors, not the
    addressing of an explicit collection query. instructions.md says so
    now, at the point an agent would otherwise trust the literal.

  - "0.24" — #1066: the pad_item `fields` OBJECT is now a
    real write form, and undeclared input keys fail loudly. Two
    halves, one contract change:

    (1) `fields` alias. Since the BUG-991 normalization, reads return
    `fields` as a native object, so writing back the structure you
    just read was the obvious call — and it was a silent no-op: not a
    declared param, nothing set additionalProperties, so the object
    was accepted, never mapped by BuildCLIArgs, and dropped while the
    PATCH still ran (success + bumped updated_at + unchanged value).
    create/update now fold `fields` into the same path as `field` /
    the dedicated params (catalog_item_fields.go). The same key with
    CONFLICTING values in two places is REFUSED with a structured
    error — refuse-on-ambiguity, same disposition as clear_parent /
    clear_assigned_user; equal duplicates collapse to one write.
    Non-writer actions refuse a `fields` param loudly rather than
    letting the now-declared key be dropped at dispatch.

    (2) Strict input validation. The fan-out handler now rejects any
    top-level key outside the tool's declared schema (action,
    workspace, declared params, and a small documented compat list —
    pad_item's v0.16 assigned_user_id / agent_role_id clear form)
    with a structured validation_failed naming the offending keys.
    This turns every future undeclared-param variant of this bug into
    a loud error instead of a silent no-op, across ALL catalog tools.

    Bump rationale: (1) is additive (new param), but (2) changes the
    contract for inputs that previously "succeeded" — any consumer
    relying on an undeclared key being ignored now gets an error.
    That reliance was indistinguishable from a bug in the caller
    (the key never did anything), so the break is the fix. Single
    bump covers both halves; they are one contract change.

    0.27 — BUG-2850. Field values are TYPED SERVER-SIDE, the `fields`
    object reaches the remote door with its JSON types intact, and
    the fields/field merge refuses several ambiguities it used to
    resolve silently.

    (1) Coercion. A string arriving for a declared number/json field
    is coerced against the collection schema before validation, at
    all eight Validate* call sites. The remote /mcp transport builds
    its field map in ingestFieldKVP, so EVERY value reached the
    server as a string and a declared number or json field was
    unwritable from that transport — a 400 on a correct value in the
    wrong clothes. Uncoercible values are still refused with the
    validator's existing message.

    (2) The `fields` OBJECT carries native types. The catalog no
    longer stringifies it; the HTTP mappers apply it last so the
    types survive. The key=value doors (CLI --field, stdio MCP via
    the CLI, remote field:[…]) are string-by-construction and
    unchanged — the fidelity is available wherever the encoding
    carries it, not everywhere.

    (3) Undeclared keys are NAMED. Item create/update responses may
    carry `warnings.undeclared_fields`; the CLI prints the same list
    to stderr, never stdout. Additive and omitempty, so a clean
    write is byte-identical to before. Keys are ACCEPTED, not
    refused: a census of 1012 items found 14 undeclared keys across
    168 live values (priority alone at 127), so refusing would have
    broken read-modify-write on items nobody had edited wrongly.

    (4) ONE conflict check over a canonical view of every source.
    The `fields` object, the `field:[]` entries, the promoted named
    params and the v0.16 compat IDs are resolved to a canonical key
    and adjudicated once. What this REFUSES that 0.26 permitted:

  - two names for one target in a single call — parent/plan,
    assign/assigned_user_id, role/agent_role_id — refused even
    when the values match, because the names address one thing
    through different vocabularies (a slug and a UUID are not
    comparable), and the doors resolved them differently;

  - the same key supplied through the `fields` object and
    another source with DIFFERING values (equal ones collapse to
    one write);

  - a non-string `assign` / `role`, which one door silently
    dropped and the other rejected;

  - an empty hierarchy value inside `fields`, which promoted
    onto a param both doors read as "not supplied" and so
    reported success having detached nothing. Use clear_parent.

    NOT refused, deliberately — but NARROWER than it first reads. A
    SCHEMA-DECLARED param colliding with a `field:[]` entry under the
    same name, with no `fields` object, still resolves: the CLI has a
    real flag for such a param, so stdio receives BOTH forms and its
    overlay order resolves them exactly as the HTTP mapper does. It
    is visibly a duplicate, so last-write-wins is a resolution the
    caller can predict. Pinned per door so they cannot drift apart.

    The v0.16 compat IDs are NOT exempt, and being undeclared is
    precisely why. BuildCLIArgs emits the CLI's real flags and there
    is none behind `assigned_user_id`, so the top-level value is
    DROPPED: stdio sees only the field entry while HTTP reads the
    param. Two different people assigned from one call, with no
    `fields` object anywhere. Last-write-wins cannot be the answer
    when the doors do not receive the same writes, so that pair
    refuses.

    Bump rationale: (1)-(3) are additive or fix outright breakage,
    but (4) refuses calls 0.26 accepted. Same grounds as 0.26, 0.25,
    0.16, 0.10 and 0.9 — no tool name, action enum or parameter
    shape changed, and the behaviour did. Every refusal added here
    replaced a call that SUCCEEDED while doing something other than
    what it said, so the break is the fix in each case.

    0.28 — IDEA-2641 / GitHub #1010. Two ADDITIVE actions on
    `pad_item`: `remind` arms a one-shot reminder at an RFC3339
    instant (`remind_at`), and `ack-reminder` acknowledges a fired
    one by id (`reminder_id`). Two new params, both optional, both
    ignored by every other action. Purely additive — no existing
    name, enum or shape moved, and a 0.27 consumer that enumerates
    neither action is unaffected. Same disposition as v0.13, v0.11
    and v0.8, which likewise wired existing CLI verbs onto the
    catalog.

    WHY AN AGENT NEEDS THIS AT ALL, since agents already RECEIVE
    reminders without it: the poll surface is `pad_project.action:
    next` / `ready`, which were already exposed, so a reminder was
    already reaching agents. What was missing is the other half —
    deferring a piece of work is exactly the moment an agent knows
    when it wants to be asked again, and it had no way to say so.

    `remind_at` REFUSES a bare date rather than reading it as
    midnight. That is a refusal at the edge of a brand-new param, so
    it breaks nothing, but it is stated here because the `date`
    schema type accepts `YYYY-MM-DD` and a caller will reasonably
    try it: a bare date names a 24-hour span, and choosing an hour
    inside it would be the server firing at a time nobody picked.

    Re-arm and disarm are deliberately CLI-ONLY for now. Both address
    a reminder by an id the agent would have to list first, and no
    listing action exists on this surface — a door with no handle.
    Adding them later is additive.

    0.30 — BUG-2870. One `--field key=value` entry means ONE thing
    at every door. Six sites parsed that entry independently — `item
    create`, `item list`, `item update`, `item move` and `item copy`
    in cmd/pad, plus ingestFieldKVP here — in four spellings, and
    they disagreed: the CLI sites used both halves verbatim, so
    `field:[" effort=l"]` stored an undeclared field literally named
    " effort" and left the declared `effort` untouched, while this
    door used to TrimSpace both halves and write `effort`. Same call, two
    stored keys, decided by nothing but the transport. All six now
    call items.SplitFieldEntry.

    Two rules, deliberately asymmetric. A padded KEY is REFUSED at
    every door rather than trimmed at one: trimming silently
    retargets the write to a different field than the caller typed,
    and a workspace with a field key that genuinely contains a space
    would have its data quietly moved. A VALUE is carried VERBATIM
    at every door: trimming reinterprets a caller's bytes, and on a
    text field the padding is content. A padded value against a
    typed field is refused one layer down by validation, naming the
    field — the same answer at both doors, since 0.27 types declared
    fields server-side.

    The catalog's conflict pass is re-grounded on the same change,
    because its rules were derived from this door's trimming: the
    0.27-era "COMPARED TRIMMED, EMITTED RAW" comparison now compares
    RAW (raw is what both doors write), a padded entry is refused in
    the pass rather than skipped, and parseFieldArray's refusal is
    propagated rather than swallowed — reshapeItemFields returns
    early with no `fields` object, so on the no-`fields` path that
    refusal had no second owner. Canonicalization and the
    re-emission path are gone with it: nothing rewrites a caller's
    key any more, it is refused.

    Bump rationale: a BEHAVIOR bump on the 0.29 / 0.27 / 0.26 / 0.16
    / 0.10 / 0.9 grounds. No tool name, action enum or parameter
    shape changed. EVERY door refuses a padded key now, and each was
    accepting it differently: /mcp trimmed it and wrote the declared
    field, the CLI stored a ghost field beside it. So both refuse
    something they used to accept — the phrase "only /mcp changes"
    was in an earlier draft of this entry and is wrong. What is /mcp-ONLY is
    the value half: it used to trim a
    padded VALUE and type the result, and now carries it through to
    the same validation the CLI has always applied.

    A caller writing canonical entries sees no difference at either
    door. A second, separately noticeable fix rides along:
    detectFieldConflicts swallowed parseFieldArray's refusal as "the
    caller owns this error surface", which held only while the sole
    possible error was a shape error — reshapeItemFields returns
    early with no `fields` object, so on the no-`fields` path four
    existing refusals were landing as successes.

    No escape hatch, for 0.29's reason — there is no legitimate call
    this refuses, only calls whose two readings a door used to
    choose between silently.

    0.29 — PLAN-2857 U1 / TASK-2878. A `relation` field value must
    now NAME A LIVE ITEM in the collection that field declares.
    `internal/items` has only ever checked the SHAPE of a relation
    ("must be a string"), because deciding whether a string names an
    item is a database question and that package is DB-free; so any
    string at all was accepted and stored, and the client then had
    no honest way to render it.

    What this REFUSES that 0.28 permitted, on every write door
    `pad_item` reaches — create, update (fields), update
    (fields_patch), bulk update, and a `field:`/`fields:` override
    on move or copy. (a) A value naming nothing in the workspace
    (`not_found`). (b) A value naming a live item in the WRONG
    collection, which is the case a workspace-wide lookup silently
    accepted. (c) A value in a field whose schema declares no target
    collection at all (`target_missing`), surfaced rather than
    treated as permission to store anything. (d) A SLUG — a
    deliberate divergence from `ResolveItem`, which tries UUID, then
    ref, then slug: a slug is neither an ID nor stable, and free
    text like "red" resolving to whatever is slugged `red` today is
    exactly the corruption this closes.

    Ordinary `validation_error`, no new error code and no new
    details key — the stdio transport classifies by matching CLI
    stderr prose, so a structured field it cannot see would help
    nobody there, and a new error shape is a contract change for
    every client.

    What this DROPS that 0.27 carried, on the migrate doors: a
    CARRIED relation value — one already on the item, asserted by
    nobody — is never refused, because refusing would make every
    legacy item un-updatable, un-movable and un-copyable. Within a
    workspace it resolves and SURVIVES; across a workspace boundary
    it is dropped without a lookup, since a source-workspace id
    cannot mean anything in the destination, and reported through
    the same `warnings.dropped_fields` channel BUG-2674 established.
    `pad_item.action=copy` therefore returns a `dropped_fields`
    entry where 0.28 silently landed a dangling reference.

    Item write responses may additionally carry
    `warnings.dropped_fields`, naming schema-declared keys the write
    DISCARDED. At 0.29 that was one case: a relation field whose
    schema DEFAULT is not a reference at all, reaching the blob
    because `ValidateFields` assigned a default and skipped its own
    type check. 0.35 generalised the cause and the case — see that
    entry — so this key can now name a field of any type. Dropped
    rather than refused because nobody in the request typed it, and
    refusing would make every write into that collection fail on a
    schema defect its author must fix elsewhere. Additive and
    omitempty, exactly like 0.27's `undeclared_fields`, so a clean
    write is byte-identical.

    Bump rationale: a BEHAVIOR bump on the 0.27 / 0.26 / 0.16 / 0.10
    / 0.9 grounds — NOT on 0.28's, which was purely additive. No tool name, action enum or parameter shape
    changed. A caller that was writing a resolvable value sees no
    difference; one that was writing an unresolvable value was
    storing something no surface could render, so the break is the
    fix. No escape hatch, deliberately: unlike 0.10's `allow_draft`
    there is no legitimate call this refuses — the carried-value
    case, which is the one with a real claim to leniency, is
    already exempt by provenance rather than by a flag.

    0.31 — PLAN-2857 U6 / TASK-2996. A `relation` field value may now
    be an EXACT TITLE, scoped to the collection that field declares,
    alongside the UUID and ref U1 accepted; reads carry a new
    `relation_targets` member hydrating each stored id to
    {id, ref, title}; and `pad_collection.create`'s `fields` DSL takes
    the target collection slug as a relation's third part.

    A BEHAVIOR bump on the v0.30/v0.29 grounds — no tool name, action
    enum or param shape changed. Two of the three parts are purely
    additive: a title is a THIRD accepted spelling, so nothing a 0.30
    consumer sends stops working, and `relation_targets` is additive
    and omitempty. The bump is owed by the DSL: `fields="owner:relation"`
    used to be ACCEPTED and is now REFUSED.

    That refusal is the fix, not a regression. The old parser put the
    third part into Options for every type, so a relation declared
    through the DSL got Options=["colors"] and NO target collection —
    and every subsequent write to that field was refused with
    `target_missing`. The DSL was building a field that could never
    accept a value, and a caller relying on that was relying on a
    field that did not work. Same disposition as v0.24's strict-input
    half: the reliance was indistinguishable from a caller bug, so the
    break is the fix.

    Title resolution is COLLECTION-SCOPED, and that is the whole
    point rather than an implementation detail. A title unique only
    workspace-wide REFUSES, naming the collection searched; resolving
    it workspace-wide would let free text land on whatever happens to
    carry that title today. Two or more matches inside the declared
    collection get a new `ambiguous` reason rather than `not_found`,
    which would state the opposite of what happened. The ladder is
    UUID, then ref, then title, so an item literally TITLED "COLO-3"
    is unreachable by title while the ref COLO-3 resolves — deliberate,
    since refs are canonical and the ambiguity is the title's doing.

    An id-only `relation_targets` entry means the target is gone OR
    the caller may not see it, and consumers must not render it as
    either: the two are made indistinguishable on purpose, and the
    write side collapses `wrong_collection` to `not_found` for the
    same reason.

  - POST-0.30, NO BUMP — BUG-2995. A successful content write through
    the designated applier used to answer with the item's PREVIOUS
    content: on that path the markdown goes to a live browser tab's
    Y.Doc and the row write runs with Content nil, so the response,
    built from that row, described the item as it stood before the
    request. It now carries the content as SENT, plus an additive
    omitempty `warnings.content_outcome: "applied_pending_flush"`
    naming where the content actually is.

    Deliberately NOT a bump, and the line is worth stating because
    0.9 looks like a counter-example. 0.9 bumped because list rows
    LOST fields a consumer was reading — `content` replaced by a
    preview, UUID plumbing dropped. Here nothing is removed and
    nothing changes type; what changed is the VALUE of one field on
    one path, and that is worth stating plainly rather than filing
    under "additive": a caller does observe different bytes than it
    did before.

    The claim is that no DOCUMENTED OR SUPPORTED reliance breaks, not
    that no reliance can possibly exist. A consumer could in
    principle have detected the applier path by noticing that the
    response echoed something other than what it sent, and that
    detection stops working. But it was never documented, the same
    mismatch was equally produced by a genuinely lost write, and
    `warnings.content_outcome` now answers the question that hack was
    approximating — so the supported replacement ships in the same
    change. Against that: every consumer taking the response at face
    value was being told its write was lost. That balance is the
    BUG-2304 disposition (a wrong answer corrected, no names/enums/
    shapes changed, hence no bump) rather than 0.9's.

    What a consumer SHOULD change is reading, not parsing: during
    the window a `get` (or `list` with full=true) still answers from
    the row and returns the previous content, so the warning is the
    signal to re-read later rather than to re-send. Whether the row
    is ever updated is not established — the flush belongs to a
    browser tab and BUG-3000 carries the open half — so no surface
    here states a duration.

    0.56 — BUG-3244. ADDITIVE bump: `content_state` gains a second value,
    `superseded_set_aside`, which no write produces. It reaches this
    surface everywhere the POST-0.33 entry below says `content_state`
    does: `pad_item` get, `pad_item` list with full=true, `pad_playbook`
    run, and the line above the body in the
    `pad://workspace/{ws}/items/{ref}` resource. It means an editor
    schema-version rebuild SET ASIDE edits that items.content never
    received: they are kept, but no tab can restore them, so the
    `applied_pending_flush` advice (open the item, re-read later) is
    wrong for it and the resource line says so. It wins when both would
    apply. A consumer that treats any `content_state` as "the body is
    stale" stays correct; one that branches on the word must add a case.
    The same value makes every content write refuse, token or not, with
    the existing `content_pending_flush` code plus an additive
    `details.set_aside_rows`; the structured hint branches on it (it
    names `pad item set-aside` and `overwrite_pending_edits`, never
    opening the item). `overwrite_pending_edits` still lifts it,
    discarding the rows, and they are counted in
    `warnings.pruned_pending_edits`. Reading or discarding the rows
    alone (GET/DELETE collab-set-aside, `pad item set-aside`) is NOT on
    this catalog. No name, enum or param shape changed; the bump is
    owed because an agent that learned the one-word vocabulary now
    meets a word it does not know, whose remedy differs.

    0.55 — BUG-2659. BEHAVIOR bump, on the v0.36 / v0.40 grounds: the same
    `pad_item.action=search` call can now answer from a DIFFERENT
    collection. Its `collection` param reaches /search exactly as sent,
    and /search resolves it the way the item routes resolve a collection:
    exact slug first, then the singular/alias fallback, an archived
    collection still claiming its name, once per workspace in scope. The
    remote mapper used to normalise it to the canonical plural first, so
    in a workspace holding BOTH `task` and `tasks`, `collection: "task"`
    answered from `tasks`; it now answers from `task`. In every other
    workspace the result is unchanged, because the shorthand still
    resolves, now server-side. An unscoped search resolves per workspace,
    so one call can read `task` in one workspace and `tasks` in another.
    Local stdio reaches the same behaviour through the CLI, which sends
    the name as typed only to a server advertising
    `search_collection_resolution` in GET /server/capabilities, and
    otherwise normalises exactly as before. No name, enum or param shape
    changed.

    0.54 — BUG-3217. A `fields` number is decoded from the raw request
    bytes with its literal kept, on BOTH transports: mcp-go fills the
    tool arguments with a plain json.Unmarshal, so 9007199254740993 used
    to arrive as 9007199254740992 and 1.10 as 1.1. Remote /mcp stored the
    rounded value; local stdio stringified the rounded float64 into its
    `--field` entry, so it was affected too (the filing believed it was
    not). Only `fields` is re-read; every other numeric param is unchanged.
    The BUMP is owed by one NEW REFUSAL (BUG-3217):
    on `pad_item.action=create` / `update`, a `fields` number beside a
    `field: ["n=…"]` entry for the same
    key is compared by exact numeric value, so two numbers that differ
    only above 2^53 — which rounded to one float64 and were silently
    collapsed into ONE rounded write — are now refused with
    `validation_failed`, message "pad_item.<action>: fields.n conflicts
    with the field array entry "n=…" (… vs …) — pass one of them, or the
    same value in both", hint "Check the input shape against the tool's
    schema." A matching pair still succeeds as one write however it is
    spelled: 3.0 beside n=3, and 1.10 beside n=1.1, collapse as they did.

    0.53 — BUG-2819. ADDITIVE: every attachment row returned by
    `pad_attachment.action=list` gains `filename_source` (caller |
    normalised | substituted | derived | unknown), on BOTH transports —
    remote /mcp passes the list handler's JSON through, and local stdio's
    `pad attachment list --format json` carries each row as raw JSON. The
    key is ALWAYS PRESENT (not omitempty): `unknown` is itself the answer
    for a legacy row, so its absence would say nothing. The
    stored filename alone cannot say whether the caller sent it or the
    server substituted it — a file can really be named "upload.bin" — and
    this is the field that can. Rows written before it read `unknown`,
    never `caller`; a bundle import stores the bundle's claim when the
    name arrives unchanged. Nothing moved, retyped or disappeared, so a
    consumer that ignores the key is unaffected: the 0.28 / 0.13
    disposition (BUG-2819: bump if and only if the
    field reaches a response, which it does). `pad_attachment.action=show`
    synthesises its shape from HEAD headers and does NOT carry it. The
    sibling `mcp_audit_log.tool_name_source` reaches no catalog action
    (the catalog's `audit-log` is the workspace activity log), so it owes
    nothing here.

    0.52 — BUG-2367 item 4. `pad_item.action=move` (and bulk move, the
    cross-workspace copy and its preflight) REFUSES a move that would
    change the item between open, done and abandoned unless the caller
    names the destination done field. It used to carry whichever value
    survived migration, or inject the destination default, so a closed
    task moved into ideas silently reopened as `new`, and an abandoned
    item could land counted as shipped. Only the STATE is compared: two
    different values that both mean done carry without asking. Move
    answers 400 `state_change_requires_value` with details {field,
    options, from, to} and a message naming both; bulk move puts the same
    in a `failed[]` row; the copy answers 400 validation_error with the
    same sentence; the preflight asks through a needs_value row with
    reason `state_change`, which the web dialog's picker already renders.
    A destination with no done select field has no state to change and is
    exempt. BEHAVIOR bump on the 0.43 / 0.29 grounds.

    0.51 — BUG-2367. `pad_item.action=move` (and the copy and bulk-move
    doors behind the same field pipeline) stops carrying a value into a
    field the destination schema marks COMPUTED, and stops carrying a
    value that collides on a destination `unique_scope` field. Before it,
    a unique collision answered 500 on single move for invocation_slug
    (the only indexed one), leaked the SQL error text through bulk move,
    and stored a duplicate on any unindexed unique field. The rule is
    provenance, as TASK-2878 made it for relation referents: a CARRIED
    value that collides is DROPPED and reported, and a supplied override
    or an injected default that collides is REFUSED with 409 conflict. A
    required field emptied by the drop is refused as required, the
    existing needs_value route. Reporting is additive and omitempty: the
    move response gains `warnings.not_unique` [{key, value, holder?,
    message}] (its keys also sit in the copy's `dropped_fields`), bulk
    `updated[]` rows and the copy's `warnings` carry the same list, and the
    copy preflight gains the drop reasons `target_computed` and
    `not_unique` plus a `detail` sentence on the dropped row. `holder` (the
    ref of the item holding the value) is present only when the caller may
    see that item, so the drop is not an existence oracle. Local stdio
    `item move` prints `  dropped: <message>` lines on stdout after its
    success line. BEHAVIOR bump on the 0.43 / 0.29 grounds: a
    move or copy stores something different from what it stored before.

    0.50 — BUG-3014. A `relation_targets` entry gains an ADDITIVE,
    omitempty `stored_as_text: true` when the stored value is not
    UUID-shaped: a title a bundle import carried verbatim, or legacy free
    text. Such a value was never an id, and it used to hydrate as a plain
    id-only entry, which reads as "the target is gone or not visible" (a
    claim about a target when there was none). An id-only entry WITHOUT
    the flag keeps exactly that meaning, and a UUID-shaped value, resolved
    or not, marshals byte-identically to 0.49. The predicate is syntactic
    and decided from the stored bytes alone, never from a lookup, so the
    flag discloses nothing about any item. It is deliberately
    not coupled to the resolver's UUID/ref/title ladder, whose evolution
    would otherwise change the flag's meaning without a bump. The CLI
    renders such a value as `"<text>" (text, not a reference)`, and the web
    chip says the same. ADDITIVE bump (the 0.28 / 0.13 disposition).

    0.49 — BUG-2410. `pad_project.action=report` with NO `collections`
    param now leaves out SYSTEM collections (Collection.IsSystem: today
    Conventions and Playbooks), so they stop counting in created, WIP and
    status totals. A call that NAMES one (`collections: "conventions"`) still
    includes it. BEHAVIOR bump on the 0.40 / 0.42 grounds: no
    tool name, action enum or param shape changed, but a default call's
    content changed for every caller. The rule is the store's
    (resolveReportCollections), so the web Insights page, the print report,
    `pad project report` and both MCP transports change together. Keyed on
    the flag, never on slugs, so a future system collection follows it.

    0.48 — BUG-3163. `pad_item.action=create` REFUSES a `field` (or
    `fields` object) entry naming any reserved metadata key —
    implementation_notes, decision_log, github_pr, convention — on every
    transport, with 400 validation_error; nothing is created. It was the
    last door that stored one: a `field` value is typed by schema lookup,
    these keys are in no schema, so it landed as a string no extractor
    reads, and for notes/decisions it also made note/decide refuse on the
    item until the row was repaired. The remedy is to create the item and
    then use note / decide on it; convention metadata comes from library
    activation. BEHAVIOR bump on the 0.47 grounds: a write door refuses a
    call it used to accept, and nothing that worked is lost.

    Library activation, the one system writer that used the create door,
    moves to a new ADDITIVE, typed item-create member, `convention` (the
    ItemConventionMetadata object; an empty one is refused), on every
    surface: CLI, remote library activate, and the web library and
    Conventions pages. It is NOT on this catalog; activation is
    `pad_library.activate`, whose shape is unchanged. The CLI verifies from
    the stored fields that the metadata landed, because a server older than
    it ignores the member and answers 201.

    Not reachable from this catalog, recorded because it is the same door
    family: a FULL `fields` blob on the item-update HTTP endpoint may now
    only CARRY stored reserved metadata unchanged. A differing value, or an
    omitted stored key (which would delete it), is refused with 400, checked
    against the row under the write lock. `pad_item.update` lowers every
    field write into fields_patch and never sends a full blob.

    0.47 — BUG-2696. `pad_item.action=update` REFUSES a `field` (or
    `fields` object, or fields_patch) entry naming `github_pr`, on every
    transport, with 400 validation_error naming `pad github link` /
    `unlink` — the same refusal the other three reserved keys have had since
    0.23. `github_pr` was exempt then as remote MCP's only writer; that door
    never worked (a field value is stored as a string, so the PR landed
    double-encoded, no link rendered, and `=null` stored the string "null").
    BEHAVIOR bump on the 0.46 / 0.44 grounds: a write door refuses a call it
    used to accept. Nothing that worked is lost: no remote agent could link a
    PR before, and the noRemoteEquivalent hint already said so.

    The writer is a new, ADDITIVE, typed item-update member, `github_pr`
    (a PR object: number > 0 and an absolute http(s) url required) plus
    `clear_github_pr`, which `pad github link` / `unlink` / `project
    reconcile` use. It is NOT on this catalog: a structured remote PR-link
    action is deferred to the MCP catalog-trim decision. What it buys is
    VALIDITY, not sender identity: any HTTP caller may send it, but only a
    well-formed PR object gets in. The CLI verifies from the response that
    the link landed, because a server older than it ignores the member and
    answers 200. Item CREATE, which still accepts hand-written reserved keys,
    is BUG-3163 (0.48).

    0.46 — BUG-3156. `pad_item.action=bulk-update` over LOCAL STDIO and
    REMOTE /mcp now REFUSES, per item, a status or priority change on an
    item whose collection does not declare that field, and writes nothing
    for that item; the rest of the call still applies. That is the answer
    WebMCP has given since 0.44, so the three transports now AGREE on
    whether the write happens. The row reports it in each transport's own
    vocabulary, unchanged in shape: stdio's `failed[]` row carries code
    `validation_error`, remote's `results[]` row carries code
    `validation_failed` with the server's message in `hint`. BEHAVIOR bump
    on the 0.44 / 0.43 grounds: no tool name, action enum or param shape
    changed, but a write that used to be accepted with a warning is now
    refused.

    The mechanism is a new, general, ADDITIVE request member on item
    update, `refuse_undeclared_fields: true` (public API, documented in
    CLAUDE.md): with it, the PATCH refuses with 400 validation_error
    exactly the keys `warnings.undeclared_fields` would otherwise have
    named. Both bulk-update transports set it, because status and priority
    are the operation's keys rather than ones the caller typed (the
    BUG-3154 line). `pad_item.update` does NOT set it and still
    accepts-and-warns (0.27). SKEW, stated: a server that predates the
    member ignores it, which is exactly the old accept-and-warn, so a newer
    client against an older server behaves as 0.45 did.

    Separately, and without a bump, #1462 (the same bug's part a) stopped
    remote bulk-update PATCHing the whole fields blob, which reverted
    concurrent writes to other fields (BUG-3049's defect on the transport
    that fix missed).

    0.45 — BUG-2829. The error CODE a caller receives for an HTTP 413, on
    BOTH transports: `too_large` (details.reason carrying the server's own
    code) where it used to be `server_error`. BEHAVIOR bump on the 0.42
    grounds; no name, enum or param shape changed. Three producers are
    reachable from the catalog, all deliberate caps: a title rename's
    wiki-link cascade (`rename_cascade_too_large`, pad_item.update), an
    oversized outbox event row (`event_payload_too_large`, any mutating
    action), and an oversized artifact (`too_large`, pad_item.import). The
    old code read as transient and invited a retry that fails identically;
    the new one says shrink or split. Not `validation_failed`, because no
    input value is wrong. REMOTE: classifyHTTPStatusKind maps 413 directly.
    STDIO: the CLI root writes a structured marker for any 413
    (cli.WriteTooLargeError), and `too_large` joins
    allowedStructuredErrorCodes. Every other unmapped 4xx still falls to
    `server_error`; the enumeration on BUG-2829's trail found none of them
    reachable from a catalog action. 0.44 is BUG-3154's (#1450).

    0.44 — BUG-3154. `pad_item.action=bulk-update` over the WebMCP
    browser transport now REFUSES, per item, a status or priority change
    on an item whose collection does not declare that field. The item is
    listed in the bulk response's `failed` array with code
    `validation_error` and a message naming the collection and the field,
    and nothing is written; the other items in the call still apply. The
    door is `POST /workspaces/{ws}/items/bulk` (`set-priority`, and `move`
    with a `status`, with or without a `collection`; for a collection move
    the TARGET's schema decides). Its request carries an operation and a
    value, and the SERVER picks the field key. It used to store the value
    as an orphan field no schema renders while reporting the item as
    updated. BEHAVIOR bump on
    the 0.43 / 0.40 / 0.29 grounds: no tool name, action enum or param
    shape changed, but a write door refuses a call it used to accept.

    THE TRANSPORTS DISAGREE after this, and it is stated rather than
    implied. Local stdio (`pad item bulk-update`) and remote /mcp
    (dispatchItemBulkUpdate) never reach the bulk endpoint. They issue a
    per-item PATCH, which is the single-item update door and ACCEPTS an
    undeclared key, naming it in `warnings.undeclared_fields` (0.27 /
    BUG-2850). So the same catalog call is refused per item on WebMCP and
    stored with a warning on the other two. The line between them is the
    one this entry draws, server-chosen key versus caller-typed key, and
    it is a property of the two HTTP doors, not of the catalog call. On
    every transport the catalog caller supplies the same `status` or
    `priority` param; only the door the transport happens to reach differs. Whether stdio and remote should call
    the bulk endpoint is tracked separately; it is not converged here.
    (CONVERGED in 0.46, BUG-3156, without moving them onto the bulk
    endpoint: they refuse through the single-item door's new
    `refuse_undeclared_fields` member.)

    0.43 — BUG-2379. `pad_item.action=move` REFUSES a field override
    naming a field the DESTINATION collection's schema does not declare,
    with 400 `malformed_override` — the same check (UndeclaredOverrideKeys,
    against the same stripped schema), code and message the cross-workspace
    copy has always used. BEHAVIOR bump on the 0.40 / 0.36 / 0.29 grounds:
    no tool name, action enum or param shape changed, but a write door
    refuses a call it used to accept. It used to merge the key into the
    moved item as an orphan field no schema renders, so the two sibling
    endpoints disagreed about one request field.

    Refused although create and update ACCEPT undeclared keys and name them
    in `warnings.undeclared_fields` (0.27 / BUG-2850). That acceptance
    exists because callers round-trip the whole fields blob; an override is
    never round-tripped state but a fresh assertion about the destination
    schema, which is the copy's reasoning. Orphans already stored on the
    moved item are carried by the migration, not by the override map, and
    are unaffected. No escape hatch, for 0.29's reason.

    0.42 — BUG-3142 + BUG-3147, one entry for one contract change: the
    error CODE a LOCAL STDIO caller receives for two families of failure,
    both of which used to arrive as `server_error` — a code that reads as
    transient, so an agent retried a deterministic refusal forever. BEHAVIOR
    bump on the 0.35 / 0.30 grounds: no tool name, action enum or param
    shape changed, and the remote transport is unaffected by either half.

    BUG-3142. BuildCLIArgs emitted positionals FIRST with no `--`, so cobra
    parsed any free-text value starting with `-` as a flag and refused the
    call before the command ran (`item search "-ship it"`: "unknown
    shorthand flag"). Every flag is now emitted first — root flags,
    --workspace and --format included, which must stay ahead of the
    terminator — then `--`, then the positionals. Calls that failed now
    succeed; the 12 free-text positionals on the stdio surface are listed
    on BUG-3142's trail. Separately, cobra's and pflag's argv refusals
    (unknown flag, flag needs an argument, arg-count, required flag, unknown
    command) now classify as `validation_failed`, and keep their message:
    the usage strip used to truncate at "Usage:", which the root's
    flag-error hook prints BEFORE the "Error:" line, so the message was
    deleted and the envelope carried an empty hint.

    BUG-3147. A 429 on any command now reaches a stdio caller as
    `rate_limited` — the code the remote transport already sent — through
    the structured marker line the CLI writes at its root, carrying the
    server's Retry-After as `details.retry_after_seconds` when present. The
    remote envelope has no such detail: its dispatcher sees the body and
    not the headers, so the two transports agree on the code and stdio
    carries one additive detail more.

    0.41 — PLAN-3114 unit 5 / TASK-3120. Adds a `match` action to
    `pad_playbook`: given free text, asks the workspace's configured
    typed-decision provider which of the workspace's ACTIVE playbooks (if
    any) it best matches — a Choice question over their
    ref/title/summary/trigger/invocation_slug, plus a reserved "none"
    option so text that asks for none of them gets an honest answer
    instead of a forced pick (and, for free, keeps a workspace with
    exactly one active playbook askable — Choice needs >= 2 options).
    Returns the choice, confidence, the provider's per-option
    probabilities exactly as received, the model, and each considered
    playbook's ref/title/invocation_slug. New optional param: `text`.
    Pure ADDITIVE bump, same disposition as 0.13/0.28/0.11 — nothing
    existing moved, and a consumer that never sends `action: match` is
    unaffected. No provider configured -> 404
    `decision_provider_unavailable` (callers fall back to slug/trigger
    routing); a provider error, OR an answer naming an option it was
    never offered, -> 502 `decision_provider_error` — kept distinct from
    the 404 case so a caller can tell "not configured, use the fallback"
    from "configured but failing, maybe retry". Read-only and
    side-effect-free: no job is enqueued, nothing is stored.

    0.40 is BUG-3028's (below) — landed on main while this unit was in
    flight; 0.41 takes the next number rather than contest it.

    0.40 — BUG-3028. BEHAVIOR bump on the 0.35 / 0.36 grounds: a write
    door refuses a value it used to accept. A scalar `relation` field had
    three stored spellings of "no target" — the key absent, `""`, and
    whitespace-only — and `required` was enforced only against the first,
    so a required relation holding `""` validated. The canonical form is now
    the one multi_relation already uses (0.33): the key ABSENT. A blank a
    write SETS — on create, in `fields_patch`, as a changed value in a full
    `fields`, or as a move/copy override — is normalised to absent BEFORE
    validation, so a required one is refused as required, the same answer
    deleting it already got. A legacy blank a write merely CARRIES (a patch
    that does not touch it, a full-`fields` read-modify-write sending it back
    unchanged, a move, a copy, an artifact import) is normalised to absent
    AFTER validation and never refused, by the provenance rule 0.29 set for
    carried relation values. `pad_item.list` with an EMPTY filter value on a
    scalar relation key of the listed collection (`owner=`) now matches all
    three spellings, where it matched only `""`. No param or shape changed;
    no escape hatch, for 0.29's reason.

    0.39 — BUG-3133. BEHAVIOR bump on the 0.35 / 0.36 grounds: a
    write door now refuses a call it used to accept. `pad_item.update`
    that sets content AND carries expected_seq or expected_updated_at
    is refused with 409 `content_pending_flush` (details: ref,
    pending_rows) while the item's op-log holds content-bearing rows
    above its flush watermark — edits a browser tab has not saved
    back, which the token cannot see because they are not in the row
    it guards. Before this the write was accepted: through the
    designated applier it replaced the tab's document, and with no tab
    open the direct path's prune DELETED those edits, which existed
    nowhere else. A new optional boolean `overwrite_pending_edits`
    (additive, same bump) lifts the refusal; it is the only way out
    without a browser, which is why it exists on this surface at all.
    `content_pending_flush` is its own code, not update_conflict:
    re-reading returns the same row and seq, so a read-and-retry loop
    would never end. Unchanged: a write with no token, a write with no
    content, and any write to an item with nothing pending. The first
    of those now carries `warnings.pruned_pending_edits` (additive,
    omitempty) naming how many pending rows a direct write deleted.
    No escape hatch beyond the param, for 0.29's reason.

    0.38 — PR #1238 (b4rk13) / GitHub #1221, execution lease. Two
    ADDITIVE actions on `pad_item`: `claim` takes an atomic lease on
    an item (`holder`, `ttl`; 409 `lease_held` with the holder and
    expiry in `details` when another live holder has it; a re-claim
    by the live holder extends the expiry), and `release` drops it
    (idempotent). Two new params, both optional, both ignored by
    every other action. Purely additive — same disposition as 0.28,
    which wired `remind` / `ack-reminder` the same way, and a 0.37
    consumer that enumerates neither action is unaffected.

    Stated because the PR thread first concluded NO bump was owed under DR-7:
    DR-7 (tool_surface.go) is about a consumer tolerating an unknown
    KEY in the serialized surface, not about the action enum. Adding
    an action is the contract change that owns the bump — the entry
    below (post-0.37) says exactly that, and 0.28 is the precedent.
    The PR merged at 0.37; this bump follows it as its own commit so
    the contributor's work lands as written.

    Also on this line: `ttl` shorter than one second is REFUSED at
    the mapper. `int(d.Seconds())` truncates, so a sub-second ttl was
    positive enough to pass the `<= 0` guard and still reach the
    server as `ttl_seconds: 0`, which the handler reads as absent and
    defaults to fifteen minutes — the exact silent default the guard
    exists to prevent. A refusal at the edge of a brand-new param
    breaks nothing that 0.37 accepted.

    0.37 — PR #1337. Added the optional `agent` boolean to
    `pad_item.get`. When true, both transports return a compact
    projection that keeps the full body and work-relevant metadata
    while dropping internal UUID plumbing and duplicate join fields.
    Default `get` output is unchanged. The CLI exposes the same
    projection as `pad item show --agent`.

    A catalog bump is required because `agent` is a new declared tool
    input. The behavior is additive and opt-in; callers that do not send
    it receive the prior response shape byte-for-byte.

    0.36 — BUG-3082. A REF-SHAPED `relation` value no longer falls
    back to matching by item NUMBER when its prefix names a collection
    that is live in the workspace. Such a value is now `not_found`.

    BEHAVIOR bump on the 0.35 / 0.30 / 0.29 / 0.16 grounds — no tool
    name, action enum or param shape changed, but a write door refuses
    a value it used to accept. Closest precedent is 0.29, which this
    finishes: that entry closed free-text corruption ("red" resolving
    to whatever is slugged red today) and left the same corruption
    open for anything shaped like a ref, which is the spelling the
    docs tell callers to prefer.

    What it closes. Item numbers are workspace-unique and sequential
    ACROSS collections, so `CONVE-1` and `SECRE-1` are never both
    real. The resolver's fallback dropped the prefix and matched on
    the number alone, and the item it found was usually inside the
    field's declared collection — so the wrong-collection check above
    it passed and NOTHING was raised. A caller wrote `CONVE-1`, the
    item stored a different item's UUID, and the write answered 201
    with the substitution visible only in `relation_targets`.

    Superseded by BUG-4119: all ref resolution, including GetItemByRef,
    relation fields, wiki links and cross-workspace backlinks, now requires
    an exact prefix, an immutable ref alias, or a move-log row whose former
    collection's CURRENT prefix matches. Deleted former collections count,
    and reuse of the prefix does not invalidate that provenance. An absent
    prefix alone proves nothing. Aliases record refs at moves and prefix
    changes; earlier unrecorded history is never inferred.
    Parsed ref misses are terminal rather than falling through to slugs.

    0.35 — BUG-3079. An injected schema DEFAULT now takes the same
    `validateFieldType` check a caller-supplied value takes. A default
    that fails it is DISCARDED and named in `warnings.dropped_fields`
    instead of being stored.

    BEHAVIOR bump on the 0.30 / 0.29 / 0.16 grounds — no tool name,
    action enum or param shape changed, but a write door now stores
    something different from what it stored before. Unlike 0.29, which
    turned an accepted value into a refusal, this turns a stored value
    into a reported drop: a create that used to land WITH a bad field
    still lands, without it.

    What it closes is two doors disagreeing about one value. The same
    bytes were refused when supplied and stored when injected, decided
    only by who put them there — so a `status` retyped to `multi_select`
    whose scalar default survived answered 400 to
    `{"status":"open"}` and 201 to `{}`, storing `{"status":"open"}`.
    A scalar in a list field is what BUG-3016, BUG-3057, BUG-3067,
    BUG-3068 and BUG-3074 have each been defending one surface against.

    No escape hatch, for 0.29's reason: there is no legitimate call
    this changes, only calls whose two readings the server used to
    choose between silently. A consumer that reads `dropped_fields`
    already handles the shape; one that ignores it sees a field it
    never asked for stop appearing.

    ONE EXCEPTION, and it is the rule finishing its sentence rather
    than a carve-out: dropping leaves a REQUIRED field absent, which is
    exactly what the required check reports, so such a write is refused
    — with a message naming the default as the cause, because a bare
    "field is required" points its reader at a request that never
    mentioned the field.

    0.34 — BUG-3037. `pad_item` gains an `expected_seq` param on
    `action: update`: the STRONG optimistic-concurrency token, preferred
    over `expected_updated_at`.

    ADDITIVE — no tool name, action enum or existing param shape changed,
    and `expected_updated_at` still works exactly as it did. Same
    disposition as 0.13 / 0.11 / 0.8, which likewise wired an existing
    server capability onto the catalog. A 0.33 consumer that never sends
    `expected_seq` is unaffected.

    WHY IT IS NEEDED RATHER THAN NICE: `updated_at` is stored at
    ONE-SECOND resolution, so two writes to a row inside one second both
    match the token and NEITHER conflicts — the loser is accepted and
    silently overwrites the winner, with both callers seeing success. That
    is precisely the shape of agent traffic (read, decide, write, fast),
    so the token an agent was offered could not refuse the race it exists
    to refuse. `seq` is bumped on every mutation of the row under the
    server's write lock, and is an integer, so it can.

    Raising `updated_at`'s resolution instead was measured and REJECTED:
    the column is TEXT on both dialects and is compared LEXICALLY in SQL
    (the since-cursor read plus eight ORDER BY sites), and Go's
    RFC3339Nano omits trailing zeros, so a sub-second value sorts BEFORE a
    whole-second value of the same second and a cursor would start
    skipping rows.

    The read side is what makes the token reachable: `seq` is now
    serialised without `omitempty` on `models.Item` AND added to the item
    SUMMARY shape (`cli.ItemSummary`), which is what `pad_item.list`
    returns by default since 0.9. A token absent from the shape a caller
    reads is a token that caller cannot send.

    A value below 1 is refused at the HTTP boundary with a 400 rather than
    a 409: the server never issues a seq below 1, so such a value is a
    caller bug, and a 409 would read as contention that never clears.

    0.33 — PLAN-2857 U4 / TASK-2999. A new `multi_relation` field type:
    an ORDERED LIST of references, each element resolving through the
    same UUID -> ref -> exact-title ladder a scalar `relation` uses.

    0.32 was reserved for PR #1337, which was opened first. This unit
    took 0.33 rather than contest the number. PR #1337
    remained open while 0.33 through 0.36 landed, so its additive
    contract now lands as 0.37 rather than moving the advertised version
    backward. Version 0.32 remains skipped; a gap is cheaper than a
    collision.

    A BEHAVIOR bump on the 0.31/0.30/0.29 grounds — no tool name or
    action enum changed. Two halves, and they have opposite
    compatibility stories:

    ADDITIVE: the type itself. A 0.31 consumer that never declares a
    `multi_relation` field is unaffected by every rule below, because
    all of them are reached only through a field whose schema says
    `type: "multi_relation"` — a type no existing schema can contain.
    `fields="owners:multi_relation:people"` takes the target collection
    as its third part, the same shape 0.31 gave `relation`, and a bare
    `owners:multi_relation` is REFUSED at parse time rather than
    building a field with Options=["people"] and no target, which is
    the unwritable field 0.31 was bumped to stop minting.

    A READ-SHAPE CHANGE, and the reason this is a bump rather than a
    silent addition: `relation_targets[key]` now carries EITHER the
    scalar object 0.31 emitted, OR a JSON ARRAY of those objects when
    the key names a `multi_relation` field, in stored order. One map,
    not a parallel `multi_relation_targets` key — a consumer rendering
    "what does this field point at?" should not have to ask two
    questions and merge the answers, and the field's key already says
    which shape to expect because the consumer has the schema.

    A SCALAR ENTRY IS BYTE-IDENTICAL to 0.31's, which is the whole
    compatibility claim, and a test pins it against a LITERAL rather
    than against another call into the same code. A consumer that
    parses `relation_targets` and has no `multi_relation` fields
    therefore sees nothing new. One that acquires such a field must
    handle the array; a strictly-typed client will fail to decode it,
    which is why this is a bump and not a no-bump.

    Value rules, all decided on TASK-2999 and all NEW rather
    than inherited, because scalar `relation` had nothing coherent to
    inherit (BUG-3028): exactly ONE stored form for "none", which is
    the key being ABSENT, with `[]` normalising to it at the write
    door; an empty or whitespace-only ELEMENT is REFUSED, not skipped
    the way an empty scalar is; `required` means at least one RESOLVED
    element; order is part of the value and duplicates are REFUSED
    with a new `duplicate_referent` reason.

    `duplicate_referent` is detected AFTER resolution, which is why it
    is not a shape check: two elements that duplicate a target are
    usually DIFFERENT STRINGS — a UUID and a ref, a ref and an exact
    title — so nothing that cannot resolve them can see it. Refused
    rather than silently de-duplicated: a caller who sent one target
    twice either erred or believes multiplicity means something, and
    storing one copy answers neither honestly.

    Cross-workspace carry drops a `multi_relation` value WHOLE, never
    partially, and reports it once through the same
    `warnings.dropped_fields` channel BUG-2674 established — so an
    import can never change an element count.

  - POST-0.33, NO BUMP — BUG-3000 / BUG-3033, the READ half of the
    BUG-2995 entry above.

    Authored against 0.31 and rebased over U4's 0.33 bump, which is
    why it is filed here rather than beside its sibling: it needed no
    bump then and needs none now, and nothing in 0.33 touches it. The
    two changes are independent — `multi_relation` is a field TYPE,
    this is a row PROPERTY on every item.

    A read that serves a body the server knows is
    behind the item's live collaborative document now says so, via
    an additive omitempty `content_state` carrying the SAME value
    vocabulary as `warnings.content_outcome`. A distinct name
    because a write warning describes what a REQUEST did and this
    describes what the ROW is; the shared vocabulary so an agent
    that learned the word from a write response recognises it on a
    read without a second lesson.

    BUG-3000 put it on models.Item, so every MCP surface that
    serialises the struct — `pad_item` get, `pad_item` list with
    full=true, the summary projection's preview — inherited it and
    needed no entry here. BUG-3033 is why there is one: the doors
    that build their OWN shape inherited nothing, and two of them
    are on this surface. `pad_playbook` run responses gain the
    field, and the `pad://workspace/{ws}/items/{ref}` RESOURCE gains
    a line of markdown above the body, because a text resource has
    no additive key to carry.

    The resource line is the one an integrator should read twice: a
    consumer diffing that markdown byte-for-byte sees a new block
    when — and only when — the body it is about is stale. That is a
    changed VALUE on one path, the BUG-2304 disposition the entry
    above argues at length, not 0.9's field removal. Nothing is
    dropped or retyped, and a current item renders exactly as before.

    What a consumer should do with it is the same on both halves:
    re-read later. The marker means the op-log is ahead of the row,
    not that a write failed, and nothing server-side ever moves that
    content into the row — so no surface here states a duration for
    this one either, and it is not a promise that the row will catch
    up at all.

    0.60 — TASK-2198 U4, op-log recovery. BEHAVIOR bump on the v0.59 /
    v0.39 grounds: no tool name, action enum or param shape changed, but
    `content_state: "applied_pending_flush"` — on `pad_item` get / full
    list, `pad_playbook` run and the item resource's line above the body —
    now CLEARS ON ITS OWN. When the item's collab room closes (60s after
    its last tab leaves) or a one-minute sweep finds it dormant, the server
    rebuilds the body from the op-log in a worker process and stores it:
    the body changes, `seq` moves (a held `expected_seq` then answers
    `update_conflict`, where it used to answer `content_pending_flush`),
    and the history gains a version by `system` / `recovery`. Before it the
    row caught up only when a tab next opened the item. Not a guarantee: a
    failed job, an item with set-aside rows and PAD_MATERIALIZE=off all
    leave the old behaviour, so "re-read later, never re-send" stands.

    0.59 — BUG-3252, the tombstone (chosen over cascade). BEHAVIOR bump
    on the v0.58 / v0.45 grounds: no name, enum or param shape changed,
    but `pad_item.action=delete-comment` on a comment that still has
    replies now SUCCEEDS where v0.58 refused it with 409
    `comment_has_replies`. The comment stays as a tombstone: body
    emptied, author and timestamps kept, reactions removed, and every
    serialised comment gains an additive `omitempty` `deleted: true` for
    one. Its replies keep their parent, and deleting its last reply
    removes it in the same transaction. `edit-comment` addressed to a
    tombstone answers 409 `comment_deleted` (details `comment_id`, and a
    hint) on both transports; so do a reply or a reaction, which have no
    catalog action. Deleting a tombstone again answers not_found.
    `comment_has_replies` stays in the allow-list and the CLI marker for
    servers that predate the tombstone.

    0.58 — BUG-3252. BEHAVIOR bump on the v0.45 / v0.42 grounds: no
    name, enum or param shape changed, but `pad_item.action=delete-comment`
    on a comment that still has replies now answers 409
    `comment_has_replies` (details `comment_id`, `reply_count`, and a hint)
    on every transport, where it used to be a retryable-looking
    `server_error`: the parent_id foreign key has no ON DELETE, so the
    delete failed inside the store. Nothing is deleted either way; a retry
    refuses identically until the replies are gone. Stdio gets the code
    from a marker the CLI root writes (cli.WriteCommentHasRepliesError),
    remote from the 409 allow-list. Whether such a delete should cascade
    or leave a tombstone is an open product decision; this refusal is the
    floor under either.

    0.57 — TASK-2695. ADDITIVE bump (the v0.28 / v0.13 disposition): two
    `pad_item` actions, `edit-comment` (ref, comment_id, message) and
    `delete-comment` (ref, comment_id), and the `comment_id` param. Web
    users could edit and delete comments since PLAN-1662; agents could
    only append corrections. Both ride new item-scoped routes,
    PATCH/DELETE /items/{ref}/comments/{id}, which answer 404 when the
    comment is not on `ref`. That check is the server's on every
    transport, and the ACL is the workspace route's unchanged: edit is
    author-only (a bearer admin gets no bypass, BUG-1919), delete is
    anyone who may edit the item. Remote packages a delete's 204 as the
    CLI's JSON, `{deleted, ref, comment_id}`. Every serialised comment
    (list-comments on all transports, and the API) now carries a derived
    `edited` bool, true once the body changed (updated_at > created_at,
    the web timeline's rule). That key is new, not a change to an
    existing one. Stdio reaches the actions through the new CLI verbs
    `pad item comment-edit` / `comment-delete`, which refuse against a
    server that does not advertise `item_scoped_comment_writes`.

    0.61 — TASK-3321 U0b. BEHAVIOR bump on the v0.20 grounds (an
    annotation change; no tool name, action enum or param shape moved).
    `pad_workspace` now advertises destructiveHint:true and
    openWorldHint:true, where v0.20 called it all-additive and every
    tool closed-world. Its `invite` action SENDS an email to an address
    the caller names: a send cannot be taken back, which the MCP spec's
    destructiveHint (and OpenAI's plugin review) counts as destructive,
    and an arbitrary recipient is outside the server's own data, which
    is what openWorldHint means. `pad_playbook` also becomes
    openWorldHint:true (still read-only and non-destructive): its
    `match` action sends the caller's text to the configured decision
    provider, a third-party model API. Every other tool's block is
    unchanged. A client that confirms destructive tools will now
    confirm pad_workspace calls.

    0.62 — BUG-3326. ADDITIVE bump on the v0.53 / v0.28 grounds: no
    tool name, action enum or param shape moved. Over REMOTE /mcp,
    `pad_set_workspace` now embeds the workspace bootstrap under
    `bootstrap`, as the stdio transport always did and as the tool's
    description already promised: registerRemoteMCP passed no
    BootstrapFetcher, so the response carried only {workspace, status:
    not_persisted, note}. The embed is the bootstrap resource's own
    in-process read (HTTPResourceFetcher), run as the token's user
    through the dispatcher's scope/consent perimeter, so a workspace the
    caller cannot read embeds nothing; a failed fetch stays non-fatal,
    as on stdio. Stdio is unchanged.

    0.101 — TASK-4035. ADDITIVE bump on the v0.28 grounds: a new
    read-only `pad_project.action=catch-up`, the caller's own catch-up
    digest (GET /workspaces/{ws}/catch-up, no params), on both
    transports. It never marks caught up: PUT /me/seen stays web-only
    (decision 380aa793), so pad_project keeps its read-only annotation.
    The ChatGPT surface gains a read-only `catch_up` over the same GET.
    No existing name, enum or param moved. Some existing tool
    descriptions were reworded to fewer bytes to pay for the entry; no
    rule, caveat, refusal or ref was dropped.

    0.100 — BUG-3864. BEHAVIOR bump on the 0.45 grounds; no name, enum
    or param shape changed. A refused call names its cause, on BOTH
    transports. `permission_denied` gains `details.reason` when the server
    says which gate refused (`role`, `token_scope`, `no_access`,
    `workspace_not_authorized`), and a hint per reason that says what to
    do next. With no reason, or one this build does not know, the hint
    leads with the server's message and claims no cause. The old hint led
    with "Insufficient role" for every 403, so a bot with a read-only API
    token was told to ask for a role. New code `email_not_verified` (the
    server's own, on every door that enforces it) replaces the
    `permission_denied` the remote gate reported for an unverified Cloud
    email. REMOTE: classifyHTTPStatus reads the body's reason, and the
    dispatcher's own scope and email gates build the same envelopes.
    STDIO: the CLI root writes a structured marker for a 403 coded
    forbidden, permission_denied or email_not_verified
    (cli.WritePermissionDeniedError); before it, a refusal whose message
    lacked "forbidden" (token scope, unverified email) said server_error.
    Both lifts build the hint in permissionDeniedPayload. "0.100" follows
    "0.99": the version is an opaque dotted string, compared by no code.

    0.99 — BUG-3790, starred truncation. ADDITIVE bump on the v0.53
    grounds: `pad_item.action=starred` returns at most 300 items, most
    recently starred first, and when more exist says `has_more: true`
    on the structured result plus the same truncation note as list. It
    never pages (as for list). Both transports ask for one
    row past the cap: remote as GET /starred?limit=301, stdio as
    `pad item starred --limit 301` (a new CLI flag; without it the CLI
    walks every page). Starred used to return everything. The `limit`
    param's description names starred; no name, enum or param moved.

    0.98 — BUG-3704, item list truncation. ADDITIVE bump on the v0.53
    grounds: `pad_item.action=list` asks for one row past its limit and,
    when that row comes back, returns `limit` rows with `has_more: true`
    on the structured result plus a second text block saying more items
    match (narrow the filters or raise limit, max 300). It never pages.
    A list that fits is byte-identical to before. No name, enum or param
    moved; the default 50 / max 300 are unchanged.

    0.97 — TASK-3613, lease worker id. ADDITIVE bump on the v0.53
    grounds: new optional `worker_id` on `pad_item` (claim, release)
    and `pad_project` (next, ready). A lease is held under a worker id
    plus the account; the holder label is display only. A remote
    call's default worker id is derived from the account and its MCP
    session, a claim answers with it, and passing it back resumes the
    lease from another connection; a malformed one is refused
    validation_failed. The remote default holder label drops BUG-2772's
    "#xxxxxxxx" suffix. `lease_held` details gain `worker` (short id).
    No name, enum or existing param moved.

    0.96 — PLAN-3598 slice (c). ADDITIVE bump on the v0.53 grounds:
    `pad_item.action=context` (read-only) returns one brief for working
    an item, the body of GET /items/{ref}/context, with new optional
    params `intent` and `budget`, and `role` now also read by it. New
    codes `unknown_intent` (400, with details.valid_intents) and
    `unknown_role` (400). No existing name, enum or param moved.

    0.95 — TASK-3611, PR linking. ADDITIVE bump on the v0.53 grounds:
    `pad_item.action=link-pr` (`ref`, `pr_number`, `pr_url`, optional
    `pr_title` / `pr_state` / `pr_branch` / `pr_repo`) links a pull
    request from metadata the agent SUPPLIES (nothing is fetched from
    GitHub), through the typed github_pr member (BUG-2696), and
    `action=unlink-pr` (`ref`) removes it, refusing an item with no link,
    as the CLI does. Both transports: `pad github link <ref> --pr-number N
    --pr-url U ...` (new flags; without them the command still reads the
    branch and `gh`) and `pad github unlink`; remote PATCHes the typed
    members. The `field` description no longer sends PR linking to a
    human. No name, enum or param moved.

    0.94 — TASK-3611, reminder list and cancel. ADDITIVE bump on the
    v0.53 grounds: `pad_item.action=reminders` (`ref`) lists an item's
    reminders with their ids (armed, fired, acknowledged), and
    `action=unremind` (`reminder_id`) disarms one, on both transports
    (`pad item reminders` / `pad item unremind`; GET
    /items/{ref}/reminders, DELETE /reminders/{id}). Listing is
    read-only; disarming needs edit permission on the item, as on the
    CLI. Re-arm stays CLI-only. No name, enum or param moved.

    0.93 — TASK-3611, structured fields on stdio. ADDITIVE bump on the
    v0.53 grounds: `pad_item.action=create` and `update` over the local
    stdio transport now WRITE a `fields` value that is an object or
    array, where they refused it (BUG-2850). The stdio door passes those
    keys, and every other non-string value (a number or boolean, which
    --field key=value would deliver as text), to the CLI as one
    `--fields-json` object (a new, additive CLI flag on `pad item
    create` / `update`), which keeps their JSON types, the shape the
    remote door already sends. Any other action still
    refuses one. The `fields` description says so. No name, enum or
    param moved.

    0.92 — TASK-3585, appends. ADDITIVE bump on the v0.53 grounds:
    `pad_item.action=comment`, `note` and `decide` accept `op_key`.
    Retrying the SAME request with the same key answers the comment or
    entry the first attempt made instead of appending again; the answer is
    recorded in the write's own transaction. On the item-update route a
    key is accepted only with an append (and source); any other member
    alongside it is refused 400. `idempotency_target_gone` (410: the item
    or comment the key wrote has since been deleted) is now a structured
    code on both transports, with its own hint; at 0.91 it reached MCP as
    a generic error. No name, enum or param moved.

    0.91 — TASK-3585, create. ADDITIVE bump on the v0.53 grounds:
    `pad_item.action=create` accepts `op_key` too. Retrying the SAME
    create with the same key answers the item the first attempt created
    (as it stands now) instead of creating a second one; the answer is
    recorded in the create's own transaction. A key reused for a
    different create is refused `idempotency_key_reused`; one still in
    flight answers `idempotency_in_flight` (both codes already exist, and
    are structured on both transports for any route). A replay whose item
    has since been deleted answers HTTP 410 `idempotency_target_gone`,
    which is NOT on the structured allow-list and reaches MCP as a generic
    error. No name, enum or param moved.

    0.90 — TASK-3585. ADDITIVE bump on the v0.53 grounds:
    `pad_item.action=patch` gains `op_key`, an idempotency key: retrying
    the SAME request with the same key returns the first answer (marked by
    the Idempotent-Replayed header on the remote transport) instead of
    applying again. New structured codes on both transports:
    `idempotency_key_reused` (422: the key was used for a different
    request), `idempotency_in_flight` (409: retry with the same key),
    `patch_outcome_unknown` (409: an earlier attempt reached an editor
    that never confirmed it and is gone; details carry seq and the diff
    since; nothing is re-applied).

    0.89 — PLAN-3578 step 3. ADDITIVE bump on the v0.53 grounds:
    `pad_item.action=patch` gains `undo` (a patch_id from an earlier patch
    answer), which inverts that patch, anchored on the text around each
    edit as it landed, and answers like any patch plus `undo_of`. It is
    refused, writing nothing, when that text has changed since
    (patch_anchor_missing / patch_anchor_ambiguous). New structured code on
    both transports: `patch_not_found` (404): the id is not a patch on this
    item.

    0.88 — PLAN-3578 step 2. BEHAVIOR bump on the v0.84 grounds (a
    call's outcome changes; no name, enum or param moved):
    `pad_item.action=patch` on an item open in a browser editor used to be
    refused `patch_room_open`; now a patch-capable editor applies it to its
    live document as a narrowed replace and the answer adds
    `content_state: "applied_pending_flush"`. New structured code on both
    transports: `patch_unstable_roundtrip` (`details.line`, `details.reason`):
    applying it there would change content outside the edit.
    `patch_room_open` now means only an editor that cannot apply patches
    (an older tab) holds the item.

    0.87 — PLAN-3578 step 1. ADDITIVE bump on the v0.38 grounds (a new
    action is the contract change): `pad_item.action=patch {ref, edits:
    [{old, new, line_hint?}], expected_seq?}` replaces exact text in an
    item's body. Each old must occur exactly once; edits apply in order,
    all or nothing; the answer is {ref, seq, patch_id, version_id,
    rebased, intervening?, diff}. A moved expected_seq does not refuse:
    the patch applies and reports rebased with the intervening writes
    ({from_seq, to_seq, changes, complete, truncated}). New structured
    codes on both transports: patch_anchor_missing,
    patch_anchor_ambiguous (details.lines), patch_room_open (the item is
    open in an editor; not supported yet). `pad_item.action=get` gains
    `lines` ("A-B"), which answers numbered body lines with seq and
    content_state instead of the item. The catalog gains the
    `array<object>` param type for `edits`.

    0.86 — PLAN-3555 phase 1. ADDITIVE bump on the v0.53 grounds: a new
    param and new response members, and no call that was accepted is
    refused. `pad_item.action=update` gains `replace` (bool), the
    deliberate-overwrite opt-out for a content write that carries no
    version token. It is refused with `expected_seq` or
    `expected_updated_at`, and without `content`, on both transports. A
    content write with neither `replace` nor a token now carries
    `warnings.unguarded_content_write: true` (omitempty) on both
    transports; a later release refuses it (phase 2, a BEHAVIOR bump). A
    seq `update_conflict` on a content write gains additive details
    (`content_write`, `changed_at`, `changed_by_kind`), a message naming
    both seqs that says not to resend the body, and the hint
    UpdateConflictContentHint on BOTH transports: stdio carried no hint
    for this code before, and the remote one said "retry". The code and
    every other conflict are unchanged.

    0.85 — BUG-3544. BEHAVIOR bump on the v0.58 / v0.45 grounds (an
    error that read as transient now says what it is; no name, enum or
    param moved): `pad_workspace.action=invite` on an instance with no
    account yet (the setup window, reachable over local stdio, where
    requests run without auth) answers 409 `setup_required`, "This Pad
    instance must be initialized with pad auth setup", and writes
    nothing. It answered 500 (`server_error`): the invitation insert
    failed its inviter foreign key. Retrying cannot help; `pad auth
    setup` does. The remote transport cannot reach the setup window.

    0.84 — BUG-3542. BEHAVIOR bump on the v0.39 / v0.43 grounds (a
    write door refuses a call it used to accept; no name, enum or param
    moved): a `pad_item` update that sets content on an item open in a
    browser tab is answered 409 `content_not_applied` with
    `details.apply_reason: "unconfirmed_edits"` when that tab still holds
    typing the server has not stored. The v0.39 check reads the op-log
    when the PATCH arrives and cannot see typing still on the wire; the
    tab can, and refuses the apply instead of replacing it. Tokenless
    writes are refused too, by design. Other fields in the call still
    land, and the content is not applied. Wait a few seconds, re-read, and
    resend the content; `overwrite_pending_edits: true` is the only way
    to replace the typing.

    0.83 — TASK-3539. BEHAVIOR bump on the v0.43 / v0.48 grounds (a
    write door refuses a call it used to accept; no name, enum or param
    moved): `pad_collection` create and update REFUSE a `schema` in which
    a field has no key, two fields share a key, or a select field lists
    an empty option or the same option twice, with 400 `validation_error`
    naming it (`field key "status" is defined more than once`, `field
    "status" lists the option "open" more than once`). Every client
    renders a collection's fields and options as lists keyed by those
    values, and one repeat blanked the view (BUG-3538). A WRITE check
    only: a schema already stored with a repeat still reads, and an
    update that sends no schema still applies.

    0.82 — PLAN-3535 PR 2. BEHAVIOR bump on the v0.49 grounds (a
    default call's content changes; no name, enum or param moved): the
    items of a REFERENCE collection (`tracks_work: false`; system
    Conventions and Playbooks, and new template Docs) stop counting as
    open work on every agent surface. `pad_project` next / ready / stale /
    standup / changelog / dashboard and the bootstrap dashboard leave them
    out (active items, attention, suggestions, by_role, active-plan
    progress); report with no `collections` leaves the collection out, as
    it already did a system one; item progress and the open-children close
    guard (`open_children`) skip them; the attention decision set is not
    asked about them. Sidebar counts, item lists, search and links are
    unchanged. A collection without the key still counts as work.

    0.81 — PLAN-3535 PR 1. ADDITIVE: `pad_collection` create and update
    take a `tracks_work` boolean. false makes the collection REFERENCE
    material (docs, conventions, playbooks): its items will stop counting
    toward parent progress, close blocking, Insights and open-work counts
    (PR 2 and 3 apply that; this version only adds the switch). On update
    it sets that one settings key server-side and leaves the rest alone.
    Omitted, create picks work iff the done field can finish, and update
    leaves it unchanged. Over stdio it reaches `pad collection create|update
    --tracks-work=<bool>`, a STRING flag so false survives (a bool flag is
    emitted only when true). An older server ignores the member; the CLI
    checks the response and says so.

    0.80 — BUG-3533. ADDITIVE bump on the v0.62 grounds (a remote door
    starts doing what the catalog always promised; stdio unchanged):
    `pad_item.action=import` over REMOTE /mcp now imports the artifact.
    It answered `validation_failed` "item import: artifact is required"
    on every call, because the catalog action dropped `artifact` from the
    input the HTTP dispatcher reads. No name, enum or param moved.

    0.79 — TASK-2863. BEHAVIOR bump, ADDITIVE in effect: a read-only
    grant (`read` / `pad:read`, PAT or OAuth) may now run a playbook.
    `pad_playbook.action=run` used to be refused for one, because run is
    a POST and read scopes allowed only GET/HEAD/OPTIONS, although run
    stores nothing. Over remote /mcp and stdio alike (the CLI's own
    `pad playbook run` with a read PAT) it now returns the bound body.
    It is the ONE POST a read grant may make: an exact-path allowlist in
    tokenScopeAllows whose variable segments must be plain names.
    `pad_playbook.action=match` and every write stay refused. No name,
    enum or param moved.

    0.78 — TASK-2308. BEHAVIOR bump on the v0.45 / v0.42 grounds: over
    REMOTE /mcp, an OAuth connection whose grant cannot write (pad:read)
    that calls a WRITE action (any catalog action not in readOnlyActions),
    in a single tools/call request of up to 1 MiB, is answered HTTP 403 with `WWW-Authenticate: Bearer realm="pad",
    error="insufficient_scope", error_description=..., scope="pad:read
    pad:write", resource_metadata=...` before dispatch, where it got a
    `permission_denied` tool result. That challenge is what lets a client
    (Claude Code among them) re-authorize with the wider grant. Nothing
    that used to succeed is refused: every write action was already
    refused for a read token, and pad_item.import fails over HTTP for
    every token (BUG-3533) (pinned by
    TestScopePopulation_WriteActionsAreRefusedForReadTokens). A read-scoped
    PAT, which cannot re-authorize, keeps the tool error, as does a larger
    request (the server does not read past the bound), and the ChatGPT
    mount keeps its own tool-result challenge. The 401 challenge also
    gains `scope="pad:read pad:write"` ahead of resource_metadata. Stdio
    is unchanged. No name, enum or param moved.

    0.77 — BUG-2772 (IDEA-2791 Tier B). BEHAVIOR bump on the
    v0.76 / v0.49 grounds: a write over REMOTE /mcp is now recorded as an
    AGENT write (created_by / actor "agent"), named by the client's declared
    MCP clientInfo.name ("claude-code"), where it was recorded as the
    human. The name comes from a modern request's own _meta clientInfo,
    else the clientInfo the session sent at initialize (remembered per
    instance by the Mcp-Session-Id pad issued and the account that
    presented it, 30-minute idle TTL), else
    none: an unnamed agent write, never the human and never a guessed name.
    The default lease holder of a remote call is that name (or
    "mcp-client") plus a short id from the session, e.g.
    "claude-code#3f9a12c4", so two connections of one client do not share a
    lease; a reconnect gets a new session id, so the agent's own earlier
    lease reads as foreign until it expires (at most 15 minutes by
    default). Stdio is unchanged. No name, enum or param moved.
    BUG-3496 rides with it: a claim refused because another holder has
    the lease reaches the caller as `lease_held` (details ref, holder,
    acquired_at, expires_at, and a hint not to retry before expiry) on
    both transports, where remote answered `conflict` and stdio
    `server_error`.

    0.76 — TASK-1809. BEHAVIOR bump on the v0.70 / v0.49
    grounds: no tool name, action enum or param shape moved. Two
    changes, one identity:

    A `pad_item.action=claim` / `release` with no `holder` now holds the
    lease under the request's agent name (X-Pad-Agent, which the CLI sets
    from the session registry, .pad.toml, $PAD_AGENT or the detected
    runtime), falling back to the account's email as before. It used to
    be the email alone, so several agents on ONE account (the common
    local case) silently shared a lease: measured, a second agent's
    claim answered 200 by refreshing the first one's lease, and both
    believed they had it. Now the second claim gets 409 `lease_held`
    naming the first agent, and cannot release it. The lease stays bound
    to the account (BUG-3341), so cross-account behaviour is unchanged.
    Local stdio reaches this through the CLI's header; remote /mcp sends
    no agent name, so there the default is still the email (TASK-3495).

    `pad_project.action=next` / `ready` (and the dashboard's
    suggested_next they are cut from) leave out an item whose LIVE lease
    a claim by the caller would lose, with that same default identity
    and the claim's own predicate. The filter runs before the cap of
    three, so a leased item frees its slot. Reminders are not filtered.
    A caller that claimed under a custom `holder` sees those items left
    out of its own next / ready (stated in the param and CLI help).

    A lease taken before the upgrade under the email default reads as
    another holder's to the same agent until it expires (at most its TTL,
    15 minutes by default).

    0.75 — BUG-3480. BEHAVIOR bump on the v0.43 / v0.29
    grounds: `pad_item.action=list` on both transports REFUSES a filter
    key (a `field` entry, or `priority` on a collection without one)
    that no schema in scope declares and no item in scope stores, with
    400 / `validation_failed` and a message starting "invalid list
    filter". It used to answer an empty list, indistinguishable from "no
    rows match". A key that is not a field key (only letters, digits,
    `_`, `-`) is refused too; the store used to DROP it and answer the
    unfiltered list. Scope: on a collection list, that collection's
    schema; on the workspace-wide list, any collection the caller can
    see. A key no schema declares but items in scope store is still
    honoured (the BUG-2850 census), and the REST response names it in
    `X-Pad-Undeclared-Filter-Keys`, which the CLI prints to stderr; the
    MCP result does not carry it. No name, enum or param moved.

    0.74 — TASK-2188. ADDITIVE bump on the v0.67 grounds
    (an omitempty warning on a write result): `pad_collection.action=update`
    answers, on both transports, with `warnings.orphaned`
    [{field, option?, items}] when its schema removed a field, or removed an
    option from a field that stays a select or multi_select, that live items
    still hold. Read after the commit, so a value an option rename migrated
    is not listed. Nothing is refused and nothing else moved; an update that
    orphans nothing reads byte-identical to before. 0.73 is BUG-3480's; if
    this lands first, that one takes 0.75 and 0.73 stays a gap.

    0.72 — TASK-2189. ADDITIVE bump on the v0.8 / v0.13
    grounds (existing CLI verbs wired onto the catalog): `pad_collection`
    gains `list-archived` (read-only: the workspace's archived
    collections with slug, id, prefix, item_count and archived_at) and
    `restore` (owner-only: un-archive a collection, named by `slug` or
    id, with its items, which the archive never deleted). The `delete`
    description no longer says "No restore endpoint exists": an agent's
    archive is now recoverable by an agent. Nothing existing moved.

    0.71 — TASK-3462 U3a. ADDITIVE bump on the v0.63 /
    v0.53 grounds: the bootstrap every bootstrap door returns
    (`pad_set_workspace`'s embed, `pad_meta.action=bootstrap`, the
    `pad://workspace/{ws}/bootstrap` resource) gains an `omitempty`
    `builtin_updates` count: the conventions and playbooks Pad ships whose
    library text changed since the workspace's copy was made (unedited, or
    edited too), among the items the caller sees in full. The server
    instructions gain a section telling the agent to mention it once and
    never apply an update itself. No name, enum or param moved; a
    workspace with nothing on offer reads byte-identical to before.

    0.70 — BUG-3453. BEHAVIOR bump on the v0.49 grounds
    (a default call's content changed, with no name, enum or param
    moved): `pad_project.action=next` and `ready`, which return the
    dashboard's suggested-next list, now fill any slot the existing tiers
    leave empty with ordinary open items, from collections that are not
    system collections and declare `priority` or `severity`. Open means
    the collection's done field is not terminal and the item is not in
    progress, so an initial status like `new` counts. They rank by
    priority (else severity), then age, below every item admitted before,
    so a workspace that filled three slots gets the same list; one that
    got "nothing ready" for a moved-in backlog now gets it. The `ready`
    description is corrected: it is the same capped top three as `next`,
    not the full backlog.

    0.69 — TASK-2314. BEHAVIOR bump on the v0.42 / v0.45 grounds (an
    error CODE a caller receives changed, with no name, enum or param
    moved): on the REMOTE transport, every route that needs a workspace
    and lacks one (a routeTable mapper, a special route, a link route, the
    `assign` / `role` resolvers) answers `no_workspace` with
    `available_workspaces` and a hint, the envelope stdio has always
    given, where it answered `validation_failed` "workspace is required".
    The single-workspace default (TASK-1076) now runs before the `assign`
    / `role` resolvers, so such a caller who omits `workspace` gets them
    resolved in that workspace instead of a refusal. The no_workspace
    hint is never empty: with no list it names `pad_workspace
    action=list`. Stdio is unchanged except for that fallback hint.

    0.68 — BUG-3448. BEHAVIOR bump on the v0.62 / v0.64
    grounds (an output shape a consumer reads changed, with no name, enum
    or param moved): the item resource `pad://workspace/{ws}/items/{ref}`
    renders a structured field (a json field's object or array) as compact
    JSON instead of Go's map syntax (`[map[name:target …]]`), keeps the
    digits of a number above 2^53, and renders a JSON null as `null`. The
    agent projection (`pad_item` get with the agent shape) no longer rounds
    a number above 2^53 when it drops the hydrated keys. Scalar fields
    render exactly as before.

    0.67 — BUG-3446. ADDITIVE bump on the v0.62 /
    v0.64 grounds: in a SYSTEM conventions or playbooks collection, a
    create whose `trigger` / `scope` is a word the convention or playbook
    LIBRARY itself uses now ADDS that word to the select's options instead
    of being refused, so `pad_library.activate` and `pad_item.action=create`
    succeed in a `blank` workspace, where every triggered library
    convention used to be refused. The create's result gains an
    `omitempty` `warnings.options_added` (keyed by field) on both
    transports. A word the library does not use is refused exactly as
    before, so the options grow only by library words. Absent when nothing
    was added, so a consumer that ignores it is unaffected. No name, enum
    or param moved.

    0.66 — BUG-2136. BEHAVIOR bump on the v0.52 /
    v0.43 grounds: `pad_workspace.action=invite` no longer ADDS an existing
    account to the workspace. Every invite now creates a pending
    invitation that the invitee accepts or declines (in the web app, or
    with `pad workspace invitations` / `accept` / `decline`, CLI-only by
    design), on both transports. The result loses the direct-add shape
    (`added`, `user_id`, `name`) and is always `{invited, code, email,
    role, join_url?}`, so it also stops saying whether the address has an
    account. A re-invite of an address with a pending invitation replaces
    it (a fresh code, role and 14-day expiry; the old code stops working).
    An agent that invited a user and then acted on them as a member must
    now wait for their acceptance. No name, enum or param moved.

    0.65 — TASK-3413 (SPEC-6 U9c). ADDITIVE bump on the v0.53 grounds:
    an item an installed APP created, a comment an app wrote and a version
    row an app's write made gain `omitempty` `via_app` (the install id) and
    `via_app_name` (the app's bot display name, else its origin; it
    survives uninstall), on both transports. They reach `pad_item` get,
    list (summary and full), comments and history (summary rows too, both
    projections pinned together). On an item they name the CREATOR's app
    (items.created_via_app), never the last app writer. Absent on every
    row a person or an agent wrote, so a consumer that ignores them is
    unaffected. No name, enum or param moved.

    0.64 — BUG-3379. ADDITIVE bump on the v0.53 grounds (bump if and only
    if the field reaches a response): a comment and an attachment row a
    WORKSPACE IMPORT wrote gain an `omitempty` `imported: true`, on both
    transports, and so does an imported VERSION row: it reaches
    `pad_item.action=comments`, `pad_attachment.action=list` and
    `pad_item.action=history` with `full: true`. History SUMMARY rows are
    projected to fixed keys and do not carry it, nor does
    `pad_attachment.action=show` or the attachment resource, which build
    their metadata from HEAD headers. Import keeps the export's author
    strings and uploader ids verbatim (BUG-3372); the flag says
    they were not verified here. Absent on every other row, so a consumer
    that ignores it is unaffected. Rows imported before this shipped are
    not marked: nothing stored distinguishes them.

    0.63 — TASK-3321 (its own PR). ADDITIVE bump on the
    v0.53 / v0.28 grounds: every `pad_item.action=history` summary row,
    on both transports, gains an `omitempty` `actor_name`, the display
    name of the user who made the change. Rows could say only
    `created_by: "user"` or `"agent"`, although the server joins the name
    on every read. Empty for rows with no user (recovery writes, versions
    from before migration 103). No name, enum or param moved.

    Post-0.37, deliberately NO bump (BUG-3098): `workspace_member_limit`
    joins the structured 403 allow-list, as ErrWorkspaceMemberLimit with
    its own hint (not the plan-limit "upgrade" hint). The server emits it
    when an INVITATION ACCEPT is refused by the workspace's member cap.
    No catalog action reaches either accept door today, so no caller of
    this surface can receive it; the entry exists so a future action does
    not collapse it to permission_denied. When an action that can reach
    it is added, that addition is the contract change and owns the bump.

v0.102 — TASK-4042: adds global pad_chat (list, inbox, show, send,
delete, read) on stdio and remote HTTP; excluded from ChatGPT. Show marks
through the highest returned seq only when the page reaches the last read
message (min <= read_seq+1); gaps mark nothing. Remote mark reports outcomes;
mark failures preserve show/send success. Replies mark through reply_to. No direction.
Existing descriptions were reworded; examples/reasons moved to docs/mcp.md
without dropping any rule, caveat, refusal or ref.

v0.103 — BUG-4061: a numeric parameter that is not a whole int64 is REFUSED
(validation_failed, naming the parameter) instead of silently changed. A
fraction used to truncate (limit 1.5 read as 1, limit 0.5 as the default), a
value outside int64 converted to an implementation-defined one, and a
json.Number that did not parse was dropped as absent. Covers limit, offset
and days on every remote door that reads them locally, pad_item.list and
pad_item.history's limit, every query-string door built by buildQuery (item
backlinks, item context's budget, project activity, item search, project
standup and changelog), whose server parsers used to default a forwarded
"1.5" silently, and expected_seq (range and json.Number; fractions were
already refused). A whole json.Number in exponent form ("1e6") is accepted,
and is parsed exactly. A JSON number decoded as float64 of magnitude 2^53
or more is refused: the decoder may already have rounded it.
The schemas declare these as "number", so the refused inputs were valid
under the advertised shape: the bump is owed by the behaviour, not by a
schema change (the precedent is the multi_relation DSL refusal).

v0.104 — BUG-4065: a numeric parameter's NON-number value is no longer read
as absent. A string, a bool, an object or an array used to be dropped, so
the default applied, and a string expected_seq made a content write
UNGUARDED. Now only null is absent. A string is accepted when it is a plain
decimal integer with no leading zero (an optional '-', then "0" or digits
not starting with 0), parsed exactly and bounded like a JSON number
(|x| < 2^53), so "10" is 10 and "123" is a GUARDED write. Every other
string ("010", "1.0", "1e3", " 10", "+10", "") and every other type is
refused (validation_failed, naming the parameter); "010" because stdio's
CLI flags read it as octal 8. An empty string or false is refused, not
skipped as absent. The rule covers the same doors as v0.103,
including every numeric key on a query-string door (item backlinks, item
search, item context's budget, project activity, project standup and
changelog), where a bool, an object or "abc" used to reach the server's
Atoi and silently become its default, plus pad_item.update's and
pad_item.patch's expected_seq, pad_item.patch's edits[].line_hint,
pad_item.link-pr's pr_number (a json.Number is read exactly; 2^53 itself is
now refused), pad_collection's and pad_role's update sort_order (which used
to reach the server's decode as a 400), and pad_chat's since, limit,
reply_to, seq and to (2^53 now bounds a float64; json.Number "1e6" is
accepted; a present null is still refused there, as before, with the same
message). Non-numeric query keys are still forwarded verbatim. These
parameters are declared "number", so the bump is owed by behaviour, as for
v0.103.

v0.105 — BUG-4070: stdio applies v0.104's rule to every top-level parameter
declared "number", before the value becomes CLI text. A string used to reach
the CLI verbatim: an int flag parses base 0, so "010" was 8, "0x10" 16,
"1_000" 1000 and "+5" 5, and pad_chat delete's positional seq parses base
10, so "010" was 10. Now a string is accepted only as a plain decimal
integer with no leading zero, bounded |x| < 2^53, and forwarded unchanged;
every other string is refused (validation_failed, naming the parameter). A
JSON number used to be formatted and forwarded whatever its size; now one
that is not whole, or of magnitude 2^53 or more (which the decoder may
already have rounded), is refused the same way, as remote has since v0.103.
For a string or a JSON number, stdio now accepts and refuses what remote
does. Other types keep their path: intParam (pad_item list and history
limit) reads null as absent, so the default applies (v0.104), and refuses a
bool, an array or an object; everywhere else the CLI's own parse refuses
all of them. The nested pad_item.patch edits[].line_hint is BUG-4082.
Behaviour only; the schemas are unchanged, as for v0.103 and v0.104.

v0.106 — BUG-4082: stdio's pad_item.patch gives each edit's line_hint
remote's rule (v0.104), through the one helper both transports now call.
stdio used to forward edits to the CLI unread, so its JSON decode refused a
string hint that remote coerces ("5" is now 5 on stdio too), and took 2^53
or more, which mcp-go's float64 decode of the request may already have
rounded, as a line number. Now
a hint that is not a whole number below 2^53 (a fraction, "010", a bool, an
object) is refused on stdio with remote's validation_failed, naming the
edit ("(in edits[1])"); null is absent, and an edit that is not an object
keeps its path. Remote is unchanged. Behaviour only; the schemas are
unchanged.

v0.107 — TASK-4105: schedules and the agenda on pad_item. The parameters
every, start, deadline, window, anchor, audience, tz, floating, state, until,
occurrence_at, from and to are new, and so are the actions schedule (read),
schedule-edit (PATCH), schedule-delete, schedule-resolve (state done | skip |
snooze | move) and agenda (read). `remind` is extended, not changed: with no
schedule parameter it is the one-shot reminder on both transports, exactly
as before; with start (or any other schedule parameter) it arms a schedule
(stdio `pad item remind --start ...`, remote POST .../commitment). A blank
string, null or floating=false is "not given" on both, so it cannot turn a
one-shot into a schedule or clear a rule in an edit; clearing a rule stays a
CLI act (`pad item remind edit --every ""`). remind_at's description now says
it is required only for the one-shot form, and comment's that
schedule-resolve takes it as optional audit text. Deadline changes use
POST .../commitment/renegotiate. occurrence_at is required on both
transports, and until (snooze and move) and from and to (agenda) must be
RFC3339 instants on both: the CLI's wall times, durations and dates read the
caller's zone, which a remote caller does not have. Only schedule and agenda
are read-only; pad_item's tool annotation is unchanged. ChatGPT: all five
are deferred to v2.
v0.108 — TASK-4351: /commitment replaces the five /schedule routes. Schedule
read/create/edit responses expose roles and timing, without kind or dtend.
Existing CLI/MCP flags map to roles through one shared helper. Native deadline
timing edits return hard_deadline; use commitment/renegotiate with a reason.
PATCH roles edits only named members; omitted offsets and outcome are kept.
schedule-edit deadline soft or none clears the deadline and keeps any window.
v0.109 — TASK-4356: additive. pad_item schedule-resolve takes actual_done_at
(RFC3339, done only; the same refusals on both transports), and the new
action schedule-renegotiate previews or applies a deadline change through
POST .../commitment/renegotiate (reason required; preview unless preview is
false, which needs the revision a preview returned). Nine new parameters:
actual_done_at, reason, scope, deadline_days, deadline_secs,
deadline_behavior, remove_deadline, revision and preview; deadline also
names the new instant for schedule-renegotiate. No existing parameter or
action changes shape. ChatGPT: schedule-renegotiate is deferred to v2.
v0.110 — TASK-4412: additive schedule-link, schedule-unlink, schedule-move,
schedule-gate actions; preview-first graph writes, offsets and gates on both
transports. link_offset is an API object; offset remains numeric pagination.
Existing catalog descriptions shortened without changing their rules.
v0.111 — TASK-4354: agenda and bootstrap return grouped date roles without
kind, independent actionable groups and per-section completeness.
v0.112 adds schedule-forecast: a hand-set estimate, set or clear, with provenance.
v0.113 — BUG-4501: additive ack-reminder by ref when exactly one unmanaged
fired reminder is unacknowledged; reminder_id remains supported, both refuse.
v0.114 — TASK-4465: additive read-only pad_board show/changes tool,
remote HTTP with Apps only. Stdio tools are unchanged.
v0.115 — TASK-4536: fired occurrence acknowledgement and acknowledged agenda provenance.
v0.116 — TASK-4537: schedule-resolve refuses a done or skip that ends an open
item's schedule (item_still_open) unless end_schedule is true; new action
schedule-dismiss (not_ended on a live schedule). Agenda priority rows gain
reason schedule_ended with ended_at.
v0.117 — TASK-4538: update and bulk-update refuse closing a live recurring
schedule with schedule_active unless force is true. Behaviour bump: previously
successful closes now require consent; the parameter shape is unchanged.
v0.118 — TASK-4539: schedule-reopen reverses one exact local resolution.
v0.119 — TASK-4522: target moves past their own hard deadline now require
confirm_past_deadline; previously successful moves refuse without consent.
v0.120: instant reminders create run-once commitments. Legacy ack keeps
work outstanding; closed items pause. Reminder create reuses an ended simple
run-once commitment without an alarm; other existing commitments refuse.
v0.121 — TASK-4643: adds pad_needs (list, not-mine, restore), the caller's
own needs-you inbox. not-mine with to_role or to_user first reassigns the
item through the item PATCH, guarded by the seq it has just read; a refusal
writes nothing. Additive: no existing tool, action or parameter changes
shape. Tool and parameter prose trimmed into docs/mcp.md for the prompt
budget, every rule kept. ChatGPT: all three excluded.
v0.122 — TASK-4489: pad_item agenda gains recipient (me by default, all for
the workspace scope, or a user ID). The default answer changes: the groups
list the caller's own work and no_date is listed instead of the
personal_only marker. stale refuses a recipient.
v0.123: additive. pad_item schedule-move takes scope (occurrence by
default, or series with role target), forwarded on both transports; a
series move also writes the target offset from the outstanding occurrence
on and answers with a series member. Without scope nothing changes.
v0.124 adds the owner-only pad_workspace.rename action.
The current and new slugs are explicit, and the old slug stays an alias.
v0.125 — TASK-4699: pad_item remind takes a bare-date remind_at, placed at
the caller's day start in the caller's account zone (previously refused);
remind and schedule-edit gain day_start (boolean) for a bare-date start.
Additive: every value that worked keeps its meaning.
v0.126 — TASK-4723: pad_item schedule-resolve snooze/move until, and
schedule-move to for role target or earliest, take a bare date placed at
the caller's day start in the caller's account zone (previously refused);
the answers mark it resolved_from=day_start. Additive.
v0.127 — TASK-4496: additive pad_item schedule-child selects, waives or
removes a milestone child (ref, child, child_action select|waive|remove;
reason for waive only), checked before dispatch with the same refusals on
both transports. New parameter child_action; child and reason gain the
action in their descriptions. ChatGPT: deferred to v2.
v0.128: pad_item agenda gains audience (human|agent|all; default agent on
both transports so an agent reads its own layer unless it asks for human to
match the web UI) and all_workspaces (boolean; reads /api/v1/me/agenda across
all admitted workspaces with include= and counts=omit, refusing an explicit
workspace, a non-me recipient, and stale). New parameter all_workspaces;
audience gains agenda semantics in its description.
v0.129 — TASK-4806: additive pad_item schedule-resolve boolean dismiss_ended
(done/skip only; implies end_schedule; refused as combination with snooze,
move, ack, or explicit end_schedule=false) ends an open item's schedule on
its last occurrence and dismisses it from Outstanding in one transaction.
v0.130 — TASK-4808: additive pad_search all_workspaces boolean searches every
workspace the caller can read via unscoped /api/v1/search (which applies the
caller's read access, OAuth allow-list and token pin) and refuses an explicit
workspace on both transports.
v0.131 — TASK-4853: additive role park line reads and controls: pad_role gains
park/unpark actions (before, after, expected_park_seq); pad_project ready/next
gain optional role param (reads role queue and park state; refused on other
actions); pad_item claim gains ignore_park boolean; item_parked, park_conflict
and park_anchor_not_in_queue map identically on stdio and HTTP; suggested_next
excludes parked queue items and bootstrap roles carry park when parked.
v0.132 — BUG-4877: additive pad_item.action=backlinks probes one row past a
full page, returning has_more: true and next_offset on the structured result
plus a note when more exist. A page that is not full, or a full page with
nothing after it, is byte-identical to before; no name, enum or param moved.
v0.133 — BUG-4000: additive bootstrap omitempty playbook_match capability;
instructions and match description require a live provider and a human
reading replies for paid matching, never a non-interactive session.
No name, enum or param moved.
v0.134 — BUG-3690: remove pad_item.group_by from the advertised parameters.
Older calls still succeed with flat results on both transports.
v0.135 — TASK-4911: pad_meta bootstrap gains role and a server-built start
block with session pending state; start designation errors retain their
HTTP codes on stdio.
v0.136 — TASK-4916: server instructions tell the agent how to act on bootstrap start (run, offer, conflicts); the ChatGPT overview keeps start. Additive; no name, enum or param moved.
v0.137 — TASK-4930: permission_denied gains reason account_unclaimed, the
same on both transports, and bootstrap gains an omitempty account block for
an unclaimed caller. No name, enum or param moved.
v0.138 — TASK-4937: pad_attachment gains delete (stdio passes --yes) and
restore, so the tool is no longer read-only and is annotated destructive;
restore is an additive write. New structured code attachment_expired (410,
details.restore_window_seconds), the same on both transports.
v0.139 — TASK-4944: additive pad_meta action claim-link (an unclaimed
account's fresh claim link and code), mapped to POST
/agent-signup/claim-link remotely and `pad auth claim-link` on stdio. It is
a write, so pad_meta's readOnlyHint becomes false (destructiveHint stays
false). New structured code account_not_unclaimed, the same on both
transports. The pad_meta line in the instructions lists claim-link; an
unclaimed caller is told to use it by the bootstrap account directive.
v0.140 — TASK-5026: additive bool param deleted on pad_attachment list,
routed to GET /deleted-attachments remotely and `pad attachment list
--deleted` on stdio. No name, enum or annotation moved.

Post-0.140, deliberately NO bump (TASK-5078): five commands printed text
under --format json, so on stdio their result was a text line, not an
object: pad_item move, pad_item import, pad_collection delete, pad_role
delete and pad_workspace invite. They now print the object the remote
transport returns: move the moved item with warnings (so
warnings.not_unique, which the server instructions promise, now reaches
stdio), import {ref, slug, warnings} (warnings is [] when there are none,
on both transports), role delete {status: "deleted"} and
invite the server's {invited, code, email, role, join_url?}. Remote
collection delete returned the server's 204 as empty text; it now returns
{slug, archived: true}, which stdio also prints. No tool name, action enum,
parameter or annotation moved, and the wire goldens are unchanged.
v0.141 — TASK-5247: additive next_steps array (and trailing "Next: ..."
text line) on pad_item list and get (omitted for get with lines), backed by
X-Pad-Next-Steps remotely and pad-next stderr JSON on stdio. No tool name,
action enum, parameter, or annotation moved.
v0.142 — additive new_items ("top" or "bottom", default "top") parameter on
pad_collection create and update to control where newly created parentless
items land in manual order. No existing tool name, action enum, parameter,
or annotation moved.
v0.143 — TASK-5221: a BEHAVIOR change for MCP callers. A pad_item
update with content and neither expected_seq, expected_updated_at nor
replace=true is refused with the new structured code content_write_unguarded
(HTTP 428; details ref, content_write, actual_seq), and nothing in the
request is written. It used to land with warnings.unguarded_content_write.
Code, message, details and hint are the same on both transports. No tool
name, action enum, parameter or annotation moved.

Post-0.143, deliberately NO bump (TASK-5281): the ChatGPT surface, exempt
when 0.143 was cut, now refuses the same write, with a message and hint that
offer only expected_seq. That surface has its own tool list and version
(ChatGPTToolSurfaceVersion); nothing on /mcp or stdio moved.

Post-0.143, deliberately NO bump (BUG-5509, BUG-5508): the message and hint
of patch_outcome_unknown no longer say the editor never confirmed the patch,
and tell the caller to wait and re-read instead of trusting details.diff. A
patch without an op_key that an open editor applied but whose row write
failed used to answer server_error on stdio and upstream_error remotely; it
now answers patch_outcome_unknown on both. No tool name, enum, parameter or
annotation moved.

v0.144 — BUG-5381, BUG-5380. pad_collection.tracks_work and
pad_playbook.allow_draft are published as booleans, the type the handlers
read. They were published as strings, and a string was ignored: tracks_work
remotely, allow_draft on both transports. A client that already sent a
boolean sees no change. pad_item schedule-renegotiate refuses apply=true
unless preview=false; on stdio it used to commit a change asked for as a
preview. No tool name, action enum or annotation moved.

v0.145 — BUG-5393: a BEHAVIOR change for local MCP. The refusal 0.143 added
(content_write_unguarded) now applies to every stdio call. It used to need an
agent name, so an unnamed, unregistered stdio server could overwrite a newer
body with only a warning. Attribution is unchanged. No tool name, action
enum, parameter or annotation moved.

Post-0.145, deliberately NO bump (BUG-5523): pad_item update may carry an
additive, omitempty warnings.comment_unconfirmed when the update was stored
but writing its comment returned an error, and the update action text gains
one line naming it. No tool name, action enum, parameter or annotation moved.

Post-0.145, deliberately NO bump (TASK-5570): schedule, agenda, dashboard and
bootstrap results may carry an additive, omitempty moves_summary; snooze and
move answers may carry reason_hint; a due reminder's reason in next and ready
may end with the same line. No tool name, action enum, parameter, description
or annotation moved.

Post-0.145, deliberately NO bump (TASK-5386): remote pad_collection create
reads fields the way its description already says. A relation's third part is
its target collection, and a relation without one is refused. No tool name,
action enum, parameter, description or annotation moved.

Post-0.145, deliberately NO bump (BUG-5589): a patch that an open editor did
not confirm used to answer a generic conflict remotely and server_error on
stdio; it now answers patch_outcome_unknown on both. No tool name, action
enum, parameter or annotation moved.

v0.146 — PerpetualSoftware/pad#3123: additive read-only pad_plan_progress
show tool, remote HTTP with Apps only. Stdio tools are unchanged.
