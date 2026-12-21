package hints

import (
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf16"
)

const (
	// Closed action set for advisory next-step hints.
	ActionCreate       = "create"
	ActionDeps         = "deps"
	ActionListStatus   = "list_status"
	ActionAssign       = "assign"
	ActionListChildren = "list_children"
	ActionComments     = "comments"
	ActionShowParent   = "show_parent"

	maxNextSteps       = 3
	maxArgValueBytes   = 64
	maxHeaderBytes     = 1024
	maxDecodeInputSize = 8192
)

var (
	reSafeArgValue = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
	reSafeWSFlag   = regexp.MustCompile(`^[A-Za-z0-9._:-]+$`)
)

// Next describes one advisory follow-up step for an item list or item show.
type Next struct {
	Action string            `json:"action"`
	Count  int               `json:"count,omitempty"`
	Floor  bool              `json:"floor,omitempty"`
	Args   map[string]string `json:"args,omitempty"`
}

// NextSet is the wire payload carried in X-Pad-Next-Steps and pad-next lines.
type NextSet struct {
	WS   string `json:"ws"`
	Next []Next `json:"next"`
}

// ListInput holds pre-aggregated, visibility-filtered counts for SelectList.
type ListInput struct {
	Collection            string
	RowCount              int
	Offset                int
	HasMore               bool
	Unfiltered            bool
	HasStatusFilter       bool
	HasAssignOrRoleFilter bool
	CanCreate             bool
	BlockedCount          int
	FirstBlockedRef       string
	TopActiveStatus       string
	TopActiveStatusCount  int
	UnassignedCount       int
}

// ShowInput holds visibility-filtered facts for SelectShow.
type ShowInput struct {
	ItemRef           string
	Archived          bool
	OpenBlockers      int
	OpenBlockersFloor bool
	OpenChildren      int
	OpenChildrenFloor bool
	CommentCount      int
	ParentRef         string
}

// SelectList chooses up to 3 advisory next steps for an item list response.
func SelectList(in ListInput) []Next {
	if in.Collection != "" && in.RowCount == 0 && in.Offset == 0 && in.Unfiltered && in.CanCreate {
		return Sanitize([]Next{{
			Action: ActionCreate,
			Args:   map[string]string{"collection": in.Collection},
		}})
	}

	floor := in.Offset > 0 || in.HasMore
	var steps []Next

	if in.BlockedCount > 0 && in.FirstBlockedRef != "" {
		steps = append(steps, Next{
			Action: ActionDeps,
			Count:  in.BlockedCount,
			Floor:  floor,
			Args: map[string]string{
				"ref":   in.FirstBlockedRef,
				"scope": "list",
			},
		})
	}

	if in.Unfiltered && !in.HasStatusFilter && in.TopActiveStatus != "" && in.TopActiveStatusCount > 0 && in.TopActiveStatusCount < in.RowCount {
		args := map[string]string{"status": in.TopActiveStatus}
		if in.Collection != "" {
			args["collection"] = in.Collection
		}
		steps = append(steps, Next{
			Action: ActionListStatus,
			Count:  in.TopActiveStatusCount,
			Floor:  floor,
			Args:   args,
		})
	}

	if !in.HasAssignOrRoleFilter && in.UnassignedCount > 0 {
		steps = append(steps, Next{
			Action: ActionAssign,
			Count:  in.UnassignedCount,
			Floor:  floor,
		})
	}

	return Sanitize(steps)
}

// SelectShow chooses up to 3 advisory next steps for an item show response.
func SelectShow(in ShowInput) []Next {
	if in.Archived || in.ItemRef == "" {
		return nil
	}

	var steps []Next

	if in.OpenBlockers > 0 {
		steps = append(steps, Next{
			Action: ActionDeps,
			Count:  in.OpenBlockers,
			Floor:  in.OpenBlockersFloor,
			Args: map[string]string{
				"ref":   in.ItemRef,
				"scope": "show",
			},
		})
	}

	if in.OpenChildren > 0 {
		steps = append(steps, Next{
			Action: ActionListChildren,
			Count:  in.OpenChildren,
			Floor:  in.OpenChildrenFloor,
			Args:   map[string]string{"parent": in.ItemRef},
		})
	}

	if in.CommentCount > 0 {
		steps = append(steps, Next{
			Action: ActionComments,
			Count:  in.CommentCount,
			Args:   map[string]string{"ref": in.ItemRef},
		})
	}

	if in.ParentRef != "" {
		steps = append(steps, Next{
			Action: ActionShowParent,
			Args:   map[string]string{"ref": in.ParentRef},
		})
	}

	return Sanitize(steps)
}

// ValidWorkspaceSlug reports whether ws is safe to render into an MCP hint.
func ValidWorkspaceSlug(ws string) bool {
	return validArgValue(ws)
}

func validArgValue(v string) bool {
	return len(v) > 0 && len(v) <= maxArgValueBytes && reSafeArgValue.MatchString(v)
}

// Sanitize filters steps to the closed action set, validates every arg value
// against ^[A-Za-z0-9._-]+$ and the 64-byte limit, checks required action args,
// and caps the slice at 3 steps.
func Sanitize(steps []Next) []Next {
	if len(steps) == 0 {
		return nil
	}
	out := make([]Next, 0, min(len(steps), maxNextSteps))
	for _, s := range steps {
		if !isValidStep(s) {
			continue
		}
		cp := s
		if len(s.Args) > 0 {
			cp.Args = maps.Clone(s.Args)
		} else {
			cp.Args = nil
		}
		out = append(out, cp)
		if len(out) == maxNextSteps {
			break
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func isValidStep(s Next) bool {
	for _, v := range s.Args {
		if !validArgValue(v) {
			return false
		}
	}
	switch s.Action {
	case ActionCreate:
		return s.Args["collection"] != ""
	case ActionDeps:
		if s.Count <= 0 || s.Args["ref"] == "" {
			return false
		}
		if scope, ok := s.Args["scope"]; ok && scope != "list" && scope != "show" {
			return false
		}
		return true
	case ActionListStatus:
		return s.Count > 0 && s.Args["status"] != ""
	case ActionAssign:
		return s.Count > 0
	case ActionListChildren:
		return s.Count > 0 && s.Args["parent"] != ""
	case ActionComments:
		return s.Count > 0 && s.Args["ref"] != ""
	case ActionShowParent:
		return s.Args["ref"] != ""
	default:
		return false
	}
}

func formatCount(count int, floor bool) string {
	if floor {
		return strconv.Itoa(count) + "+"
	}
	return strconv.Itoa(count)
}

func cliWorkspaceSuffix(wsFlag string) string {
	if wsFlag == "" {
		return ""
	}
	if reSafeWSFlag.MatchString(wsFlag) {
		return " --workspace " + wsFlag
	}
	quoted := "'" + strings.ReplaceAll(wsFlag, "'", `'\''`) + "'"
	return " --workspace " + quoted
}

// RenderCLI formats a single Next step for human/agent stderr output on the CLI.
// wsFlag is appended as --workspace <ws> only when non-empty (and never on assign).
func RenderCLI(n Next, wsFlag string) string {
	if !isValidStep(n) {
		return ""
	}
	ws := cliWorkspaceSuffix(wsFlag)
	cnt := formatCount(n.Count, n.Floor)

	switch n.Action {
	case ActionCreate:
		coll := n.Args["collection"]
		return fmt.Sprintf("0 open in %s: pad item create %s \"<title>\"%s", coll, coll, ws)
	case ActionDeps:
		ref := n.Args["ref"]
		if n.Args["scope"] == "show" {
			return fmt.Sprintf("blocked by %s open: pad item deps %s%s", cnt, ref, ws)
		}
		return fmt.Sprintf("%s blocked; first: pad item deps %s%s", cnt, ref, ws)
	case ActionListStatus:
		status := n.Args["status"]
		if coll := n.Args["collection"]; coll != "" {
			return fmt.Sprintf("%s %s: pad item list %s --status %s%s", cnt, status, coll, status, ws)
		}
		return fmt.Sprintf("%s %s: pad item list --status %s%s", cnt, status, status, ws)
	case ActionAssign:
		return fmt.Sprintf("%s unassigned (action: assign)", cnt)
	case ActionListChildren:
		parent := n.Args["parent"]
		noun := "open children"
		if n.Count == 1 && !n.Floor {
			noun = "open child"
		}
		return fmt.Sprintf("%s %s: pad item list --parent %s%s", cnt, noun, parent, ws)
	case ActionComments:
		ref := n.Args["ref"]
		noun := "comments"
		if n.Count == 1 && !n.Floor {
			noun = "comment"
		}
		return fmt.Sprintf("%s %s: pad item comments %s%s", cnt, noun, ref, ws)
	case ActionShowParent:
		return fmt.Sprintf("parent: pad item show %s%s", n.Args["ref"], ws)
	default:
		return ""
	}
}

// RenderMCP formats a single Next step for MCP responses. Returns "" when n is
// invalid or ws fails workspace-slug validation.
func RenderMCP(n Next, ws string) string {
	if !ValidWorkspaceSlug(ws) || !isValidStep(n) {
		return ""
	}
	cnt := formatCount(n.Count, n.Floor)

	switch n.Action {
	case ActionCreate:
		coll := n.Args["collection"]
		return fmt.Sprintf("0 open in %s: pad_item action=create workspace=%s collection=%s title=<title>", coll, ws, coll)
	case ActionDeps:
		ref := n.Args["ref"]
		if n.Args["scope"] == "show" {
			return fmt.Sprintf("blocked by %s open: pad_item action=deps workspace=%s ref=%s", cnt, ws, ref)
		}
		return fmt.Sprintf("%s blocked; first: pad_item action=deps workspace=%s ref=%s", cnt, ws, ref)
	case ActionListStatus:
		status := n.Args["status"]
		if coll := n.Args["collection"]; coll != "" {
			return fmt.Sprintf("%s %s: pad_item action=list workspace=%s collection=%s status=%s", cnt, status, ws, coll, status)
		}
		return fmt.Sprintf("%s %s: pad_item action=list workspace=%s status=%s", cnt, status, ws, status)
	case ActionAssign:
		return fmt.Sprintf("%s unassigned (action: assign)", cnt)
	case ActionListChildren:
		parent := n.Args["parent"]
		noun := "open children"
		if n.Count == 1 && !n.Floor {
			noun = "open child"
		}
		return fmt.Sprintf("%s %s: pad_item action=list workspace=%s parent=%s", cnt, noun, ws, parent)
	case ActionComments:
		ref := n.Args["ref"]
		noun := "comments"
		if n.Count == 1 && !n.Floor {
			noun = "comment"
		}
		return fmt.Sprintf("%s %s: pad_item action=list-comments workspace=%s ref=%s", cnt, noun, ws, ref)
	case ActionShowParent:
		return fmt.Sprintf("parent: pad_item action=get workspace=%s ref=%s", ws, n.Args["ref"])
	default:
		return ""
	}
}

// EncodeHeader serializes ns into an ASCII-only JSON header value with every
// non-ASCII rune escaped as \uXXXX. Returns ok=false when no valid steps remain
// or when the encoded value exceeds 1024 bytes.
func EncodeHeader(ns NextSet) (string, bool) {
	clean := Sanitize(ns.Next)
	if len(clean) == 0 {
		return "", false
	}
	raw, err := json.Marshal(NextSet{WS: ns.WS, Next: clean})
	if err != nil {
		return "", false
	}
	escaped := escapeNonASCIIJSON(string(raw))
	if len(escaped) > maxHeaderBytes {
		return "", false
	}
	return escaped, true
}

func escapeNonASCIIJSON(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r < 0x80 {
			b.WriteRune(r)
			continue
		}
		if r <= 0xffff {
			fmt.Fprintf(&b, `\u%04x`, r)
			continue
		}
		r1, r2 := utf16.EncodeRune(r)
		fmt.Fprintf(&b, `\u%04x\u%04x`, r1, r2)
	}
	return b.String()
}

// DecodeHeader parses an X-Pad-Next-Steps header or pad-next payload and
// validates its steps through Sanitize. Malformed or empty inputs return nil.
func DecodeHeader(raw string) *NextSet {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > maxDecodeInputSize {
		return nil
	}
	var ns NextSet
	if err := json.Unmarshal([]byte(trimmed), &ns); err != nil {
		return nil
	}
	ns.Next = Sanitize(ns.Next)
	if len(ns.Next) == 0 {
		return nil
	}
	return &ns
}
