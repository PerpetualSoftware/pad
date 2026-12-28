package server

import (
	"log/slog"
	"net/http"

	"github.com/PerpetualSoftware/pad/internal/models"
)

// PLAN-3555: agent content writes are version-checked by default. An unguarded
// write (no expected_seq, no expected_updated_at, no replace) is counted by
// door and kind. An agent's unguarded content write through the CLI, remote MCP
// or ChatGPT is refused with 428 and writes nothing (TASK-5221,
// refuseUnguardedWrite). Any other unguarded content
// write from a door other than the web lands, and is told so in
// warnings.unguarded_content_write.

// Doors a write can arrive through, bounded for a metric label.
const (
	writeDoorWeb       = "web"        // a browser session (cookie)
	writeDoorCLI       = "cli"        // the pad CLI, including local stdio MCP, which runs it
	writeDoorAPI       = "api"        // a token-authenticated caller that is not the CLI
	writeDoorMCPRemote = "mcp_remote" // remote MCP over /mcp
	writeDoorChatGPT   = "chatgpt"    // the ChatGPT catalog
)

// Kinds of item update, by what the write can clobber.
const (
	writeKindContent = "content" // the body
	writeKindFields  = "fields"  // title, fields, tags, parent, assignment and other row members
)

// writeDoor names the door r arrived through. The ChatGPT surface is checked
// before remote MCP because it is one; the CLI before the generic token check
// because it authenticates with one.
func writeDoor(r *http.Request) string {
	if isChatGPTSurface(r) {
		return writeDoorChatGPT
	}
	if _, ok := remoteMCPCaller(r); ok {
		return writeDoorMCPRemote
	}
	if r.Header.Get("X-Pad-Client") == "cli" {
		return writeDoorCLI
	}
	if r.Header.Get("Authorization") != "" || isAPITokenAuth(r) {
		return writeDoorAPI
	}
	return writeDoorWeb
}

// updateWriteKind classifies an item update. An update that only appends
// (implementation notes, decisions, a comment) or carries nothing a later
// write could have changed returns "": the ruling exempts append-only
// operations, because they cannot clobber anything.
func updateWriteKind(in *models.ItemUpdate) string {
	if in.Content != nil {
		return writeKindContent
	}
	if in.Title != nil || in.Fields != nil || in.FieldsPatch != nil || in.Tags != nil ||
		in.Pinned != nil || in.SortOrder != nil || in.ParentID != nil ||
		in.AssignedUserID != nil || in.AgentRoleID != nil || in.ClearAssignedUser ||
		in.ClearAgentRole || in.GitHubPR != nil || in.ClearGitHubPR {
		return writeKindFields
	}
	return ""
}

// updateIsUnguarded reports whether an update carries neither a version token
// nor the deliberate-overwrite opt-out.
func updateIsUnguarded(in *models.ItemUpdate) bool {
	return in.ExpectedSeq == nil && in.ExpectedUpdatedAt == "" && !in.Replace
}

// refuseUnguardedWrite reports whether an unguarded update is refused: a content
// write by an agent (writeFromAgent) through the CLI, remote MCP or ChatGPT.
// The api door is only warned: a CLI older than 0.18.0 sends X-Pad-Agent but no
// X-Pad-Client, so its agents arrive there and could not be told apart. A ChatGPT
// call is a remote MCP call, so it is an agent's whether or not its client gave
// a name (TASK-5281). A person at the CLI and a token caller that names no agent
// are only warned.
func refuseUnguardedWrite(door, kind string, fromAgent bool) bool {
	switch door {
	case writeDoorCLI, writeDoorMCPRemote, writeDoorChatGPT:
		return kind == writeKindContent && fromAgent
	}
	return false
}

// writeFromAgent reports whether an agent sent r, for the version check only: a
// caller actorFromRequest calls an agent, or a CLI run by the stdio MCP server,
// which may have no agent name (BUG-5393). Such a write is still attributed by
// actorFromRequest. The header can only make the check stricter.
func writeFromAgent(r *http.Request) bool {
	actor, _ := actorFromRequest(r)
	return actor == "agent" || r.Header.Get("X-Pad-Transport") == "mcp-stdio"
}

// classifyCollabSnapshot decides whether r is a valid collab-snapshot flush.
// The flag is honoured only on the web door when content is present and an
// op_log_cursor is supplied (bounds are checked later against content_op_cursor
// and MAX(item_yjs_updates.id)). On any non-web door the flag is ignored and
// logged with identifiers only; on any non-snapshot or contentless update
// input.OpLogCursor is cleared.
func classifyCollabSnapshot(r *http.Request, itemID string, input *models.ItemUpdate) (snapshot, refuse bool) {
	if r.URL.Query().Get("source") != "collab-snapshot" || input.Content == nil {
		input.OpLogCursor = nil
		return false, false
	}
	if door := writeDoor(r); door != writeDoorWeb {
		input.OpLogCursor = nil
		slog.Info("collab-snapshot: flag ignored on non-web door",
			"door", door,
			"item_id", itemID,
			"actor_user_id", currentUserID(r),
		)
		return false, false
	}
	if input.OpLogCursor == nil {
		return false, true
	}
	return true, false
}
