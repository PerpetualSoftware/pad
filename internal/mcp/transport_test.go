package mcp

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	mcpspec "github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

// generateOnlySessionIDs mirrors cmd/pad's padMCPGenerateOnlySessionIDManager
// closely enough for a transport test: Generate returns a value, Validate
// accepts anything. The real one is in package main and unreachable from here;
// what is under test is the option set, not the manager.
type generateOnlySessionIDs struct{}

func (generateOnlySessionIDs) Generate() string               { return "test-session" }
func (generateOnlySessionIDs) Validate(string) (bool, error)  { return false, nil }
func (generateOnlySessionIDs) Terminate(string) (bool, error) { return false, nil }

// postJSONRPC drives one JSON-RPC request through a Streamable HTTP transport
// and returns the decoded envelope. Modern-era requests are identified by the
// Mcp-Protocol-Version header, which is how the transport decides the era.
func postJSONRPC(t *testing.T, h http.Handler, protocolVersion, method, body string) map[string]any {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if protocolVersion != "" {
		req.Header.Set(mcpspec.HeaderProtocolVersion, protocolVersion)
	}
	// The modern era requires the JSON-RPC method to be mirrored in a header
	// (SEP-2243) so gateways can route without parsing bodies. Set it whenever
	// the caller supplied one, so a request that reaches the version gate is
	// well-formed in every OTHER respect — otherwise a refusal could be about
	// the headers and the test would not know.
	if method != "" {
		req.Header.Set(mcpspec.HeaderMethod, method)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	raw := rec.Body.String()
	// A Streamable HTTP response may arrive as SSE; take the first data frame.
	if strings.HasPrefix(strings.TrimSpace(raw), "event:") || strings.Contains(raw, "\ndata: ") {
		for _, line := range strings.Split(raw, "\n") {
			if after, ok := strings.CutPrefix(line, "data: "); ok {
				raw = after
				break
			}
		}
	}
	var envelope map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(raw)), &envelope); err != nil {
		t.Fatalf("status %d, body %q: %v", rec.Code, rec.Body.String(), err)
	}
	return envelope
}

func modernDiscover(t *testing.T, h http.Handler) map[string]any {
	t.Helper()
	return postJSONRPC(t, h, mcpspec.ProtocolVersion20260728, string(mcpspec.MethodServerDiscover), modernDiscoverBody)
}

// modernDiscoverBody is a well-formed 2026-07-28 server/discover request: the
// protocol version, client identity and client capabilities all travel in
// _meta, because the modern era has no handshake to carry them.
const modernDiscoverBody = `{
	"jsonrpc": "2.0", "id": 1, "method": "server/discover",
	"params": {"_meta": {
		"io.modelcontextprotocol/protocolVersion": "2026-07-28",
		"io.modelcontextprotocol/clientInfo": {"name": "test", "version": "0.0.0"},
		"io.modelcontextprotocol/clientCapabilities": {}
	}}
}`

func TestRemoteTransportServesTheModernEra(t *testing.T) {
	transport := NewRemoteTransport(server.NewMCPServer("pad-test", "0.0.0"), generateOnlySessionIDs{})
	env := modernDiscover(t, transport)
	result, ok := env["result"].(map[string]any)
	if !ok {
		t.Fatalf("discover returned no result: %v", env)
	}
	want := append([]string{"2026-07-28"}, mcpspec.LegacyProtocolVersions()...)
	if got := toStrings(t, result["supportedVersions"]); !slices.Equal(got, want) {
		t.Fatalf("supportedVersions = %v, want %v", got, want)
	}
}

func TestRemoteTransportRefusesAnUnservedModernRevision(t *testing.T) {
	// Simulate an SDK that recognizes a future modern revision. Pad must still
	// reject it, so this also catches removal of the transport's version filter.
	versions := mcpspec.ValidProtocolVersions
	mcpspec.ValidProtocolVersions = append([]string{"2099-01-01"}, versions...)
	defer func() { mcpspec.ValidProtocolVersions = versions }()
	transport := NewRemoteTransport(server.NewMCPServer("pad-test", "0.0.0"), generateOnlySessionIDs{})
	env := postJSONRPC(t, transport, "2099-01-01", "server/discover", strings.ReplaceAll(modernDiscoverBody, "2026-07-28", "2099-01-01"))
	errObj, ok := env["error"].(map[string]any)
	if !ok || errObj["code"] != float64(-32022) {
		t.Fatalf("want unsupported protocol error: %v", env)
	}
	data, ok := errObj["data"].(map[string]any)
	if !ok || data["requested"] != "2099-01-01" {
		t.Fatalf("invalid error data: %v", errObj)
	}
	supported := toStrings(t, data["supported"])
	want := append([]string{"2026-07-28"}, mcpspec.LegacyProtocolVersions()...)
	if slices.Contains(supported, "2099-01-01") || !slices.Equal(supported, want) {
		t.Fatalf("supported = %v, want %v", supported, want)
	}
}

func TestServedProtocolVersionsPinsTheModernRevision(t *testing.T) {
	got := ServedProtocolVersions()
	if len(got) == 0 || got[0] != "2026-07-28" || !mcpspec.IsValidProtocolVersion(got[0]) || !mcpspec.IsModernProtocol(got[0]) {
		t.Fatalf("invalid modern revision: %v", got)
	}
	if !slices.Equal(got[1:], mcpspec.LegacyProtocolVersions()) {
		t.Fatalf("legacy revisions = %v", got[1:])
	}
}

func TestHandshakeStillCapsAtLegacy(t *testing.T) {
	transport := NewRemoteTransport(server.NewMCPServer("pad-test", "0.0.0"), generateOnlySessionIDs{})
	env := postJSONRPC(t, transport, "", "", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2026-07-28","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`)
	result, ok := env["result"].(map[string]any)
	if !ok || result["protocolVersion"] != HandshakeMCPProtocolVersion {
		t.Fatalf("handshake = %v, want legacy cap", env)
	}
}

func toStrings(t *testing.T, v any) []string {
	t.Helper()
	raw, ok := v.([]any)
	if !ok {
		t.Fatalf("not a list: %#v", v)
	}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		s, ok := item.(string)
		if !ok {
			t.Fatalf("not a string in %#v", v)
		}
		out = append(out, s)
	}
	return out
}

// Legacy initialization remains independent of the HTTP advertised list.
func TestRemoteTransportStillAnswersTheLegacyHandshake(t *testing.T) {
	transport := NewRemoteTransport(server.NewMCPServer("pad-test", "0.0.0"), generateOnlySessionIDs{})

	env := postJSONRPC(t, transport, "", "", `{
		"jsonrpc": "2.0", "id": 1, "method": "initialize",
		"params": {
			"protocolVersion": "2025-11-25",
			"capabilities": {},
			"clientInfo": {"name": "test", "version": "0.0.0"}
		}
	}`)

	result, ok := env["result"].(map[string]any)
	if !ok {
		t.Fatalf("initialize returned no result: %v", env)
	}
	if got := result["protocolVersion"]; got != mcpspec.ProtocolVersion20251125 {
		t.Errorf("initialize negotiated %v, want %s", got, mcpspec.ProtocolVersion20251125)
	}

	// The independence, asserted. A transport advertising ONLY 2025-06-18
	// still answers initialize with 2025-11-25, because the handshake never
	// consults the transport's list. If this ever starts failing, the two have
	// been wired together and the restriction has become able to break legacy
	// clients — which is the moment this file needs a different test.
	t.Run("the handshake ignores the advertised list", func(t *testing.T) {
		narrow := server.NewStreamableHTTPServer(
			server.NewMCPServer("pad-test", "0.0.0"),
			server.WithEndpointPath("/mcp"),
			server.WithSessionIdManager(generateOnlySessionIDs{}),
			server.WithStreamableHTTPProtocolVersions(mcpspec.ProtocolVersion20250618),
			server.WithDisableLocalhostProtection(true),
		)
		env := postJSONRPC(t, narrow, "", "", `{
			"jsonrpc": "2.0", "id": 1, "method": "initialize",
			"params": {
				"protocolVersion": "2025-11-25",
				"capabilities": {},
				"clientInfo": {"name": "test", "version": "0.0.0"}
			}
		}`)
		result, ok := env["result"].(map[string]any)
		if !ok {
			t.Fatalf("initialize returned no result: %v", env)
		}
		if got := result["protocolVersion"]; got != mcpspec.ProtocolVersion20251125 {
			t.Errorf("negotiated %v, want %s — the handshake has become coupled to the "+
				"transport's advertised list, so the restriction can now refuse "+
				"legacy clients", got, mcpspec.ProtocolVersion20251125)
		}
	})
}

// The version resource and discovery must advertise the same maximum revision.
func TestAdvertisedRevisionMatchesWhatTheTransportServes(t *testing.T) {
	served := ServedProtocolVersions()
	if len(served) == 0 {
		t.Fatal("ServedProtocolVersions is empty; the transport would advertise every revision")
	}
	// Newest first, per ValidProtocolVersions' documented order.
	if newest := served[0]; newest != AdvertisedMCPProtocolVersion {
		t.Errorf("the transport's newest advertised revision is %s but "+
			"AdvertisedMCPProtocolVersion says %s — pad://_meta/version and "+
			"server/discover must not disagree about what this server can negotiate",
			newest, AdvertisedMCPProtocolVersion)
	}
}

// Both mounts expose their served revisions to stream admission.
func TestBothMountsReportTheVersionsTheyServe(t *testing.T) {
	type versions interface{ SupportsProtocolVersion(string) bool }
	for name, h := range map[string]http.Handler{
		"mcp":     NewRemoteTransport(server.NewMCPServer("pad-test", "0.0.0"), generateOnlySessionIDs{}),
		"chatgpt": WithChatGPTToolSchemes(NewRemoteTransport(server.NewMCPServer("pad-test", "0.0.0"), generateOnlySessionIDs{})),
	} {
		v, ok := h.(versions)
		if !ok {
			t.Fatalf("%s: the mount's handler does not report the versions it serves", name)
		}
		if !v.SupportsProtocolVersion(mcpspec.ProtocolVersion20260728) {
			t.Errorf("%s: does not report serving %s", name, mcpspec.ProtocolVersion20260728)
		}
		for _, legacy := range ServedProtocolVersions() {
			if !v.SupportsProtocolVersion(legacy) {
				t.Errorf("%s: does not report serving %s", name, legacy)
			}
		}
	}
}
