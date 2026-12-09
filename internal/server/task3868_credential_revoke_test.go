package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/PerpetualSoftware/pad/internal/email"
	"github.com/PerpetualSoftware/pad/internal/models"
)

// TASK-3868: POST /api/v1/credentials/revoke lets anyone who finds a leaked
// pad_ key revoke it. The answer depends only on the request, never on
// whether a key was live; a live key is deleted and its owner's connections
// kicked before the response, and the owner is told afterwards.

const (
	task3868Path     = "/api/v1/credentials/revoke"
	task3868Reporter = "203.0.113.77"
	task3868UA       = "leak-scanner/9.9 (reporter-agent-marker)"
)

type task3868Mail struct {
	To      string
	Subject string
	HTML    string
	Plain   string
}

type task3868Mailbox struct {
	mu   sync.Mutex
	mail []task3868Mail
}

func (m *task3868Mailbox) all() []task3868Mail {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]task3868Mail(nil), m.mail...)
}

type task3868Fixture struct {
	t     *testing.T
	srv   *Server
	owner *models.User
	tok   *models.APITokenWithSecret
	box   *task3868Mailbox
}

func newTask3868Fixture(t *testing.T) *task3868Fixture {
	t.Helper()
	srv := testServer(t)
	// The production floor is 500 ms; most cases do not measure it.
	srv.credentialRevokeFloor = time.Millisecond
	f := &task3868Fixture{t: t, srv: srv, box: &task3868Mailbox{}}
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var p struct {
			To []struct {
				Address string `json:"address"`
			} `json:"to"`
			Subject string `json:"subject"`
			HTML    string `json:"html"`
			Plain   string `json:"plain"`
		}
		if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
			t.Errorf("mail stub decode: %v", err)
		}
		m := task3868Mail{Subject: p.Subject, HTML: p.HTML, Plain: p.Plain}
		if len(p.To) > 0 {
			m.To = p.To[0].Address
		}
		f.box.mu.Lock()
		f.box.mail = append(f.box.mail, m)
		f.box.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"success":true}`))
	}))
	t.Cleanup(stub.Close)
	sender := email.NewSender("test-key", "pad@example.com", "Pad", "")
	sender.SetEndpoint(stub.URL, stub.Client())
	srv.SetEmailSender(sender)
	f.owner = mkUser(t, srv, "leaky-owner@example.com")
	f.tok = f.mint(f.owner, "ci deploy key")
	return f
}

func (f *task3868Fixture) mint(u *models.User, name string) *models.APITokenWithSecret {
	f.t.Helper()
	tok, err := f.srv.store.CreateAPIToken(u.ID, models.APITokenCreate{Name: name}, 0, 0)
	if err != nil {
		f.t.Fatalf("CreateAPIToken: %v", err)
	}
	return tok
}

// post sends a raw body from addr; edit may add headers.
func (f *task3868Fixture) post(body, addr string, edit func(*http.Request)) *httptest.ResponseRecorder {
	f.t.Helper()
	req := httptest.NewRequest("POST", task3868Path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", task3868UA)
	req.RemoteAddr = addr + ":4242"
	if edit != nil {
		edit(req)
	}
	rr := httptest.NewRecorder()
	f.srv.ServeHTTP(rr, req)
	return rr
}

func (f *task3868Fixture) postKeys(keys ...string) *httptest.ResponseRecorder {
	f.t.Helper()
	b, _ := json.Marshal(map[string]any{"keys": keys})
	return f.post(string(b), task3868Reporter, nil)
}

// settle waits for the post-response work (activity row, mail).
func (f *task3868Fixture) settle() { f.srv.bg.Wait() }

func (f *task3868Fixture) live(key string) bool {
	f.t.Helper()
	v, err := f.srv.store.ValidateTokenForLiveness(key)
	if err != nil {
		f.t.Fatalf("validate: %v", err)
	}
	return v != nil
}

func (f *task3868Fixture) rows() []models.Activity {
	f.t.Helper()
	rows, err := f.srv.store.ListAuditLog(models.AuditLogParams{Action: models.ActionTokenRevoked, Limit: 100})
	if err != nil {
		f.t.Fatalf("ListAuditLog: %v", err)
	}
	return rows
}

func task3868Miss() string { return "pad_" + strings.Repeat("ab", 32) }

func task3868Want(t *testing.T, rr *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	if rr.Code != status {
		t.Fatalf("status %d, want %d: %s", rr.Code, status, rr.Body.String())
	}
	if code == "" {
		return
	}
	var e struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &e)
	if e.Error.Code != code {
		t.Fatalf("code %q, want %q: %s", e.Error.Code, code, rr.Body.String())
	}
}

func TestTask3868_RevokedBearerGets401Next(t *testing.T) {
	f := newTask3868Fixture(t)
	if rr := doRequestWithBearer(f.srv, "GET", "/api/v1/auth/tokens", f.tok.Token, nil); rr.Code != http.StatusOK {
		t.Fatalf("control: the key does not authenticate: %d %s", rr.Code, rr.Body.String())
	}
	task3868Want(t, f.postKeys(f.tok.Token), http.StatusOK, "")
	if rr := doRequestWithBearer(f.srv, "GET", "/api/v1/auth/tokens", f.tok.Token, nil); rr.Code != http.StatusUnauthorized {
		t.Fatalf("the revoked key still authenticates: %d %s", rr.Code, rr.Body.String())
	}
}

// The oracle: a live key and a miss get the same status, body and headers.
func TestTask3868_LiveAndMissByteIdentical(t *testing.T) {
	f := newTask3868Fixture(t)
	live := f.postKeys(f.tok.Token)
	miss := f.postKeys(task3868Miss())
	if f.live(f.tok.Token) {
		t.Fatal("control: the live key was not revoked")
	}
	if live.Code != http.StatusOK || miss.Code != live.Code {
		t.Fatalf("status live=%d miss=%d", live.Code, miss.Code)
	}
	if !bytes.Equal(live.Body.Bytes(), miss.Body.Bytes()) {
		t.Fatalf("bodies differ:\nlive: %s\nmiss: %s", live.Body.String(), miss.Body.String())
	}
	if want := `{"message":"Any live key among these has been revoked.","received":1}`; strings.TrimSpace(live.Body.String()) != want {
		t.Fatalf("body %s, want %s", live.Body.String(), want)
	}
	norm := func(h http.Header) http.Header {
		c := h.Clone()
		c.Del("Date")
		for k := range c {
			if strings.Contains(strings.ToLower(k), "request-id") {
				c.Del(k)
			}
		}
		return c
	}
	lh, mh := norm(live.Header()), norm(miss.Header())
	if fmt.Sprint(lh) != fmt.Sprint(mh) {
		t.Fatalf("headers differ:\nlive: %v\nmiss: %v", lh, mh)
	}
	if live.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", live.Header().Get("Cache-Control"))
	}
}

func TestTask3868_FloorHonouredForBoth(t *testing.T) {
	f := newTask3868Fixture(t)
	f.srv.credentialRevokeFloor = 40 * time.Millisecond
	for name, key := range map[string]string{"live": f.tok.Token, "miss": task3868Miss()} {
		start := time.Now()
		task3868Want(t, f.postKeys(key), http.StatusOK, "")
		if d := time.Since(start); d < 40*time.Millisecond {
			t.Errorf("%s answered after %v, before the 40ms floor", name, d)
		}
	}
}

// One activity row with the key's name and prefix and no secret; the
// reporter's address and agent land only in the admin-only columns.
func TestTask3868_OneActivityRowNoSecret(t *testing.T) {
	f := newTask3868Fixture(t)
	task3868Want(t, f.postKeys(f.tok.Token), http.StatusOK, "")
	f.settle()
	rows := f.rows()
	if len(rows) != 1 {
		t.Fatalf("%d token_revoked rows, want 1", len(rows))
	}
	a := rows[0]
	if a.UserID != f.owner.ID || a.Actor != "system" || a.Source != "system" || a.WorkspaceID != "" {
		t.Fatalf("row %+v: want user %s, actor/source system, no workspace", a, f.owner.ID)
	}
	var meta map[string]string
	if err := json.Unmarshal([]byte(a.Metadata), &meta); err != nil {
		t.Fatalf("metadata %q: %v", a.Metadata, err)
	}
	want := map[string]string{"token_id": f.tok.ID, "name": "ci deploy key", "prefix": f.tok.Prefix, "via": "exposure_report"}
	if fmt.Sprint(meta) != fmt.Sprint(want) {
		t.Fatalf("metadata %v, want %v", meta, want)
	}
	for _, s := range []string{f.tok.Token[8:], task3868Reporter, task3868UA} {
		if strings.Contains(a.Metadata, s) {
			t.Fatalf("the owner-visible metadata carries %q: %s", s, a.Metadata)
		}
	}
	if a.IPAddress != task3868Reporter || a.UserAgent != task3868UA {
		t.Fatalf("admin-only columns ip=%q ua=%q, want the reporter's", a.IPAddress, a.UserAgent)
	}
}

func TestTask3868_MailNamesKeyNotSecret(t *testing.T) {
	f := newTask3868Fixture(t)
	task3868Want(t, f.postKeys(f.tok.Token), http.StatusOK, "")
	f.settle()
	mail := f.box.all()
	if len(mail) != 1 {
		t.Fatalf("%d mails, want 1", len(mail))
	}
	m := mail[0]
	if m.To != f.owner.Email || m.Subject != "A Pad API key was revoked" {
		t.Fatalf("mail to %q subject %q", m.To, m.Subject)
	}
	for _, body := range []string{m.HTML, m.Plain} {
		if !strings.Contains(body, "ci deploy key") || !strings.Contains(body, f.tok.Prefix+"…") {
			t.Fatalf("mail does not name the key and prefix:\n%s", body)
		}
		for _, s := range []string{f.tok.Token[8:], task3868Reporter, task3868UA} {
			if strings.Contains(body, s) {
				t.Fatalf("mail carries %q:\n%s", s, body)
			}
		}
	}
}

func TestTask3868_DuplicateOneMailOneRow(t *testing.T) {
	f := newTask3868Fixture(t)
	task3868Want(t, f.postKeys(f.tok.Token), http.StatusOK, "")
	task3868Want(t, f.postKeys(f.tok.Token), http.StatusOK, "")
	f.settle()
	if n := len(f.box.all()); n != 1 {
		t.Fatalf("%d mails for one key reported twice, want 1", n)
	}
	if n := len(f.rows()); n != 1 {
		t.Fatalf("%d rows for one key reported twice, want 1", n)
	}
}

func TestTask3868_MissSendsNothing(t *testing.T) {
	f := newTask3868Fixture(t)
	task3868Want(t, f.postKeys(task3868Miss()), http.StatusOK, "")
	f.settle()
	if n := len(f.box.all()); n != 0 {
		t.Fatalf("%d mails for a miss, want 0", n)
	}
	if n := len(f.rows()); n != 0 {
		t.Fatalf("%d rows for a miss, want 0", n)
	}
	if !f.live(f.tok.Token) {
		t.Fatal("a miss revoked a bystander key")
	}
}

func TestTask3868_OwnerKickRecorded(t *testing.T) {
	f := newTask3868Fixture(t)
	kick, unreg := f.srv.accessKicks().register(f.owner.ID, "")
	defer unreg()
	task3868Want(t, f.postKeys(f.tok.Token), http.StatusOK, "")
	// The kick runs before the response, so it is already buffered.
	select {
	case <-kick:
	default:
		t.Fatal("the owner's connections were not kicked before the response")
	}
}

// A refused batch revokes nothing, even when it holds a live key.
func TestTask3868_RefusedBatchRevokesNothing(t *testing.T) {
	f := newTask3868Fixture(t)
	k := f.tok.Token
	many := make([]string, 21)
	for i := range many {
		many[i] = fmt.Sprintf("pad_%064x", i+1)
	}
	many[20] = k
	manyJSON, _ := json.Marshal(map[string]any{"keys": many})
	cases := []struct {
		name, body, code, detail string
		index                    int
	}{
		{"not json", `{"keys":[` + `"` + k + `"`, "invalid_body", "", -1},
		{"unknown field", `{"keys":["` + k + `"],"note":"x"}`, "invalid_body", "", -1},
		{"trailing data", `{"keys":["` + k + `"]} {}`, "invalid_body", "", -1},
		{"repeated member", `{"keys":["` + k + `"],"keys":["` + k + `"]}`, "invalid_body", "", -1},
		{"over the cap", `{"keys":["` + k + `"]}` + strings.Repeat(" ", 8<<10), "invalid_body", "", -1},
		{"keys missing", `{}`, "validation_error", "required", -1},
		{"keys empty", `{"keys":[]}`, "validation_error", "required", -1},
		{"too many", string(manyJSON), "validation_error", "range", -1},
		{"bad element", `{"keys":["` + k + `","pad_xyz"]}`, "validation_error", "format", 1},
		{"uppercase hex", `{"keys":["` + k + `","pad_` + strings.Repeat("AB", 32) + `"]}`, "validation_error", "format", 1},
		{"other prefix", `{"keys":["padsess_` + strings.Repeat("ab", 32) + `","` + k + `"]}`, "validation_error", "format", 0},
		{"not a string", `{"keys":["` + k + `",7]}`, "invalid_body", "", -1},
		// null decodes as an empty key, which is not a pad_ key.
		{"null element", `{"keys":["` + k + `",null]}`, "validation_error", "format", 1},
	}
	for i, c := range cases {
		// One address per case: the table is longer than the address burst.
		rr := f.post(c.body, fmt.Sprintf("198.51.100.%d", 10+i), nil)
		if rr.Code != http.StatusBadRequest {
			t.Fatalf("%s: %d %s, want 400", c.name, rr.Code, rr.Body.String())
		}
		var e struct {
			Error struct {
				Code    string         `json:"code"`
				Details map[string]any `json:"details"`
			} `json:"error"`
		}
		_ = json.Unmarshal(rr.Body.Bytes(), &e)
		if e.Error.Code != c.code {
			t.Fatalf("%s: code %q, want %q: %s", c.name, e.Error.Code, c.code, rr.Body.String())
		}
		if c.detail != "" {
			if e.Error.Details["field"] != "keys" || e.Error.Details["code"] != c.detail {
				t.Fatalf("%s: details %v, want field keys code %s", c.name, e.Error.Details, c.detail)
			}
			if c.index >= 0 && e.Error.Details["index"] != float64(c.index) {
				t.Fatalf("%s: details %v, want index %d", c.name, e.Error.Details, c.index)
			}
		}
		if !f.live(k) {
			t.Fatalf("%s: a refused batch revoked the live key", c.name)
		}
	}
}

func TestTask3868_DedupTrimmedReceivedOne(t *testing.T) {
	f := newTask3868Fixture(t)
	k := f.tok.Token
	rr := f.postKeys(k, k, " "+k+" ")
	task3868Want(t, rr, http.StatusOK, "")
	var out struct {
		Received int `json:"received"`
	}
	parseJSON(t, rr, &out)
	if out.Received != 1 {
		t.Fatalf("received %d, want 1", out.Received)
	}
	if f.live(k) {
		t.Fatal("the key was not revoked")
	}
	f.settle()
	if n := len(f.box.all()); n != 1 {
		t.Fatalf("%d mails, want 1", n)
	}
}

func TestTask3868_AddrLimit(t *testing.T) {
	f := newTask3868Fixture(t)
	body := `{"keys":["` + task3868Miss() + `"]}`
	for i := 0; i < 10; i++ {
		task3868Want(t, f.post(body, task3868Reporter, nil), http.StatusOK, "")
	}
	rr := f.post(body, task3868Reporter, nil)
	task3868Want(t, rr, http.StatusTooManyRequests, "rate_limited")
	if rr.Header().Get("Retry-After") == "" {
		t.Fatal("429 without Retry-After")
	}
	task3868Want(t, f.post(body, "198.51.100.9", nil), http.StatusOK, "")
}

func TestTask3868_KeysLimitPast100(t *testing.T) {
	f := newTask3868Fixture(t)
	n := 0
	for batch := 0; batch < 5; batch++ {
		keys := make([]string, 20)
		for i := range keys {
			n++
			keys[i] = fmt.Sprintf("pad_%064x", n)
		}
		task3868Want(t, f.postKeys(keys...), http.StatusOK, "")
	}
	rr := f.postKeys(f.tok.Token)
	task3868Want(t, rr, http.StatusTooManyRequests, "rate_limited")
	if rr.Header().Get("Retry-After") == "" {
		t.Fatal("429 without Retry-After")
	}
	if !f.live(f.tok.Token) {
		t.Fatal("a batch refused by the key limit revoked its live key")
	}
}

// The route reads no caller credential: a Bearer and a session cookie on
// the request are neither used nor touched.
func TestTask3868_CallerCredentialsUntouched(t *testing.T) {
	f := newTask3868Fixture(t)
	caller := mkUser(t, f.srv, "caller@example.com")
	callerTok := f.mint(caller, "caller key")
	sess, err := f.srv.store.CreateSession(caller.ID, "web", "127.0.0.1", testSessionUA, webSessionTTL)
	if err != nil {
		t.Fatal(err)
	}
	rr := f.post(`{"keys":["`+task3868Miss()+`"]}`, task3868Reporter, func(r *http.Request) {
		r.Header.Set("Authorization", "Bearer "+callerTok.Token)
		r.AddCookie(&http.Cookie{Name: sessionCookieName(false), Value: sess})
	})
	task3868Want(t, rr, http.StatusOK, "")
	if !f.live(callerTok.Token) {
		t.Fatal("the caller's own Bearer was revoked")
	}
	if info, err := f.srv.store.ValidateSession(sess); err != nil || info == nil {
		t.Fatalf("the caller's session did not survive: %v", err)
	}
	if rr.Header().Get("Set-Cookie") != "" {
		t.Fatalf("Set-Cookie %q", rr.Header().Get("Set-Cookie"))
	}
	// The same request with a garbage Bearer is not refused as unauthenticated.
	rr = f.post(`{"keys":["`+task3868Miss()+`"]}`, task3868Reporter, func(r *http.Request) {
		r.Header.Set("Authorization", "Bearer pad_"+strings.Repeat("0", 64))
	})
	task3868Want(t, rr, http.StatusOK, "")
}

func TestTask3868_NoCORSNoCookie(t *testing.T) {
	f := newTask3868Fixture(t)
	rr := f.post(`{"keys":["`+f.tok.Token+`"]}`, task3868Reporter, func(r *http.Request) {
		r.Header.Set("Origin", "https://evil.example")
	})
	task3868Want(t, rr, http.StatusOK, "")
	for _, h := range []string{"Access-Control-Allow-Origin", "Access-Control-Allow-Credentials", "Set-Cookie"} {
		if v := rr.Header().Get(h); v != "" {
			t.Fatalf("%s = %q", h, v)
		}
	}
}

// A token with no user (a legacy workspace token) kicks its workspace and
// writes a workspace row; there is nobody to mail.
func TestTask3868_UserlessTokenKicksWorkspace(t *testing.T) {
	f := newTask3868Fixture(t)
	ownerTok := f.mint(f.owner, "ws maker")
	rr := doRequestWithBearer(f.srv, "POST", "/api/v1/workspaces", ownerTok.Token, map[string]any{"name": "Leak WS"})
	if rr.Code != http.StatusCreated {
		t.Fatalf("create workspace: %d %s", rr.Code, rr.Body.String())
	}
	var ws models.Workspace
	parseJSON(t, rr, &ws)
	legacy, err := f.srv.store.CreateAPIToken(f.owner.ID, models.APITokenCreate{Name: "legacy", WorkspaceID: ws.ID}, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.srv.store.DB().Exec(`UPDATE api_tokens SET user_id = NULL WHERE id = ?`, legacy.ID); err != nil {
		t.Fatal(err)
	}
	wsKick, unregW := f.srv.accessKicks().register("", ws.ID)
	defer unregW()
	select {
	case <-wsKick:
	default:
	}
	task3868Want(t, f.postKeys(legacy.Token), http.StatusOK, "")
	select {
	case <-wsKick:
	default:
		t.Fatal("the workspace was not kicked before the response")
	}
	if f.live(legacy.Token) {
		t.Fatal("the legacy token was not revoked")
	}
	f.settle()
	rows := f.rows()
	if len(rows) != 1 || rows[0].WorkspaceID != ws.ID || rows[0].UserID != "" {
		t.Fatalf("rows %+v, want one workspace row with no user", rows)
	}
	if strings.Contains(rows[0].Metadata, task3868Reporter) || strings.Contains(rows[0].Metadata, task3868UA) {
		t.Fatalf("the workspace row metadata carries the reporter: %s", rows[0].Metadata)
	}
	if n := len(f.box.all()); n != 0 {
		t.Fatalf("%d mails for a user-less token, want 0", n)
	}
}
