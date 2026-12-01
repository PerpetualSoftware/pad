package main

import (
	"testing"

	mcpspec "github.com/mark3labs/mcp-go/mcp"

	mcpserver "github.com/PerpetualSoftware/pad/internal/mcp"
)

// Both production mounts expose their served revisions to stream admission.
func TestBothMountsReportTheVersionsTheyServe(t *testing.T) {
	f := newCapFixture(t, cfgHTTP, false, nil, "true")
	for _, mount := range []struct {
		name    string
		chatgpt bool
	}{{"/mcp", false}, {"/mcp/chatgpt", true}} {
		if !f.srv.MCPMountServesVersion(mount.chatgpt, mcpspec.ProtocolVersion20260728) {
			t.Errorf("%s: admission treats %s as unserved; the mounted transport does not report its versions", mount.name, mcpspec.ProtocolVersion20260728)
		}
		for _, v := range mcpserver.ServedProtocolVersions() {
			if !f.srv.MCPMountServesVersion(mount.chatgpt, v) {
				t.Errorf("%s: admission treats %s as unserved", mount.name, v)
			}
		}
	}
}
