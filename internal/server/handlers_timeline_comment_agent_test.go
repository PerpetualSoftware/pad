package server

import (
	"fmt"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
)

// TASK-2760. An agent's comment rendered under the human's name because the
// timeline payload carried the comment and dropped the one row holding the
// agent's name (its linked `commented` activity). These drive the real create
// path — X-Pad-Agent header in, timeline and comments endpoints out — so they
// assert the BINDING from header to payload, not the store query alone
// (CONVE-19). Each has a control leg: the same request without the header
// must yield no name, or a hardcoded value would pass.

func postComment(t *testing.T, srv *Server, ws, itemSlug, agent, body string) models.Comment {
	t.Helper()
	rr := doAttributionRequest(t, srv, agent, "POST",
		"/api/v1/workspaces/"+ws+"/items/"+itemSlug+"/comments", map[string]any{"body": body})
	var c models.Comment
	decodeAttributionBody(t, rr, &c)
	return c
}

// postReply uses the dedicated reply route — the one the web UI calls — not
// the top-level route with a parent_id. The reply route wrote
// no `commented` activity, so a reply had nothing to carry the name through,
// and a test driving the top-level route would never have seen that.
func postReply(t *testing.T, srv *Server, ws, parentID, agent, body string) models.Comment {
	t.Helper()
	rr := doAttributionRequest(t, srv, agent, "POST",
		"/api/v1/workspaces/"+ws+"/comments/"+parentID+"/replies", map[string]any{"body": body})
	var c models.Comment
	decodeAttributionBody(t, rr, &c)
	return c
}

func commentEntryByID(entries []models.TimelineEntry, id string) *models.TimelineEntry {
	for i := range entries {
		if entries[i].Kind == "comment" && entries[i].ID == id {
			return &entries[i]
		}
	}
	return nil
}

func TestTimeline_CommentEntryCarriesAgentName(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		agent string
		want  string
	}{
		{name: "agent comment", agent: "wren", want: "wren"},
		{name: "generic client id verbatim", agent: "claude-code", want: "claude-code"},
		{name: "human comment (control)", agent: "", want: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := testServer(t)
			ws := createTestWorkspaceViaAPI(t, srv)
			item := timelineItemWithStructured(t, srv, ws, "", "")

			c := postComment(t, srv, ws, item.Slug, tc.agent, "hello")

			resp := fetchTimeline(t, srv, ws, item.Slug, "")
			entry := commentEntryByID(resp.Entries, c.ID)
			if entry == nil {
				t.Fatalf("comment %s not in timeline: %+v", c.ID, resp.Entries)
			}
			if entry.AgentName != tc.want {
				t.Errorf("entry.agent_name = %q, want %q", entry.AgentName, tc.want)
			}
			if entry.Comment == nil || entry.Comment.AgentName != tc.want {
				t.Errorf("entry.comment.agent_name = %v, want %q", entry.Comment, tc.want)
			}
			// The two are one value: the entry field is derived from the
			// nested comment's, never set independently.
			if entry.Comment != nil && entry.AgentName != entry.Comment.AgentName {
				t.Errorf("entry.agent_name %q != entry.comment.agent_name %q", entry.AgentName, entry.Comment.AgentName)
			}
			// The human account the write rode on stays its own fact.
			if entry.ActorName != c.Author {
				t.Errorf("entry.actor_name = %q, want the comment author %q", entry.ActorName, c.Author)
			}
			// The linked activity is still suppressed — the comment card
			// stands in for it. Carrying the name must not have re-opened
			// the double-card problem the suppression exists to solve.
			for _, e := range resp.Entries {
				if e.Kind == "activity" && e.ID == c.ActivityID {
					t.Errorf("the comment's linked activity %s leaked into the payload", c.ActivityID)
				}
			}
		})
	}
}

// Replies are nested Comment objects under the parent's entry, not entries of
// their own — the reason the field lives on models.Comment and not only on
// TimelineEntry. A reply's name has to arrive through the nested object.
func TestTimeline_ReplyCarriesAgentName(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	ws := createTestWorkspaceViaAPI(t, srv)
	item := timelineItemWithStructured(t, srv, ws, "", "")

	parent := postComment(t, srv, ws, item.Slug, "", "question")
	reply := postReply(t, srv, ws, parent.ID, "rook", "answer")
	if reply.ActivityID == "" {
		t.Fatal("reply route wrote no commented activity — the name has no row to live on")
	}

	resp := fetchTimeline(t, srv, ws, item.Slug, "")
	entry := commentEntryByID(resp.Entries, parent.ID)
	if entry == nil || entry.Comment == nil {
		t.Fatalf("parent comment %s not in timeline: %+v", parent.ID, resp.Entries)
	}
	if entry.AgentName != "" {
		t.Errorf("human parent got agent_name %q", entry.AgentName)
	}
	if len(entry.Comment.Replies) != 1 {
		t.Fatalf("replies = %+v, want the one reply nested", entry.Comment.Replies)
	}
	if got := entry.Comment.Replies[0]; got.ID != reply.ID || got.AgentName != "rook" {
		t.Errorf("nested reply = %+v, want id %s with agent_name %q", got, reply.ID, "rook")
	}
	// The reply's new activity row must be suppressed like the parent's —
	// one card per reply, not a card plus a "commented" activity entry.
	for _, e := range resp.Entries {
		if e.Kind == "activity" && e.ID == reply.ActivityID {
			t.Errorf("the reply's linked activity %s leaked into the payload", reply.ActivityID)
		}
	}
}

// The comments endpoint shares the store read path, so it carries the same
// field — one mechanism, every surface (`pad item comments` reads this).
func TestListComments_CarriesAgentName(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	ws := createTestWorkspaceViaAPI(t, srv)
	item := timelineItemWithStructured(t, srv, ws, "", "")

	named := postComment(t, srv, ws, item.Slug, "wren", "by agent")
	human := postComment(t, srv, ws, item.Slug, "", "by human")

	rr := doRequest(srv, "GET", "/api/v1/workspaces/"+ws+"/items/"+item.Slug+"/comments", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET comments = %d: %s", rr.Code, rr.Body.String())
	}
	var comments []models.Comment
	parseJSON(t, rr, &comments)

	got := map[string]string{}
	for _, c := range comments {
		got[c.ID] = c.AgentName
	}
	if got[named.ID] != "wren" || got[human.ID] != "" || len(got) != 2 {
		t.Errorf("agent names = %v, want %s→wren, %s→\"\"", got, named.ID, human.ID)
	}
}

// TASK-2760, driven end to end. The comment sources and the
// activity source are windowed separately (perSource = limit*3 each), so a
// comment can fall outside the comment window while the activity it links to
// sits inside the activity window. The handler's in-memory guard cannot see
// that comment, so only the query-level exclusion keeps the activity from
// rendering as a standalone "commented" card. The one-second sleep is
// load-bearing: timestamps are second-precision, and the comment must sort
// strictly older than the rows that crowd it out.
func TestTimeline_LinkedActivityNeverLeaksAtCommentWindowEdge(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	ws := createTestWorkspaceViaAPI(t, srv)
	item := timelineItemWithStructured(t, srv, ws, "", "")

	early := postComment(t, srv, ws, item.Slug, "wren", "early")
	if early.ActivityID == "" {
		t.Fatal("comment has no linked activity")
	}
	time.Sleep(1100 * time.Millisecond)

	// limit=3 → each source window is 9 rows. Nine comments newer than
	// `early` push it out of the comment window; eight of them are replies
	// written straight to the store with no activity, so the activity window
	// stays small enough to still hold early's activity — and they nest
	// under the parent, so they do not push the merged page past limit.
	parent := postComment(t, srv, ws, item.Slug, "", "parent")
	for i := 0; i < 8; i++ {
		if _, err := srv.store.CreateComment(item.WorkspaceID, item.ID, "", models.CommentCreate{
			Body: "reply", CreatedBy: "user", Source: "web", ParentID: parent.ID,
		}); err != nil {
			t.Fatalf("create reply %d: %v", i, err)
		}
	}

	resp := fetchTimeline(t, srv, ws, item.Slug, "limit=3")
	if commentEntryByID(resp.Entries, early.ID) != nil {
		t.Fatal("premise broken: the early comment is still inside the comment window; the test proves nothing")
	}
	for _, e := range resp.Entries {
		if e.Kind == "activity" && e.ID == early.ActivityID {
			t.Fatalf("early comment's activity %s rendered as a standalone card while the comment was outside the window", early.ActivityID)
		}
	}
}

// A new reply to an old comment must be on the first page even when its parent
// is cut from that page: the next cursor is already older than the reply.
func TestTimeline_ReplyToACutParentIsStillReturned(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	ws := createWSForTest(t, srv)
	item := timelineItemWithStructured(t, srv, ws, "", "")

	const limit = 3
	base := time.Date(2026, 4, 1, 9, 0, 0, 0, time.UTC)
	pin := func(id string, sec int) {
		t.Helper()
		ts := base.Add(time.Duration(sec) * time.Second).Format(time.RFC3339)
		if _, err := srv.store.DB().Exec(fmt.Sprintf("UPDATE comments SET created_at = '%s' WHERE id = '%s'", ts, id)); err != nil {
			t.Fatalf("set comment time: %v", err)
		}
	}
	var ids []string // oldest first, the reply last
	for i := 0; i < limit+1; i++ {
		c := postComment(t, srv, ws, item.Slug, "", fmt.Sprintf("comment %d", i))
		pin(c.ID, i)
		ids = append(ids, c.ID)
	}
	reply := postReply(t, srv, ws, ids[0], "", "reply to the oldest")
	pin(reply.ID, limit+1)
	ids = append(ids, reply.ID)

	seen := map[string]int{}
	filter := fmt.Sprintf("kinds=comment&limit=%d", limit)
	query := filter
	for page := 1; ; page++ {
		if page > 5 {
			t.Fatal("paging did not terminate within 5 requests")
		}
		resp := fetchTimeline(t, srv, ws, item.Slug, query)
		for _, e := range resp.Entries {
			seen[e.ID]++
			for _, r := range e.Comment.Replies {
				seen[r.ID]++
			}
		}
		if page == 1 && seen[reply.ID] != 1 {
			t.Errorf("the reply is on the first page %d times, want 1", seen[reply.ID])
		}
		if !resp.HasMore {
			break
		}
		query = filter + "&before=" + url.QueryEscape(resp.NextBefore) + "&before_id=" + url.QueryEscape(resp.NextBeforeID)
	}
	for i, id := range ids {
		if seen[id] != 1 {
			t.Errorf("comment %d of %d (oldest first, the reply last) was returned %d times, want 1", i+1, len(ids), seen[id])
		}
	}
	if len(seen) != len(ids) {
		t.Errorf("returned %d distinct comments, want %d", len(seen), len(ids))
	}
}
