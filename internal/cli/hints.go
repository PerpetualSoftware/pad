package cli

import (
	"os"
	"strings"
	"sync"
)

var (
	hintsHookMu sync.RWMutex
	hintsHook   func() bool
)

// SetHintsDisabledHook registers a process-level predicate (used by cmd/pad
// to report --no-hints) consulted alongside PAD_NO_HINTS.
func SetHintsDisabledHook(fn func() bool) {
	hintsHookMu.Lock()
	hintsHook = fn
	hintsHookMu.Unlock()
}

// HintsDisabledByEnv reports whether PAD_NO_HINTS disables recovery hints
// (1, true, yes, case-insensitive).
func HintsDisabledByEnv() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("PAD_NO_HINTS"))) {
	case "1", "true", "yes":
		return true
	default:
		return false
	}
}

// HintsDisabled reports whether recovery hints are disabled by environment
// variable or by a registered CLI hook.
func HintsDisabled() bool {
	if HintsDisabledByEnv() {
		return true
	}
	hintsHookMu.RLock()
	fn := hintsHook
	hintsHookMu.RUnlock()
	return fn != nil && fn()
}
