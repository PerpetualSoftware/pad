package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/PerpetualSoftware/pad/internal/models"
)

// planChildLimit caps the children returned, work and reference together.
const planChildLimit = 300

// planChildRead is how many children are read to choose those from: the most
// the children door answers at once.
const planChildRead = 1000

type planProgressResult struct {
	Workspace  string          `json:"workspace"`
	Plan       planSummary     `json:"plan"`
	Progress   planProgress    `json:"progress"`
	Counts     []planCount     `json:"counts"`
	Children   []planChild     `json:"children"`
	References []planReference `json:"references"`
	HasCycle   bool            `json:"has_cycle"`
	Truncated  bool            `json:"truncated"`
}

type planSummary struct {
	Ref      string `json:"ref"`
	Title    string `json:"title"`
	Status   string `json:"status"`
	Terminal bool   `json:"terminal"`
	// Archived: the item door answers for archived items too.
	Archived bool `json:"archived"`
}

type planProgress struct {
	Done  int `json:"done"`
	Total int `json:"total"`
}

type planCount struct {
	Status    string `json:"status"`
	Terminal  bool   `json:"terminal"`
	Abandoned bool   `json:"abandoned"`
	Count     int    `json:"count"`
}

type planChild struct {
	ID        string        `json:"id"`
	Ref       string        `json:"ref"`
	Title     string        `json:"title"`
	Status    string        `json:"status"`
	Terminal  bool          `json:"terminal"`
	Abandoned bool          `json:"abandoned"`
	Assignee  string        `json:"assignee"`
	Wave      int           `json:"wave"`
	Blockers  []planBlocker `json:"blockers"`
}

type planBlocker struct {
	Ref      string `json:"ref"`
	Title    string `json:"title"`
	Status   string `json:"status"`
	Terminal bool   `json:"terminal"`
	InPlan   bool   `json:"in_plan"`
}

type planReference struct {
	ID     string `json:"id"`
	Ref    string `json:"ref"`
	Title  string `json:"title"`
	Status string `json:"status"`
}

// planGraph is the part of the /graph answer read here. Edges name refs; a
// blocks edge runs from the blocker to the blocked item.
type planGraph struct {
	Nodes []struct {
		Ref        string `json:"ref"`
		Title      string `json:"title"`
		Status     string `json:"status"`
		IsTerminal bool   `json:"is_terminal"`
	} `json:"nodes"`
	Edges []struct {
		Source string `json:"source"`
		Target string `json:"target"`
		Type   string `json:"type"`
	} `json:"edges"`
}

// dispatchPlanProgress answers pad_plan_progress show from five existing REST
// reads. As in dispatchBoard, every read uses executeRequest, so each door
// applies its own visibility and this adds no other path to the data.
func (d *HTTPHandlerDispatcher) dispatchPlanProgress(ctx context.Context, input map[string]any, user *models.User) (*CallToolResult, error) {
	const key = "plan-progress show"
	workspace, _ := input["workspace"].(string)
	if workspace == "" {
		return noWorkspaceResult(ctx, d.Lister), nil
	}
	ref, _ := input["ref"].(string)
	if ref = strings.TrimSpace(ref); ref == "" {
		return validationFailedResult(key, "ref is required and must be a string", "Pass the ref of a plan or other parent item, e.g. PLAN-7."), nil
	}
	base := "/api/v1/workspaces/" + url.PathEscape(workspace)
	// read returns nil once decode has taken the door's answer, else the
	// error result to hand back.
	read := func(path, what string, decode func([]byte) error) *CallToolResult {
		res, err := d.executeRequest(ctx, key, user, http.MethodGet, base+path, nil)
		if err != nil {
			return dispatcherErrorResult(key, "execute request", err)
		}
		if res.IsError {
			return res
		}
		if err := decodeBoardText(res, decode); err != nil {
			return dispatcherErrorResult(key, "decode "+what, err)
		}
		return nil
	}

	var plan models.Item
	if failure := read("/items/"+url.PathEscape(ref), "item", func(raw []byte) error { return json.Unmarshal(raw, &plan) }); failure != nil {
		return failure, nil
	}
	// The doors below get the item's ID. Its ref changes if the plan moves to
	// another collection between two reads, and an item can lack one.
	itemPath := "/items/" + url.PathEscape(plan.ID)
	var progress planProgress
	if failure := read(itemPath+"/progress", "progress", func(raw []byte) error { return json.Unmarshal(raw, &progress) }); failure != nil {
		return failure, nil
	}
	var graph planGraph
	// Only the links into this plan's children: the whole workspace's graph
	// costs the same for a plan of three tasks as for the largest one.
	if failure := read("/graph?include_terminal=true&blocking_children_of="+url.QueryEscape(plan.ID), "graph", func(raw []byte) error { return json.Unmarshal(raw, &graph) }); failure != nil {
		return failure, nil
	}
	// More than the cap, so that the cut can keep the open work.
	var items []models.Item
	if failure := read(fmt.Sprintf("%s/children?summary=true&limit=%d", itemPath, planChildRead), "children", func(raw []byte) error { return json.Unmarshal(raw, &items) }); failure != nil {
		return failure, nil
	}
	var cols []models.Collection
	if failure := read("/collections", "collections", func(raw []byte) error { return json.Unmarshal(raw, &cols) }); failure != nil {
		return failure, nil
	}

	result := buildPlanProgress(plan, progress, graph, items, cols)
	result.Workspace = workspace
	return structuredResult(result, planProgressText(result)), nil
}

func buildPlanProgress(plan models.Item, progress planProgress, graph planGraph, items []models.Item, cols []models.Collection) planProgressResult {
	result := planProgressResult{Progress: progress, Counts: []planCount{}, Children: []planChild{}, References: []planReference{}}
	collections := make(map[string]models.Collection, len(cols))
	for _, c := range cols {
		collections[c.ID] = c
	}
	if len(items) > planChildLimit {
		items, result.Truncated = openWorkFirst(items, collections)[:planChildLimit], true
	}
	_, planTerminal, _ := planItemState(plan, collections)
	result.Plan = planSummary{Ref: plan.Ref, Title: plan.Title, Status: projectBoardItem(plan).Status, Terminal: planTerminal, Archived: plan.DeletedAt != nil}

	// known holds the state of every possible blocker. The graph and the
	// children are separate reads, so a returned child's own state wins.
	known := make(map[string]planBlocker, len(graph.Nodes))
	for _, n := range graph.Nodes {
		known[n.Ref] = planBlocker{Ref: n.Ref, Title: n.Title, Status: n.Status, Terminal: n.IsTerminal}
	}
	work := make(map[string]int, len(items)) // ref → index in result.Children
	hasWork := map[string]bool{}             // ids of the collections those are in
	for _, it := range items {
		row := projectBoardItem(it)
		reference, terminal, abandoned := planItemState(it, collections)
		known[row.Ref] = planBlocker{Ref: row.Ref, Title: row.Title, Status: row.Status, Terminal: terminal, InPlan: true}
		if reference {
			result.References = append(result.References, planReference{ID: row.ID, Ref: row.Ref, Title: row.Title, Status: row.Status})
			continue
		}
		work[row.Ref] = len(result.Children)
		hasWork[it.CollectionID] = true
		result.Children = append(result.Children, planChild{
			ID: row.ID, Ref: row.Ref, Title: row.Title, Status: row.Status,
			Terminal: terminal, Abandoned: abandoned, Assignee: row.Assignee, Blockers: []planBlocker{},
		})
	}

	blockedBy := make([][]int, len(result.Children))
	seen := map[[2]string]bool{}
	for _, e := range graph.Edges {
		target, ok := work[e.Target]
		link := [2]string{e.Source, e.Target}
		if e.Type != models.ItemLinkTypeBlocks || !ok || e.Source == e.Target || seen[link] {
			continue
		}
		seen[link] = true
		blocker, ok := known[e.Source]
		if !ok {
			continue
		}
		result.Children[target].Blockers = append(result.Children[target].Blockers, blocker)
		if source, ok := work[e.Source]; ok {
			blockedBy[target] = append(blockedBy[target], source)
		}
	}
	waves, hasCycle := planWaves(blockedBy)
	if hasCycle {
		// A closed task holds nothing up, so a cycle through one is none. The
		// last wave is what could not be placed: its closed tasks wait for
		// nothing, and what is still stuck after that is a cycle of open tasks.
		last := slices.Max(waves)
		for i, c := range result.Children {
			if c.Terminal && waves[i] == last {
				blockedBy[i] = nil
			}
		}
		waves, hasCycle = planWaves(blockedBy)
	}
	result.HasCycle = hasCycle
	for i := range result.Children {
		result.Children[i].Wave = waves[i]
		// The graph query has no order of its own. Sort, so that two polls of
		// an unchanged plan answer alike.
		slices.SortFunc(result.Children[i].Blockers, func(a, b planBlocker) int {
			if len(a.Ref) != len(b.Ref) {
				return len(a.Ref) - len(b.Ref)
			}
			return strings.Compare(a.Ref, b.Ref)
		})
	}
	// Stable: inside a wave the plan's manual order stays.
	slices.SortStableFunc(result.Children, func(a, b planChild) int { return a.Wave - b.Wave })
	result.Counts = planCounts(result.Children, planStatusOrder(cols, hasWork))
	return result
}

// openWorkFirst puts the open tasks before everything else. Each part keeps the
// plan's manual order.
func openWorkFirst(items []models.Item, collections map[string]models.Collection) []models.Item {
	open, rest := make([]models.Item, 0, len(items)), []models.Item{}
	for _, it := range items {
		if reference, terminal, _ := planItemState(it, collections); reference || terminal {
			rest = append(rest, it)
		} else {
			open = append(open, it)
		}
	}
	return append(open, rest...)
}

// planItemState judges one item by its own collection, as childProgressState
// does for the /progress door. A reference item (tracks_work false) is not
// work, whatever its status, so callers keep it out of counts and waves.
// abandoned, closed without delivering, implies terminal.
func planItemState(it models.Item, collections map[string]models.Collection) (reference, terminal, abandoned bool) {
	fields := map[string]any{}
	_ = json.Unmarshal([]byte(it.Fields), &fields)
	col, ok := collections[it.CollectionID]
	if !ok {
		// Created between the reads.
		status, _ := fields["status"].(string)
		return false, models.IsTerminalStatusDefault(status), models.IsAbandonedStatusDefault(status)
	}
	var schema models.CollectionSchema
	var settings models.CollectionSettings
	// Best effort, as buildDoneContextMap: what does not parse stays empty.
	_ = models.UnmarshalItemFieldSchema([]byte(col.Schema), &schema)
	_ = json.Unmarshal([]byte(col.Settings), &settings)
	return !models.CollectionTracksWorkJSON(col.Settings), models.IsTerminalItem(fields, schema, settings), models.IsAbandonedItem(fields, schema, settings)
}

// planWaves puts each task in the wave after the last task that blocks it,
// starting at 1. blockedBy[i] lists the tasks that block task i. Tasks in a
// cycle, and the tasks behind them, share one final wave.
func planWaves(blockedBy [][]int) (waves []int, hasCycle bool) {
	waves = make([]int, len(blockedBy))
	for placed, wave := 0, 1; placed < len(waves); wave++ {
		var free []int
		for i, blockers := range blockedBy {
			// A wave of 0 is a task not placed yet.
			if waves[i] == 0 && !slices.ContainsFunc(blockers, func(b int) bool { return waves[b] == 0 }) {
				free = append(free, i)
			}
		}
		if len(free) == 0 {
			for i := range waves {
				if waves[i] == 0 {
					waves[i] = wave
				}
			}
			return waves, true
		}
		for _, i := range free {
			waves[i] = wave
		}
		placed += len(free)
	}
	return waves, false
}

// planStatusOrder ranks status names by the schemas of the collections that
// have work in the plan: collections in the order /collections returns them,
// each one's statuses in its schema's order, and a name keeps its first place.
// Task states play no part, so a status does not move as tasks change.
func planStatusOrder(cols []models.Collection, hasWork map[string]bool) map[string]int {
	order := map[string]int{}
	for _, col := range cols {
		if !hasWork[col.ID] {
			continue
		}
		var schema models.CollectionSchema
		// Best effort, as in planItemState.
		_ = models.UnmarshalItemFieldSchema([]byte(col.Schema), &schema)
		for _, field := range schema.Fields {
			if field.Key != "status" {
				continue
			}
			for _, status := range field.Options {
				if _, ok := order[status]; !ok {
					order[status] = len(order)
				}
			}
		}
	}
	return order
}

// planCounts groups children by status, terminal and abandoned together: a
// collection can close items on another field, so one status can be both.
// Open entries come first, then delivered, then abandoned. Each group follows
// order, with statuses it does not list after those, by name.
func planCounts(children []planChild, order map[string]int) []planCount {
	counts := []planCount{}
	for _, c := range children {
		i := slices.IndexFunc(counts, func(n planCount) bool {
			return n.Status == c.Status && n.Terminal == c.Terminal && n.Abandoned == c.Abandoned
		})
		if i < 0 {
			i = len(counts)
			counts = append(counts, planCount{Status: c.Status, Terminal: c.Terminal, Abandoned: c.Abandoned})
		}
		counts[i].Count++
	}
	rank := func(n planCount) int {
		switch {
		case n.Abandoned:
			return 2
		case n.Terminal:
			return 1
		}
		return 0
	}
	position := func(status string) int {
		if i, ok := order[status]; ok {
			return i
		}
		return len(order)
	}
	slices.SortStableFunc(counts, func(a, b planCount) int {
		if d := rank(a) - rank(b); d != 0 {
			return d
		}
		if d := position(a.Status) - position(b.Status); d != 0 {
			return d
		}
		return strings.Compare(a.Status, b.Status)
	})
	return counts
}

// planProgressText is the same plan as readable lines, for a model whose host
// does not render the view.
func planProgressText(r planProgressResult) string {
	var b strings.Builder
	if r.Plan.Ref == "" {
		fmt.Fprintf(&b, "%s (%s)\n", planLine(r.Plan.Title), r.Workspace)
	} else {
		fmt.Fprintf(&b, "%s (%s): %s\n", r.Plan.Ref, r.Workspace, planLine(r.Plan.Title))
	}
	status := planStatusText(r.Plan.Status)
	if r.Plan.Archived {
		status += " (archived)"
	}
	fmt.Fprintf(&b, "Plan status: %s. ", status)
	if r.Progress.Total == 0 {
		b.WriteString("No work to count.\n")
	} else {
		fmt.Fprintf(&b, "%d/%d done.\n", r.Progress.Done, r.Progress.Total)
	}
	if len(r.Counts) > 0 {
		open := map[string]bool{}
		parts := make([]string, 0, len(r.Counts))
		for _, c := range r.Counts {
			label := planStatusText(c.Status)
			if !c.Terminal {
				open[c.Status] = true
			} else if open[c.Status] {
				// Open entries come first, so the open twin is already known.
				label += " (closed)"
			}
			label = fmt.Sprintf("%s %d", label, c.Count)
			if c.Abandoned {
				label += " (not counted)"
			}
			parts = append(parts, label)
		}
		fmt.Fprintf(&b, "By status: %s.\n", strings.Join(parts, ", "))
	}
	if r.HasCycle {
		b.WriteString("Some tasks block each other in a cycle. The last wave holds them and the tasks behind them.\n")
	}
	if r.Truncated {
		fmt.Fprintf(&b, "Only %d children are listed, open work first.\n", planChildLimit)
	}
	wave := 0
	for _, c := range r.Children {
		if c.Wave != wave {
			wave = c.Wave
			fmt.Fprintf(&b, "Wave %d:\n", wave)
		}
		fmt.Fprintf(&b, "  %s [%s] %s", c.Ref, planStatusText(c.Status), planLine(c.Title))
		if c.Assignee != "" {
			b.WriteString(", " + planLine(c.Assignee))
		}
		// A blocker with a row of its own is named by ref. One without has
		// no other line in this text, so its state and title go here. In a
		// cut list it may be a cut child, so the text cannot call it outside.
		where := "outside this plan"
		if r.Truncated {
			where = fmt.Sprintf("not in the %d listed", planChildLimit)
		}
		var open []string
		for _, blocker := range c.Blockers {
			// A closed task waits for nothing, and a closed blocker holds
			// nothing up.
			if c.Terminal || blocker.Terminal {
				continue
			}
			label := blocker.Ref
			if !blocker.InPlan {
				at := where
				if blocker.Ref == r.Plan.Ref {
					at = "this plan"
				}
				label += fmt.Sprintf(" (%s: %s, %s)", at, planStatusText(blocker.Status), planLine(blocker.Title))
			}
			open = append(open, label)
		}
		if len(open) > 0 {
			fmt.Fprintf(&b, " (blocked by %s)", strings.Join(open, ", "))
		}
		b.WriteString("\n")
	}
	if len(r.References) > 0 {
		fmt.Fprintf(&b, "References (%d):\n", len(r.References))
		for _, ref := range r.References {
			fmt.Fprintf(&b, "  %s [%s] %s\n", ref.Ref, planStatusText(ref.Status), planLine(ref.Title))
		}
	}
	return strings.TrimSuffix(b.String(), "\n")
}

func planStatusText(status string) string {
	if s := planLine(status); s != "" {
		return s
	}
	return "no status"
}

// planLine keeps caller text on one line, so a title with a line break cannot
// pass for another row.
func planLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
