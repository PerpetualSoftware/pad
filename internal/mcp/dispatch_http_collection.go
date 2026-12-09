package mcp

import (
	"context"
	"errors"

	"github.com/PerpetualSoftware/pad/internal/models"
)

// dispatchCollectionDelete handles `pad collection delete <slug>` over /mcp.
//
// The server answers 204 No Content, which the plain route packaged as an
// empty text block, while the CLI under --format json (and so stdio) prints
// {slug, archived: true}. This runs the same route-table request, passes a
// refusal through untouched (the default-collection and owner-only refusals
// stay the server's error, with its code and details), and on success returns
// the CLI's object. `archived` rather than a status, as item delete does:
// the collection is soft-deleted and `collection restore` brings it back.
func (d *HTTPHandlerDispatcher) dispatchCollectionDelete(
	ctx context.Context,
	input map[string]any,
	user *models.User,
) (*CallToolResult, error) {
	const cmdKey = "collection delete"

	routes := d.Routes
	if routes == nil {
		routes = routeTable
	}
	mapper, ok := routes[cmdKey]
	if !ok {
		return dispatcherErrorResult(cmdKey, "route", errors.New("no route mapper for "+cmdKey)), nil
	}
	method, urlPath, body, err := mapper(input)
	if errors.Is(err, errWorkspaceRequired) {
		return noWorkspaceResult(ctx, d.Lister), nil
	}
	if err != nil {
		return validationFailedResult(cmdKey, err.Error(),
			"Check the input shape against the tool's schema (most route-mapper errors are missing required path placeholders)."), nil
	}

	res, err := d.executeRequest(ctx, cmdKey, user, method, urlPath, body)
	if err != nil || res.IsError {
		return res, err
	}
	slug, _ := input["slug"].(string)
	return packageStructuredResponse(cmdKey, map[string]any{"slug": slug, "archived": true})
}
