package mcp

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/cli"
	"github.com/PerpetualSoftware/pad/internal/models"
)

// claimLinkStub answers POST /api/v1/agent-signup/claim-link with status and
// body, and records what reached it.
type claimLinkStub struct {
	status       int
	body         string
	method, path string
}

func (s *claimLinkStub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.method, s.path = r.Method, r.URL.Path
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(s.status)
	_, _ = io.WriteString(w, s.body)
}

func dispatchClaimLinkRemote(t *testing.T, stub *claimLinkStub) *CallToolResult {
	t.Helper()
	d := &HTTPHandlerDispatcher{Handler: stub, UserResolver: fixedUserResolver(&models.User{ID: "user-1", Username: "agent-x"})}
	ctx := WithDispatchInput(context.Background(), map[string]any{})
	res, err := d.Dispatch(ctx, []string{"auth", "claim-link"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// TestClaimLinkNotUnclaimed_SameOnBothTransports: the claim-link 404 reads
// as account_not_unclaimed, with the same message and hint, on remote MCP
// (the server's body) and on stdio (the CLI's marker).
func TestClaimLinkNotUnclaimed_SameOnBothTransports(t *testing.T) {
	stub := &claimLinkStub{status: http.StatusNotFound, body: `{"error":{"code":"not_found","message":"No unclaimed account"}}`}
	remoteRes := dispatchClaimLinkRemote(t, stub)
	if stub.method != http.MethodPost || stub.path != "/api/v1/agent-signup/claim-link" {
		t.Fatalf("remote reached %s %s", stub.method, stub.path)
	}
	if !remoteRes.IsError {
		t.Fatal("remote 404 is not an error result")
	}
	remote := decodeEnvelope(t, remoteRes)

	var stderr bytes.Buffer
	stderr.WriteString("Error: " + cli.AccountNotUnclaimedMessage + "\n")
	cli.WriteAccountNotUnclaimedError(&stderr)
	lifted := extractStructuredCLIError(stderr.String())
	if lifted == nil {
		t.Fatalf("stdio did not lift the marker: %s", stderr.String())
	}
	stdio := decodeEnvelope(t, lifted)

	for door, env := range map[string]ErrorEnvelope{"remote": remote, "stdio": stdio} {
		if env.Error.Code != ErrAccountNotUnclaimed || env.Error.Message != accountNotUnclaimedMessage || env.Error.Hint != accountNotUnclaimedHint {
			t.Errorf("%s: %+v", door, env.Error)
		}
	}
	if remote.Error.Code != stdio.Error.Code || remote.Error.Message != stdio.Error.Message || remote.Error.Hint != stdio.Error.Hint ||
		string(remote.Error.Details) != string(stdio.Error.Details) {
		t.Errorf("the transports differ:\n remote %+v\n stdio  %+v", remote.Error, stdio.Error)
	}
}

// TestClaimLink_OtherCommands404Unchanged: the mapping is the claim-link
// route's only; any other 404 still classifies as before.
func TestClaimLink_OtherCommands404Unchanged(t *testing.T) {
	body := []byte(`{"error":{"code":"not_found","message":"No unclaimed account"}}`)
	env := decodeEnvelope(t, classifyHTTPStatus(context.Background(), "auth whoami", http.StatusNotFound, body, nil))
	if env.Error.Code == ErrAccountNotUnclaimed {
		t.Errorf("auth whoami 404 = %+v", env.Error)
	}
}

// TestClaimLink_RemoteSuccessPassesThrough: a 200 reaches the agent as the
// server's claim block.
func TestClaimLink_RemoteSuccessPassesThrough(t *testing.T) {
	stub := &claimLinkStub{status: http.StatusOK, body: `{"claim":{"url":"https://pad.example/claim/x","code":"BCDF-GHJK-LMNP","activate_url":"https://pad.example/activate","expires_at":"2026-12-30T10:00:00Z"},"directive":"Show your human the claim link https://pad.example/claim/x."}`}
	res := dispatchClaimLinkRemote(t, stub)
	if res.IsError {
		t.Fatalf("error: %s", textOf(res))
	}
	sc, _ := res.StructuredContent.(map[string]any)
	claim, _ := sc["claim"].(map[string]any)
	if claim["code"] != "BCDF-GHJK-LMNP" {
		t.Errorf("structured = %v", res.StructuredContent)
	}
}

// TestCLIAndMCPAgreeOnAccountNotUnclaimed: the duplicated constants match,
// and the code is allowed through the stdio classifier.
func TestCLIAndMCPAgreeOnAccountNotUnclaimed(t *testing.T) {
	if cli.AccountNotUnclaimedCode != string(ErrAccountNotUnclaimed) {
		t.Fatalf("codes differ: cli %q mcp %q", cli.AccountNotUnclaimedCode, ErrAccountNotUnclaimed)
	}
	if cli.AccountNotUnclaimedMessage != accountNotUnclaimedMessage || cli.AccountNotUnclaimedHint != accountNotUnclaimedHint {
		t.Error("the duplicated message or hint constants have drifted")
	}
	if _, ok := allowedStructuredErrorCodes[cli.AccountNotUnclaimedCode]; !ok {
		t.Error("account_not_unclaimed missing from allowedStructuredErrorCodes")
	}
}

// TestPadMeta_ClaimLinkDispatchesAuthClaimLink: pad_meta claim-link runs
// `auth claim-link` on either transport, and the remote route exists.
func TestPadMeta_ClaimLinkDispatchesAuthClaimLink(t *testing.T) {
	fn, ok := padMetaTool.Actions["claim-link"]
	if !ok {
		t.Fatal("pad_meta has no claim-link action")
	}
	disp := &fakeDispatcher{out: `{}`}
	env := ActionEnv{Doc: liveCmdhelpDoc(t), Workspace: NewWorkspaceState("docapp"), Dispatcher: disp}
	if _, err := fn(context.Background(), map[string]any{}, env); err != nil {
		t.Fatal(err)
	}
	if len(disp.gotPath) != 2 || disp.gotPath[0] != "auth" || disp.gotPath[1] != "claim-link" {
		t.Errorf("dispatched %v", disp.gotPath)
	}
	m, p, body, err := routeTable["auth claim-link"](map[string]any{"workspace": "docapp"})
	if err != nil || m != http.MethodPost || p != "/api/v1/agent-signup/claim-link" || len(body) != 0 {
		t.Errorf("route = %s %s %q %v", m, p, body, err)
	}
	if isReadOnlyAction("pad_meta", "claim-link") || !isAdditiveWriteAction("pad_meta", "claim-link") {
		t.Error("claim-link must be an additive write")
	}
	if !CallNeedsWriteScope("pad_meta", "claim-link") {
		t.Error("claim-link must need write scope on remote MCP")
	}
	if _, local := noRemoteEquivalent["auth signup"]; !local {
		t.Error("auth signup has no noRemoteEquivalent entry")
	}
}
