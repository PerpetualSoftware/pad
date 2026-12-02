package mcp

import (
	"context"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

func TestCleanClientName(t *testing.T) {
	for _, tt := range []struct {
		name, input, want string
	}{
		{"large", strings.Repeat("a", 64*1024), strings.Repeat("a", 128)},
		{"multibyte", strings.Repeat("é", 200), strings.Repeat("é", 128)},
		{"controls", " \tshort\x00-\nclient\x7f \r", "short-client"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := cleanClientName(tt.input)
			if got != tt.want || !utf8.ValidString(got) {
				t.Errorf("cleanClientName: got %d runes (valid UTF-8: %v), want %d runes and matching cleaned content", utf8.RuneCountInString(got), utf8.ValidString(got), utf8.RuneCountInString(tt.want))
			}
		})
	}
}

func TestResolveRemoteCallerModernNameLimit(t *testing.T) {
	ctx := server.WithRequestProtocolInfo(context.Background(), &server.RequestProtocolInfo{
		Modern: true, ProtocolVersion: "2026-07-28",
		ClientInfo: &mcp.Implementation{Name: strings.Repeat("a", 64*1024)},
	})
	caller := NewClientRegistry().resolveRemoteCaller(ctx)
	for field, value := range map[string]string{"Name": caller.Name, "LeaseHolder": caller.LeaseHolder} {
		if n := utf8.RuneCountInString(value); n > 128 {
			t.Errorf("%s has %d runes, want at most 128", field, n)
		}
	}
}
