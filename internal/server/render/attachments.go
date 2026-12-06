// Package render implements server-side rendering helpers shared between
// API endpoints that emit pre-rendered HTML (a future shared-item view,
// markdown export pipelines, etc.) and the editor's preview path.
//
// Today the only consumer is the attachment reference resolver — image
// and file-chip rendering for `pad-attachment:UUID` markdown references.
// The TS-side companion lives at `web/src/lib/markdown/attachments.ts`;
// keep the two implementations in lock-step so server-rendered and
// client-rendered output match for the same input. See DOC-865 for the
// architecture.
package render

import (
	"fmt"
	"net/url"
	"strings"
)

// AttachmentMeta is the minimal metadata needed to render a `pad-attachment:UUID`
// reference. Trimmed from the full models.Attachment row so callers can pass
// a thin DTO without dragging the whole package graph in.
type AttachmentMeta struct {
	ID        string
	MimeType  string
	Filename  string
	SizeBytes int64
	Width     *int
	Height    *int
	// DerivedVariants names the derived (thumbnail) variants the server holds
	// for this attachment (BUG-2964), e.g. ["thumb-sm","thumb-md"].
	//
	// PER-VARIANT, NOT A BOOLEAN: derivation writes
	// each variant independently, so "some thumbnail exists" does not mean the
	// one this render will REQUEST exists. If only thumb-sm were present and the
	// render asked for thumb-md, a boolean would say "image", the endpoint would
	// fall back to the undecodable original, and the broken image would be back
	// with an extra layer of machinery in front of it.
	//
	// DerivedKnown separates "the server said none" from "nobody looked" without
	// a nil-versus-empty-slice subtlety: false means UNKNOWN and falls back to
	// the pre-BUG-2964 MIME-prefix behaviour. The TS mirror is
	// `AttachmentMeta.derived_variants?: string[] | undefined`, where undefined
	// is the same third state.
	DerivedVariants []string
	DerivedKnown    bool
}

// AttachmentResolver looks up an attachment by UUID. Returns nil for
// missing/deleted attachments — the resolver renders a "missing"
// placeholder in that case so the document doesn't show a broken-image
// icon.
type AttachmentResolver func(uuid string) *AttachmentMeta

// attachmentRefPrefix is the URL scheme item content uses to reference
// attachments (mirrored on the TS side as ATTACHMENT_URL_PREFIX). Stored
// verbatim — never resolved to a backend URL — so a backend migration can
// rewrite storage_keys without touching item content. See DOC-865.
const attachmentRefPrefix = "pad-attachment:"

// IsAttachmentHref reports whether href is a `pad-attachment:UUID` reference.
func IsAttachmentHref(href string) bool {
	return strings.HasPrefix(href, attachmentRefPrefix)
}

// ParseAttachmentHref returns the UUID portion of a `pad-attachment:UUID`
// reference, or "" if href is not a pad-attachment reference / has an
// empty UUID after trimming whitespace.
func ParseAttachmentHref(href string) string {
	if !IsAttachmentHref(href) {
		return ""
	}
	return strings.TrimSpace(strings.TrimPrefix(href, attachmentRefPrefix))
}

// AttachmentDownloadURL builds the canonical attachment download URL.
// Pass an empty variant for the original; otherwise "thumb-sm" / "thumb-md"
// (the server falls back to the original if no derived row exists).
func AttachmentDownloadURL(workspaceSlug, attachmentID, variant string) string {
	base := "/api/v1/workspaces/" + url.PathEscape(workspaceSlug) + "/attachments/" + url.PathEscape(attachmentID)
	if variant == "" {
		return base
	}
	return base + "?variant=" + url.QueryEscape(variant)
}

// IsImageMime reports whether the MIME type is LABELLED as an image.
// Mirrors `image/*` from the server-side allowlist (image/png, image/jpeg,
// image/gif, image/webp, image/avif, image/heic, image/heif).
//
// No longer the embed decision on its own — see ShouldEmbedAsImage.
func IsImageMime(mime string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(mime)), "image/")
}

// imgPaintableMimes are the types a BROWSER paints inside an <img> tag
// (BUG-2964). Byte-for-byte mirror of IMG_PAINTABLE_MIMES in
// web/src/lib/markdown/attachments.ts; a test asserts the two agree.
//
// HEIC/HEIF are absent deliberately: Chrome and Firefox decode neither, so an
// <img> pointed at HEIC bytes shows the broken-image icon. AVIF IS present —
// browsers decode it — which is why AVIF stays an image even on a build that
// derives no thumbnail for it. image/svg+xml IS present: an SVG in an <img>
// runs no script, and it has been embedded that way in existing documents
// since attachments shipped.
// imageRenderVariant is the variant this renderer puts in an <img> src. Named
// once so the embed DECISION and the URL it produces cannot disagree about
// which variant is being asked for — the exact disagreement
// between a boolean availability flag and a specific request.
const imageRenderVariant = "thumb-md"

var imgPaintableMimes = map[string]bool{
	"image/png":     true,
	"image/jpeg":    true,
	"image/gif":     true,
	"image/webp":    true,
	"image/avif":    true,
	"image/svg+xml": true,
}

// ShouldEmbedAsImage decides <img> vs file chip (BUG-2964).
//
// THE RULE IS A DISJUNCTION: embed as <img> iff THE VARIANT THIS RENDER WILL
// REQUEST exists (the server can serve decodable bytes) OR the browser paints
// the original (no derivative needed).
//
// `wantVariant` is the variant the caller is about to put in the URL, and it
// must be the same one — asking about a variant you will not request answers a
// question nobody has. An empty wantVariant means the render
// points at the original, so only the paintable half can carry it.
//
// Not a MIME prefix test, because a pure-Go build derives no HEIC thumbnail and
// the byte endpoint falls back to the ORIGINAL when the variant row is missing —
// so image/heic produced an <img> full of bytes the browser cannot decode. Not
// variant availability alone either, because that same build derives no AVIF
// thumbnail and every current browser decodes AVIF.
//
// DerivedKnown false means unknown and falls back to the prefix test.
func ShouldEmbedAsImage(meta *AttachmentMeta, wantVariant string) bool {
	if meta == nil || !IsImageMime(meta.MimeType) {
		return false
	}
	if !meta.DerivedKnown {
		return true
	}
	if wantVariant != "" {
		for _, v := range meta.DerivedVariants {
			if v == wantVariant {
				return true
			}
		}
	}
	mime := strings.ToLower(strings.TrimSpace(meta.MimeType))
	if i := strings.IndexByte(mime, ';'); i >= 0 {
		mime = strings.TrimSpace(mime[:i])
	}
	return imgPaintableMimes[mime]
}

// htmlEscaper escapes exactly the five characters the TS escapeHtml in
// web/src/lib/markdown/attachments.ts does, with the same replacements. It is
// a single-pass Replacer, so an emitted entity is never re-escaped (the same
// result as the TS chain that handles `&` first).
var htmlEscaper = strings.NewReplacer(
	"&", "&amp;",
	"<", "&lt;",
	">", "&gt;",
	`"`, "&quot;",
	"'", "&#39;",
)

// escapeHTML exists to keep byte parity with escapeHtml in
// web/src/lib/markdown/attachments.ts (TASK-4195). html.EscapeString
// emits `&#34;` for a double quote where the TS side emits `&quot;`, so the
// two renderers disagreed on any name or alt containing one. The shared
// fixture web/src/lib/markdown/testdata/file-chip-parity.json pins the output.
func escapeHTML(s string) string {
	return htmlEscaper.Replace(s)
}

// FormatAttachmentSize returns a human-readable byte count ("832 B",
// "1.2 MB", "5 GB"). Negative sizes return "" — that's a corrupt-row
// signal, not something to print to the user.
func FormatAttachmentSize(bytes int64) string {
	if bytes < 0 {
		return ""
	}
	if bytes < 1024 {
		return fmt.Sprintf("%d B", bytes)
	}
	units := []string{"KB", "MB", "GB", "TB"}
	n := float64(bytes) / 1024
	i := 0
	for n >= 1024 && i < len(units)-1 {
		n /= 1024
		i++
	}
	if n < 10 {
		return fmt.Sprintf("%.1f %s", n, units[i])
	}
	return fmt.Sprintf("%.0f %s", n, units[i])
}

// RenderAttachmentImage builds an inline `<img>` element for an image
// attachment. Width/height attributes are emitted when both are known and
// positive so the browser can reserve layout space before the bytes
// arrive — avoiding the reflow jank that would otherwise hit on every
// render cycle.
//
// The `data-attachment-id` attribute is the editor's hook for click-to-
// zoom, rotate, and crop interactions.
//
// All user-controlled strings are HTML-escaped before interpolation;
// callers can safely pipe the result into a larger HTML document.
func RenderAttachmentImage(meta *AttachmentMeta, alt, workspaceSlug string) string {
	if meta == nil {
		return ""
	}
	src := AttachmentDownloadURL(workspaceSlug, meta.ID, imageRenderVariant)
	altText := alt
	if strings.TrimSpace(altText) == "" {
		altText = meta.Filename
	}
	sizeAttrs := ""
	if meta.Width != nil && meta.Height != nil && *meta.Width > 0 && *meta.Height > 0 {
		sizeAttrs = fmt.Sprintf(` width="%d" height="%d"`, *meta.Width, *meta.Height)
	}
	return fmt.Sprintf(`<img src="%s" data-attachment-id="%s" alt="%s"%s>`,
		escapeHTML(src),
		escapeHTML(meta.ID),
		escapeHTML(altText),
		sizeAttrs,
	)
}

// RenderAttachmentChip builds a Notion-style file-chip anchor for a
// non-image attachment. `target=_blank` + `rel=noopener noreferrer`
// matches the existing external-link defaults, and the `download`
// attribute lets browsers save the file with its canonical filename.
//
// displayText overrides the chip label when non-empty; otherwise the
// attachment's filename is used.
func RenderAttachmentChip(meta *AttachmentMeta, displayText, workspaceSlug string) string {
	if meta == nil {
		return ""
	}
	href := AttachmentDownloadURL(workspaceSlug, meta.ID, "")
	label := displayText
	if strings.TrimSpace(label) == "" {
		label = meta.Filename
	}
	size := FormatAttachmentSize(meta.SizeBytes)
	sizeSpan := ""
	if size != "" {
		sizeSpan = ` <span class="file-chip-size">· ` + escapeHTML(size) + `</span>`
	}
	return fmt.Sprintf(
		`<a class="file-chip" href="%s" data-attachment-id="%s" download="%s" target="_blank" rel="noopener noreferrer"><span class="file-chip-icon" aria-hidden="true">📄</span><span class="file-chip-name"><bdi>%s</bdi></span>%s</a>`,
		escapeHTML(href),
		escapeHTML(meta.ID),
		escapeHTML(meta.Filename),
		escapeHTML(label),
		sizeSpan,
	)
}

// RenderAttachmentMissing builds a placeholder span for a missing/deleted
// attachment. Keeps the document layout intact and tells the user *why*
// there's no image — a broken-image icon would suggest a transient network
// failure, but this is a permanent metadata state (the row is soft-deleted
// or the UUID was never valid).
func RenderAttachmentMissing(uuid, alt string) string {
	safeAlt := alt
	if strings.TrimSpace(safeAlt) == "" {
		safeAlt = "Missing attachment"
	}
	return fmt.Sprintf(
		`<span class="attachment-missing" data-attachment-id="%s" title="This attachment is missing or has been deleted">📎 %s</span>`,
		escapeHTML(uuid),
		escapeHTML(safeAlt),
	)
}

// ResolveAttachmentImage resolves a `![alt](pad-attachment:UUID)` image
// reference into rendered HTML. Falls back to a file chip when the
// attachment exists but isn't an image MIME — the markdown author asked
// for an embed, but a PDF or zip can't sensibly inline.
func ResolveAttachmentImage(href, alt, workspaceSlug string, resolve AttachmentResolver) string {
	uuid := ParseAttachmentHref(href)
	if uuid == "" {
		return ""
	}
	meta := resolve(uuid)
	if meta == nil {
		return RenderAttachmentMissing(uuid, alt)
	}
	if ShouldEmbedAsImage(meta, imageRenderVariant) {
		return RenderAttachmentImage(meta, alt, workspaceSlug)
	}
	chipText := alt
	if strings.TrimSpace(chipText) == "" {
		chipText = meta.Filename
	}
	return RenderAttachmentChip(meta, chipText, workspaceSlug)
}

// ResolveAttachmentLink resolves a `[text](pad-attachment:UUID)` link
// reference into rendered HTML. Always renders as a file chip — link
// syntax indicates the user wants a downloadable reference, not an
// inline embed, even when the underlying MIME is an image.
func ResolveAttachmentLink(href, text, workspaceSlug string, resolve AttachmentResolver) string {
	uuid := ParseAttachmentHref(href)
	if uuid == "" {
		return ""
	}
	meta := resolve(uuid)
	if meta == nil {
		return RenderAttachmentMissing(uuid, text)
	}
	return RenderAttachmentChip(meta, text, workspaceSlug)
}

// attachmentDestPrefix opens the destination of a pad-attachment reference.
const attachmentDestPrefix = "(" + attachmentRefPrefix

// isDestSpace reports whether c is in RE2's `\s` class ([\t\n\f\r ]).
func isDestSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\f' || c == '\r'
}

// destIndex holds per-segment lookup tables so each destination is matched in
// constant time. Without them, many bracket pairs whose destinations share one
// long UUID or title run rescan that run once per pair, which is quadratic in
// the segment length. Each table has len(seg)+1 entries; len(seg) means "none".
type destIndex struct {
	runEnd    []int // first j >= i with seg[j] in `\s` or `)`
	spaceEnd  []int // first j >= i with seg[j] not in `\s`
	nextQuote []int // first j >= i with seg[j] == '"'
}

// newDestIndex builds the tables in one backward pass over seg.
func newDestIndex(seg string) *destIndex {
	n := len(seg)
	idx := &destIndex{
		runEnd:    make([]int, n+1),
		spaceEnd:  make([]int, n+1),
		nextQuote: make([]int, n+1),
	}
	idx.runEnd[n], idx.spaceEnd[n], idx.nextQuote[n] = n, n, n
	for i := n - 1; i >= 0; i-- {
		c := seg[i]
		if isDestSpace(c) || c == ')' {
			idx.runEnd[i] = i
		} else {
			idx.runEnd[i] = idx.runEnd[i+1]
		}
		if isDestSpace(c) {
			idx.spaceEnd[i] = idx.spaceEnd[i+1]
		} else {
			idx.spaceEnd[i] = i
		}
		if c == '"' {
			idx.nextQuote[i] = i
		} else {
			idx.nextQuote[i] = idx.nextQuote[i+1]
		}
	}
	return idx
}

// matchAttachmentDest matches the destination of a pad-attachment reference
// starting at seg[i], which must be the `(` right after a label's closing `]`:
//
//	(pad-attachment:UUID)
//	(pad-attachment:UUID "optional title")
//
// It accepts exactly the grammar `\(pad-attachment:([^\s)]+)(?:\s+"[^"]*")?\)`:
// the UUID is a non-empty run without whitespace or `)`, and an optional quoted
// title after whitespace is accepted and ignored. It returns the end of the
// destination (after `)`) and the UUID span, in constant time given idx.
func matchAttachmentDest(seg string, i int, idx *destIndex) (end, uuidStart, uuidEnd int, ok bool) {
	if !strings.HasPrefix(seg[i:], attachmentDestPrefix) {
		return 0, 0, 0, false
	}
	n := len(seg)
	us := i + len(attachmentDestPrefix)
	ue := idx.runEnd[us]
	if ue == us || ue == n {
		return 0, 0, 0, false
	}
	if seg[ue] == ')' {
		return ue + 1, us, ue, true
	}
	// seg[ue] is whitespace: only a quoted title, then `)`, may follow.
	q := idx.spaceEnd[ue]
	if q == n || seg[q] != '"' {
		return 0, 0, 0, false
	}
	closeQ := idx.nextQuote[q+1]
	if closeQ == n || closeQ+1 == n || seg[closeQ+1] != ')' {
		return 0, 0, 0, false
	}
	return closeQ + 2, us, ue, true
}

// attachmentRefMatch represents a validated pad-attachment reference within a
// non-fenced markdown chunk.
type attachmentRefMatch struct {
	start   int
	end     int
	isImage bool
	label   string
	uuid    string
}

type bracketPair struct {
	open         int
	close        int
	hasInnerLink bool
}

// countPrecedingBackslashes returns the length of the consecutive backslash
// run immediately before byte index idx in s.
func countPrecedingBackslashes(s string, idx int) int {
	n := 0
	for idx-1-n >= 0 && s[idx-1-n] == '\\' {
		n++
	}
	return n
}

// findAttachmentRefMatches returns all valid pad-attachment references in a
// non-fenced markdown chunk:
//
//	![alt](pad-attachment:UUID)
//	[text](pad-attachment:UUID)
//
// Labels may be empty (e.g. `![](pad-attachment:UUID)`), contain backslash
// escapes (`\]`, `\[`, `\\`, etc.), span single newlines, and contain
// arbitrarily nested balanced `[...]` pairs (matching marked 18.2.1's inline
// parser). Captured escapes stay raw in attachmentRefMatch.label and are
// unwound in unescapeMarkdownText by the callers.
//
// The scanner runs in linear time:
//
//  1. Paragraph segments: s is split at blank lines (a newline, optional
//     spaces or tabs, optional `\r`, and another newline) so no label crosses
//     a blank line.
//  2. Bracket pairing: within each segment, a single left-to-right stack pass
//     pairs unescaped `[` and `]` (a backslash escapes the next byte, so any
//     `[` preceded by an odd run of backslashes is treated as literal text).
//     Unmatched brackets pair with nothing.
//  3. Candidate acceptance: openers are walked in ascending order, skipping
//     any opener inside an already-accepted match. A paired `[...]` is
//     accepted when matchAttachmentDest matches at close+1 (constant time per
//     pair, through the segment's destIndex) and no recorded pair
//     strictly inside it (open < o2 && c2 < close) has `(` at c2+1. Rejecting
//     any inner pair followed by `(` mirrors CommonMark's "a link cannot
//     contain a link" rule and deliberately also rejects a nested image such
//     as `[![i](pad-attachment:a)](pad-attachment:b)`, so the inner image is
//     matched while the outer stays literal and extraction never loses the
//     inner attachment ID.
//  4. Opening escapes: an immediately preceding `!` promotes the match to an
//     image starting at `!`, unless that `!` is preceded by an odd run of
//     backslashes (in which case `!` stays literal text and the reference is
//     the link form starting at `[`).
//
// References inside fenced code blocks are skipped by splitCodeFences.
// Inline code spans inside labels are not skipped.
func findAttachmentRefMatches(s string) []attachmentRefMatch {
	var matches []attachmentRefMatch
	segStart := 0
	for i := 0; i < len(s); i++ {
		if s[i] != '\n' {
			continue
		}
		j := i + 1
		for j < len(s) && (s[j] == ' ' || s[j] == '\t') {
			j++
		}
		if j < len(s) && s[j] == '\r' {
			j++
		}
		if j < len(s) && s[j] == '\n' {
			if segStart < i {
				matches = appendSegmentAttachmentRefMatches(matches, s, segStart, i)
			}
			segStart = j + 1
			i = j
			continue
		}
		i = j - 1
	}
	if segStart < len(s) {
		matches = appendSegmentAttachmentRefMatches(matches, s, segStart, len(s))
	}
	return matches
}

func appendSegmentAttachmentRefMatches(matches []attachmentRefMatch, s string, segStart, segEnd int) []attachmentRefMatch {
	seg := s[segStart:segEnd]
	if !strings.Contains(seg, attachmentRefPrefix) {
		return matches
	}

	var pairs []bracketPair
	var stack []int
	for i := 0; i < len(seg); i++ {
		switch seg[i] {
		case '\\':
			i++
		case '[':
			stack = append(stack, len(pairs))
			pairs = append(pairs, bracketPair{open: i, close: -1})
		case ']':
			if len(stack) == 0 {
				continue
			}
			idx := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			pairs[idx].close = i
			if len(stack) > 0 && (pairs[idx].hasInnerLink || (i+1 < len(seg) && seg[i+1] == '(')) {
				pairs[stack[len(stack)-1]].hasInnerLink = true
			}
		}
	}

	acceptedEnd := 0
	var dest *destIndex // built on the first candidate destination
	for _, p := range pairs {
		if p.close < 0 || p.open < acceptedEnd || p.hasInnerLink {
			continue
		}
		destStart := p.close + 1
		if destStart >= len(seg) || seg[destStart] != '(' {
			continue
		}
		if dest == nil {
			dest = newDestIndex(seg)
		}
		end, uuidStart, uuidEnd, ok := matchAttachmentDest(seg, destStart, dest)
		if !ok {
			continue
		}

		isImage := false
		matchStart := p.open
		if p.open > 0 && seg[p.open-1] == '!' && countPrecedingBackslashes(seg, p.open-1)%2 == 0 {
			isImage = true
			matchStart = p.open - 1
		}

		matches = append(matches, attachmentRefMatch{
			start:   segStart + matchStart,
			end:     segStart + end,
			isImage: isImage,
			label:   seg[p.open+1 : p.close],
			uuid:    strings.TrimSpace(seg[uuidStart:uuidEnd]),
		})
		acceptedEnd = end
	}
	return matches
}

// unescapeMarkdownText reverses CommonMark escape sequences in a captured
// label. Marked's tokenizer drops the backslash and emits the literal
// character, so the regex-based Go path needs to mirror that behavior
// before passing the label to the render helpers — otherwise a label
// like `Q1 \] report` would render with the backslash visible.
//
// We only unescape backslash + ASCII punctuation that can appear inside
// a label match: `\\`, `\]`, `\[`, `\(`, `\)`, `\!`. Other escapes
// pass through unchanged — matches CommonMark §6.1 closely enough for
// the labels Pad's editor produces.
func unescapeMarkdownText(s string) string {
	if !strings.ContainsRune(s, '\\') {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			switch s[i+1] {
			case '\\', ']', '[', '(', ')', '!':
				b.WriteByte(s[i+1])
				i++
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// ResolveAttachmentReferences scans `markdown` for `pad-attachment:UUID`
// references in standard markdown image/link syntax and replaces each
// with rendered HTML using the supplied resolver:
//
//   - `![alt](pad-attachment:UUID)` → <img> for image MIMEs, file chip otherwise
//   - `[text](pad-attachment:UUID)` → file chip
//   - resolver returns nil → missing-attachment placeholder span
//
// References inside fenced code blocks (```…```) are left untouched so
// documentation about the reference syntax renders verbatim. References
// inside inline code (single backticks) are NOT skipped — that's a known
// limitation; the editor doesn't generate references inside code spans,
// and stripping them robustly would require a full markdown tokenizer.
//
// The output is mixed markdown + HTML. Downstream callers can pass it
// through a CommonMark-compatible markdown→HTML stage, which renders
// HTML blocks and inline HTML transparently.
func ResolveAttachmentReferences(markdown, workspaceSlug string, resolve AttachmentResolver) string {
	if resolve == nil {
		return markdown
	}
	chunks := splitCodeFences(markdown)
	var b strings.Builder
	b.Grow(len(markdown))
	for _, c := range chunks {
		if c.fenced {
			b.WriteString(c.text)
			continue
		}
		matches := findAttachmentRefMatches(c.text)
		if len(matches) == 0 {
			b.WriteString(c.text)
			continue
		}
		last := 0
		for _, m := range matches {
			b.WriteString(c.text[last:m.start])
			altOrText := unescapeMarkdownText(m.label)
			href := attachmentRefPrefix + m.uuid
			if m.isImage {
				b.WriteString(ResolveAttachmentImage(href, altOrText, workspaceSlug, resolve))
			} else {
				b.WriteString(ResolveAttachmentLink(href, altOrText, workspaceSlug, resolve))
			}
			last = m.end
		}
		b.WriteString(c.text[last:])
	}
	return b.String()
}

// ExtractAttachmentRefs returns the unique attachment UUIDs referenced in
// `markdown` via `pad-attachment:UUID` image/link syntax, in first-seen
// order. References inside fenced code blocks are skipped — same rule as
// ResolveAttachmentReferences, so a docs page that DEMONSTRATES the syntax
// doesn't cause a live attachment to be treated as embedded.
//
// This is the read-side companion the share-link minter uses to decide
// which attachments a public page will actually render, so it can mint a
// signed/anchored ref for exactly those and nothing more (TASK-2637).
func ExtractAttachmentRefs(markdown string) []string {
	var out []string
	seen := make(map[string]struct{})
	for _, c := range splitCodeFences(markdown) {
		if c.fenced {
			continue
		}
		for _, m := range findAttachmentRefMatches(c.text) {
			if m.uuid == "" {
				continue
			}
			if _, ok := seen[m.uuid]; ok {
				continue
			}
			seen[m.uuid] = struct{}{}
			out = append(out, m.uuid)
		}
	}
	return out
}

// codeChunk is a single span of input — either inside a fenced code
// block (fenced=true) or outside one. ResolveAttachmentReferences
// skips substitution inside fenced spans so docs that demonstrate the
// reference syntax render literally.
type codeChunk struct {
	text   string
	fenced bool
}

// splitCodeFences partitions markdown source into alternating fenced /
// non-fenced spans. The fence detector recognizes the CommonMark form:
// at least three backticks or tildes at the start of a line, optional
// info string, terminated by a fence of the same character at column 0
// (or end of input). Indented code blocks are not skipped — they're
// rare in our content and the spec for indented code is already fragile.
func splitCodeFences(s string) []codeChunk {
	var chunks []codeChunk
	lines := strings.SplitAfter(s, "\n")
	var cur strings.Builder
	inFence := false
	var fenceChar byte
	var fenceLen int
	flush := func(fenced bool) {
		if cur.Len() == 0 {
			return
		}
		chunks = append(chunks, codeChunk{text: cur.String(), fenced: fenced})
		cur.Reset()
	}
	for _, line := range lines {
		if !inFence {
			if ch, n, ok := openingFence(line); ok {
				// flush the non-fenced span we were accumulating
				flush(false)
				inFence = true
				fenceChar = ch
				fenceLen = n
				cur.WriteString(line)
				continue
			}
			cur.WriteString(line)
			continue
		}
		// inside a fence
		cur.WriteString(line)
		if isClosingFence(line, fenceChar, fenceLen) {
			flush(true)
			inFence = false
		}
	}
	if inFence {
		flush(true)
	} else {
		flush(false)
	}
	return chunks
}

// openingFence checks if line starts a CommonMark fenced code block.
// Returns the fence character (' ` ' or '~'), the length, and ok.
func openingFence(line string) (byte, int, bool) {
	trimmed := strings.TrimLeft(line, " ")
	// CommonMark allows up to 3 spaces of indent before the fence.
	if len(line)-len(trimmed) > 3 {
		return 0, 0, false
	}
	if len(trimmed) < 3 {
		return 0, 0, false
	}
	ch := trimmed[0]
	if ch != '`' && ch != '~' {
		return 0, 0, false
	}
	n := 0
	for n < len(trimmed) && trimmed[n] == ch {
		n++
	}
	if n < 3 {
		return 0, 0, false
	}
	// For backtick fences, the info string MUST NOT contain a backtick
	// (CommonMark §4.5). We don't bother validating beyond fence length
	// here; isClosingFence enforces the matching rules on the close.
	return ch, n, true
}

// isClosingFence checks if line closes a fenced code block opened with
// `fenceLen` of `fenceChar`. The closing fence must be at least as long
// as the opening fence, and must consist only of the fence character
// (after optional indentation).
func isClosingFence(line string, fenceChar byte, fenceLen int) bool {
	trimmed := strings.TrimLeft(line, " ")
	if len(line)-len(trimmed) > 3 {
		return false
	}
	// Strip the trailing newline if present.
	trimmed = strings.TrimRight(trimmed, "\n")
	trimmed = strings.TrimRight(trimmed, "\r")
	if len(trimmed) < fenceLen {
		return false
	}
	for i := 0; i < len(trimmed); i++ {
		if trimmed[i] != fenceChar {
			// closing fence may be followed only by whitespace
			return strings.TrimSpace(trimmed[i:]) == "" && i >= fenceLen
		}
	}
	return len(trimmed) >= fenceLen
}
