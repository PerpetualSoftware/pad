package attachments

import (
	"errors"
	"fmt"
	"image"
	"io"
	"path/filepath"
	"strings"
)

// Processor abstracts image decode / transform / encode operations so
// that two implementations can coexist:
//
//   - Pure-Go (default, no build tag) — `processor_purego.go`. Uses
//     `github.com/disintegration/imaging` and the stdlib decoders. Keeps
//     Pad's single-binary distribution intact (no cgo). Handles PNG /
//     JPEG / GIF / BMP / TIFF for all ops; WebP / AVIF / HEIC are
//     accepted on upload but rejected at the processor level — the
//     editor surface uses Capabilities() to gate rotate/crop UI for
//     those formats.
//
//   - libvips (`-tags libvips`, requires cgo) — Phase 2 / Pad Cloud
//     Docker. Faster, lower-memory, and adds native WebP / AVIF / HEIC
//     processing. The interface is intentionally simple so the libvips
//     backend can wrap a *vips.Image internally and only round-trip
//     through image.Image at the API boundary.
//
// Methods are safe for concurrent use; backends may share state (e.g.
// libvips' global concurrency pool) but must not introduce per-call
// races. All methods MUST be self-contained — never assume call order.
type Processor interface {
	// Decode reads bytes from r and returns the decoded image plus the
	// detected format ("png", "jpeg", "gif", "bmp", "tiff", …). The
	// returned format is the canonical lowercase name; callers can pass
	// it back to Encode unchanged. If r holds bytes that this backend
	// can't decode, the error wraps ErrUnsupportedFormat.
	Decode(r io.Reader) (img image.Image, format string, err error)

	// Resize returns a new image with the longer edge fitted to maxLong,
	// preserving aspect ratio. Images already within maxLong are
	// returned unchanged so callers don't pay the encode cost on
	// pass-through. maxLong must be positive.
	Resize(img image.Image, maxLong int) (image.Image, error)

	// Rotate returns a new image rotated by deg degrees clockwise.
	// Only multiples of 90 (90, 180, 270, plus their negatives) are
	// supported in Phase 1 — that's what the editor's rotation tool
	// (TASK-879) emits, and it sidesteps the resampling cost of
	// arbitrary-angle rotation.
	Rotate(img image.Image, deg int) (image.Image, error)

	// Crop returns the rectangular sub-image bounded by `rect`. The
	// rectangle is interpreted in the image's coordinate space (origin
	// top-left) and intersected with the image bounds — a rect that
	// extends past the bounds is silently clipped rather than rejected,
	// so the editor's crop tool (TASK-880) can be lazy with rounding.
	Crop(img image.Image, rect image.Rectangle) (image.Image, error)

	// Encode writes img to w in the given format ("png" / "jpeg").
	// JPEG is encoded at quality 85 — small enough for thumbnails,
	// high enough that pixel-level lossy artifacts are rare on the
	// kinds of content (screenshots, photos, diagrams) Pad sees most.
	// Unknown formats wrap ErrUnsupportedFormat.
	Encode(img image.Image, format string, w io.Writer) error

	// Capabilities reports what this backend can do. The editor reads
	// these flags via GET /api/v1/server/capabilities and gates
	// rotate/crop UI on per-format support, with an explanatory tooltip
	// when disabled. Uploads always succeed (the MIME allowlist is the
	// gate). Self-hosters with the pure-Go build see their image formats
	// list shrink, never an upload rejection.
	//
	// This comment used to end "display always works (browsers handle
	// WebP / AVIF / HEIC natively)". It doesn't: the client's own table
	// (web/src/lib/attachments/display.ts) excludes image/heic from the
	// viewer precisely because a browser may not decode it, and where no
	// derived variant exists the read path serves the original. The
	// sentence was harmless while http.DetectContentType made those three
	// types unreachable at the door (BUG-2961); it stopped being harmless
	// when the ISO-BMFF sniff made them uploadable, so it is corrected
	// here rather than left as a claim the fix would have made load-bearing.
	Capabilities() Capabilities
}

// Capabilities describes the static capability profile of a Processor.
// It's safe to embed in HTTP responses — nothing here changes between
// requests, so callers can cache for the lifetime of the binary.
type Capabilities struct {
	// ImageFormats are the canonical lowercase format names the backend
	// can decode AND encode (i.e. fully supports for transformation).
	// Pure-Go: ["png", "jpeg", "gif", "bmp", "tiff"]; libvips adds
	// "webp", "avif", "heic" on top.
	ImageFormats []string `json:"image_formats"`

	// CanTranscode reports whether the backend can re-encode between
	// formats. Pure-Go is true (it can decode any supported format and
	// encode to PNG / JPEG); libvips is also true. Effectively a
	// future-proofing flag — false would indicate a degraded build.
	CanTranscode bool `json:"can_transcode"`

	// MaxPixels is the hard ceiling on input image area (width * height).
	// Decode rejects bigger images before allocating decoded pixel
	// buffers — the rejection is on raw dimensions read from the file
	// header, not on the decoded buffer. 64 megapixels (8000 * 8000)
	// is generous enough for high-end DSLRs and low enough that the
	// decode buffer (~256 MiB at 4 bytes/pixel) doesn't OOM the server
	// under concurrent uploads.
	MaxPixels int `json:"max_pixels"`
}

// MaxPixelsDefault is the default value used by the pure-Go backend.
// Public so the Capabilities struct's MaxPixels field has a single
// source of truth and so tests can reference it.
const MaxPixelsDefault = 8000 * 8000

// ErrUnsupportedFormat is wrapped by Decode when the input bytes are
// in a format the backend cannot decode (e.g. pure-Go on WebP), and by
// Encode when the requested output format is not "png" or "jpeg".
//
// Callers handle this by skipping the operation, not by failing the
// surrounding flow — the upload itself succeeded, the user sees the
// original at native resolution, and the editor disables the rotate /
// crop UI for that format.
var ErrUnsupportedFormat = errors.New("attachments: image format not supported by this processor")

// ErrImageTooLarge is wrapped by Decode when the input image's
// pixel area exceeds MaxPixels. Reported separately from
// ErrUnsupportedFormat because the format IS supported — only the
// size isn't — and the upload-side caller may want to surface a
// distinct user-facing message.
var ErrImageTooLarge = errors.New("attachments: image dimensions exceed processor limit")

// Format-policy helpers — shared between the pure-Go and libvips
// backends. These are intentionally NOT inside a build-tagged file
// so they compile under every build tag. Both backends produce PNG
// for PNG inputs (preserves alpha) and JPEG for everything else.

// ThumbnailFormat picks the best output format for a thumbnail
// derived from an input of the given format. PNG inputs stay PNG so
// transparency survives; everything else encodes as JPEG (smaller
// files, good enough for thumbnails). Single source of truth shared
// by the upload pipeline and tests.
func ThumbnailFormat(inputFormat string) string {
	if inputFormat == "png" {
		return "png"
	}
	return "jpeg"
}

// ThumbnailMime returns the canonical MIME type for a thumbnail
// encoded in `format` (paired with ThumbnailFormat above).
func ThumbnailMime(format string) string {
	switch format {
	case "png":
		return "image/png"
	case "jpeg", "jpg":
		return "image/jpeg"
	default:
		return "application/octet-stream"
	}
}

// ThumbnailFormatForMime is the inverse of ThumbnailMime: the encoding format
// of a stored thumbnail row, read from its mime_type. A type no thumbnail is
// encoded in gives "", which ThumbnailExt maps to ".bin", as it does for any
// format it does not know.
func ThumbnailFormatForMime(mime string) string {
	switch mime {
	case "image/png":
		return "png"
	case "image/jpeg":
		return "jpeg"
	default:
		return ""
	}
}

// ThumbnailExt returns the file extension for a thumbnail encoded in
// `format`. Used to build a synthetic filename for the derived row
// (parent's basename + variant + extension) so downloads with
// Content-Disposition expose a sensible filename.
func ThumbnailExt(format string) string {
	switch format {
	case "png":
		return ".png"
	case "jpeg", "jpg":
		return ".jpg"
	default:
		return ".bin"
	}
}

// ThumbnailFilename builds the synthetic filename for a derived row
// — parent's basename + variant suffix + extension. Surfaces a
// sensible Content-Disposition when a user downloads a thumbnail
// directly (e.g. via the storage usage admin UI in TASK-882).
//
// It is the one rule for these names: derivation calls it when it inserts a
// thumbnail, and store.RenameAttachment when the original gets a new name.
func ThumbnailFilename(parent, variant, format string) string {
	ext := ThumbnailExt(format)
	base := strings.TrimSuffix(parent, filepath.Ext(parent))
	if base == "" {
		base = "attachment"
	}
	return fmt.Sprintf("%s.%s%s", base, variant, ext)
}
