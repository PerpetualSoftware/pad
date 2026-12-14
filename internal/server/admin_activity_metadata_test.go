package server

import (
	"bytes"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/models"
)

func TestAdminActivityMetadata_NoWorkspaceContentLeaked(t *testing.T) {
	t.Setenv("PAD_DISABLE_RATE_LIMITS", "1")
	srv, _ := testServerWithAttachments(t)

	admin, err := srv.store.CreateUser(models.UserCreate{
		Email: "audit-admin@example.com", Name: "Audit Admin", Password: "correct-horse-battery-staple", Role: "admin",
	})
	if err != nil {
		t.Fatalf("create admin: %v", err)
	}
	owner, err := srv.store.CreateUser(models.UserCreate{
		Email: "audit-owner@example.com", Name: "Audit Owner", Password: "correct-horse-battery-staple", Role: "member",
	})
	if err != nil {
		t.Fatalf("create owner: %v", err)
	}
	ws, err := srv.store.CreateWorkspace(models.WorkspaceCreate{Name: "Audit Leak WS", OwnerID: owner.ID})
	if err != nil {
		t.Fatalf("create ws: %v", err)
	}
	if err := srv.store.AddWorkspaceMember(ws.ID, owner.ID, "owner"); err != nil {
		t.Fatalf("add owner: %v", err)
	}
	coll1, err := srv.store.CreateCollection(ws.ID, models.CollectionCreate{
		Name:   "Tasks",
		Slug:   "tasks",
		Prefix: "TASK",
		Schema: `{"fields":[{"key":"status","label":"Status","type":"text"}]}`,
	})
	if err != nil {
		t.Fatalf("create coll1: %v", err)
	}
	coll2, err := srv.store.CreateCollection(ws.ID, models.CollectionCreate{
		Name:   "Secret Destination",
		Slug:   "secret-dest-coll-omega",
		Prefix: "SEC",
		Schema: `{"fields":[]}`,
	})
	if err != nil {
		t.Fatalf("create coll2: %v", err)
	}

	adminSess, err := srv.store.CreateSession(admin.ID, "web-test", "192.0.2.1", "", webSessionTTL)
	if err != nil {
		t.Fatalf("admin sess: %v", err)
	}
	ownerSess, err := srv.store.CreateSession(owner.ID, "web-test", "192.0.2.1", "", webSessionTTL)
	if err != nil {
		t.Fatalf("owner sess: %v", err)
	}

	const (
		origTitle    = "ConfidentialTitle-Alpha99"
		updatedTitle = "ConfidentialTitle-Beta88"
		secretField  = "SecretFieldVal-Gamma77"
		secretBody   = "SecretCommentText-Delta66"
		secretFile   = "SecretAttachment-Epsilon55.txt"
		renamedSlug  = "secret-renamed-ws-zeta44"
		testCSRF     = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	)

	// 1. Create item
	item, err := srv.store.CreateItem(ws.ID, coll1.ID, models.ItemCreate{
		Title:  origTitle,
		Fields: `{"status":"open"}`,
	})
	if err != nil {
		t.Fatalf("create item: %v", err)
	}

	// 2. Update item with distinctive title & field value via HTTP (with X-Pad-Agent header)
	req := httptest.NewRequest(http.MethodPatch, "/api/v1/workspaces/"+ws.Slug+"/items/"+item.Ref,
		strings.NewReader(`{"title":"`+updatedTitle+`","fields":{"status":"`+secretField+`"}}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Pad-Agent", "TestAgentName")
	req.Header.Set("X-CSRF-Token", testCSRF)
	req.RemoteAddr = "192.0.2.1:1234"
	req.AddCookie(&http.Cookie{Name: "pad_session", Value: ownerSess})
	req.AddCookie(&http.Cookie{Name: "pad_csrf", Value: testCSRF})
	rr := httptest.NewRecorder()
	srv.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("PATCH item: %d %s", rr.Code, rr.Body.String())
	}

	// 3. Comment on item
	rr = doRequestWithCookie(srv, http.MethodPost, "/api/v1/workspaces/"+ws.Slug+"/items/"+item.Ref+"/comments",
		map[string]string{"body": secretBody}, ownerSess)
	if rr.Code != http.StatusCreated {
		t.Fatalf("POST comment: %d %s", rr.Code, rr.Body.String())
	}

	// 4. Upload attachment with distinctive filename
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile("file", secretFile)
	if err != nil {
		t.Fatalf("create form file: %v", err)
	}
	_, _ = fw.Write([]byte("attachment contents"))
	_ = mw.WriteField("item_id", item.ID)
	_ = mw.Close()
	attReq := httptest.NewRequest(http.MethodPost, "/api/v1/workspaces/"+ws.Slug+"/attachments", &buf)
	attReq.Header.Set("Content-Type", mw.FormDataContentType())
	attReq.Header.Set("X-CSRF-Token", testCSRF)
	attReq.RemoteAddr = "192.0.2.1:1234"
	attReq.AddCookie(&http.Cookie{Name: "pad_session", Value: ownerSess})
	attReq.AddCookie(&http.Cookie{Name: "pad_csrf", Value: testCSRF})
	attRR := httptest.NewRecorder()
	srv.ServeHTTP(attRR, attReq)
	if attRR.Code != http.StatusCreated && attRR.Code != http.StatusOK {
		t.Fatalf("POST attachment: %d %s", attRR.Code, attRR.Body.String())
	}

	// 5. Move item to coll2 (triggers moved activity with from_collection, to_collection, dropped_fields)
	rr = doRequestWithCookie(srv, http.MethodPost, "/api/v1/workspaces/"+ws.Slug+"/items/"+item.Ref+"/move",
		map[string]any{"target_collection": coll2.Slug}, ownerSess)
	if rr.Code != http.StatusOK {
		t.Fatalf("POST move: %d %s", rr.Code, rr.Body.String())
	}

	// 6. Rename workspace slug (triggers workspace.renamed with previous_slug, slug)
	rr = doRequestWithCookie(srv, http.MethodPatch, "/api/v1/workspaces/"+ws.Slug+"/slug",
		map[string]any{"expected_slug": ws.Slug, "slug": renamedSlug}, ownerSess)
	if rr.Code != http.StatusOK {
		t.Fatalf("PATCH workspace slug: %d %s", rr.Code, rr.Body.String())
	}

	// Also write an auth event so we verify account/auth metadata IS preserved.
	if _, err := srv.store.CreateActivity(models.Activity{
		Action:   models.ActionLogin,
		Actor:    "user",
		Source:   "web",
		UserID:   owner.ID,
		Metadata: `{"email":"audit-owner@example.com","2fa":"verified","unexpected_extra":"dropped"}`,
	}); err != nil {
		t.Fatalf("create login activity: %v", err)
	}

	forbidden := []string{
		origTitle,
		updatedTitle,
		secretField,
		secretBody,
		secretFile,
		coll2.Slug,
		renamedSlug,
		ws.Slug,
		"unexpected_extra",
	}

	// Check GET /api/v1/audit-log
	rr = doRequestWithCookie(srv, http.MethodGet, "/api/v1/audit-log?limit=100", nil, adminSess)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /audit-log: %d %s", rr.Code, rr.Body.String())
	}
	auditBody := rr.Body.String()
	for _, s := range forbidden {
		if strings.Contains(auditBody, s) {
			t.Errorf("GET /api/v1/audit-log leaked %q in response: %s", s, auditBody)
		}
	}
	if !strings.Contains(auditBody, "TestAgentName") {
		t.Errorf("GET /api/v1/audit-log dropped agent name from metadata: %s", auditBody)
	}
	if !strings.Contains(auditBody, "audit-owner@example.com") {
		t.Errorf("GET /api/v1/audit-log dropped login email from metadata: %s", auditBody)
	}

	// Check GET /api/v1/admin/users/{ownerID}/activity
	rr = doRequestWithCookie(srv, http.MethodGet, "/api/v1/admin/users/"+owner.ID+"/activity?limit=50", nil, adminSess)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /admin/users/%s/activity: %d %s", owner.ID, rr.Code, rr.Body.String())
	}
	userActBody := rr.Body.String()
	for _, s := range forbidden {
		if strings.Contains(userActBody, s) {
			t.Errorf("GET /api/v1/admin/users/{id}/activity leaked %q in response: %s", s, userActBody)
		}
	}
	if !strings.Contains(userActBody, "TestAgentName") {
		t.Errorf("GET /api/v1/admin/users/{id}/activity dropped agent name from metadata: %s", userActBody)
	}

	// Control: workspace member's own activity feed is UNCHANGED and still shows the title and field value.
	rr = doRequestWithCookie(srv, http.MethodGet, "/api/v1/workspaces/"+renamedSlug+"/activity?limit=50", nil, ownerSess)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET workspace activity: %d %s", rr.Code, rr.Body.String())
	}
	memberFeed := rr.Body.String()
	if !strings.Contains(memberFeed, updatedTitle) || !strings.Contains(memberFeed, secretField) {
		t.Errorf("member activity feed should remain unchanged and include update details: %s", memberFeed)
	}
}

func TestAdminActivityMetadata_FilterRules(t *testing.T) {
	t.Parallel()

	// Unlisted action keeps no metadata.
	if got := filterAdminActivityMetadata("unknown_future_action", `{"agent":"bot","secret":"leak"}`); got != "{}" {
		t.Errorf("unlisted action = %q, want {}", got)
	}
	// Malformed JSON becomes "{}".
	if got := filterAdminActivityMetadata("updated", `not valid json{`); got != "{}" {
		t.Errorf("malformed metadata = %q, want {}", got)
	}
	// Empty metadata becomes "{}".
	if got := filterAdminActivityMetadata("updated", ""); got != "{}" {
		t.Errorf("empty metadata = %q, want {}", got)
	}
	// Workspace rename drops all user-typed fields.
	if got := filterAdminActivityMetadata("workspace.renamed", `{"previous_slug":"old-co","slug":"new-co"}`); got != "{}" {
		t.Errorf("workspace.renamed = %q, want {}", got)
	}
	// Item update keeps agent/ids/enums and strips changes/not_unique/dropped_fields.
	got := filterAdminActivityMetadata("updated", `{"agent":"cli","changes":"title: A -> B","not_unique":"field=val","dropped_fields":"secret_field","seq":"4","prev_seq":"3","bulk_op":"assign"}`)
	var m map[string]any
	if err := json.Unmarshal([]byte(got), &m); err != nil {
		t.Fatalf("unmarshal filtered updated: %v (%s)", err, got)
	}
	if m["agent"] != "cli" || m["seq"] != "4" || m["prev_seq"] != "3" || m["bulk_op"] != "assign" {
		t.Errorf("updated missing expected keys: %+v", m)
	}
	for _, drop := range []string{"changes", "not_unique", "dropped_fields"} {
		if _, exists := m[drop]; exists {
			t.Errorf("updated kept forbidden key %q: %+v", drop, m)
		}
	}
}

// TestAdminActivityMetadata_SourceWalkCoversAllActions walks internal/models/activity.go
// and every non-test Go file in internal/server and internal/store to ensure
// every action constant, every ValidActions entry, and every literal action
// string passed to an activity writer is present in adminActivityMetadataKeys.
func TestAdminActivityMetadata_SourceWalkCoversAllActions(t *testing.T) {
	t.Parallel()

	fset := token.NewFileSet()
	seen := map[string]string{} // action -> source location

	// 1. Parse internal/models/activity.go for all Action* constants and ValidActions literals.
	actFile := filepath.Join("..", "models", "activity.go")
	mf, err := parser.ParseFile(fset, actFile, nil, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", actFile, err)
	}
	for _, decl := range mf.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok {
			continue
		}
		for _, spec := range gd.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			for i, name := range vs.Names {
				if gd.Tok == token.CONST && strings.HasPrefix(name.Name, "Action") && i < len(vs.Values) {
					if s, ok := stringLitValue(vs.Values[i]); ok {
						seen[s] = "internal/models/activity.go:" + name.Name
					}
				}
				if gd.Tok == token.VAR && name.Name == "ValidActions" && i < len(vs.Values) {
					if cl, ok := vs.Values[i].(*ast.CompositeLit); ok {
						for _, elt := range cl.Elts {
							if s, ok := stringLitValue(elt); ok {
								seen[s] = "internal/models/activity.go:ValidActions"
							}
						}
					}
				}
			}
		}
	}

	// 2. Walk internal/server and internal/store for literal action strings passed to any writer.
	writerActionArgIndex := map[string]int{
		"logActivity":                    2,
		"logActivityWithMeta":            2,
		"logActivityWithMetaReturningID": 2,
		"activityForRequest":             2,
		"logAuditEvent":                  0,
		"logAuditEventForUser":           0,
		"logWorkspaceAuditEvent":         1,
	}

	for _, relDir := range []string{"internal/server", "internal/store"} {
		absDir := filepath.Join("..", "..", relDir)
		entries, err := os.ReadDir(absDir)
		if err != nil {
			t.Fatalf("readdir %s: %v", absDir, err)
		}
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
			ast.Inspect(f, func(n ast.Node) bool {
				switch x := n.(type) {
				case *ast.CallExpr:
					fnName := callFuncName(x.Fun)
					if idx, ok := writerActionArgIndex[fnName]; ok && idx < len(x.Args) {
						if s, ok := stringLitValue(x.Args[idx]); ok && s != "" {
							if _, exists := seen[s]; !exists {
								pos := fset.Position(x.Pos())
								seen[s] = relPath + ":" + strconv.Itoa(pos.Line)
							}
						}
					}
				case *ast.CompositeLit:
					if isModelsActivityType(x.Type) {
						for _, elt := range x.Elts {
							kv, ok := elt.(*ast.KeyValueExpr)
							if !ok {
								continue
							}
							ident, ok := kv.Key.(*ast.Ident)
							if !ok || ident.Name != "Action" {
								continue
							}
							if s, ok := stringLitValue(kv.Value); ok && s != "" {
								if _, exists := seen[s]; !exists {
									pos := fset.Position(x.Pos())
									seen[s] = relPath + ":" + strconv.Itoa(pos.Line)
								}
							}
						}
					}
				}
				return true
			})
		}
	}

	if len(seen) < 50 {
		t.Fatalf("source walk found only %d actions; expected at least 50", len(seen))
	}
	for action, loc := range seen {
		if _, ok := adminActivityMetadataKeys[action]; !ok {
			t.Errorf("action %q (from %s) is missing from adminActivityMetadataKeys", action, loc)
		}
	}
}

func stringLitValue(e ast.Expr) (string, bool) {
	lit, ok := e.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return "", false
	}
	s, err := strconv.Unquote(lit.Value)
	if err != nil {
		return "", false
	}
	return s, true
}

func callFuncName(e ast.Expr) string {
	switch x := e.(type) {
	case *ast.Ident:
		return x.Name
	case *ast.SelectorExpr:
		return x.Sel.Name
	default:
		return ""
	}
}

func isModelsActivityType(e ast.Expr) bool {
	sel, ok := e.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	pkg, ok := sel.X.(*ast.Ident)
	return ok && pkg.Name == "models" && sel.Sel.Name == "Activity"
}
