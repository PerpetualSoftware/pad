# CLI JSON output

Every `pad` command that prints data takes the global `--format json` flag.
This page is the contract for what that prints. The table at the end is
generated from `cmd/pad/json_shapes.go`, the registry every command declares
its shape in; `go test ./cmd/pad/` fails when a command is missing from it,
or prints something other than what it declares.

To see one command's shape from the CLI:

```bash
pad help item list --format json   # commands["item list"].stdout.json_schema_ref -> "#/schemas/item.list"
```

The same document carries the referenced fragment under `schemas`.

## The rules

1. **One value.** With `--format json`, stdout holds exactly one JSON value.
   Warnings, progress and notices (for example the "more exist" notice of a
   capped `--limit`) go to stderr.
2. **Lists are arrays.** A list with no metadata is a bare JSON array. An
   empty list is `[]`, never `null`.
3. **Single things are objects.** Reading one thing, or the result of a
   write, is a JSON object. Item objects carry `fields` and `tags` as native
   JSON, not strings.
4. **Lists with metadata are envelopes.** A list that comes with totals, a
   cursor, counts, facets or partial results is an object with the rows in an
   array under a declared key: `item search` uses `results`, `needs list` uses
   `rows` next to `next_cursor`, `attachment list` uses `attachments`.
5. **Only declared flags change the shape.** The shape depends on the command
   path plus the flags listed as variants in the table (`item list --full`,
   `item history --full`, `item show --agent`/`--lines`, `item copy
   --dry-run`, `library list --type`, `project ready --role`, `project next
   --role`). Filters never change the shape.
6. **Errors go to stderr** with a non-zero exit. Two commands also print a
   JSON object on stdout when they refuse: `auth setup` on an already
   initialized instance (`{"error": {"code": "already_initialized", ...}}`)
   and `item copy` when the destination needs a value (the preflight).
7. **Some commands print text only.** They are listed as `text` below and
   ignore `--format json` (it is accepted, so callers that always pass it keep
   working).
8. **Item objects carry native `fields` and `tags`** wherever an item is
   printed whole (create, update, show, `item list --full`, starred, move).

`project next` prints a bare array while `project ready` and `project stale`
print `{count, results}`; both are kept as they are. With `--role`, `ready`
and `next` print the same role-queue envelope (`next` caps it at three).

## Commands

<!-- BEGIN GENERATED: cli-json-shapes -->
| Command | Shape | Rows | Notes |
|---|---|---|---|
| `pad agent guide` | text |  |  |
| `pad agent install` | text |  |  |
| `pad agent status` | text |  |  |
| `pad agent update` | text |  |  |
| `pad attachment attach` | object |  |  |
| `pad attachment delete` | array | per-attachment result |  |
| `pad attachment download` | text |  | writes the file |
| `pad attachment list` | envelope | `attachments`: attachment | plus total, limit, offset |
| `pad attachment restore` | array | per-attachment result |  |
| `pad attachment show` | object |  |  |
| `pad attachment upload` | object |  |  |
| `pad attachment view` | object |  | {path, mime, size} |
| `pad auth 2fa disable` | text |  |  |
| `pad auth 2fa setup` | text |  |  |
| `pad auth claim-link` | object |  |  |
| `pad auth configure` | text |  |  |
| `pad auth day-start` | object |  | {day_start} |
| `pad auth login` | text |  |  |
| `pad auth logout` | text |  |  |
| `pad auth reset-password` | text |  |  |
| `pad auth setup` | object |  | the created account; when already initialized, prints {error: {code: already_initialized, message}} on stdout and exits non-zero |
| `pad auth signup` | object |  |  |
| `pad auth timezone` | object |  | {timezone} |
| `pad auth whoami` | object |  | the signed-in user |
| `pad bootstrap` | object |  | compact (one line) |
| `pad chat arm` | object |  | {chat_direction, path, warning} |
| `pad chat delete` | object |  |  |
| `pad chat disarm` | object |  | {chat_direction} |
| `pad chat inbox` | envelope | `conversations`: conversation |  |
| `pad chat list` | envelope | `conversations`: conversation |  |
| `pad chat read` | object |  |  |
| `pad chat send` | object |  | the sent message plus mark (the read-marker outcome) |
| `pad chat show` | envelope | `messages`: message | plus mark (the read-marker outcome) |
| `pad collection archived` | array | collection |  |
| `pad collection create` | object |  | the collection |
| `pad collection delete` | object |  | {slug, archived} |
| `pad collection list` | array | collection |  |
| `pad collection restore` | object |  | the collection |
| `pad collection update` | object |  | the collection |
| `pad completion` | text |  | a shell completion script |
| `pad db backup` | text |  |  |
| `pad db migrate-to-pg` | text |  |  |
| `pad db release-cloud` | text |  |  |
| `pad db repair-nul` | text |  |  |
| `pad db restore` | text |  |  |
| `pad db scan-nul` | text |  |  |
| `pad github link` | object |  | the item |
| `pad github status` | array | {ref, title, github_pr} | with a ref argument, that item's one row |
| `pad github unlink` | object |  | the item |
| `pad init` | text |  |  |
| `pad item ack` | object |  | the reminder |
| `pad item backlinks` | array | backlink |  |
| `pad item block` | object |  | the link |
| `pad item blocked-by` | object |  | the link |
| `pad item bulk-update` | envelope | `updated`: per-item result | failed holds the refusals, total the count of refs |
| `pad item claim` | object |  | the lease |
| `pad item comment` | object |  | the comment |
| `pad item comment-delete` | object |  | {deleted, ref, comment_id} |
| `pad item comment-edit` | object |  | the comment |
| `pad item comments` | array | comment |  |
| `pad item context` | object |  | the context brief |
| `pad item copy` | object |  | the copy and dropped_fields; a needs_value refusal prints its preflight on stdout and exits non-zero |
| `pad item copy --dry-run` | object |  | the preflight, nothing written |
| `pad item create` | object |  | the item, native fields and tags |
| `pad item decide` | object |  |  |
| `pad item delete` | object |  |  |
| `pad item deps` | array | dependency link |  |
| `pad item edit` | text |  |  |
| `pad item export` | text |  | writes a .pad.md artifact |
| `pad item history` | array | version summary |  |
| `pad item history --full` | array | version with content |  |
| `pad item implemented-by` | envelope | `results`: implementing item | plus item_ref, item_title, count |
| `pad item implements` | object |  | the link |
| `pad item import` | object |  | {ref, slug, warnings}; warnings is [] when there are none |
| `pad item list` | array | item summary |  |
| `pad item list --full` | array | item, native fields and tags, with content |  |
| `pad item move` | object |  | the moved item, native fields and tags, plus warnings |
| `pad item note` | object |  |  |
| `pad item open` | text |  |  |
| `pad item patch` | object |  | the patch answer with its diff |
| `pad item redact` | object |  | the redaction report |
| `pad item related` | envelope | `groups`: relation group | plus item_ref, item_title, collection, group_count |
| `pad item release` | object |  | {ref, released} |
| `pad item remind` | object |  | the reminder or commitment |
| `pad item remind ack` | object |  |  |
| `pad item remind agenda` | envelope | `entries`: agenda entry |  |
| `pad item remind child remove` | object |  |  |
| `pad item remind child select` | object |  |  |
| `pad item remind child waive` | object |  |  |
| `pad item remind dismiss` | object |  |  |
| `pad item remind done` | object |  |  |
| `pad item remind edit` | object |  |  |
| `pad item remind forecast clear` | object |  |  |
| `pad item remind forecast set` | object |  |  |
| `pad item remind gate add` | object |  |  |
| `pad item remind gate list` | envelope | `gates`: gate | plus state |
| `pad item remind gate rm` | object |  |  |
| `pad item remind link add` | object |  |  |
| `pad item remind link edit` | object |  |  |
| `pad item remind link list` | envelope | `links`: link |  |
| `pad item remind link rm` | object |  |  |
| `pad item remind move` | object |  |  |
| `pad item remind renegotiate` | object |  |  |
| `pad item remind reopen` | object |  |  |
| `pad item remind rm` | object |  |  |
| `pad item remind show` | object |  |  |
| `pad item remind skip` | object |  |  |
| `pad item remind snooze` | object |  |  |
| `pad item reminders` | array | reminder |  |
| `pad item restore` | object |  |  |
| `pad item search` | envelope | `results`: {item, snippet, matched_in} | plus total, limit, offset, facets |
| `pad item set-aside` | object |  |  |
| `pad item show` | object |  | the item, native fields and tags, plus backlinks_top |
| `pad item show --agent` | object |  | the compact agent view (one line, printed even without --format json) |
| `pad item show --lines` | object |  | {ref, seq, start, end, total_lines, lines} |
| `pad item split-from` | object |  | the link |
| `pad item star` | object |  |  |
| `pad item starred` | array | item, native fields and tags |  |
| `pad item supersedes` | object |  | the link |
| `pad item unblock` | object |  | {status: removed} |
| `pad item unimplements` | object |  | {status: removed} |
| `pad item unremind` | object |  | {id, deleted} |
| `pad item unsplit` | object |  | {status: removed} |
| `pad item unstar` | object |  |  |
| `pad item unsupersede` | object |  | {status: removed} |
| `pad item update` | object |  | the item, native fields and tags |
| `pad item verifications` | envelope | `verifications`: verification | plus ref and criteria |
| `pad item verify` | object |  | {ref, run_id, verifications} |
| `pad library activate` | object |  | the activated item |
| `pad library diff` | object |  |  |
| `pad library get` | object |  | the library entry |
| `pad library list` | object |  | {conventions, playbooks} |
| `pad library list --type` | object |  | the one library named |
| `pad library update` | object |  | the updated item, or {ref, key, state, updated} when already current |
| `pad mcp install` | text |  |  |
| `pad mcp serve` | text |  | speaks MCP on stdio |
| `pad mcp status` | text |  |  |
| `pad mcp uninstall` | text |  |  |
| `pad needs list` | envelope | `rows`: attention row | plus next_cursor |
| `pad needs not-mine` | envelope | `results`: per-row result |  |
| `pad needs restore` | envelope | `results`: per-row result |  |
| `pad playbook list` | array | playbook metadata |  |
| `pad playbook match` | object |  |  |
| `pad playbook run` | object |  |  |
| `pad playbook show` | object |  |  |
| `pad project activity` | array | activity |  |
| `pad project catch-up` | object |  |  |
| `pad project changelog` | envelope | `groups`: changelog group |  |
| `pad project dashboard` | object |  |  |
| `pad project next` | array | suggestion |  |
| `pad project next --role` | envelope | `results`: role queue item | at most 3; plus count, role, now, queue_total, queue_more, park |
| `pad project ready` | envelope | `results`: suggestion | plus count |
| `pad project ready --role` | envelope | `results`: role queue item | plus count, role, now, queue_total, queue_more, park |
| `pad project reconcile` | envelope | `results`: per-item result | plus apply, updated |
| `pad project report` | object |  |  |
| `pad project stale` | envelope | `results`: attention row | plus count |
| `pad project standup` | object |  |  |
| `pad project watch` | text |  | streams events |
| `pad push` | object |  |  |
| `pad remind` | object |  | the reminder or commitment |
| `pad remind ack` | object |  |  |
| `pad remind agenda` | envelope | `entries`: agenda entry |  |
| `pad remind child remove` | object |  |  |
| `pad remind child select` | object |  |  |
| `pad remind child waive` | object |  |  |
| `pad remind dismiss` | object |  |  |
| `pad remind done` | object |  |  |
| `pad remind edit` | object |  |  |
| `pad remind forecast clear` | object |  |  |
| `pad remind forecast set` | object |  |  |
| `pad remind gate add` | object |  |  |
| `pad remind gate list` | envelope | `gates`: gate | plus state |
| `pad remind gate rm` | object |  |  |
| `pad remind link add` | object |  |  |
| `pad remind link edit` | object |  |  |
| `pad remind link list` | envelope | `links`: link |  |
| `pad remind link rm` | object |  |  |
| `pad remind move` | object |  |  |
| `pad remind renegotiate` | object |  |  |
| `pad remind reopen` | object |  |  |
| `pad remind rm` | object |  |  |
| `pad remind show` | object |  |  |
| `pad remind skip` | object |  |  |
| `pad remind snooze` | object |  |  |
| `pad role create` | object |  | the role |
| `pad role delete` | object |  | {status: deleted} |
| `pad role list` | array | role |  |
| `pad role park` | object |  |  |
| `pad role unpark` | object |  |  |
| `pad role update` | object |  | the role |
| `pad server info` | object |  |  |
| `pad server open` | text |  |  |
| `pad server start` | text |  |  |
| `pad server stop` | text |  |  |
| `pad session activity` | text |  | a client hook; prints nothing for scripts |
| `pad session arm` | object |  |  |
| `pad session disarm` | object |  |  |
| `pad session list` | array | session |  |
| `pad session prune` | object |  | the prune report |
| `pad session register` | object |  | the session |
| `pad session reset` | object |  |  |
| `pad session status` | object |  |  |
| `pad tag list` | array | tag with count |  |
| `pad token create` | object |  | the token, secret shown once |
| `pad token edit` | object |  | the token |
| `pad token list` | array | token |  |
| `pad token revoke` | object |  | {id, revoked: true} |
| `pad token rotate` | object |  | the token, secret shown once |
| `pad watch` | object |  | the watch |
| `pad watch list` | array | watch |  |
| `pad watch remove` | object |  | the server result: {ref, watched: false} |
| `pad webhook create` | object |  | the webhook |
| `pad webhook delete` | object |  | {id, deleted: true} |
| `pad webhook list` | array | webhook |  |
| `pad webhook test` | object |  | the server result: {status, message} |
| `pad workspace accept` | object |  | the server result: {workspace_id, role, workspace_slug, owner_username, accepted} |
| `pad workspace audit-log` | array | audit entry |  |
| `pad workspace claim` | object |  |  |
| `pad workspace context` | object |  | the workspace context, {} when unset |
| `pad workspace context set` | object |  | the workspace context |
| `pad workspace create` | object |  | the workspace |
| `pad workspace decline` | object |  | {id, declined: true} |
| `pad workspace deleted` | array | deleted workspace |  |
| `pad workspace export` | text |  | writes a bundle |
| `pad workspace import` | object |  | the workspace plus import_summary, dropped_unique_values and dropped_schedules ([] when none), stale_bodies when the server reports any, and with --repair-nul nul_repaired (null when the server does not report it); when the answer was lost and the server reports the import complete, {slug, name, owner_username, answer_lost: true} |
| `pad workspace init` | object |  | {slug, name, created, already_linked, template, path, skills_installed: [{tool, path}]}; template only when created, path only when .pad.toml was written; never prompts; --list-templates prints text |
| `pad workspace invitations` | envelope | `invitations`: invitation | plus email_verified |
| `pad workspace invite` | object |  | the server result: {invited, code, email, role, join_url} |
| `pad workspace join` | object |  | the server result: {workspace_id, role, workspace_slug, owner_username, accepted}, {} when it sends none |
| `pad workspace link` | object |  | {slug, name, already_linked, server, path, skills_installed: [{tool, path}]}; server "" is the local server, path only when .pad.toml was written; never prompts |
| `pad workspace list` | array | {slug, name, updated_at, default} |  |
| `pad workspace members` | envelope | `members`: member | plus invitations |
| `pad workspace rename` | object |  | the workspace |
| `pad workspace restore` | object |  | the workspace |
| `pad workspace storage` | object |  |  |
| `pad workspace switch` | object |  | {slug, name, path} |
<!-- END GENERATED: cli-json-shapes -->
