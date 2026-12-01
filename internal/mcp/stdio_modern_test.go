package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestStdioServesModernEra(t *testing.T) {
	srv := NewServer(Options{Version: "test"})
	var output bytes.Buffer
	// Stdio frames requests by line; compact the HTTP fixture first.
	var input bytes.Buffer
	if err := json.Compact(&input, []byte(modernDiscoverBody)); err != nil {
		t.Fatal(err)
	}
	if err := srv.RunStdio(context.Background(), strings.NewReader(input.String()+"\n"), &output); err != nil {
		t.Fatal(err)
	}
	var response struct {
		Result struct {
			SupportedVersions []string `json:"supportedVersions"`
		}
	}
	if err := json.Unmarshal(output.Bytes(), &response); err != nil {
		t.Fatalf("stdio response %q: %v", output.String(), err)
	}
	if !slices.Contains(response.Result.SupportedVersions, "2026-07-28") {
		t.Fatalf("stdio versions = %v", response.Result.SupportedVersions)
	}
}
