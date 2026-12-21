package main

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/PerpetualSoftware/pad/internal/hints"
)

// printNextSteps emits advisory follow-up hints to stderr after command output.
// When PAD_HINTS_EMIT=json is set (used by the stdio MCP dispatcher), it emits
// a single machine-readable `pad-next: <header JSON>` line instead of `Next:` lines.
func printNextSteps(next *hints.NextSet) {
	writeNextSteps(os.Stderr, next)
}

func writeNextSteps(w io.Writer, next *hints.NextSet) {
	if next == nil || len(next.Next) == 0 || hintsDisabled() {
		return
	}
	steps := hints.Sanitize(next.Next)
	if len(steps) == 0 {
		return
	}
	if strings.EqualFold(strings.TrimSpace(os.Getenv("PAD_HINTS_EMIT")), "json") {
		if encoded, ok := hints.EncodeHeader(hints.NextSet{WS: next.WS, Next: steps}); ok {
			fmt.Fprintf(w, "pad-next: %s\n", encoded)
		}
		return
	}
	for _, step := range steps {
		if line := hints.RenderCLI(step, workspaceFlag); line != "" {
			fmt.Fprintf(w, "Next: %s\n", line)
		}
	}
}
