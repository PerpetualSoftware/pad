package main

// BUG-3894: a refused resources/read on /mcp audited as error/jsonrpc_error
// instead of denied, because HTTPResourceFetcher turned inner 401/403/429
// responses into plain fmt.Errorf strings and only the OnError hook
// recordJSONRPCError saw them. Driven through the real wireMCP binding
// (bearer auth, audit middleware, Streamable HTTP transport, resource
// handlers, HTTPResourceFetcher, and REST routes).

import (
	"net/http"
	"strings"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/models"
)

func TestBUG3894_ResourceReadOutcomeReachesTheAuditRow(t *testing.T) {
	f := newCapFixture(t, cfgHTTP, false, nil, "true")
	if err := f.store.SeedCollectionsFromTemplate(f.ws.ID, "startup"); err != nil {
		t.Fatalf("SeedCollectionsFromTemplate: %v", err)
	}
	tasks, err := f.store.GetCollectionBySlug(f.ws.ID, "tasks")
	if err != nil || tasks == nil {
		t.Fatalf("GetCollectionBySlug tasks: %v", err)
	}
	item, err := f.store.CreateItem(f.ws.ID, tasks.ID, models.ItemCreate{Title: "BUG-3894 probe item"})
	if err != nil {
		t.Fatalf("CreateItem: %v", err)
	}

	// Asking by slug returns a byte-identical 404 from resolveWorkspace for
	// both regular non-members and bearer admins not in the workspace (hiding
	// workspace existence). Asking by workspace UUID resolves the workspace and
	// hits RequireWorkspaceAccess's 403 permission_denied/no_access refusal for
	// a platform admin's bearer token (same real 403 path as BUG-3864).
	outsider, err := f.store.CreateUser(models.UserCreate{Email: "outsider-3894@example.com", Name: "Outsider", Password: "correct-horse-battery-staple"})
	if err != nil {
		t.Fatalf("CreateUser outsider: %v", err)
	}
	outsiderPAT, err := f.store.CreateAPIToken(outsider.ID, models.APITokenCreate{Name: "outsider"}, 30, 0)
	if err != nil {
		t.Fatalf("CreateAPIToken outsider: %v", err)
	}

	itemURI := "pad://workspace/cap-ws/items/" + item.Ref
	dashboardURI := "pad://workspace/cap-ws/dashboard"
	itemUUIDURI := "pad://workspace/" + f.ws.ID + "/items/" + item.Ref
	dashboardUUIDURI := "pad://workspace/" + f.ws.ID + "/dashboard"
	missingItemURI := "pad://workspace/cap-ws/items/TASK-99999"

	cases := []struct {
		name       string
		user       *models.User
		bearer     string
		uri        string
		wantStatus models.MCPAuditResultStatus
		wantKind   string
		wantBody   string // optional substring expected in the JSON-RPC response
	}{
		{
			name:       "allowed item read",
			user:       f.member,
			bearer:     f.memberPAT,
			uri:        itemURI,
			wantStatus: models.MCPAuditResultOK,
			wantKind:   "",
			wantBody:   "BUG-3894 probe item",
		},
		{
			name:       "allowed dashboard read",
			user:       f.member,
			bearer:     f.memberPAT,
			uri:        dashboardURI,
			wantStatus: models.MCPAuditResultOK,
			wantKind:   "",
		},
		{
			name:       "admin bearer refused 403 on item read",
			user:       f.admin,
			bearer:     f.adminPAT,
			uri:        itemUUIDURI,
			wantStatus: models.MCPAuditResultDenied,
			wantKind:   "permission_denied:no_access",
			wantBody:   "GET /api/v1/workspaces/" + f.ws.ID + "/items/" + item.Ref + ": HTTP 403:",
		},
		{
			name:       "admin bearer refused 403 on dashboard read",
			user:       f.admin,
			bearer:     f.adminPAT,
			uri:        dashboardUUIDURI,
			wantStatus: models.MCPAuditResultDenied,
			wantKind:   "permission_denied:no_access",
			wantBody:   "GET /api/v1/workspaces/" + f.ws.ID + "/dashboard: HTTP 403:",
		},
		{
			name:       "admin bearer 404 on item read by slug",
			user:       f.admin,
			bearer:     f.adminPAT,
			uri:        itemURI,
			wantStatus: models.MCPAuditResultError,
			wantKind:   "jsonrpc_error",
			wantBody:   "HTTP 404:",
		},
		{
			name:       "admin bearer 404 on dashboard read by slug",
			user:       f.admin,
			bearer:     f.adminPAT,
			uri:        dashboardURI,
			wantStatus: models.MCPAuditResultError,
			wantKind:   "jsonrpc_error",
			wantBody:   "HTTP 404:",
		},
		{
			// Non-member receives a byte-identical 404 (not 403) so workspace
			// existence is not leaked; that stays an error/jsonrpc_error.
			name:       "non-member 404 stays error",
			user:       outsider,
			bearer:     outsiderPAT.Token,
			uri:        dashboardURI,
			wantStatus: models.MCPAuditResultError,
			wantKind:   "jsonrpc_error",
			wantBody:   "HTTP 404:",
		},
		{
			name:       "missing item ref stays error",
			user:       f.member,
			bearer:     f.memberPAT,
			uri:        missingItemURI,
			wantStatus: models.MCPAuditResultError,
			wantKind:   "jsonrpc_error",
			wantBody:   "HTTP 404:",
		},
		{
			name:       "unknown resource URI stays resource_not_found",
			user:       f.member,
			bearer:     f.memberPAT,
			uri:        "pad://unknown/resource",
			wantStatus: models.MCPAuditResultError,
			wantKind:   "resource_not_found",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bug3894Read(t, f, tc.user, tc.bearer, tc.uri, tc.wantStatus, tc.wantKind, tc.wantBody)
		})
	}
}

// bug3894Read runs one resources/read JSON-RPC call over /mcp and checks the
// audit row written for it.
func bug3894Read(t *testing.T, f *capFixture, user *models.User, bearer, uri string, wantStatus models.MCPAuditResultStatus, wantKind, wantBody string) {
	t.Helper()
	before := bug3879Rows(t, f, user.ID, "resources/read")
	body := `{"jsonrpc":"2.0","id":11,"method":"resources/read","params":{"uri":"` + uri + `"}}`
	rr := bug3879Post(t, f, bearer, body)
	if rr.Code != http.StatusOK {
		t.Fatalf("resources/read answered %d, want 200: %.300s", rr.Code, rr.Body.String())
	}
	respBody := rr.Body.String()
	failed := strings.Contains(respBody, `"error":{"code":`)
	if wantFailed := wantStatus != models.MCPAuditResultOK; failed != wantFailed {
		t.Fatalf("precondition: resources/read failed=%v, want %v: %.500s", failed, wantFailed, respBody)
	}
	if wantBody != "" && !strings.Contains(respBody, wantBody) {
		t.Fatalf("response missing %q: %.500s", wantBody, respBody)
	}
	row := bug3879NextRow(t, f, user.ID, "resources/read", before)
	kind := ""
	if row.ErrorKind != nil {
		kind = *row.ErrorKind
	}
	if row.ResultStatus != wantStatus || kind != wantKind {
		t.Fatalf("audit row = (%q, %q), want (%q, %q); response %.300s",
			row.ResultStatus, kind, wantStatus, wantKind, respBody)
	}
}
