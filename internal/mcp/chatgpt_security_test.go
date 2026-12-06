package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"

	"github.com/PerpetualSoftware/pad/internal/models"
	padserver "github.com/PerpetualSoftware/pad/internal/server"
)

// TASK-3321 U2c: WithChatGPTToolSchemes rewrites exactly one thing, a
// tools/list JSON response, and hands everything else through byte for
// byte, request body included.

const listWithMeta = `{"jsonrpc":"2.0","id":2,"result":{"tools":[{"name":"a","_meta":{"securitySchemes":[{"type":"oauth2","scopes":["pad:read"]}]}},{"name":"b"}]}}` + "\n"

// stub answers with fixed bytes and records the request body it read.
func stubTransport(contentType string, status int, answer string, seen *[]byte) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*seen, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", contentType)
		w.WriteHeader(status)
		_, _ = io.WriteString(w, answer)
	})
}

func serveSchemes(h http.Handler, body string) *httptest.ResponseRecorder {
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body)))
	return rr
}

func TestWithChatGPTToolSchemes_LiftsOnToolsList(t *testing.T) {
	var seen []byte
	req := `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`
	rr := serveSchemes(WithChatGPTToolSchemes(stubTransport("application/json", 200, listWithMeta, &seen)), req)
	if string(seen) != req {
		t.Fatalf("the transport read %q, want the request body intact", seen)
	}
	want := `{"id":2,"jsonrpc":"2.0","result":{"tools":[{"_meta":{"securitySchemes":[{"type":"oauth2","scopes":["pad:read"]}]},"name":"a","securitySchemes":[{"type":"oauth2","scopes":["pad:read"]}]},{"name":"b"}]}}` + "\n"
	if rr.Body.String() != want {
		t.Fatalf("got  %s\nwant %s", rr.Body.String(), want)
	}
}

func TestWithChatGPTToolSchemes_PassesEverythingElseThrough(t *testing.T) {
	list := `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`
	cases := []struct {
		name, body, contentType string
		status                  int
	}{
		{"another method", `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"a"}}`, "application/json", 200},
		{"a batch", "[" + list + "]", "application/json", 200},
		{"an oversized body", `{"jsonrpc":"2.0","id":2,"method":"tools/list","pad":"` + strings.Repeat("x", chatGPTListBodyLimit) + `"}`, "application/json", 200},
		{"an event stream", list, "text/event-stream", 200},
		{"a refusal", list, "application/json", 400},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var seen []byte
			rr := serveSchemes(WithChatGPTToolSchemes(stubTransport(c.contentType, c.status, listWithMeta, &seen)), c.body)
			if !bytes.Equal(seen, []byte(c.body)) {
				t.Errorf("the transport read %d bytes, want the %d-byte body intact", len(seen), len(c.body))
			}
			if rr.Code != c.status || rr.Body.String() != listWithMeta {
				t.Errorf("response changed: %d %s", rr.Code, rr.Body.String())
			}
		})
	}
}

// The writer WithChatGPTToolSchemes hands the transport must not stream:
// mcp-go upgrades a response to an event stream only through a writer that
// can flush, and a streamed tools/list would leave the rewrite nothing to
// rewrite.
func TestBufferedResponseCannotStream(t *testing.T) {
	if _, ok := any(&bufferedResponse{}).(http.Flusher); ok {
		t.Fatal("bufferedResponse implements http.Flusher, so tools/list could be answered as an event stream")
	}
}

// BUG-3894 / BUG-3864: chatGPTScopeDenied carries details.reason=token_scope
// and the token_scope hint while preserving its message and www_authenticate
// challenge meta, and audits through recordToolOutcome as denied /
// permission_denied:token_scope.
func TestChatGPTScopeDenied_CarriesTokenScopeReasonAndAuditsDenied(t *testing.T) {
	const (
		wantMsg     = "Pad needs permission to make changes. Reconnect Pad and allow it to edit your workspaces."
		resource    = "https://mcp.example.test/mcp/chatgpt"
		wantMetaURL = "https://mcp.example.test/.well-known/oauth-protected-resource/mcp/chatgpt"
		wantChall   = `Bearer resource_metadata="` + wantMetaURL + `", error="insufficient_scope", scope="pad:read pad:write", error_description="` + wantMsg + `"`
	)

	var mountCtx context.Context
	padserver.WithMCPResource(resource)(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		mountCtx = r.Context()
	})).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/mcp/chatgpt", nil))

	res := chatGPTScopeDenied(mountCtx)
	if !res.IsError {
		t.Fatal("expected IsError=true")
	}
	env := decodeEnvelope(t, res)
	if env.Error.Code != ErrPermissionDenied {
		t.Errorf("code = %q, want %q", env.Error.Code, ErrPermissionDenied)
	}
	if env.Error.Message != wantMsg {
		t.Errorf("message = %q, want %q", env.Error.Message, wantMsg)
	}
	// No hint: the token-scope hint advises creating an API token, which is
	// wrong for an OAuth grant; the message already says to reconnect.
	if env.Error.Hint != "" {
		t.Errorf("hint = %q, want none", env.Error.Hint)
	}
	var details struct {
		Reason string `json:"reason"`
	}
	if err := json.Unmarshal(env.Error.Details, &details); err != nil || details.Reason != "token_scope" {
		t.Errorf("details = %s (err=%v), want reason=token_scope", env.Error.Details, err)
	}
	if res.Meta == nil {
		t.Fatal("expected Meta with mcp/www_authenticate challenge")
	}
	gotChall, _ := res.Meta.AdditionalFields["mcp/www_authenticate"].([]string)
	if len(gotChall) != 1 || gotChall[0] != wantChall {
		t.Errorf("mcp/www_authenticate = %#v, want [%q]", gotChall, wantChall)
	}

	// Without resource metadata on ctx: no challenge meta, same error payload.
	plain := chatGPTScopeDenied(context.Background())
	if plain.Meta != nil {
		t.Errorf("off-mount Meta = %#v, want nil", plain.Meta)
	}
	plainEnv := decodeEnvelope(t, plain)
	if plainEnv.Error.Code != ErrPermissionDenied || plainEnv.Error.Message != wantMsg || plainEnv.Error.Hint != "" || string(plainEnv.Error.Details) != string(env.Error.Details) {
		t.Errorf("off-mount payload = %+v, want token_scope payload", plainEnv.Error)
	}

	// Through recordToolOutcome: audits as denied / permission_denied:token_scope.
	ctx, sink := padserver.WithMCPToolOutcomeSink(mountCtx)
	wrapped := recordToolOutcome(func(ctx context.Context, _ mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return chatGPTScopeDenied(ctx), nil
	})
	if _, err := wrapped(ctx, mcp.CallToolRequest{}); err != nil {
		t.Fatalf("wrapped handler: %v", err)
	}
	status, kind, failed := sink.Outcome()
	if !failed || status != models.MCPAuditResultDenied || kind != "permission_denied:token_scope" {
		t.Errorf("audit outcome = (%q, %q, failed=%v), want (denied, permission_denied:token_scope)", status, kind, failed)
	}
}
