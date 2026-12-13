package server

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/go-chi/chi/v5"
)

// TestSupportAccess_RouterWalk_NonMemberAdminRefusedLikePlainNonMember walks
// every GET route under /api/v1/workspaces/{slug} and verifies that a cookie
// admin who is neither a member nor a grant holder (and has no open support
// grant) receives the exact same status and body as an ordinary non-member.
func TestSupportAccess_RouterWalk_NonMemberAdminRefusedLikePlainNonMember(t *testing.T) {
	t.Setenv("PAD_DISABLE_RATE_LIMITS", "1")
	srv := testServer(t)
	srv.ensureRouter()

	owner, err := srv.store.CreateUser(models.UserCreate{
		Email: "owner-walk1@example.com", Name: "Owner", Password: "correct-horse-battery-staple", Role: "member",
	})
	if err != nil {
		t.Fatalf("create owner: %v", err)
	}
	admin, err := srv.store.CreateUser(models.UserCreate{
		Email: "admin-walk1@example.com", Name: "Admin", Password: "correct-horse-battery-staple", Role: "admin",
	})
	if err != nil {
		t.Fatalf("create admin: %v", err)
	}
	outsider, err := srv.store.CreateUser(models.UserCreate{
		Email: "outsider-walk1@example.com", Name: "Outsider", Password: "correct-horse-battery-staple", Role: "member",
	})
	if err != nil {
		t.Fatalf("create outsider: %v", err)
	}
	ws, err := srv.store.CreateWorkspace(models.WorkspaceCreate{Name: "Private Walk WS", OwnerID: owner.ID})
	if err != nil {
		t.Fatalf("create workspace: %v", err)
	}
	if err := srv.store.AddWorkspaceMember(ws.ID, owner.ID, "owner"); err != nil {
		t.Fatalf("add owner: %v", err)
	}

	adminSess, err := srv.store.CreateSession(admin.ID, "web-test", "192.0.2.1", "", webSessionTTL)
	if err != nil {
		t.Fatalf("create admin session: %v", err)
	}
	outsiderSess, err := srv.store.CreateSession(outsider.ID, "web-test", "192.0.2.1", "", webSessionTTL)
	if err != nil {
		t.Fatalf("create outsider session: %v", err)
	}

	var routes []string
	if err := chi.Walk(srv.router, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		if method == http.MethodGet && strings.HasPrefix(route, "/api/v1/workspaces/{slug}/") {
			routes = append(routes, route)
		}
		return nil
	}); err != nil {
		t.Fatalf("walk router: %v", err)
	}
	if len(routes) < 50 {
		t.Fatalf("expected at least 50 GET routes under /api/v1/workspaces/{slug}/, got %d", len(routes))
	}
	sort.Strings(routes)

	for _, pattern := range routes {
		for _, wsRef := range []string{ws.Slug, ws.ID} {
			path := materializeWorkspaceRoute(pattern, wsRef)
			want := doRequestWithCookie(srv, http.MethodGet, path, nil, outsiderSess)
			got := doRequestWithCookie(srv, http.MethodGet, path, nil, adminSess)
			if got.Code == http.StatusOK {
				t.Errorf("%s (ref=%s): cookie admin got 200, must be refused", pattern, wsRef)
				continue
			}
			if got.Code != want.Code || got.Body.String() != want.Body.String() {
				t.Errorf("%s (ref=%s): cookie admin got (%d, %q), plain non-member got (%d, %q)",
					pattern, wsRef, got.Code, got.Body.String(), want.Code, want.Body.String())
			}
		}
	}
}

// TestSupportAccess_SlugOracle_UnreachableMatchesMissing verifies that an
// admin asking for a workspace slug they cannot reach gets the exact same
// status and body as for a slug that does not exist (both cookie and bearer).
func TestSupportAccess_SlugOracle_UnreachableMatchesMissing(t *testing.T) {
	t.Parallel()
	srv := testServer(t)

	owner, err := srv.store.CreateUser(models.UserCreate{
		Email: "owner-slug@example.com", Name: "Owner", Password: "correct-horse-battery-staple", Role: "member",
	})
	if err != nil {
		t.Fatalf("create owner: %v", err)
	}
	admin, err := srv.store.CreateUser(models.UserCreate{
		Email: "admin-slug@example.com", Name: "Admin", Password: "correct-horse-battery-staple", Role: "admin",
	})
	if err != nil {
		t.Fatalf("create admin: %v", err)
	}
	ws, err := srv.store.CreateWorkspace(models.WorkspaceCreate{Name: "Secret Slug WS", OwnerID: owner.ID})
	if err != nil {
		t.Fatalf("create workspace: %v", err)
	}
	if err := srv.store.AddWorkspaceMember(ws.ID, owner.ID, "owner"); err != nil {
		t.Fatalf("add owner: %v", err)
	}

	adminSess, err := srv.store.CreateSession(admin.ID, "web-test", "192.0.2.1", "", webSessionTTL)
	if err != nil {
		t.Fatalf("create admin session: %v", err)
	}
	pat, err := srv.store.CreateAPIToken(admin.ID, models.APITokenCreate{Name: "admin-slug-pat"}, 0, 0)
	if err != nil {
		t.Fatalf("create pat: %v", err)
	}

	missingSlug := "definitely-does-not-exist-99999"

	// Cookie admin: existing unreachable slug must match missing slug.
	for _, suffix := range []string{"", "/items", "/dashboard", "/me"} {
		want := doRequestWithCookie(srv, http.MethodGet, "/api/v1/workspaces/"+missingSlug+suffix, nil, adminSess)
		got := doRequestWithCookie(srv, http.MethodGet, "/api/v1/workspaces/"+ws.Slug+suffix, nil, adminSess)
		if got.Code != http.StatusNotFound {
			t.Errorf("cookie admin GET %s%s: status=%d, want 404; body=%s", ws.Slug, suffix, got.Code, got.Body.String())
		}
		if got.Code != want.Code || got.Body.String() != want.Body.String() {
			t.Errorf("cookie admin GET %s%s: got (%d, %q), missing slug got (%d, %q)",
				ws.Slug, suffix, got.Code, got.Body.String(), want.Code, want.Body.String())
		}
	}

	// Bearer admin (PAT and CLI session bearer): existing unreachable slug must match missing slug.
	for name, bearer := range map[string]string{"pat": pat.Token, "cli-session": adminSess} {
		want := doRequestWithBearer(srv, http.MethodGet, "/api/v1/workspaces/"+missingSlug+"/items", bearer, nil)
		got := doRequestWithBearer(srv, http.MethodGet, "/api/v1/workspaces/"+ws.Slug+"/items", bearer, nil)
		if got.Code != http.StatusNotFound {
			t.Errorf("bearer admin (%s): status=%d, want 404; body=%s", name, got.Code, got.Body.String())
		}
		if got.Code != want.Code || got.Body.String() != want.Body.String() {
			t.Errorf("bearer admin (%s): got (%d, %q), missing slug got (%d, %q)",
				name, got.Code, got.Body.String(), want.Code, want.Body.String())
		}
	}
}

// TestSupportAccess_RouterWalk_UnderGrant walks every route under
// /api/v1/workspaces/{slug} while an open support grant is active:
//   - Every non-GET/HEAD route is refused with 403 support_access_read_only
//     and changes nothing.
//   - Every GET/HEAD route is either on supportAccessAllowedRoutes (and NOT
//     refused with support_access_not_available / support_access_read_only)
//     or refused with 403 support_access_not_available.
//   - supportAccessAllowedRoutes holds no stale pattern absent from the router.
func TestSupportAccess_RouterWalk_UnderGrant(t *testing.T) {
	t.Setenv("PAD_DISABLE_RATE_LIMITS", "1")
	srv := testServer(t)
	srv.ensureRouter()

	owner, err := srv.store.CreateUser(models.UserCreate{
		Email: "owner-walk2@example.com", Name: "Owner", Password: "correct-horse-battery-staple", Role: "member",
	})
	if err != nil {
		t.Fatalf("create owner: %v", err)
	}
	admin, err := srv.store.CreateUser(models.UserCreate{
		Email: "admin-walk2@example.com", Name: "Admin", Password: "correct-horse-battery-staple", Role: "admin",
	})
	if err != nil {
		t.Fatalf("create admin: %v", err)
	}
	ws, err := srv.store.CreateWorkspace(models.WorkspaceCreate{Name: "Grant Walk WS", OwnerID: owner.ID})
	if err != nil {
		t.Fatalf("create workspace: %v", err)
	}
	if err := srv.store.AddWorkspaceMember(ws.ID, owner.ID, "owner"); err != nil {
		t.Fatalf("add owner: %v", err)
	}
	coll, err := srv.store.CreateCollection(ws.ID, models.CollectionCreate{Name: "Tasks", Slug: "tasks", Prefix: "TASK"})
	if err != nil {
		t.Fatalf("create collection: %v", err)
	}
	item, err := srv.store.CreateItem(ws.ID, coll.ID, models.ItemCreate{Title: "Seed Item", Content: "Body"})
	if err != nil {
		t.Fatalf("create item: %v", err)
	}
	if _, _, err := srv.store.CreateSupportGrant(ws.ID, owner.ID, "router walk", 24*time.Hour, time.Now().UTC()); err != nil {
		t.Fatalf("create support grant: %v", err)
	}

	adminSess, err := srv.store.CreateSession(admin.ID, "web-test", "192.0.2.1", "", webSessionTTL)
	if err != nil {
		t.Fatalf("create admin session: %v", err)
	}

	type routeEntry struct {
		method  string
		pattern string
	}
	var allRoutes []routeEntry
	liveReadPatterns := map[string]bool{}
	if err := chi.Walk(srv.router, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		if !strings.HasPrefix(route, "/api/v1/workspaces/{slug}/") {
			return nil
		}
		allRoutes = append(allRoutes, routeEntry{method: method, pattern: route})
		if method == http.MethodGet || method == http.MethodHead {
			liveReadPatterns[route] = true
		}
		return nil
	}); err != nil {
		t.Fatalf("walk router: %v", err)
	}

	// Verify no stale pattern exists in supportAccessAllowedRoutes.
	for pat := range supportAccessAllowedRoutes {
		if !liveReadPatterns[pat] {
			t.Errorf("stale pattern in supportAccessAllowedRoutes: %q is not a registered GET/HEAD route", pat)
		}
	}

	parseErrCode := func(body []byte) string {
		var env struct {
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		_ = json.Unmarshal(body, &env)
		return env.Error.Code
	}

	for _, rt := range allRoutes {
		path := strings.Replace(rt.pattern, "{slug}", ws.Slug, 1)
		path = strings.Replace(path, "{collSlug}", coll.Slug, 1)
		path = strings.Replace(path, "{itemSlug}", item.Ref, 1)
		path = routeParam.ReplaceAllString(path, "00000000-0000-0000-0000-000000000001")

		var body any
		if rt.method == http.MethodPost || rt.method == http.MethodPatch || rt.method == http.MethodPut {
			body = map[string]any{"title": "mutated", "name": "mutated"}
		}
		rr := doRequestWithCookie(srv, rt.method, path, body, adminSess)
		code := parseErrCode(rr.Body.Bytes())

		if rt.method != http.MethodGet && rt.method != http.MethodHead {
			// POST /workspaces/{slug}/restore lives outside RequireWorkspaceAccess
			// (soft-delete recovery, owner-only inside handler) and refuses non-owners with 404.
			if rt.pattern == "/api/v1/workspaces/{slug}/restore" {
				if rr.Code != http.StatusNotFound {
					t.Errorf("%s %s: got status=%d, want 404; body=%s", rt.method, rt.pattern, rr.Code, rr.Body.String())
				}
				continue
			}
			if rr.Code != http.StatusForbidden || code != "support_access_read_only" {
				t.Errorf("%s %s: got status=%d code=%q, want 403 support_access_read_only; body=%s",
					rt.method, rt.pattern, rr.Code, code, rr.Body.String())
			}
			continue
		}

		_, allowed := supportAccessAllowedRoutes[rt.pattern]
		if allowed {
			if code == "support_access_not_available" || code == "support_access_read_only" {
				t.Errorf("%s %s: allow-listed route was refused with %q", rt.method, rt.pattern, code)
			}
		} else {
			if rr.Code != http.StatusForbidden || code != "support_access_not_available" {
				t.Errorf("%s %s: off-list route got status=%d code=%q, want 403 support_access_not_available; body=%s",
					rt.method, rt.pattern, rr.Code, code, rr.Body.String())
			}
		}
	}

	// Confirm the seed item and workspace were untouched by all the refused mutations.
	gotItem, err := srv.store.GetItem(item.ID)
	if err != nil || gotItem == nil || gotItem.Title != "Seed Item" {
		t.Fatalf("seed item changed during router walk: got=%+v err=%v", gotItem, err)
	}
	gotWS, err := srv.store.GetWorkspaceByID(ws.ID)
	if err != nil || gotWS == nil || gotWS.Name != "Grant Walk WS" {
		t.Fatalf("workspace changed during router walk: got=%+v err=%v", gotWS, err)
	}
}

// materializeWorkspaceRoute replaces path parameters in a chi route pattern
// with concrete non-empty values for probing.
func materializeWorkspaceRoute(pattern, wsRef string) string {
	p := strings.Replace(pattern, "{slug}", wsRef, 1)
	p = routeParam.ReplaceAllString(p, "00000000-0000-0000-0000-000000000001")
	return p
}

// TestSupportAccess_SourceCheck_AdminRoleComparisons enforces an explicit
// allow-list over every comparison with the platform admin role (== "admin",
// != "admin", and SQL role = 'admin') across all non-test Go files in
// internal/server and internal/store. Any new admin role check without an
// entry — or any stale entry whose check was removed — fails this test.
func TestSupportAccess_SourceCheck_AdminRoleComparisons(t *testing.T) {
	t.Parallel()

	// Allow-list keyed by "<pkg-rel-path>:<funcName>" -> reason and expected count.
	// Every entry must be justified; workspace content bypasses are forbidden here.
	type allowedEntry struct {
		reason string
		count  int
	}
	allowed := map[string]allowedEntry{
		// Platform administration handlers (/api/v1/admin/*, /api/v1/audit-log, cloud billing)
		"internal/server/decision_settings.go:handleGetDecisionSettings":          {reason: "admin-only decision provider settings read", count: 1},
		"internal/server/decision_settings.go:handleUpdateDecisionSettings":       {reason: "admin-only decision provider settings update", count: 1},
		"internal/server/handlers_admin.go:handleGetPlatformSettings":             {reason: "admin-only platform settings read", count: 1},
		"internal/server/handlers_admin.go:handleUpdatePlatformSettings":          {reason: "admin-only platform settings update", count: 1},
		"internal/server/handlers_admin.go:handleTestEmail":                       {reason: "admin-only test email", count: 1},
		"internal/server/handlers_admin_mcp.go:handleGetMCPSettings":              {reason: "admin-only MCP settings read", count: 1},
		"internal/server/handlers_admin_mcp.go:handleUpdateMCPSettings":           {reason: "admin-only MCP settings update", count: 1},
		"internal/server/handlers_admin_users.go:requireAdmin":                    {reason: "shared admin-only guard for /api/v1/admin/* handlers", count: 1},
		"internal/server/handlers_apps_install.go:handleGetAppsSettings":          {reason: "admin-only apps settings read", count: 1},
		"internal/server/handlers_apps_install.go:handleUpdateAppsSettings":       {reason: "admin-only apps settings update", count: 1},
		"internal/server/handlers_audit.go:handleAuditLog":                        {reason: "admin-only platform audit log", count: 1},
		"internal/server/handlers_mcp_audit.go:handleAdminMCPAudit":               {reason: "admin-only MCP audit log", count: 1},
		"internal/server/handlers_support_access.go:handleAdminListSupportAccess": {reason: "admin-only list of open support grants across workspaces", count: 1},

		// Cloud billing handlers (unchanged admin-or-sidecar gates)
		"internal/server/handlers_cloud.go:handleSetPlan":              {reason: "cloud billing admin or sidecar gate", count: 1},
		"internal/server/handlers_cloud.go:handleSetStripeCustomerID":  {reason: "cloud billing admin or sidecar gate", count: 1},
		"internal/server/handlers_cloud.go:handleGetUserByCustomerID":  {reason: "cloud billing admin or sidecar gate", count: 1},
		"internal/server/handlers_cloud.go:handleGetUserByID":          {reason: "cloud billing admin or sidecar gate", count: 1},
		"internal/server/handlers_cloud.go:handleListBillingUsers":     {reason: "cloud billing admin or sidecar gate", count: 1},
		"internal/server/handlers_cloud.go:handleStripeEventProcessed": {reason: "cloud billing admin or sidecar gate", count: 1},
		"internal/server/handlers_cloud.go:handleStripeEventUnmark":    {reason: "cloud billing admin or sidecar gate", count: 1},
		"internal/server/handlers_cloud.go:handleStripeEventComplete":  {reason: "cloud billing admin or sidecar gate", count: 1},
		"internal/server/handlers_cloud.go:handlePaymentFailed":        {reason: "cloud billing admin or sidecar gate", count: 1},

		// Account registration: platform admin creating accounts under restricted registration
		"internal/server/handlers_auth.go:handleRegister": {reason: "platform admin may register accounts when registration is restricted", count: 1},

		// Import note: workspace owners and admins who are actual members (not under support view)
		"internal/server/handlers_workspaces.go:mayReadImportNote": {reason: "partial-import diagnostic note for owners and member admins (blocked under support view)", count: 1},

		// Bearer-admin restriction: membership only, never shares or support grants
		"internal/server/authz_cross_workspace.go:crossWorkspaceRole":           {reason: "bearer admin denied guest-grant fallback (membership only)", count: 1},
		"internal/server/handlers_collab.go:authorizeCollabAccess":              {reason: "bearer admin denied guest-grant fallback (membership only)", count: 1},
		"internal/server/handlers_events.go:handleSSE":                          {reason: "bearer admin denied guest-grant fallback (membership only)", count: 1},
		"internal/server/handlers_events.go:sseSubscriberAccessCheck":           {reason: "bearer admin denied guest-grant fallback on SSE revalidation", count: 1},
		"internal/server/handlers_ref_resolver.go:resolverWorkspaceRole":        {reason: "bearer admin denied guest-grant fallback on ref resolver", count: 1},
		"internal/server/handlers_search.go:searchAccessForQ":                   {reason: "bearer admin denied guest-grant fallback in search", count: 1},
		"internal/server/handlers_watch_access.go:resolveWatchAccessVisibility": {reason: "bearer admin denied guest-grant fallback on watch/push visibility", count: 1},
		"internal/server/middleware_auth.go:RequireWorkspaceAccess":             {reason: "bearer admin denied guest-grant fallback in workspace middleware", count: 1},
		"internal/store/app_item_actions.go:ViewerRoleQ":                        {reason: "app viewer role denies non-member admin guest-grant fallback", count: 1},
		"internal/store/wiki_links.go:GetCrossWorkspaceBacklinks":               {reason: "bearer admin enumerates member workspaces only", count: 1},

		// Support access single rule
		"internal/server/server.go:resolveWorkspace":    {reason: "cookie admin slug fallback runs SupportViewQ only for platform admins", count: 1},
		"internal/store/support_access.go:SupportViewQ": {reason: "single rule deciding whether a cookie admin holds a support view", count: 1},

		// Store user/lifecycle checks
		"internal/store/users.go:guardActiveAdminLossTxCtx":                  {reason: "SQL last-active-admin guard prevents demoting or deleting the final admin", count: 2},
		"internal/store/users.go:SetUserRole":                                {reason: "refuse promoting an app bot principal to platform admin", count: 1},
		"internal/store/workspace_members.go:inviterCanGrantQ":               {reason: "left for part B per specification", count: 1},
		"internal/store/workspace_members.go:BackfillWorkspaceOwnersToAdmin": {reason: "self-hosted server startup fallback assigns ownerless pre-auth workspaces to earliest active human admin", count: 1},
	}

	sqlAdminRe := regexp.MustCompile(`(?i)\brole\s*=\s*'admin'`)
	found := map[string]int{}

	for _, relDir := range []string{"internal/server", "internal/store"} {
		absDir := filepath.Join("..", "..", relDir)
		entries, err := os.ReadDir(absDir)
		if err != nil {
			t.Fatalf("readdir %s: %v", absDir, err)
		}
		fset := token.NewFileSet()
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") || strings.HasSuffix(entry.Name(), "_test.go") {
				continue
			}
			fullPath := filepath.Join(absDir, entry.Name())
			relPath := filepath.ToSlash(filepath.Join(relDir, entry.Name()))
			f, err := parser.ParseFile(fset, fullPath, nil, 0)
			if err != nil {
				t.Fatalf("parse %s: %v", relPath, err)
			}

			for _, decl := range f.Decls {
				fn, ok := decl.(*ast.FuncDecl)
				if !ok || fn.Body == nil {
					continue
				}
				key := relPath + ":" + fn.Name.Name
				ast.Inspect(fn.Body, func(n ast.Node) bool {
					switch x := n.(type) {
					case *ast.BinaryExpr:
						if x.Op == token.EQL || x.Op == token.NEQ {
							if isAdminStringLit(x.X) && !isGrantPermExpr(x.Y) || isAdminStringLit(x.Y) && !isGrantPermExpr(x.X) {
								found[key]++
							}
						}
					case *ast.BasicLit:
						if x.Kind == token.STRING && sqlAdminRe.MatchString(x.Value) {
							found[key]++
						}
					}
					return true
				})
			}
		}
	}

	for key, count := range found {
		entry, ok := allowed[key]
		if !ok {
			t.Errorf("unlisted admin role comparison in %s (%d occurrence(s)); remove bypass or add justified entry", key, count)
			continue
		}
		if count != entry.count {
			t.Errorf("admin role comparison count mismatch in %s: got %d, allow-list expects %d (%s)", key, count, entry.count, entry.reason)
		}
	}
	for key, entry := range allowed {
		if found[key] == 0 {
			t.Errorf("stale allow-list entry %s (expected %d: %s): no matching admin role comparison found", key, entry.count, entry.reason)
		}
	}
}

func isAdminStringLit(e ast.Expr) bool {
	lit, ok := e.(*ast.BasicLit)
	return ok && lit.Kind == token.STRING && (lit.Value == `"admin"` || lit.Value == "`admin`")
}

// isGrantPermExpr returns true for grant-permission string comparisons (e.g.
// perm == "admin"), which are workspace grant levels rather than users.role.
func isGrantPermExpr(e ast.Expr) bool {
	ident, ok := e.(*ast.Ident)
	if !ok {
		return false
	}
	return ident.Name == "perm"
}
