package server

import "github.com/PerpetualSoftware/pad/internal/models"

// supportAccessAllowedRoutes maps every GET/HEAD chi route pattern under
// /api/v1/workspaces/{slug} permitted under a support view to the use kind
// recorded in support_access_uses.
//
// Any GET/HEAD route not listed here is refused with 403
// support_access_not_available. Any method other than GET or HEAD is refused
// earlier with 403 support_access_read_only.
//
// Deliberately excluded:
//   - /agent/bootstrap (writes session start-offer claim state)
//   - /apps, /apps/{installID}, /apps/install/pending/{pendingID}, /items/{itemSlug}/app-actions (owner-only apps and app link-out actions)
//   - /archived-collections, /collections/{collSlug}/field-usage (owner-only)
//   - /claim-code (returns an OAuth claim code)
//   - /export (owner-only full workspace export)
//   - /collections/{collSlug}/grants, /items/{itemSlug}/grants, /users/{userID}/grants (grants lists)
//   - /collections/{collSlug}/share-links, /items/{itemSlug}/share-links, /share-links/{linkID}/views (share links and their views)
//   - /members/{userID}/collection-access (member collection-access management)
//   - /support-access (owner-only support-access management)
//   - /tokens/ (owner-only API tokens)
//   - /webhooks/ (owner-only webhooks)
var supportAccessAllowedRoutes = map[string]string{
	// Workspace overview and workspace-wide lists
	"/api/v1/workspaces/{slug}/":                                         models.SupportAccessKindList, // workspace metadata; partial-import note stays hidden under support view
	"/api/v1/workspaces/{slug}/activity":                                 models.SupportAccessKindList, // workspace activity; support_access.* rows are excluded
	"/api/v1/workspaces/{slug}/agenda":                                   models.SupportAccessKindList,
	"/api/v1/workspaces/{slug}/agent-activity":                           models.SupportAccessKindList,
	"/api/v1/workspaces/{slug}/agent-roles/":                             models.SupportAccessKindList,
	"/api/v1/workspaces/{slug}/agent-roles/{roleID}/":                    models.SupportAccessKindList,
	"/api/v1/workspaces/{slug}/agent-roles/{roleID}/queue":               models.SupportAccessKindList,
	"/api/v1/workspaces/{slug}/attachments":                              models.SupportAccessKindList, // metadata list only
	"/api/v1/workspaces/{slug}/builtins":                                 models.SupportAccessKindList,
	"/api/v1/workspaces/{slug}/catch-up":                                 models.SupportAccessKindList, // read-only digest; GET never writes or advances read cursor
	"/api/v1/workspaces/{slug}/changelog":                                models.SupportAccessKindList,
	"/api/v1/workspaces/{slug}/changes":                                  models.SupportAccessKindList,
	"/api/v1/workspaces/{slug}/collections/":                             models.SupportAccessKindList,
	"/api/v1/workspaces/{slug}/collections/{collSlug}/":                  models.SupportAccessKindList,
	"/api/v1/workspaces/{slug}/collections/{collSlug}/calendar":          models.SupportAccessKindList,
	"/api/v1/workspaces/{slug}/collections/{collSlug}/checkbox-progress": models.SupportAccessKindList,
	"/api/v1/workspaces/{slug}/collections/{collSlug}/child-progress":    models.SupportAccessKindList,
	"/api/v1/workspaces/{slug}/collections/{collSlug}/items":             models.SupportAccessKindList,
	"/api/v1/workspaces/{slug}/collections/{collSlug}/views":             models.SupportAccessKindList,
	"/api/v1/workspaces/{slug}/dashboard":                                models.SupportAccessKindList,
	"/api/v1/workspaces/{slug}/deleted-attachments":                      models.SupportAccessKindList, // viewer-accessible deleted attachment metadata for support troubleshooting
	"/api/v1/workspaces/{slug}/documents/":                               models.SupportAccessKindList, // legacy v1 document list
	"/api/v1/workspaces/{slug}/graph":                                    models.SupportAccessKindList,
	"/api/v1/workspaces/{slug}/items":                                    models.SupportAccessKindList,
	"/api/v1/workspaces/{slug}/items-changes":                            models.SupportAccessKindList,
	"/api/v1/workspaces/{slug}/items-index":                              models.SupportAccessKindList,
	"/api/v1/workspaces/{slug}/me":                                       models.SupportAccessKindList, // returns viewer role, full view access, no edit rights, support_view.expires_at
	"/api/v1/workspaces/{slug}/members/":                                 models.SupportAccessKindList, // viewer role sees members only, never pending invitations or join codes
	"/api/v1/workspaces/{slug}/next":                                     models.SupportAccessKindList,
	"/api/v1/workspaces/{slug}/plans-progress":                           models.SupportAccessKindList,
	"/api/v1/workspaces/{slug}/playbooks":                                models.SupportAccessKindList,
	"/api/v1/workspaces/{slug}/report":                                   models.SupportAccessKindList,
	"/api/v1/workspaces/{slug}/report/layout":                            models.SupportAccessKindList, // read-only per-user report layout preferences
	"/api/v1/workspaces/{slug}/roles/board":                              models.SupportAccessKindList,
	"/api/v1/workspaces/{slug}/standup":                                  models.SupportAccessKindList,
	"/api/v1/workspaces/{slug}/starred":                                  models.SupportAccessKindList, // read-only per-user star list
	"/api/v1/workspaces/{slug}/storage/usage":                            models.SupportAccessKindList, // viewer-accessible workspace storage usage
	"/api/v1/workspaces/{slug}/tags":                                     models.SupportAccessKindList,

	// Item and legacy document reads
	"/api/v1/workspaces/{slug}/documents/{docID}/":                         models.SupportAccessKindItem, // legacy v1 document read
	"/api/v1/workspaces/{slug}/documents/{docID}/activity":                 models.SupportAccessKindItem,
	"/api/v1/workspaces/{slug}/documents/{docID}/versions":                 models.SupportAccessKindItem,
	"/api/v1/workspaces/{slug}/documents/{docID}/versions/{versionID}":     models.SupportAccessKindItem,
	"/api/v1/workspaces/{slug}/items/{itemSlug}/":                          models.SupportAccessKindItem, // markStartFetched skipped under support view
	"/api/v1/workspaces/{slug}/items/{itemSlug}/activity":                  models.SupportAccessKindItem,
	"/api/v1/workspaces/{slug}/items/{itemSlug}/backlinks":                 models.SupportAccessKindItem, // cross-workspace backlinks remain closed
	"/api/v1/workspaces/{slug}/items/{itemSlug}/builtin":                   models.SupportAccessKindItem,
	"/api/v1/workspaces/{slug}/items/{itemSlug}/children":                  models.SupportAccessKindItem,
	"/api/v1/workspaces/{slug}/items/{itemSlug}/collab-set-aside":          models.SupportAccessKindItem, // read-only set-aside collab diagnostics
	"/api/v1/workspaces/{slug}/items/{itemSlug}/comments":                  models.SupportAccessKindItem,
	"/api/v1/workspaces/{slug}/items/{itemSlug}/commitment":                models.SupportAccessKindItem,
	"/api/v1/workspaces/{slug}/items/{itemSlug}/commitment/gates":          models.SupportAccessKindItem,
	"/api/v1/workspaces/{slug}/items/{itemSlug}/commitment/links":          models.SupportAccessKindItem,
	"/api/v1/workspaces/{slug}/items/{itemSlug}/context":                   models.SupportAccessKindItem,
	"/api/v1/workspaces/{slug}/items/{itemSlug}/decisions":                 models.SupportAccessKindItem,
	"/api/v1/workspaces/{slug}/items/{itemSlug}/export":                    models.SupportAccessKindItem, // single-item portable markdown view; viewer-accessible
	"/api/v1/workspaces/{slug}/items/{itemSlug}/links":                     models.SupportAccessKindItem,
	"/api/v1/workspaces/{slug}/items/{itemSlug}/progress":                  models.SupportAccessKindItem,
	"/api/v1/workspaces/{slug}/items/{itemSlug}/relation-backlinks":        models.SupportAccessKindItem,
	"/api/v1/workspaces/{slug}/items/{itemSlug}/reminders":                 models.SupportAccessKindItem,
	"/api/v1/workspaces/{slug}/items/{itemSlug}/star":                      models.SupportAccessKindItem, // read-only star status
	"/api/v1/workspaces/{slug}/items/{itemSlug}/tasks":                     models.SupportAccessKindItem, // deprecated alias for children
	"/api/v1/workspaces/{slug}/items/{itemSlug}/timeline":                  models.SupportAccessKindItem,
	"/api/v1/workspaces/{slug}/items/{itemSlug}/verifications":             models.SupportAccessKindItem,
	"/api/v1/workspaces/{slug}/items/{itemSlug}/versions":                  models.SupportAccessKindItem,
	"/api/v1/workspaces/{slug}/items/{itemSlug}/versions/{versionID}":      models.SupportAccessKindItem,
	"/api/v1/workspaces/{slug}/items/{itemSlug}/versions/{versionID}/diff": models.SupportAccessKindItem,
	"/api/v1/workspaces/{slug}/playbooks/{ref}":                            models.SupportAccessKindItem, // markStartFetched skipped under support view

	// Attachment content and metadata probes (GET and HEAD)
	"/api/v1/workspaces/{slug}/attachments/{attachmentID}": models.SupportAccessKindAttachment, // attachment blob or HEAD metadata; filename never recorded in audit
}
