package server

import (
	"net/http"

	"github.com/PerpetualSoftware/pad/internal/attachments"
)

// serverCapabilities is the response shape for GET /api/v1/server/capabilities.
// Currently surfaces only the image processor's static capability profile —
// future capability flags (FTS dialect, Stripe configured, etc.) can extend
// this struct without breaking the existing image fields.
//
// Static for the lifetime of the binary, so clients are free to cache.
type serverCapabilities struct {
	Image attachments.Capabilities `json:"image"`

	// CollectionResolution is true when this build resolves a collection slug
	// server-side with exact-match-first + the singular/alias fallback and the
	// archived-claims refusal (resolveItemCollectionSlug, BUG-2578/2630). The
	// CLI reads it to decide, on a collection-not-found, whether that answer is
	// AUTHORITATIVE (this build already tried every alias, so the slug is truly
	// absent/archived/hidden — do not retry an alias and defeat the protection)
	// or whether it is talking to an older build with no resolver and should
	// fall back to the legacy client-side alias retry. Always true here; its
	// ABSENCE (an old build that 404s this endpoint or omits the field) is the
	// signal to retry.
	CollectionResolution bool `json:"collection_resolution"`

	// ItemFieldAppend is true when the item PATCH honours
	// append_implementation_note / append_decision (BUG-3056). The CLI must
	// know BEFORE it sends one: an older build decodes the request without
	// those keys, writes nothing, and answers 200, so a client that sent the
	// append and checked afterwards could only fall back by writing a second
	// time — a duplicate whenever that check was wrong. Always true here; its
	// absence means "send the legacy full-fields write".
	ItemFieldAppend bool `json:"item_field_append"`

	// SearchCollectionResolution is true when GET /search resolves its
	// `collection` filter with the same exact-first resolver, per workspace
	// in scope (BUG-2659). A client may then send the collection exactly as
	// the user typed it. Without it, an older build matches the filter as a
	// literal slug, so a shorthand (`task` for `tasks`) finds nothing and the
	// client must keep normalising.
	SearchCollectionResolution bool `json:"search_collection_resolution"`

	// ItemScopedCommentWrites is true when PATCH and DELETE are routed at
	// /items/{ref}/comments/{id} (TASK-2695). An older build has no such
	// route and answers a bare 404, which a client would read as "comment
	// not found", so the CLI refuses instead of sending when this is absent.
	ItemScopedCommentWrites bool `json:"item_scoped_comment_writes"`

	// AttachmentAttach is true when POST /attachments/{id}/attach binds an
	// unattached attachment to an item (TASK-2247). An older build answers
	// that path with a bare 404, which reads as "attachment not found", so
	// the CLI refuses instead of sending when this is absent.
	AttachmentAttach bool `json:"attachment_attach"`

	// AttachmentRestore is true when POST /attachments/{id}/restore undoes an
	// attachment delete (TASK-4937). An older build answers that path with a
	// bare 404, which reads as "attachment not found", so the CLI refuses
	// instead of sending when this is absent.
	AttachmentRestore bool `json:"attachment_restore"`

	// AttachmentDeletedList advertises the workspace deleted-attachments list.
	AttachmentDeletedList bool `json:"attachment_deleted_list"`

	// LibraryActivate is true when POST /workspaces/{ws}/library/activate
	// creates an item from a library entry server-side and records its
	// built-in origin (TASK-3462). Against an older build the CLI falls back
	// to building the create itself, which records no origin.
	LibraryActivate bool `json:"library_activate"`

	// BuiltinUpdate is true when GET /workspaces/{ws}/items/{ref}/builtin and
	// POST …/builtin/update are served (TASK-3462 U3c). An older build answers
	// those routes with a bare 404 that reads exactly like not_builtin, so the
	// CLI refuses instead of sending when this is absent.
	BuiltinUpdate bool `json:"builtin_update"`

	// ItemSortOrderBulk is true when PUT /workspaces/{ws}/items/sort-order
	// sets sort_order for many items in one all-or-nothing request (TASK-3517).
	// The web client does not probe it: its bundle is served by the same
	// binary. It is here for any non-web caller, which against an older build
	// falls back to one PATCH per item.
	ItemSortOrderBulk bool `json:"item_sort_order_bulk"`

	// ItemPatch is true when POST /workspaces/{ws}/items/{ref}/patch is served
	// (PLAN-3578). An older build answers that route with a bare 404 that
	// reads exactly like a missing item, so the CLI refuses instead of sending
	// when this is absent.
	ItemPatch bool `json:"item_patch"`

	// IdempotencyKeys is true when a patch honors an Idempotency-Key header
	// or op_key (TASK-3585): a retry with the same key replays the first
	// answer. An older build ignores op_key, so a client that relies on
	// replay checks this first.
	IdempotencyKeys bool `json:"idempotency_keys"`

	// ExportIncludeVersions is true when GET /workspaces/{ws}/export honours
	// include_versions=false to omit item version history (TASK-4839). An
	// older build ignores the parameter and still exports history, so the CLI
	// checks this flag before sending --no-versions.
	ExportIncludeVersions bool `json:"export_include_versions"`

	// CollectionNewItems is true when collections honor settings.new_items
	// ("top" or "bottom") for parentless item placement in manual order.
	CollectionNewItems bool `json:"collection_new_items"`
}

// WHAT A BUILD THAT CANNOT DECODE A FORMAT ACTUALLY COSTS THE READER
// (BUG-2964, documented here because this endpoint is where a client asks what
// this build can do).
//
// `Image.ImageFormats` is not only about the rotate/crop affordances. Thumbnail
// derivation uses the same processor, so a format absent from that list gets NO
// derived variant on this build — and the pure-Go processor decodes PNG, JPEG,
// GIF, BMP and TIFF, while HEIC and AVIF need the libvips build. Three
// consequences follow, and they differ by surface:
//
//   - IN THE EDITOR, a HEIC attachment is embedded as a downloadable file chip
//     rather than an <img>. The byte endpoint falls back to the original when
//     the variant row is missing, and Chrome and Firefox decode neither HEIC nor
//     HEIF, so an <img> would render the broken-image icon. AVIF stays an image:
//     it has no derived variant here either, but browsers decode it. The client
//     reads `X-Pad-Attachment-Derived` from the byte endpoint to tell these
//     apart per attachment — see web/src/lib/markdown/attachments.ts.
//   - ON PUBLIC SHARE LINKS, a HEIC attachment is unreachable: the share read
//     path serves VARIANTS ONLY and answers 404 when the variant row is missing.
//     That is deliberate and stays. The variant pipeline is the privacy
//     boundary — a stripped, normalized derivative rather than the uploader's
//     original with its EXIF/GPS intact — so serving the original to an
//     anonymous viewer to fix a rendering complaint would trade a broken image
//     for a location leak. The correct refusal, and the wrong outcome for the
//     reader; the fix is to run the libvips build.
//   - PAD CLOUD IS UNAFFECTED. It runs libvips, derives HEIC thumbnails as
//     JPEG, and every surface above gets a decodable variant.
//
// Uploads of these formats are ACCEPTED regardless (BUG-2961): the allowlist is
// not build-dependent, Safari decodes HEIC, and refusing at the door would take
// a working format away from those users to spare others a chip.
//
// handleServerCapabilities reports what this build can do to the editor.
// Accessible without auth — the editor needs to know whether to gate
// rotate/crop UI before the user even logs in (e.g. on the share page,
// where the same editor preview path may run). Returns a degraded
// "no processor configured" body when SetImageProcessor was not called,
// rather than 500-ing — that signals to the editor "uploads still work,
// but disable transformation tools."
func (s *Server) handleServerCapabilities(w http.ResponseWriter, r *http.Request) {
	resp := serverCapabilities{CollectionResolution: true, ItemFieldAppend: true, SearchCollectionResolution: true, ItemScopedCommentWrites: true, AttachmentAttach: true, AttachmentRestore: true, AttachmentDeletedList: true, LibraryActivate: true, BuiltinUpdate: true, ItemSortOrderBulk: true, ItemPatch: true, IdempotencyKeys: true, ExportIncludeVersions: true, CollectionNewItems: true}
	if s.imageProcessor != nil {
		resp.Image = s.imageProcessor.Capabilities()
	} else {
		// Empty list + can_transcode false signals the editor to hide
		// the rotation / crop affordances. Originals still upload and
		// display — only derived transformations are unavailable.
		resp.Image = attachments.Capabilities{
			ImageFormats: []string{},
			CanTranscode: false,
			MaxPixels:    0,
		}
	}
	writeJSON(w, http.StatusOK, resp)
}
