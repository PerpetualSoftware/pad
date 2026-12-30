package models

import "strings"

// ContentPreviewHeader and ContentPreviewValue are the opt-in on the item
// lists: a request carrying `X-Pad-Content: preview` gets each row's
// content_preview with an empty content. A server that does not know the
// header sends full bodies, so a client must handle both.
const (
	ContentPreviewHeader = "X-Pad-Content"
	ContentPreviewValue  = "preview"
)

// bodyPreviewLimit caps a preview, in runes. A preview exists so an agent can
// recognize an item without the whole body.
const bodyPreviewLimit = 200

// BodyPreview returns the first non-blank line of an item body, without a
// leading heading marker, cut to bodyPreviewLimit runes with an ellipsis when
// longer. An empty body yields "".
func BodyPreview(content string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(content), "\n")
	line = strings.TrimSpace(strings.TrimLeft(line, "#"))
	runes := 0
	for i := range line {
		if runes == bodyPreviewLimit {
			return strings.TrimSpace(line[:i]) + "…"
		}
		runes++
	}
	return line
}
