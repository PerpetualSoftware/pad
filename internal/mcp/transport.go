package mcp

import (
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

// servedModernProtocolVersion is a deliberate pad-owned protocol revision.
// An SDK upgrade must not opt the remote transport into a new modern revision.
const servedModernProtocolVersion = "2026-07-28"

// ServedProtocolVersions lists the revisions served by the remote transport,
// newest first. Modern revisions are approved and listed individually; legacy
// revisions are derived from the SDK's initialize/initialized handshake era.
// Discovery and pad://_meta/version advertise the newest served revision, while
// initialize continues to negotiate only legacy revisions. Modern requests
// carry their own identity and capabilities and never establish a session.
func ServedProtocolVersions() []string {
	return append([]string{servedModernProtocolVersion}, mcp.LegacyProtocolVersions()...)
}

// NewRemoteTransport builds the Streamable HTTP transport pad serves at /mcp.
// sessionIDs supplies legacy session ids for caller identity and session
// tracking. Modern callers are tracked separately without issuing session ids.
func NewRemoteTransport(srv *server.MCPServer, sessionIDs server.SessionIdManager) *server.StreamableHTTPServer {
	return server.NewStreamableHTTPServer(
		srv,
		server.WithEndpointPath("/mcp"),
		server.WithSessionIdManager(sessionIDs),
		// Pin modern revisions explicitly while retaining the SDK legacy set.
		server.WithStreamableHTTPProtocolVersions(ServedProtocolVersions()...),
		// mcp-go v0.56 turns on DNS-rebinding protection by default: a request
		// whose accept socket is loopback but whose Host header is non-loopback
		// gets a 403. That is exactly what a reverse proxy produces when it
		// forwards to this process over 127.0.0.1 while preserving the
		// original Host (pad-cloud's mcp.getpad.dev, and a self-host behind
		// nginx), so the default would reject every real proxied request, and
		// it has no allowlist to configure. Rebinding is handled by pad
		// instead: off cloud, requireConfiguredHost answers 421 to any Host
		// that is not one of the configured MCP addresses, before auth
		// (PLAN-2310 DR-6), which is strictly stronger. Cloud keeps its
		// behaviour, where every request is Bearer/OAuth authenticated.
		server.WithDisableLocalhostProtection(true),
	)
}
