package server

import (
	"bytes"
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/PerpetualSoftware/pad/internal/store"
)

func TestTask4431SingleImportStoreCall(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	var calls []token.Position
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		for node := range ast.Preorder(file) {
			if call, ok := node.(*ast.CallExpr); ok {
				if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "ImportWorkspaceWithReport" {
					calls = append(calls, fset.Position(call.Pos()))
				}
			}
		}
	}
	if len(calls) != 1 {
		t.Fatalf("want one gated ImportWorkspaceWithReport call, found %v", calls)
	}
}

func takeImportSlot(t *testing.T, g *importGate, owner string) func() {
	t.Helper()
	release, err := g.acquire(t.Context(), owner)
	if err != nil {
		t.Fatal(err)
	}
	return release
}

func checkImportSlots(t *testing.T, g *importGate, want int, owners map[string]int) {
	t.Helper()
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.running != want || !maps.Equal(g.byOwner, owners) {
		t.Fatalf("running %d, owners %v, want %d and %v", g.running, g.byOwner, want, owners)
	}
}

func TestTask4431ImportGateTotal(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := newImportGate(2, 2, time.Second)
		first := takeImportSlot(t, g, "a")
		second := takeImportSlot(t, g, "b")
		ready := make(chan func(), 1)
		go func() {
			release, err := g.acquire(t.Context(), "c")
			if err != nil {
				t.Error(err)
			}
			ready <- release
		}()
		synctest.Wait()
		select {
		case <-ready:
			t.Fatal("third owner did not wait for a slot")
		default:
		}
		first()
		third := <-ready
		checkImportSlots(t, g, 2, map[string]int{"b": 1, "c": 1})
		first()
		checkImportSlots(t, g, 2, map[string]int{"b": 1, "c": 1})
		second()
		third()
		checkImportSlots(t, g, 0, nil)
	})
}

func TestTask4431ImportGateOwnerAndTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := newImportGate(2, 1, 10*time.Millisecond)
		first := takeImportSlot(t, g, "")
		start := time.Now()
		if release, err := g.acquire(t.Context(), ""); release != nil || !errors.Is(err, errImportBusy) {
			t.Fatalf("second anonymous import got release=%t, err=%v", release != nil, err)
		}
		if elapsed := time.Since(start); elapsed != g.wait {
			t.Fatalf("waited %v, want %v", elapsed, g.wait)
		}
		checkImportSlots(t, g, 1, map[string]int{"": 1})
		second := takeImportSlot(t, g, "other")
		first()
		second()
		checkImportSlots(t, g, 0, nil)
	})
}

func TestTask4431ImportGateCanceled(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := newImportGate(1, 1, time.Second)
		first := takeImportSlot(t, g, "a")
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan error, 1)
		go func() {
			_, err := g.acquire(ctx, "b")
			done <- err
		}()
		synctest.Wait()
		cancel()
		synctest.Wait()
		select {
		case err := <-done:
			if !errors.Is(err, errImportBusy) {
				t.Fatalf("canceled waiter returned %v", err)
			}
		default:
			t.Fatal("canceled waiter still blocked")
		}
		checkImportSlots(t, g, 1, map[string]int{"a": 1})
		first()
		checkImportSlots(t, g, 0, nil)
	})
}

func TestTask4431ImportGateConcurrent(t *testing.T) {
	g := newImportGate(4, 2, time.Second)
	start := make(chan struct{})
	var wg sync.WaitGroup
	var total atomic.Int32
	var owners [3]atomic.Int32
	for i := range 96 {
		owner := i % len(owners)
		wg.Go(func() {
			<-start
			release, err := g.acquire(t.Context(), strconv.Itoa(owner))
			if err != nil {
				t.Error(err)
				return
			}
			if n := total.Add(1); n > 4 {
				t.Errorf("%d concurrent imports", n)
			}
			if n := owners[owner].Add(1); n > 2 {
				t.Errorf("%d concurrent imports for owner %d", n, owner)
			}
			runtime.Gosched()
			owners[owner].Add(-1)
			total.Add(-1)
			release()
		})
	}
	close(start)
	wg.Wait()
	checkImportSlots(t, g, 0, nil)
}

func TestTask4431ImportGateHTTP(t *testing.T) {
	srv := attachmentsServerOn(t, store.DriverSQLite)
	user, tok := memberImporter(t, srv)
	g := srv.importGate
	if g == nil || g.limit != 4 || g.perOwner != 2 || g.wait != 10*time.Second {
		t.Fatalf("unexpected server import gate %+v", g)
	}
	g.wait = 10 * time.Millisecond
	bundle := realBundleWithBlob(t)
	const key = "gate-4431"
	data := models.WorkspaceExport{
		Version:   1,
		Workspace: models.WorkspaceExportMeta{Name: "gate-json", Slug: "gate-json"},
	}
	postJSON := func() *httptest.ResponseRecorder {
		return doRequestWithCookie(srv, "POST", "/api/v1/workspaces/import", data, tok)
	}
	postBundle := func() *httptest.ResponseRecorder {
		return importKeyed(srv, "gate-bundle", key, bytes.NewReader(bundle), tok)
	}

	first := takeImportSlot(t, g, user.ID)
	second := takeImportSlot(t, g, user.ID)
	for _, tc := range []struct {
		slug string
		post func() *httptest.ResponseRecorder
	}{
		{"gate-json", postJSON},
		{"gate-bundle", postBundle},
	} {
		rr := tc.post()
		if rr.Code != http.StatusServiceUnavailable || rr.Header().Get("Retry-After") != "30" {
			t.Fatalf("%s got %d, Retry-After %q, body %s", tc.slug, rr.Code, rr.Header().Get("Retry-After"), rr.Body)
		}
		code, message := importErrorEnvelope(t, rr.Body.Bytes())
		if code != "import_busy" || message != "This server is already running as many workspace imports as it can. Nothing was created; try again in a minute." {
			t.Fatalf("%s refusal: %s %q", tc.slug, code, message)
		}
		if ws, err := srv.store.GetWorkspaceBySlug(tc.slug); err != nil || ws != nil {
			t.Fatalf("refused %s left workspace %v, err %v", tc.slug, ws, err)
		}
	}
	if code, st := importStatus(t, srv, key, tok); code != http.StatusOK || st.State != "not_created" {
		t.Fatalf("refused bundle status %d %+v", code, st)
	}
	checkImportSlots(t, g, 2, map[string]int{user.ID: 2})
	first()
	second()

	srv.importBundleAfterMintHook = func() { checkImportSlots(t, g, 0, nil) }
	for _, post := range []func() *httptest.ResponseRecorder{postJSON, postBundle} {
		if rr := post(); rr.Code != http.StatusCreated {
			t.Fatalf("retry got %d %s", rr.Code, rr.Body)
		}
		checkImportSlots(t, g, 0, nil)
	}
	if code, st := importStatus(t, srv, key, tok); code != http.StatusOK || st.State != "complete" {
		t.Fatalf("retried bundle status %d %+v", code, st)
	}

	data.Version = 0
	rr := postJSON()
	if rr.Code != http.StatusBadRequest || !strings.Contains(rr.Body.String(), "unsupported export version") {
		t.Fatalf("want store validation error, got %d %s", rr.Code, rr.Body)
	}
	checkImportSlots(t, g, 0, nil)
}

func TestTask4431ImportGatePanic(t *testing.T) {
	srv := attachmentsServerOn(t, store.DriverSQLite)
	defer func() {
		if recover() == nil {
			t.Fatal("expected a panic reading the nil export in the store")
		}
		checkImportSlots(t, srv.importGate, 0, nil)
	}()
	srv.importWorkspace(t.Context(), nil, "", workspaceMintAuth{})
}
