package server

import (
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/go-chi/chi/v5"
)

// refResolverRefPattern matches the wiki-link ref shape: a letter-led
// alphanumeric prefix, a hyphen, and a positive integer. Mirrors the
// renderer's client-side regex so a 404 here is congruent with what the
// editor renders as a broken link. Anchored to reject ambiguous inputs
// before any DB lookup (the validator runs BEFORE workspace resolution,
// so a malformed REF can't reveal whether the workspace exists).
var refResolverRefPattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9]*-\d+$`)

// handleResolveCrossWorkspaceRef implements IDEA-1492's resolver route.
//
//	GET /-/r/{workspace}/{REF}
//
// The `/-/r/` prefix is structurally impossible to collide with any
// page route under /{username}/{workspace}/{collection}/... because
// username and collection slugs both require a leading letter. This
// shape sidesteps a collision with pre-existing `ref`-slugged
// collections in upgraded workspaces, without a migration.
//
// 404 cases (in order of evaluation):
//
//  1. REF doesn't match the wiki-link pattern. Rejected before the DB hit
//     so anonymous probes can't enumerate workspace existence by ref shape.
//  2. Workspace slug doesn't resolve, OR resolves but the current viewer
//     lacks access. We deliberately return 404 (not 403) — the brief calls
//     for "don't leak workspace existence", so members of a different
//     workspace see the same response as anonymous viewers.
//  3. Ref resolves to no item in the target workspace.
//  4. The item's collection isn't visible to the viewer.
//  5. The workspace's owner has no username on record — the canonical
//     redirect target requires one, and `"/" + "" + "/" + slug + …`
//     would produce a protocol-relative URL (`//slug/…`) the browser
//     interprets as a network-path reference. Returning 404 here is
//     safer than emitting a broken redirect.
func (s *Server) handleResolveCrossWorkspaceRef(w http.ResponseWriter, r *http.Request) {
	workspaceSlug := chi.URLParam(r, "workspace")
	ref := chi.URLParam(r, "ref")

	// 1. Validate REF shape FIRST — cheap, no DB hit, and doesn't leak
	//    whether the workspace exists. A malformed REF on a real workspace
	//    looks the same as a malformed REF on a phantom workspace.
	if !refResolverRefPattern.MatchString(ref) {
		s.refResolverNotFound(w, r)
		return
	}

	// A workspace-pinned token resolves refs in its own workspace only
	// (BUG-3982), decided before the name is resolved; anywhere else is the
	// resolver's ordinary 404.
	if pin := tokenPinFrom(r.Context()); pin != nil && !s.pinAdmitsWorkspaceRef(pin, workspaceSlug) {
		s.refResolverNotFound(w, r)
		return
	}

	// 2. Resolve the workspace. Uses currentUser(r) so the ACL is
	//    consistent: members + guests with grants see the workspace;
	//    everyone else gets nil (→ 404).
	ws, err := s.resolveWorkspace(workspaceSlug, currentUser(r), isBearerAuth(r))
	if err != nil {
		// Internal error path — write a generic 404 rather than 500 to keep
		// the no-leak contract intact for ambiguous failures.
		s.refResolverNotFound(w, r)
		return
	}
	if ws == nil {
		s.refResolverNotFound(w, r)
		return
	}

	// The pin compared by resolved ID too, so the check above does not rest
	// on slugs being unique (BUG-3982).
	if pin := tokenPinFrom(r.Context()); pin != nil && pin.ID != ws.ID {
		s.refResolverNotFound(w, r)
		return
	}

	// 3. Resolve the ref within the workspace. Both parsers canonicalize
	// prefixes to uppercase. BUG-4119: a prefix miss resolves only through
	// immutable ref aliases or durable collection-move history, never its number alone.
	prefix, number, ok := parseRefForRedirect(ref)
	if !ok {
		s.refResolverNotFound(w, r)
		return
	}
	item, err := s.store.GetItemByRef(ws.ID, prefix, number)
	if err != nil || item == nil {
		s.refResolverNotFound(w, r)
		return
	}

	// 4. ACL: replay RequireWorkspaceAccess's role-derivation logic for
	//    the viewer, then delegate to checkItemVisible — the same context-
	//    free helper the middleware-gated routes use. Drift between the
	//    resolver's ACL and the rest of the system is structurally
	//    impossible.
	visible, err := s.resolverItemVisible(r, ws, item)
	if err != nil || !visible {
		s.refResolverNotFound(w, r)
		return
	}

	// 5. Determine the username segment for the canonical redirect target.
	//    The new URL shape has no URL-path username, so we always synthesize
	//    from the workspace owner. Empty result → 404 rather than a broken
	//    `//slug/…` protocol-relative URL.
	username := s.resolverOwnerUsername(ws)
	if username == "" {
		s.refResolverNotFound(w, r)
		return
	}

	// 6. Build the canonical item URL and 302 to it. Matches itemUrlId()
	//    in the frontend so the redirect target is indistinguishable from a
	//    direct in-app navigation.
	dest := "/" + username + "/" + ws.Slug + "/" + item.CollectionSlug + "/"
	if item.ItemNumber != nil && *item.ItemNumber > 0 && item.CollectionPrefix != "" {
		dest += item.CollectionPrefix + "-" + strconv.Itoa(*item.ItemNumber)
	} else {
		dest += item.Slug
	}
	http.Redirect(w, r, dest, http.StatusFound)
}

// refResolverNotFound writes a 404 with no body details. Centralized so all
// failure paths produce identical responses — preventing oracle-style probes
// that compare response bodies to distinguish "workspace missing" from
// "ref missing" from "no access" from "owner-username missing".
func (s *Server) refResolverNotFound(w http.ResponseWriter, _ *http.Request) {
	writeError(w, http.StatusNotFound, "not_found", "Not found")
}

// resolverItemVisible derives the viewer's workspace role outside the
// RequireWorkspaceAccess middleware path, then delegates to
// checkItemVisible. The role-derivation mirrors RequireWorkspaceAccess's
// rules byte-for-byte:
//
//   - Pre-setup mode (UserCount == 0) → implicit "owner" so the
//     route is reachable before the first admin exists.
//   - Workspace owner → "owner".
//   - Member with explicit role → that role ("owner" / "editor" / "viewer").
//   - Non-member with workspace grants (except bearer admins) → "guest".
//   - Otherwise → not visible (returns false, nil — distinct from an error).
//
// The returned (false, err) pair is reserved for genuine DB errors; the
// caller still maps both to a 404 to honor the no-leak contract.
//
// Note this route does NOT consult the OAuth/MCP token consent allow-list,
// and — because it is registered inside the full middleware stack — it IS
// reachable by PATs and CLI session bearers. What keeps that acceptable is
// that it discloses nothing but a 302 to a URL the caller can already read.
// Do not copy it as a template for a cross-workspace surface that returns
// data: use AuthorizeCrossWorkspaceRead (authz_cross_workspace.go), which
// checks the allow-list.
func (s *Server) resolverItemVisible(r *http.Request, ws *models.Workspace, item *models.Item) (bool, error) {
	user := currentUser(r)

	// Pre-setup mode: no users yet, the whole system is open (matches
	// RequireAuth + RequireWorkspaceAccess's fresh-install bypass). We
	// short-circuit to visible HERE rather than calling checkItemVisible
	// with a synthetic role because the extended checkItemVisible
	// honors role-only bypasses ("owner"/"editor") for tokenized access,
	// but the pre-setup path is conceptually distinct from a real
	// authenticated owner — bypassing here keeps the intent explicit.
	if user == nil {
		count, err := s.store.UserCount()
		if err != nil {
			return false, err
		}
		if count == 0 {
			return true, nil
		}
		// Authenticated-instance anonymous viewer: no item-read access via
		// the resolver. Share links own the public-read surface via
		// /s/{token}.
		return false, nil
	}

	// Derive the role from membership and shares (no admin bypass, no support
	// view); pass the bearer signal so a bearer-borne platform admin gets no
	// guest-grant fallback.
	authIsBearer := isBearerAuth(r)
	role, err := s.resolverWorkspaceRole(ws, user, authIsBearer)
	if err != nil {
		return false, err
	}
	if role == "" {
		// Not a member, no grants, not owner. Not visible.
		return false, nil
	}
	// Cross-workspace ref resolution never honors support views.
	return s.checkItemVisibleClosed(ws.ID, item, user, role, authIsBearer)
}

// resolverWorkspaceRole reproduces workspace role lookup for the ref resolver.
// Returns "" when the user has no role and no shares in the workspace.
// Platform admins receive no bypass here and support grants are ignored;
// bearer-borne admins get no guest-grant fallback (membership only).
//
// A non-nil error is a genuine store failure, never "no role". Callers MUST
// fail closed on it.
//
// NOT reusable for a second workspace, despite the shape. The ws.OwnerID
// short-circuit below fires on every auth surface (BUG-1618), whereas
// RequireWorkspaceAccess requires an actual workspace_members row for every
// bearer caller. Cross-workspace callers use Server.crossWorkspaceRole
// (authz_cross_workspace.go), which tracks the middleware instead so it can
// never grant more than the front door.
func (s *Server) resolverWorkspaceRole(ws *models.Workspace, user *models.User, authIsBearer bool) (string, error) {
	if ws.OwnerID == user.ID {
		return "owner", nil
	}
	member, err := s.store.GetWorkspaceMember(ws.ID, user.ID)
	if err != nil {
		return "", err
	}
	if member != nil {
		return member.Role, nil
	}
	// Bearer-borne platform admin who is not a member gets no share fallback
	// (membership-only stance).
	if user.Role == "admin" && authIsBearer {
		return "", nil
	}
	// Not a member — guest path requires at least one grant.
	hasGrants, err := s.store.UserHasGrantsInWorkspace(ws.ID, user.ID)
	if err != nil {
		return "", err
	}
	if hasGrants {
		return "guest", nil
	}
	return "", nil
}

// resolverOwnerUsername returns the workspace owner's username — the
// only source for the leading path segment of the canonical redirect
// target (since `/-/r/{workspace}/{ref}` URLs carry no username
// themselves). Returns "" when the owner record is missing or has no
// username on file. Callers MUST treat empty as "can't build a valid
// redirect" and 404 — emitting `/` + "" + `/slug/...` yields a
// protocol-relative URL the browser interprets as a network-path
// reference.
func (s *Server) resolverOwnerUsername(ws *models.Workspace) string {
	if ws.OwnerUsername != "" {
		return ws.OwnerUsername
	}
	if ws.OwnerID == "" {
		return ""
	}
	user, err := s.store.GetUser(ws.OwnerID)
	if err != nil || user == nil {
		return ""
	}
	return user.Username
}

// parseRefForRedirect splits a validated ref into its uppercase prefix and
// number. GetItemByRef accepts exact refs, immutable aliases and move-log-proven refs
// (BUG-4119); redirect parsing does not provide a number-only escape hatch.
func parseRefForRedirect(s string) (string, int, bool) {
	up := strings.ToUpper(s)
	dash := strings.LastIndex(up, "-")
	if dash <= 0 || dash == len(up)-1 {
		return "", 0, false
	}
	prefix := up[:dash]
	num, err := strconv.Atoi(up[dash+1:])
	if err != nil || num <= 0 {
		return "", 0, false
	}
	return prefix, num, true
}
