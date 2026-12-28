package mcp

import (
	"context"
	"strings"

	"github.com/mark3labs/mcp-go/mcp"

	"github.com/PerpetualSoftware/pad/internal/hints"
)

const (
	padHintsEmitEnv    = "PAD_HINTS_EMIT"
	padMCPStdioEnv     = "PAD_MCP_STDIO"      // read by internal/cli calledByStdioMCP
	padMCPBodyLinesEnv = "PAD_MCP_BODY_LINES" // read by cmd/pad showsWholeBody
	padNextLinePrefix  = "pad-next: "
	padNextStepsHeader = "X-Pad-Next-Steps"
)

type nextStepsWantedKey struct{}

type nextStepsSuppressedKey struct{}

// withoutNextSteps marks ctx so a dispatcher does not opt into next-step hints:
// the caller discards them (pad_item get with lines).
func withoutNextSteps(ctx context.Context) context.Context {
	return context.WithValue(ctx, nextStepsSuppressedKey{}, true)
}

func nextStepsSuppressed(ctx context.Context) bool {
	v, _ := ctx.Value(nextStepsSuppressedKey{}).(bool)
	return v
}

type bodyLinesKey struct{}

// withBodyLines marks ctx with the line range the caller will see of a full
// item read (pad_item get with lines).
func withBodyLines(ctx context.Context, lines string) context.Context {
	return context.WithValue(ctx, bodyLinesKey{}, lines)
}

func bodyLines(ctx context.Context) string {
	v, _ := ctx.Value(bodyLinesKey{}).(string)
	return v
}

// withNextStepsWanted marks ctx so HTTPHandlerDispatcher requests
// X-Pad-Hints: next and decodes X-Pad-Next-Steps on the response.
func withNextStepsWanted(ctx context.Context) context.Context {
	return context.WithValue(ctx, nextStepsWantedKey{}, true)
}

func nextStepsWanted(ctx context.Context) bool {
	v, _ := ctx.Value(nextStepsWantedKey{}).(bool)
	return v
}

// withEnvVar returns a copy of env with key=value replacing any prior entry
// for key.
func withEnvVar(env []string, key, value string) []string {
	prefix := key + "="
	out := make([]string, 0, len(env)+1)
	for _, entry := range env {
		if strings.HasPrefix(entry, prefix) {
			continue
		}
		out = append(out, entry)
	}
	return append(out, prefix+value)
}

// parsePadNextStderr extracts ONLY the last stderr line starting with the exact
// prefix "pad-next: ", decodes it through hints.DecodeHeader (which sanitizes),
// and renders each step with hints.RenderMCP. Raw stderr text is never returned.
func parsePadNextStderr(stderr string) []string {
	var lastPayload string
	found := false
	for _, line := range strings.Split(stderr, "\n") {
		line = strings.TrimSuffix(line, "\r")
		if payload, ok := strings.CutPrefix(line, padNextLinePrefix); ok {
			lastPayload = payload
			found = true
		}
	}
	if !found {
		return nil
	}
	return renderNextStepsFromHeader(lastPayload)
}

// renderNextStepsFromHeader decodes an X-Pad-Next-Steps JSON value, validates
// the workspace slug and steps, and renders each step in MCP param form.
func renderNextStepsFromHeader(raw string) []string {
	ns := hints.DecodeHeader(raw)
	if ns == nil || !hints.ValidWorkspaceSlug(ns.WS) {
		return nil
	}
	out := make([]string, 0, len(ns.Next))
	for _, step := range ns.Next {
		if rendered := hints.RenderMCP(step, ns.WS); rendered != "" {
			out = append(out, rendered)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// attachNextSteps places rendered next_steps on a successful structured result.
func attachNextSteps(res *CallToolResult, steps []string) *CallToolResult {
	if res == nil || res.IsError || len(steps) == 0 {
		return res
	}
	obj, ok := res.StructuredContent.(map[string]any)
	if !ok {
		return res
	}
	obj["next_steps"] = steps
	return res
}

// appendNextStepsText appends a single trailing `Next: a | b | c` text block
// when res carries structured next_steps.
func appendNextStepsText(res *CallToolResult) *CallToolResult {
	if res == nil || res.IsError {
		return res
	}
	obj, ok := res.StructuredContent.(map[string]any)
	if !ok {
		return res
	}
	steps := extractNextStepsStrings(obj["next_steps"])
	if len(steps) == 0 {
		return res
	}
	res.Content = append(res.Content, mcp.NewTextContent("Next: "+strings.Join(steps, " | ")))
	return res
}

// floorNextStepCounts marks the leading count of each rendered list step as a
// floor ("3" becomes "3+"). markItemListTruncation calls it when it trims the
// probe row: the server counted that row, and more rows exist than the page
// shows. Every list action RenderMCP produces on a non-empty page (deps,
// list_status, assign) starts with its count; TestFloorNextStepCounts pins it.
func floorNextStepCounts(steps []string) []string {
	out := make([]string, len(steps))
	for i, s := range steps {
		j := 0
		for j < len(s) && s[j] >= '0' && s[j] <= '9' {
			j++
		}
		if j > 0 && (j == len(s) || s[j] != '+') {
			s = s[:j] + "+" + s[j:]
		}
		out[i] = s
	}
	return out
}

func extractNextStepsStrings(raw any) []string {
	switch v := raw.(type) {
	case []string:
		if len(v) == 0 {
			return nil
		}
		return v
	case []any:
		out := make([]string, 0, len(v))
		for _, elem := range v {
			if s, ok := elem.(string); ok && s != "" {
				out = append(out, s)
			}
		}
		if len(out) == 0 {
			return nil
		}
		return out
	default:
		return nil
	}
}
