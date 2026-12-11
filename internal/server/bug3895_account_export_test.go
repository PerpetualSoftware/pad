package server

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// BUG-3895: a deadline that passes after the last preflight read and before
// the body answers 503 as JSON, not a 200 whose body is cut.
func TestBUG3895_DeadlinePassedAfterThePreflightAnswers503(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	tok := bug3626Owner(t, srv)
	// Long enough for every preflight read to finish on a loaded machine. A
	// stalled read answers 503 too, so preflightDone tells the cases apart.
	const timeout = 3 * time.Second
	srv.accountExportHooks.timeout = timeout
	var preflightDone atomic.Bool
	srv.accountExportHooks.afterPreflight = func() {
		preflightDone.Store(true)
		// The deadline was set before this hook ran, so it passes first.
		time.Sleep(timeout + 250*time.Millisecond)
	}

	// Not bug3626Export: the response headers are under test.
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	req, err := http.NewRequest(http.MethodGet, ts.URL+"/api/v1/auth/export", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("User-Agent", testSessionUA)
	req.AddCookie(&http.Cookie{Name: sessionCookieName(srv.secureCookies), Value: tok})
	resp, err := ts.Client().Do(req)
	if !preflightDone.Load() {
		t.Fatalf("instrument: the preflight reads did not finish within %v, so the late deadline was not reached (%v)", timeout, err)
	}
	if err != nil {
		// A body cut before the first flush takes the status line with it.
		t.Fatalf("the export was cut before any response arrived, want a 503: %v", err)
	}
	defer resp.Body.Close()
	body, readErr := io.ReadAll(resp.Body)

	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("status = %d, want 503", resp.StatusCode)
	}
	if readErr != nil {
		t.Errorf("the response body was cut: %v", readErr)
	}
	var e struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &e); err != nil {
		t.Errorf("the body is not JSON: %v\n%s", err, body)
	} else if e.Error.Code != "unavailable" {
		t.Errorf("error code = %q, want unavailable", e.Error.Code)
	}
	if cd := resp.Header.Get("Content-Disposition"); cd != "" {
		t.Errorf("Content-Disposition = %q on a refused export, want none", cd)
	}
	if parsesAsCompleteExport(body) {
		t.Errorf("the refusal parses as a complete export:\n%s", body)
	}
}

// A read abandoned at the deadline can outlive the handler, so it holds its
// own copy of the request: a later change to the original does not reach it.
func TestBUG3895_AnAbandonedReadHoldsItsOwnRequest(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	_ = bug3626Owner(t, srv)
	owner, err := srv.store.GetUserByEmail("bug3626@example.com")
	if err != nil || owner == nil {
		t.Fatalf("owner: %v", err)
	}
	// Long enough for the workspace listing to finish before the stall.
	srv.accountExportHooks.timeout = 2 * time.Second

	got := make(chan *http.Request, 1)
	readDone := make(chan struct{})
	// Cleanups run last first: the stall is released, then this waits for the
	// read, then the server closes.
	t.Cleanup(func() {
		select {
		case <-readDone:
		case <-time.After(10 * time.Second):
			t.Error("the abandoned read did not finish")
		}
	})
	stall := bug3659Stall(t)
	srv.accountExportHooks.visibleColls = func(r *http.Request, _ string) ([]string, error) {
		defer close(readDone)
		got <- r
		stall()
		return nil, nil
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/export", nil)
	req = req.WithContext(WithCurrentUser(req.Context(), owner))
	rr := httptest.NewRecorder()
	srv.handleExportAccount(rr, req)
	if rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("a stalled access check answered %d, want 503: %s", rr.Code, rr.Body.String())
	}
	var captured *http.Request
	select {
	case captured = <-got:
	case <-time.After(5 * time.Second):
		t.Fatal("instrument: the export never reached the stalled access check")
	}
	select {
	case <-readDone:
		t.Fatal("instrument: the read finished before the request was changed")
	default:
	}

	req.Header.Set("Authorization", "Bearer x")
	if !isBearerAuth(req) {
		t.Fatal("instrument: the original request does not read as bearer")
	}
	if isBearerAuth(captured) {
		t.Error("the abandoned read sees a header set on the original request after the handler returned")
	}
}

// visibleCollectionIDs and the export's preflight share
// visibleCollectionIDsOn, so the BUG-3334 fault seam is called there and
// nowhere else.
func TestBUG3895_VisibleCollectionIDsFaultIsCalledOnlyInTheSharedHelper(t *testing.T) {
	t.Parallel()
	names, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	scanned := 0
	var callers []string
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		scanned++
		for _, d := range f.Decls {
			where := name + ":(package level)"
			if fd, ok := d.(*ast.FuncDecl); ok {
				where = name + ":" + fd.Name.Name
			}
			ast.Inspect(d, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "visibleCollectionIDsFault" {
					callers = append(callers, where)
				}
				return true
			})
		}
	}
	if scanned == 0 {
		t.Fatal("instrument: the scan found no non-test .go files")
	}
	slices.Sort(callers)
	callers = slices.Compact(callers)
	if want := []string{"server.go:visibleCollectionIDsOn"}; !slices.Equal(callers, want) {
		t.Errorf("visibleCollectionIDsFault is called in %v, want only %v", callers, want)
	}
}
