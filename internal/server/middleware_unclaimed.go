package server

import "net/http"

// Unclaimed accounts (TASK-4930): an account an agent signed up for itself,
// which no person has claimed yet. It holds one workspace and one token
// pinned to it, and may write content there and nothing else.

// writeAccountUnclaimed is the one refusal every unclaimed-account gate
// writes: 403, code account_unclaimed, with the same value as details.reason
// so MCP reports permission_denied with that reason on both transports.
// action completes "Ask your human to claim this account to ...".
func writeAccountUnclaimed(w http.ResponseWriter, action string) {
	writeForbidden(w, "account_unclaimed",
		"This account is unclaimed. Ask your human to claim this account to "+action+".",
		"account_unclaimed")
}
