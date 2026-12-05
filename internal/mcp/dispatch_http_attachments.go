package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	goMime "mime"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"

	"github.com/PerpetualSoftware/pad/internal/models"
)

// dispatchAttachmentList handles `pad attachment list` — pure metadata
// query against /api/v1/workspaces/{ws}/attachments, or /deleted-attachments
// when deleted=true, with the same filters and restore metadata in the response.
//
// Custom dispatcher (rather than a routeSpec) for two reasons:
//
//  1. `--item <ref>` needs ref→UUID resolution. The handler reads
//     `item_id` (UUID); the CLI resolves the ref via GetItem before
//     calling the API. Without resolution, an agent passing
//     `item=TASK-5` would get an empty result silently.
//  2. `--attached` / `--unattached` are mutex booleans on the CLI
//     side that fold into a single `item=attached|unattached` query
//     param. The dispatcher does the same fold (and rejects the
//     mutex violation) so MCP behaviour matches the CLI's
//     pre-flight validation.
//
// Also returns the same `{attachments, total, limit, offset}` shape
// the handler emits (plus restore_window_seconds for deleted lists).
func (d *HTTPHandlerDispatcher) dispatchAttachmentList(
	ctx context.Context,
	input map[string]any,
	user *models.User,
) (*CallToolResult, error) {
	const cmdKey = "attachment list"
	workspace, _ := input["workspace"].(string)
	if workspace == "" {
		return noWorkspaceResult(ctx, d.Lister), nil
	}

	attached, _ := input["attached"].(bool)
	unattached, _ := input["unattached"].(bool)
	if attached && unattached {
		return validationFailedResult(cmdKey,
			"attached and unattached are mutually exclusive",
			"Pass at most one of `attached=true` or `unattached=true`."), nil
	}
	itemRef, _ := input["item"].(string)
	if itemRef != "" && unattached {
		return validationFailedResult(cmdKey,
			"item and unattached are mutually exclusive",
			"`item=<ref>` filters to that item's attachments; `unattached=true` filters to attachments NOT linked to any item. Drop one."), nil
	}

	q := url.Values{}
	if s, _ := input["category"].(string); s != "" {
		q.Set("category", s)
	}
	if s, _ := input["collection"].(string); s != "" {
		q.Set("collection", s)
	}
	if s, _ := input["sort"].(string); s != "" {
		q.Set("sort", s)
	}
	for _, key := range []string{"limit", "offset"} {
		n, ok, err := intParam(input, key)
		if err != nil {
			return validationFailedResult(cmdKey, err.Error(), "Pass "+key+" as a whole number."), nil
		}
		if ok && n > 0 {
			q.Set(key, strconv.FormatInt(n, 10))
		}
	}
	switch {
	case attached:
		q.Set("item", "attached")
	case unattached:
		q.Set("item", "unattached")
	}

	// Resolve --item ref → item_id UUID. Goes through the existing
	// resolveItemRef helper that the link dispatchers use, so the
	// Apply (OAuth-scope) hook applies uniformly.
	if itemRef != "" {
		resolved, err := d.resolveItemRef(ctx, user, workspace, itemRef)
		if err != nil {
			if res := tooLargeResultIfExceeded(cmdKey, err); res != nil {
				return res, nil
			}
			return validationFailedResult(cmdKey, "resolve --item: "+err.Error(),
				fmt.Sprintf("Verify item %q exists in workspace %q (use pad_item search / list).", itemRef, workspace)), nil
		}
		q.Set("item_id", resolved.ID)
	}

	urlPath := "/api/v1/workspaces/" + url.PathEscape(workspace) + "/attachments"
	deleted, _ := input["deleted"].(bool)
	if deleted {
		urlPath = "/api/v1/workspaces/" + url.PathEscape(workspace) + "/deleted-attachments"
	}
	if encoded := q.Encode(); encoded != "" {
		urlPath += "?" + encoded
	}
	return d.executeRequest(ctx, cmdKey, user, http.MethodGet, urlPath, nil)
}

// dispatchAttachmentShow handles `pad attachment show <attachment-id>
// [--variant ...]` — metadata-only HEAD request.
//
// The HEAD response has no body; the metadata lives in headers
// (Content-Type, Content-Length, Content-Disposition, ETag,
// Last-Modified). We extract those into a JSON object that mirrors
// the CLI's `--format json` output (cmd/pad/main.go attachmentShowCmd):
//
//	{id, mime, size, filename?, etag?, last_modified?}
//
// Custom dispatcher because packageHTTPResponse expects a JSON body —
// HEAD responses always have an empty body, so we'd otherwise return
// empty TextContent which is uninformative.
func (d *HTTPHandlerDispatcher) dispatchAttachmentShow(
	ctx context.Context,
	input map[string]any,
	user *models.User,
) (*CallToolResult, error) {
	const cmdKey = "attachment show"
	workspace, _ := input["workspace"].(string)
	if workspace == "" {
		return noWorkspaceResult(ctx, d.Lister), nil
	}
	attachmentID, _ := input["attachment_id"].(string)
	if attachmentID == "" {
		return validationFailedResult(cmdKey, "attachment_id is required",
			"Pass `attachment_id=<id>` (use pad_item show to see an item's attachments)."), nil
	}

	urlPath := "/api/v1/workspaces/" + url.PathEscape(workspace) +
		"/attachments/" + url.PathEscape(attachmentID)
	if v, _ := input["variant"].(string); v != "" {
		urlPath += "?variant=" + url.QueryEscape(v)
	}

	req, err := d.buildAuthedRequest(ctx, http.MethodHead, urlPath, nil, user)
	if err != nil {
		return dispatcherErrorResult(cmdKey, "build request", err), nil
	}
	resp, exceeded := d.serveCapped(req)
	if exceeded {
		return responseTooLargeResult(cmdKey, d.responseMaxBytes()), nil
	}
	defer resp.Body.Close()
	bodyBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return dispatcherErrorResult(cmdKey, "read response", err), nil
	}

	if resp.StatusCode >= 400 {
		return upstreamHTTPErrorResult(ctx, cmdKey, "fetch attachment metadata", urlPath,
			resp.StatusCode, bodyBytes, d.Lister, ResourceAttachment, attachmentID), nil
	}

	return packageStructuredResponse(cmdKey, synthesizeAttachmentMetadata(resp.Header, attachmentID))
}

// dispatchAttachmentDelete handles `pad attachment delete <attachment-id>`
// over /mcp: one DELETE, no confirmation (the route has no prompt). The
// result mirrors the CLI's --format json array, `[{id, deleted}]`; the CLI
// also names the file and its size, from a HEAD this route does not make.
func (d *HTTPHandlerDispatcher) dispatchAttachmentDelete(
	ctx context.Context,
	input map[string]any,
	user *models.User,
) (*CallToolResult, error) {
	const cmdKey = "attachment delete"
	if _, fail := d.attachmentWrite(ctx, cmdKey, "delete attachment", http.MethodDelete, "", input, user); fail != nil {
		return fail, nil
	}
	id, _ := input["attachment_id"].(string)
	return attachmentResults(cmdKey, map[string]any{"id": id, "deleted": true})
}

// dispatchAttachmentRestore handles `pad attachment restore <attachment-id>`
// over /mcp. The result mirrors the CLI's --format json array,
// `[{id, filename, size, restored}]`.
func (d *HTTPHandlerDispatcher) dispatchAttachmentRestore(
	ctx context.Context,
	input map[string]any,
	user *models.User,
) (*CallToolResult, error) {
	const cmdKey = "attachment restore"
	body, fail := d.attachmentWrite(ctx, cmdKey, "restore attachment", http.MethodPost, "/restore", input, user)
	if fail != nil {
		return fail, nil
	}
	var att models.Attachment
	if err := json.Unmarshal(body, &att); err != nil {
		return dispatcherErrorResult(cmdKey, "decode response", err), nil
	}
	entry := map[string]any{"id": att.ID, "restored": true}
	if att.Filename != "" {
		entry["filename"] = att.Filename
	}
	if att.SizeBytes != 0 {
		entry["size"] = att.SizeBytes
	}
	return attachmentResults(cmdKey, entry)
}

// attachmentWrite issues a write against one attachment and returns the
// response body, or the error result to hand back. Refusals are
// classified as attachment refusals, so a 404 names the attachment_id.
func (d *HTTPHandlerDispatcher) attachmentWrite(
	ctx context.Context,
	cmdKey, op, method, suffix string,
	input map[string]any,
	user *models.User,
) ([]byte, *CallToolResult) {
	workspace, _ := input["workspace"].(string)
	if workspace == "" {
		return nil, noWorkspaceResult(ctx, d.Lister)
	}
	attachmentID, _ := input["attachment_id"].(string)
	if attachmentID == "" {
		return nil, validationFailedResult(cmdKey, "attachment_id is required",
			"Pass `attachment_id=<id>` (use pad_attachment list to find one).")
	}
	urlPath := "/api/v1/workspaces/" + url.PathEscape(workspace) +
		"/attachments/" + url.PathEscape(attachmentID) + suffix

	req, err := d.buildAuthedRequest(ctx, method, urlPath, nil, user)
	if err != nil {
		return nil, buildRequestErrorResult(cmdKey, err)
	}
	resp, exceeded := d.serveCapped(req)
	if exceeded {
		return nil, responseTooLargeResult(cmdKey, d.responseMaxBytes())
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, dispatcherErrorResult(cmdKey, "read response", err)
	}
	if resp.StatusCode >= 400 {
		return nil, upstreamHTTPErrorResult(req.Context(), cmdKey, op, urlPath,
			resp.StatusCode, body, d.Lister, ResourceAttachment, attachmentID)
	}
	return body, nil
}

// attachmentResults packages one result entry the way the stdio transport
// packages the CLI's one-element JSON array.
func attachmentResults(cmdKey string, entry map[string]any) (*CallToolResult, error) {
	raw, err := json.Marshal([]any{entry})
	if err != nil {
		return dispatcherErrorResult(cmdKey, "encode result", err), nil
	}
	return packageJSONResult(string(raw)), nil
}

// synthesizeAttachmentMetadata maps an attachment HEAD response's headers
// into the `{id, mime, size, filename?, etag?, last_modified?}` JSON shape
// that `pad attachment show --format json` emits. Shared by the pad_attachment
// tool (dispatchAttachmentShow) and the attachment resource fetcher
// (HTTPResourceFetcher.fetchAttachmentMetadata) so the two surfaces for the
// same HEAD-derived shape can't drift.
func synthesizeAttachmentMetadata(headers http.Header, id string) map[string]any {
	out := map[string]any{
		"id":   id,
		"mime": headers.Get("Content-Type"),
	}
	if cl := headers.Get("Content-Length"); cl != "" {
		if n, err := strconv.ParseInt(cl, 10, 64); err == nil {
			out["size"] = n
		}
	}
	if filename := parseAttachmentFilename(headers.Get("Content-Disposition")); filename != "" {
		out["filename"] = filename
	}
	if etag := headers.Get("ETag"); etag != "" {
		out["etag"] = etag
	}
	if lm := headers.Get("Last-Modified"); lm != "" {
		out["last_modified"] = lm
	}
	return out
}

// parseAttachmentFilename extracts the filename from a
// Content-Disposition header. Mirrors the CLI's helper of the same
// name (cmd/pad/main.go parseAttachmentFilename): defers to
// mime.ParseMediaType so quoted filenames containing semicolons —
// like `attachment; filename="a;b.png"` — round-trip correctly.
// A naive `strings.Split(";")` here would chop the filename at the
// first internal `;` and silently corrupt the result (PR #350).
//
// Returns filepath.Base(name) so a server-emitted path-like value
// can't escape into a directory traversal — same defensive base
// the CLI applies even though the server is supposed to sanitize
// before emitting the header.
//
// mime.ParseMediaType handles BOTH the bare `filename="value"` and
// the RFC 5987 `filename*=UTF-8”<urlencoded>` forms automatically;
// we don't need to special-case either.
func parseAttachmentFilename(header string) string {
	if header == "" {
		return ""
	}
	_, params, err := goMime.ParseMediaType(header)
	if err != nil {
		return ""
	}
	name := params["filename"]
	if name == "" {
		return ""
	}
	return filepath.Base(name)
}
