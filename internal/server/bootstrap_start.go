package server

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"sort"

	"github.com/PerpetualSoftware/pad/internal/collections"
	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/PerpetualSoftware/pad/internal/store"
)

type BootstrapStart struct {
	Ref            string   `json:"ref"`
	Title          string   `json:"title"`
	InvocationSlug string   `json:"invocation_slug,omitempty"`
	Mode           string   `json:"mode"`
	Role           string   `json:"role,omitempty"`
	SessionTracked bool     `json:"session_tracked"`
	Pending        *bool    `json:"pending,omitempty"`
	Conflicts      []string `json:"conflicts,omitempty"`
	Directive      string   `json:"directive"`
}

func startFields(item *models.Item) map[string]any {
	fields := map[string]any{}
	if item != nil {
		_ = json.Unmarshal([]byte(item.Fields), &fields)
	}
	return fields
}
func startMode(item *models.Item) string { return store.ItemStartMode(item) }

// isStartSlotCollection reports whether the start rules apply to a
// collection: it is the playbook kind AND its schema declares start as the
// run/offer select. A workspace whose playbooks define a start field of their
// own keeps it as ordinary data (the migration skips those too).
func isStartSlotCollection(coll *models.Collection) bool {
	return collections.IsStartSlotCollection(coll)
}

// resolveStart only considers the caller-visible bootstrap source items.
func resolveStart(pbItems []models.Item, roleSlug string) (*models.Item, []models.Item) {
	var defaults, overrides []models.Item
	for _, item := range pbItems {
		fields := startFields(&item)
		if (fields["start"] != "run" && fields["start"] != "offer") || fields["status"] != "active" {
			continue
		}
		if item.AgentRoleSlug == "" {
			defaults = append(defaults, item)
		} else if roleSlug != "" && item.AgentRoleSlug == roleSlug {
			overrides = append(overrides, item)
		}
	}
	candidates := defaults
	if len(overrides) > 0 {
		candidates = overrides
	}
	if len(candidates) == 0 {
		return nil, nil
	}
	sort.Slice(candidates, func(i, j int) bool {
		a, b := candidates[i], candidates[j]
		if a.ItemNumber == nil && b.ItemNumber != nil {
			return false
		}
		if a.ItemNumber != nil && b.ItemNumber == nil {
			return true
		}
		if a.ItemNumber != nil && b.ItemNumber != nil && *a.ItemNumber != *b.ItemNumber {
			return *a.ItemNumber < *b.ItemNumber
		}
		return a.ID < b.ID
	})
	return &candidates[0], candidates[1:]
}

// startConditionHolds reports whether a resolved start's start_when holds
// (TASK-4926). Only a schema that declares the start_when select gives the
// field meaning; elsewhere it is ordinary data and the start always holds.
// Empty means always; needs_onboarding holds while the workspace needs
// onboarding; any other value fails closed.
func startConditionHolds(coll *models.Collection, item *models.Item, needsOnboarding bool) bool {
	if coll == nil || !collections.SchemaHasStartWhen(coll.Schema) {
		return true
	}
	switch v := startFields(item)["start_when"]; v {
	case nil, "":
		return true
	case collections.StartWhenOnboarding:
		return needsOnboarding
	default:
		return false
	}
}

// buildBootstrapStart resolves the session start. A start whose condition
// does not hold is suppressed: no start block, no claimed offer, and no
// fallback to another candidate.
func (s *Server) buildBootstrapStart(items []models.Item, workspaceID string, needsOnboarding bool, r *http.Request) *BootstrapStart {
	role := ""
	worker := ""
	if r != nil {
		role = r.URL.Query().Get("role")
		worker = defaultLeaseWorker(r)
	}
	item, conflicts := resolveStart(items, role)
	if item == nil {
		return nil
	}
	coll, err := s.store.GetCollection(item.CollectionID)
	if err != nil || !isStartSlotCollection(coll) {
		if err != nil {
			slog.Warn("start playbook collection unavailable", "item_id", item.ID, "error", err)
		}
		return nil
	}
	if !startConditionHolds(coll, item, needsOnboarding) {
		return nil
	}
	slug, _ := startFields(item)["invocation_slug"].(string)
	out := &BootstrapStart{Ref: item.Ref, Title: item.Title, InvocationSlug: slug, Mode: startMode(item), Role: item.AgentRoleSlug, SessionTracked: models.ValidWorkerID(worker)}
	for _, c := range conflicts {
		out.Conflicts = append(out.Conflicts, c.Ref)
	}
	verb := "run"
	if out.Mode == "offer" {
		verb = "offer to run"
	}
	identifier := slug
	if identifier == "" {
		identifier = item.Ref
	}
	out.Directive = fmt.Sprintf("Before other work in this session, %s playbook %s (%s): CLI `pad playbook show %s --format markdown`; MCP `pad_playbook` get.", verb, item.Ref, item.Title, identifier)
	if out.SessionTracked {
		pending := out.Mode == "run"
		if s.sessionPresence != nil {
			var err error
			if out.Mode == "offer" {
				pending, err = s.sessionPresence.ClaimStartOffer(currentUserID(r), worker, workspaceID, item.ID)
				if err != nil {
					pending = false
				}
			} else {
				var done bool
				done, err = s.sessionPresence.StartDone(currentUserID(r), worker, workspaceID, item.ID)
				pending = err != nil || !done
			}
			if err != nil {
				slog.Warn("start playbook session state unavailable", "workspace_id", workspaceID, "error", err)
			}
		} else {
			slog.Warn("start playbook session presence unavailable", "workspace_id", workspaceID)
		}
		out.Pending = &pending
	}
	return out
}

func (s *Server) markStartFetched(r *http.Request, item *models.Item) {
	if supportGrantFrom(r) != nil {
		return
	}
	worker := defaultLeaseWorker(r)
	// Only an active designation counts as run: fetching one while it is a
	// draft must not satisfy it once it is activated.
	if s.sessionPresence == nil || !models.ValidWorkerID(worker) || startMode(item) == "" || startFields(item)["status"] != "active" {
		return
	}
	coll, err := s.store.GetCollection(item.CollectionID)
	if err != nil {
		slog.Warn("start playbook collection unavailable", "item_id", item.ID, "error", err)
		return
	}
	if !isStartSlotCollection(coll) {
		return
	}
	if err := s.sessionPresence.MarkStart(currentUserID(r), worker, item.WorkspaceID, item.ID); err != nil {
		slog.Warn("start playbook session mark failed", "item_id", item.ID, "error", err)
	}
}
