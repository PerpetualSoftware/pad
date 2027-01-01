package mcp

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

// MetaPayload is the JSON shape returned by pad://_meta/version.
//
// The fields are explicit (no embedded structs, no omitempty) so
// downstream consumers can pin against a known schema across pad
// releases. Adding fields is safe; renaming or removing them is a
// CmdhelpVersion bump.
type MetaPayload struct {
	// PadVersion is the runtime version of the pad binary (e.g. "0.1.5").
	PadVersion string `json:"pad_version"`

	// CmdhelpVersion is the CLI help-tree stability tier. See the
	// CmdhelpVersion constant for the bump policy.
	CmdhelpVersion string `json:"cmdhelp_version"`

	// ToolSurfaceVersion is the MCP tool catalog stability tier. See
	// internal/mcp/unreleased/README.md for what raises it. Independent
	// of CmdhelpVersion: the catalog can rev without changing the CLI.
	ToolSurfaceVersion string `json:"tool_surface_version"`

	// ToolSurfaceStable signals that the tool surface has shipped its
	// stability contract. False during pre-release iteration.
	ToolSurfaceStable bool `json:"tool_surface_stable"`

	// MCPProtocolVersion is the newest wire revision pad serves, including
	// stateless discovery. It is a pad-owned claim tied to ServedProtocolVersions,
	// independent of the SDK's latest revision and the legacy handshake cap.
	MCPProtocolVersion string `json:"mcp_protocol_version"`
}

// AdvertisedMCPProtocolVersion is the newest MCP revision pad serves.
// It matches the first revision advertised by remote server/discover.
const AdvertisedMCPProtocolVersion = "2026-07-28"

// HandshakeMCPProtocolVersion is the maximum revision initialize negotiates.
// The modern stateless era uses server/discover instead of a handshake.
const HandshakeMCPProtocolVersion = "2025-11-25"

// BuildMetaPayload returns the meta payload for the given pad runtime version.
// An empty version falls back to FallbackVersion, as serverInfo.version does.
// MCPProtocolVersion reports the newest served revision, independently of any
// legacy session's negotiated revision.
func BuildMetaPayload(padVersion string) MetaPayload {
	if padVersion == "" {
		padVersion = FallbackVersion
	}
	return MetaPayload{
		PadVersion:         padVersion,
		CmdhelpVersion:     CmdhelpVersion,
		ToolSurfaceVersion: ToolSurfaceVersion,
		ToolSurfaceStable:  true,
		MCPProtocolVersion: AdvertisedMCPProtocolVersion,
	}
}

// RegisterMeta installs the pad://_meta/version static resource on srv
// so MCP clients can discover pad's tool-surface stability tier
// without parsing the (free-form) handshake instructions field.
//
// padVersion is typically the same string passed to NewServer's
// Options.Version (the runtime fullVersion()).
func RegisterMeta(srv *server.MCPServer, padVersion string) {
	payload := BuildMetaPayload(padVersion)
	resource := mcp.NewResource(
		MetaVersionURI,
		"pad meta version",
		mcp.WithResourceDescription(
			"Tool-surface stability metadata for this pad MCP server. "+
				"Returns pad runtime version, cmdhelp surface version "+
				"(the contract external agents depend on), and the MCP "+
				"protocol revision the server pins against.",
		),
		mcp.WithMIMEType(jsonMIMEType),
	)
	srv.AddResource(resource, func(_ context.Context, req mcp.ReadResourceRequest) ([]mcp.ResourceContents, error) {
		body, err := json.Marshal(payload)
		if err != nil {
			// json.Marshal failing on a struct with only string + bool
			// fields is so unlikely it would indicate a runtime bug;
			// surface as an error rather than panicking the handler.
			return nil, fmt.Errorf("marshal meta payload: %w", err)
		}
		return []mcp.ResourceContents{
			mcp.TextResourceContents{
				URI:      req.Params.URI,
				MIMEType: jsonMIMEType,
				Text:     string(body),
			},
		}, nil
	})
}

// experimentalCapabilities returns the map advertised at
// capabilities.experimental in the initialize handshake's result
// envelope. Lets clients discover the cmdhelp + tool-surface tiers in
// one round-trip without reading the meta resource.
//
// Wire shape:
//
//	"result": {
//	  "capabilities": {
//	    "experimental": {
//	      "padCmdhelp": {
//	        "version":             "0.1",
//	        "tool_surface_stable": true
//	      },
//	      "padToolSurface": {
//	        "version":             "0.2",
//	        "tool_surface_stable": true
//	      }
//	    },
//	    ...
//	  },
//	  ...
//	}
//
// Two independent contracts: padCmdhelp tracks CLI help-tree shape,
// padToolSurface tracks the MCP tool catalog. They version separately
// so a catalog reshape doesn't force a cmdhelp bump and vice versa.
func experimentalCapabilities() map[string]any {
	return map[string]any{
		experimentalCapabilityKey: map[string]any{
			"version":             CmdhelpVersion,
			"tool_surface_stable": true,
		},
		experimentalToolSurfaceKey: map[string]any{
			"version":             ToolSurfaceVersion,
			"tool_surface_stable": true,
		},
	}
}
