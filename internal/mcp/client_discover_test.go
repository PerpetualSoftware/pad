package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

func TestModernDiscoverLogsClientIdentity(t *testing.T) {
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	defer slog.SetDefault(old)
	clients := NewClientRegistry()
	srv := NewServer(Options{Clients: clients})
	// Direct dispatch isolates the hook from the transport's version filter.
	resp := srv.MCP().HandleMessage(context.Background(), []byte(modernDiscoverBody))
	if resp == nil {
		t.Fatal("missing discovery response")
	}
	var found bool
	for _, line := range strings.Split(strings.TrimSpace(logs.String()), "\n") {
		var record map[string]any
		if json.Unmarshal([]byte(line), &record) != nil || record["msg"] != "mcp client initialized" {
			continue
		}
		found = true
		if record["client_name"] != "test" || record["client_version"] != "0.0.0" || record["protocol_version"] != "2026-07-28" || record["transport"] != "streamable-http" || record["session_tracked"] != false {
			t.Errorf("discovery log = %v", record)
		}
	}
	if !found {
		t.Fatalf("missing initialization log: %s", logs.String())
	}
	if len(clients.entries) != 0 {
		t.Fatal("discovery registered a legacy session")
	}
}

// Even if a transport supplies a session context, modern identity must come
// exclusively from this request, and an explicit worker must still win.
func TestModernCallerIgnoresSessionContext(t *testing.T) {
	clients := NewClientRegistry()
	clients.owner = func(context.Context) string { return "owner" }
	clients.record(registryKey("owner", "legacy"), "alpha")
	srv := server.NewMCPServer("test", "1")
	session := &identitySession{}
	for _, name := range []string{"", "modern"} {
		ctx := server.WithRequestProtocolInfo(srv.WithContext(context.Background(), session), &server.RequestProtocolInfo{Modern: true, ProtocolVersion: "2026-07-28", ClientInfo: &mcp.Implementation{Name: name}})
		caller := clients.resolveRemoteCaller(ctx)
		if caller.Name != name || caller.WorkerID != "" {
			t.Fatalf("modern caller = %+v, want name %q and no worker", caller, name)
		}
		if got := clients.resolveRemoteCaller(withExplicitWorkerID(ctx, "wk_explicit")).WorkerID; got != "wk_explicit" {
			t.Fatalf("explicit worker = %q", got)
		}
	}
}

type identitySession struct{ server.ClientSession }

func (*identitySession) SessionID() string { return "legacy" }
