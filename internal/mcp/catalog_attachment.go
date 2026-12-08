package mcp

import "context"

// padAttachmentTool exposes attachment metadata (list, show) and the two
// writes an agent needs to manage attachments it does not need bytes for:
// delete (soft-delete, reclaimed by the orphan GC after its grace period)
// and restore (undo a delete within the restore window, TASK-4937).
//
// Why a dedicated tool rather than actions on pad_item: an attachment
// is its own resource (workspace-scoped, optionally item-linked), not a
// property of an item — folding these into pad_item would force yet
// more entries onto an already-large action enum and conflate item CRUD
// with attachment operations. The HTTP dispatcher routes the
// `attachment list|show|delete|restore` cmdPaths as first-class commands
// (dispatch_http_attachments.go); this tool surfaces them.
//
// delete and restore ship together, so an agent that deletes the wrong
// attachment can undo it. delete makes the tool destructive in its
// annotation; restore is an additive write.
//
// Upload / download / view stay CLI-only (filesystem-bound) and are
// excluded from the MCP surface per the catalog's exclusion rules — same
// rationale HTTPHandlerDispatcher's noRemoteEquivalent table encodes.
// Multimodal agents read bounded image bytes through the separate
// pad://workspace/{ws}/attachments/{id} resource.

func init() {
	appendToCatalog(padAttachmentTool)
}

var padAttachmentTool = ToolDef{
	Name:        "pad_attachment",
	Description: padAttachmentToolDescription,
	Schema: ToolSchema{
		Workspace: true,
		Params: []ParamDef{
			// list filters
			{
				Name:        "deleted",
				Type:        "bool",
				Description: "List deleted attachments still inside the restore window instead of live ones (each row carries deleted_at, can_restore, restore_blocked_reason, restore_until, purge_at). Optional for action=list. Combine with the other list filters; restore one with action=restore.",
			},
			{
				Name:        "item",
				Type:        "string",
				Description: "Filter to attachments on this item ref (e.g. TASK-5) or slug. Optional for action=list. Resolved to a UUID before querying.",
			},
			{
				Name:        "category",
				Type:        "string",
				Description: "Filter by attachment category (e.g. \"image\"). Optional for action=list.",
			},
			{
				Name:        "collection",
				Type:        "string",
				Description: "Filter to attachments on items in this collection, by collection UUID (NOT slug — the value is matched against the raw collection_id). Optional for action=list.",
			},
			{
				Name:        "attached",
				Type:        "bool",
				Description: "Only attachments linked to some item. Optional for action=list. Mutually exclusive with `unattached`.",
			},
			{
				Name:        "unattached",
				Type:        "bool",
				Description: "Only orphan attachments not linked to any item. Optional for action=list. Mutually exclusive with `attached` and `item`.",
			},
			{
				Name:        "sort",
				Type:        "string",
				Description: "Sort order for action=list (e.g. created_at_desc). Optional.",
			},
			{
				Name:        "limit",
				Type:        "number",
				Description: "Maximum results for action=list. Optional.",
			},
			{
				Name:        "offset",
				Type:        "number",
				Description: "Pagination offset for action=list. Optional.",
			},
			// show
			{
				Name:        "attachment_id",
				Type:        "string",
				Description: "The attachment's ID. Required for action=show, delete and restore.",
			},
			{
				Name:        "variant",
				Type:        "string",
				Description: "Request a derived variant (thumb-sm | thumb-md) for action=show. Optional.",
			},
		},
	},
	Actions: map[string]ActionFn{
		"list":    passThrough([]string{"attachment", "list"}),
		"show":    passThrough([]string{"attachment", "show"}),
		"delete":  actionAttachmentDelete,
		"restore": passThrough([]string{"attachment", "restore"}),
	},
}

// actionAttachmentDelete handles pad_attachment.action=delete. The CLI asks
// before it deletes and a subprocess cannot answer, so stdio passes --yes;
// the remote route has no prompt.
func actionAttachmentDelete(ctx context.Context, input map[string]any, env ActionEnv) (*CallToolResult, error) {
	out := make(map[string]any, len(input)+1)
	for k, v := range input {
		out[k] = v
	}
	out["yes"] = true
	return env.Dispatch(ctx, []string{"attachment", "delete"}, out)
}

const padAttachmentToolDescription = `Attachment metadata, delete and restore.

Actions:
  list  — List attachments in the workspace with optional filters.
          Required: workspace.
          Optional: item (ref/slug), category, collection (collection
          UUID, not slug), attached, unattached, deleted, sort, limit, offset.
          deleted lists attachments inside the restore window; also accepts
          sort=deleted_at|deleted_at_desc (default deleted_at_desc).
          (attached / unattached are mutually exclusive; item and
          unattached are mutually exclusive.)
  show  — Inspect one attachment's metadata (MIME, size, filename, ETag,
          last-modified) via a HEAD request — no bytes transferred.
          Required: workspace, attachment_id.
          Optional: variant (thumb-sm | thumb-md).
  delete  — Delete an attachment and its thumbnails. Recoverable with
          restore until the restore window closes: the orphan GC grace
          (30 days by default) less 15 minutes.
          Required: workspace, attachment_id. A thumbnail id is refused:
          delete the original.
  restore — Undo a delete. Returns the attachment; one that is not
          deleted is returned unchanged. Refused as attachment_expired
          (details.restore_window_seconds) past the window, and as
          plan_limit_exceeded when it no longer fits the storage limit.
          Required: workspace, attachment_id.

Upload, download and raw bytes are CLI-only; fetch bytes from the
attachment URL.`
