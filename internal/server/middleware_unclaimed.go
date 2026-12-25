package server

import (
	"log/slog"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/PerpetualSoftware/pad/internal/logging"
	"github.com/PerpetualSoftware/pad/internal/models"
)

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

// unclaimedAllowedRoutes is the complete list of mutating routes an unclaimed
// account may call, keyed "METHOD pattern" by the router's own pattern. Every
// other mutating route is refused, including one added later: a new route is
// locked until it is classified here, and TestUnclaimedGate_RoutePolicyGolden
// fails until it is.
//
// What is here is content in the account's own workspace: items, comments,
// collections, views, documents, attachments, roles, reminders and the
// workspace's own name and settings (PATCH /workspaces/{slug} takes no slug).
// What is not: members, invitations, grants, share links, tokens, webhooks,
// apps, imports from a URL, chat, calendar feeds, push devices, new
// workspaces, the slug rename (a rename claims a global slug), playbook
// matching (a paid provider call), and every account change.
var unclaimedAllowedRoutes = map[string]bool{
	// The one account route an unclaimed account calls on purpose.
	"POST /api/v1/agent-signup/claim-link": true,
	// Exposed-key revocation (TASK-3868) is mounted outside this gate and
	// acts only on the key it is sent, never as its caller, so it is open to
	// anyone, an unclaimed account included.
	"POST /api/v1/credentials/revoke":        true,
	"POST /api/v1/credentials/revoke/github": true,
	// Ending the request or the account; harmless (an unclaimed account has
	// no session, and delete-account needs one).
	"POST /api/v1/auth/delete-account":                                                 true,
	"POST /api/v1/auth/logout":                                                         true,
	"PUT /api/v1/me/ui-dismissals/{key}":                                               true,
	"POST /api/v1/sessions/activity":                                                   true,
	"DELETE /api/v1/workspaces/{slug}/":                                                true,
	"PATCH /api/v1/workspaces/{slug}/":                                                 true,
	"POST /api/v1/workspaces/{slug}/agent-roles/":                                      true,
	"DELETE /api/v1/workspaces/{slug}/agent-roles/{roleID}/":                           true,
	"PATCH /api/v1/workspaces/{slug}/agent-roles/{roleID}/":                            true,
	"DELETE /api/v1/workspaces/{slug}/agent-roles/{roleID}/park":                       true,
	"PUT /api/v1/workspaces/{slug}/agent-roles/{roleID}/park":                          true,
	"POST /api/v1/workspaces/{slug}/archived-collections/{collRef}/restore":            true,
	"POST /api/v1/workspaces/{slug}/attachments":                                       true,
	"DELETE /api/v1/workspaces/{slug}/attachments/{attachmentID}":                      true,
	"PATCH /api/v1/workspaces/{slug}/attachments/{attachmentID}":                       true,
	"POST /api/v1/workspaces/{slug}/attachments/{attachmentID}/attach":                 true,
	"POST /api/v1/workspaces/{slug}/attachments/{attachmentID}/restore":                true,
	"POST /api/v1/workspaces/{slug}/attachments/{attachmentID}/transform":              true,
	"POST /api/v1/workspaces/{slug}/collections/":                                      true,
	"DELETE /api/v1/workspaces/{slug}/collections/{collSlug}/":                         true,
	"PATCH /api/v1/workspaces/{slug}/collections/{collSlug}/":                          true,
	"POST /api/v1/workspaces/{slug}/collections/{collSlug}/items":                      true,
	"POST /api/v1/workspaces/{slug}/collections/{collSlug}/views":                      true,
	"DELETE /api/v1/workspaces/{slug}/collections/{collSlug}/views/{viewID}/":          true,
	"PATCH /api/v1/workspaces/{slug}/collections/{collSlug}/views/{viewID}/":           true,
	"DELETE /api/v1/workspaces/{slug}/comments/{commentID}/":                           true,
	"PATCH /api/v1/workspaces/{slug}/comments/{commentID}/":                            true,
	"POST /api/v1/workspaces/{slug}/comments/{commentID}/reactions":                    true,
	"DELETE /api/v1/workspaces/{slug}/comments/{commentID}/reactions/{emoji}":          true,
	"POST /api/v1/workspaces/{slug}/comments/{commentID}/replies":                      true,
	"DELETE /api/v1/workspaces/{slug}/commitment-gates/{gateID}":                       true,
	"DELETE /api/v1/workspaces/{slug}/commitment-links/{linkID}":                       true,
	"PATCH /api/v1/workspaces/{slug}/commitment-links/{linkID}":                        true,
	"POST /api/v1/workspaces/{slug}/documents/":                                        true,
	"DELETE /api/v1/workspaces/{slug}/documents/{docID}/":                              true,
	"PATCH /api/v1/workspaces/{slug}/documents/{docID}/":                               true,
	"POST /api/v1/workspaces/{slug}/documents/{docID}/restore":                         true,
	"POST /api/v1/workspaces/{slug}/import-artifact":                                   true,
	"POST /api/v1/workspaces/{slug}/items/bulk":                                        true,
	"PUT /api/v1/workspaces/{slug}/items/sort-order":                                   true,
	"DELETE /api/v1/workspaces/{slug}/items/{itemSlug}/":                               true,
	"PATCH /api/v1/workspaces/{slug}/items/{itemSlug}/":                                true,
	"POST /api/v1/workspaces/{slug}/items/{itemSlug}/builtin/update":                   true,
	"POST /api/v1/workspaces/{slug}/items/{itemSlug}/claim":                            true,
	"DELETE /api/v1/workspaces/{slug}/items/{itemSlug}/collab-set-aside":               true,
	"POST /api/v1/workspaces/{slug}/items/{itemSlug}/collab-watermark":                 true,
	"POST /api/v1/workspaces/{slug}/items/{itemSlug}/comments":                         true,
	"DELETE /api/v1/workspaces/{slug}/items/{itemSlug}/comments/{commentID}":           true,
	"PATCH /api/v1/workspaces/{slug}/items/{itemSlug}/comments/{commentID}":            true,
	"DELETE /api/v1/workspaces/{slug}/items/{itemSlug}/commitment":                     true,
	"PATCH /api/v1/workspaces/{slug}/items/{itemSlug}/commitment":                      true,
	"POST /api/v1/workspaces/{slug}/items/{itemSlug}/commitment":                       true,
	"DELETE /api/v1/workspaces/{slug}/items/{itemSlug}/commitment/children/{childRef}": true,
	"PUT /api/v1/workspaces/{slug}/items/{itemSlug}/commitment/children/{childRef}":    true,
	"POST /api/v1/workspaces/{slug}/items/{itemSlug}/commitment/dismiss-ended":         true,
	"DELETE /api/v1/workspaces/{slug}/items/{itemSlug}/commitment/forecast":            true,
	"PUT /api/v1/workspaces/{slug}/items/{itemSlug}/commitment/forecast":               true,
	"POST /api/v1/workspaces/{slug}/items/{itemSlug}/commitment/gates":                 true,
	"POST /api/v1/workspaces/{slug}/items/{itemSlug}/commitment/links":                 true,
	"POST /api/v1/workspaces/{slug}/items/{itemSlug}/commitment/move":                  true,
	"POST /api/v1/workspaces/{slug}/items/{itemSlug}/commitment/move-preview":          true,
	"POST /api/v1/workspaces/{slug}/items/{itemSlug}/commitment/renegotiate":           true,
	"POST /api/v1/workspaces/{slug}/items/{itemSlug}/commitment/reopen":                true,
	"POST /api/v1/workspaces/{slug}/items/{itemSlug}/commitment/resolve":               true,
	"POST /api/v1/workspaces/{slug}/items/{itemSlug}/copy":                             true,
	"POST /api/v1/workspaces/{slug}/items/{itemSlug}/copy/preflight":                   true,
	"POST /api/v1/workspaces/{slug}/items/{itemSlug}/links":                            true,
	"POST /api/v1/workspaces/{slug}/items/{itemSlug}/move":                             true,
	"DELETE /api/v1/workspaces/{slug}/items/{itemSlug}/needs/not-mine":                 true,
	"PUT /api/v1/workspaces/{slug}/items/{itemSlug}/needs/not-mine":                    true,
	"DELETE /api/v1/workspaces/{slug}/items/{itemSlug}/needs/snooze":                   true,
	"PUT /api/v1/workspaces/{slug}/items/{itemSlug}/needs/snooze":                      true,
	"POST /api/v1/workspaces/{slug}/items/{itemSlug}/patch":                            true,
	"POST /api/v1/workspaces/{slug}/items/{itemSlug}/release":                          true,
	"POST /api/v1/workspaces/{slug}/items/{itemSlug}/reminders":                        true,
	"POST /api/v1/workspaces/{slug}/items/{itemSlug}/reminders/ack":                    true,
	"POST /api/v1/workspaces/{slug}/items/{itemSlug}/restore":                          true,
	"DELETE /api/v1/workspaces/{slug}/items/{itemSlug}/star":                           true,
	"POST /api/v1/workspaces/{slug}/items/{itemSlug}/star":                             true,
	"POST /api/v1/workspaces/{slug}/items/{itemSlug}/verifications":                    true,
	"POST /api/v1/workspaces/{slug}/items/{itemSlug}/versions/{versionID}/restore":     true,
	"DELETE /api/v1/workspaces/{slug}/items/{itemSlug}/watch":                          true,
	"POST /api/v1/workspaces/{slug}/items/{itemSlug}/watch":                            true,
	"POST /api/v1/workspaces/{slug}/library/activate":                                  true,
	"DELETE /api/v1/workspaces/{slug}/links/{linkID}":                                  true,
	"PUT /api/v1/workspaces/{slug}/me/seen":                                            true,
	"POST /api/v1/workspaces/{slug}/playbooks/{ref}/run":                               true,
	"DELETE /api/v1/workspaces/{slug}/reminders/{reminderID}":                          true,
	"PATCH /api/v1/workspaces/{slug}/reminders/{reminderID}":                           true,
	"POST /api/v1/workspaces/{slug}/reminders/{reminderID}/ack":                        true,
	"PUT /api/v1/workspaces/{slug}/report/layout":                                      true,
	"POST /api/v1/workspaces/{slug}/restore":                                           true,
	"PUT /api/v1/workspaces/{slug}/roles/board/lane-order":                             true,
	"PUT /api/v1/workspaces/{slug}/roles/board/reorder":                                true,
}

// unclaimedRoutePattern is the pattern the router dispatches method and path
// to, or "" when none matches. path is the escaped path chi routes on
// (RawPath when set), so an encoded, doubled or trailing-slash spelling is
// classified as the route it reaches, or as none.
//
// chi's Find answers a path that ends at a mount point (".../{itemSlug}")
// with the mount's own pattern, where the dispatch goes on to the subrouter's
// "/" route. That route is the one classified: when the path plus a slash
// finds exactly the pattern plus a slash, the pattern is that leaf.
func (s *Server) unclaimedRoutePattern(method, path string) string {
	if s.router == nil {
		return ""
	}
	find := func(p string) string {
		return strings.ReplaceAll(s.router.Find(chi.NewRouteContext(), method, p), "/*/", "/")
	}
	pattern := find(path)
	if pattern != "" && !strings.HasSuffix(pattern, "/") && !strings.HasSuffix(path, "/") {
		if leaf := find(path + "/"); leaf == pattern+"/" {
			return leaf
		}
	}
	return pattern
}

// UnclaimedRequestBlocked reports whether a request from user must be
// refused by the unclaimed-account gate: user is unclaimed, the method
// mutates, and the route it reaches is not in unclaimedAllowedRoutes. A
// path that reaches no route is refused too. Reads pass. path may carry a
// query, as the MCP dispatcher builds it; the remote MCP hook is wired here.
func (s *Server) UnclaimedRequestBlocked(user *models.User, method, path string) bool {
	if !user.IsUnclaimed() || !isMutatingMethod(method) {
		return false
	}
	if i := strings.IndexByte(path, '?'); i >= 0 {
		path = path[:i]
	}
	return !unclaimedAllowedRoutes[method+" "+s.unclaimedRoutePattern(method, path)]
}

// RequireClaimedAccount is the unclaimed-account gate on /api/v1, mounted
// right before RequireAuth, so the agent's pinned token hears
// account_unclaimed (the reason that names the fix) rather than the pin's
// refusal for a route outside its workspace. It is keyed on the user, not on how the
// request authenticated, so the agent's pinned token and a synthesized MCP
// request pass the same check, and it runs in every mode. It also charges
// the account's own buckets: UnclaimedAPI on every request and
// UnclaimedWrite on a mutating one.
func (s *Server) RequireClaimedAccount(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user := currentUser(r)
		if !user.IsUnclaimed() {
			next.ServeHTTP(w, r)
			return
		}
		path := r.URL.RawPath
		if path == "" {
			path = r.URL.Path
		}
		if s.UnclaimedRequestBlocked(user, r.Method, path) {
			writeAccountUnclaimed(w, "do this")
			return
		}
		if rl := s.rateLimiters; rl != nil {
			limiter := rl.UnclaimedAPI
			if isMutatingMethod(r.Method) {
				limiter = rl.UnclaimedWrite
			}
			if limiter != nil && !limiter.allow("user:"+user.ID) {
				slog.Warn("rate limited", "key", "user:"+user.ID, "path", logging.RedactPath(r.URL.Path), "limiter", "unclaimed")
				writeRateLimitResponse(w, limiter.config)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}
