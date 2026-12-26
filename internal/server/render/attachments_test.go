package render

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"
)

func intp(i int) *int { return &i }

func TestIsAttachmentHref(t *testing.T) {
	cases := []struct {
		href string
		want bool
	}{
		{"pad-attachment:abc-123", true},
		{"pad-attachment:", true}, // technically a prefix, ParseAttachmentHref returns ""
		{"pad-attachments:abc", false},
		{"http://example.com", false},
		{"pad-attachment", false},
		{"", false},
	}
	for _, c := range cases {
		if got := IsAttachmentHref(c.href); got != c.want {
			t.Errorf("IsAttachmentHref(%q) = %v, want %v", c.href, got, c.want)
		}
	}
}

func TestParseAttachmentHref(t *testing.T) {
	cases := []struct {
		href string
		want string
	}{
		{"pad-attachment:abc-123", "abc-123"},
		{"pad-attachment: abc-123 ", "abc-123"}, // whitespace trimmed
		{"pad-attachment:", ""},                 // empty UUID
		{"pad-attachment:   ", ""},              // whitespace-only UUID
		{"http://example.com", ""},              // not a pad-attachment href
		{"", ""},
	}
	for _, c := range cases {
		if got := ParseAttachmentHref(c.href); got != c.want {
			t.Errorf("ParseAttachmentHref(%q) = %q, want %q", c.href, got, c.want)
		}
	}
}

func TestAttachmentDownloadURL(t *testing.T) {
	cases := []struct {
		ws, id, variant, want string
	}{
		{"acme", "abc-123", "", "/api/v1/workspaces/acme/attachments/abc-123"},
		{"acme", "abc-123", "thumb-md", "/api/v1/workspaces/acme/attachments/abc-123?variant=thumb-md"},
		{"weird ws", "id with space", "", "/api/v1/workspaces/weird%20ws/attachments/id%20with%20space"},
	}
	for _, c := range cases {
		if got := AttachmentDownloadURL(c.ws, c.id, c.variant); got != c.want {
			t.Errorf("AttachmentDownloadURL(%q,%q,%q) = %q, want %q", c.ws, c.id, c.variant, got, c.want)
		}
	}
}

func TestIsImageMime(t *testing.T) {
	cases := map[string]bool{
		"image/png":       true,
		"image/jpeg":      true,
		"image/webp":      true,
		"IMAGE/PNG":       true, // case-insensitive
		" image/png":      true, // whitespace tolerated
		"application/pdf": false,
		"text/plain":      false,
		"video/mp4":       false,
		"":                false,
		"image":           false,
		"images/png":      false,
	}
	for mime, want := range cases {
		if got := IsImageMime(mime); got != want {
			t.Errorf("IsImageMime(%q) = %v, want %v", mime, got, want)
		}
	}
}

func TestFormatAttachmentSize(t *testing.T) {
	cases := []struct {
		bytes int64
		want  string
	}{
		{-1, ""},
		{0, "0 B"},
		{512, "512 B"},
		{1023, "1023 B"},
		{1024, "1.0 KB"},
		{1536, "1.5 KB"},
		{10 * 1024, "10 KB"},
		{1024 * 1024, "1.0 MB"},
		{int64(5.5 * 1024 * 1024), "5.5 MB"},
		{1024 * 1024 * 1024, "1.0 GB"},
		{1024 * 1024 * 1024 * 1024, "1.0 TB"},
	}
	for _, c := range cases {
		if got := FormatAttachmentSize(c.bytes); got != c.want {
			t.Errorf("FormatAttachmentSize(%d) = %q, want %q", c.bytes, got, c.want)
		}
	}
}

func TestRenderAttachmentImage(t *testing.T) {
	meta := &AttachmentMeta{
		ID:        "abc-123",
		MimeType:  "image/png",
		Filename:  "screenshot.png",
		SizeBytes: 12345,
		Width:     intp(800),
		Height:    intp(600),
	}
	got := RenderAttachmentImage(meta, "Screenshot of dashboard", "acme")
	wantSubstrs := []string{
		`src="/api/v1/workspaces/acme/attachments/abc-123?variant=thumb-md"`,
		`data-attachment-id="abc-123"`,
		`alt="Screenshot of dashboard"`,
		`width="800"`,
		`height="600"`,
	}
	for _, s := range wantSubstrs {
		if !strings.Contains(got, s) {
			t.Errorf("RenderAttachmentImage missing %q in: %s", s, got)
		}
	}
}

func TestRenderAttachmentImage_NoDimensions(t *testing.T) {
	meta := &AttachmentMeta{ID: "abc", MimeType: "image/webp", Filename: "x.webp", SizeBytes: 1}
	got := RenderAttachmentImage(meta, "", "ws")
	if strings.Contains(got, "width=") || strings.Contains(got, "height=") {
		t.Errorf("expected no width/height when dims unknown, got: %s", got)
	}
	// Falls back to filename when alt is empty.
	if !strings.Contains(got, `alt="x.webp"`) {
		t.Errorf("expected alt fallback to filename, got: %s", got)
	}
}

func TestRenderAttachmentImage_EscapesUserInput(t *testing.T) {
	meta := &AttachmentMeta{ID: `<id>`, MimeType: "image/png", Filename: `f.png`, SizeBytes: 1}
	got := RenderAttachmentImage(meta, `"><script>alert(1)</script>`, "ws")
	if strings.Contains(got, "<script>") {
		t.Errorf("alt text not escaped: %s", got)
	}
	if strings.Contains(got, "<id>") {
		t.Errorf("id not escaped: %s", got)
	}
}

func TestRenderAttachmentImage_NilMeta(t *testing.T) {
	if got := RenderAttachmentImage(nil, "x", "ws"); got != "" {
		t.Errorf("nil meta should return empty string, got %q", got)
	}
}

func TestRenderAttachmentChip(t *testing.T) {
	meta := &AttachmentMeta{
		ID:        "abc-123",
		MimeType:  "application/pdf",
		Filename:  "report.pdf",
		SizeBytes: 5 * 1024 * 1024,
	}
	got := RenderAttachmentChip(meta, "", "acme")
	wants := []string{
		`class="file-chip"`,
		`href="/api/v1/workspaces/acme/attachments/abc-123"`,
		`data-attachment-id="abc-123"`,
		`download="report.pdf"`,
		`target="_blank"`,
		`rel="noopener noreferrer"`,
		`report.pdf`,
		`5.0 MB`,
	}
	for _, s := range wants {
		if !strings.Contains(got, s) {
			t.Errorf("chip missing %q in: %s", s, got)
		}
	}
}

func TestRenderAttachmentChip_DisplayTextOverridesFilename(t *testing.T) {
	meta := &AttachmentMeta{ID: "x", MimeType: "application/zip", Filename: "release.zip", SizeBytes: 100}
	got := RenderAttachmentChip(meta, "Latest release", "ws")
	if !strings.Contains(got, "><bdi>Latest release</bdi></span>") {
		t.Errorf("expected display text override, got: %s", got)
	}
	// download attribute always uses canonical filename, not the display text.
	if !strings.Contains(got, `download="release.zip"`) {
		t.Errorf("download attribute should use filename, got: %s", got)
	}
}

func TestRenderAttachmentChip_EscapesUserInput(t *testing.T) {
	meta := &AttachmentMeta{ID: "x", MimeType: "application/pdf", Filename: `<bad>".pdf`, SizeBytes: 1}
	got := RenderAttachmentChip(meta, `<script>alert(1)</script>`, "ws")
	if strings.Contains(got, "<script>") {
		t.Errorf("display text not escaped: %s", got)
	}
	if strings.Contains(got, `download="<bad>`) {
		t.Errorf("filename not escaped in download attr: %s", got)
	}
}

func TestRenderAttachmentMissing(t *testing.T) {
	got := RenderAttachmentMissing("abc-123", "Lost photo")
	wants := []string{
		`class="attachment-missing"`,
		`data-attachment-id="abc-123"`,
		`title="This attachment is missing or has been deleted"`,
		`Lost photo`,
	}
	for _, s := range wants {
		if !strings.Contains(got, s) {
			t.Errorf("missing placeholder lacks %q in: %s", s, got)
		}
	}
}

func TestRenderAttachmentMissing_DefaultText(t *testing.T) {
	got := RenderAttachmentMissing("abc-123", "")
	if !strings.Contains(got, "Missing attachment") {
		t.Errorf("expected default text, got: %s", got)
	}
}

func TestRenderAttachmentMissing_EscapesUuid(t *testing.T) {
	got := RenderAttachmentMissing(`<uuid>`, "")
	if strings.Contains(got, "<uuid>") {
		t.Errorf("uuid not escaped: %s", got)
	}
}

func TestResolveAttachmentImage(t *testing.T) {
	resolver := func(uuid string) *AttachmentMeta {
		switch uuid {
		case "img-1":
			return &AttachmentMeta{ID: "img-1", MimeType: "image/png", Filename: "shot.png", SizeBytes: 100}
		case "pdf-1":
			return &AttachmentMeta{ID: "pdf-1", MimeType: "application/pdf", Filename: "doc.pdf", SizeBytes: 100}
		}
		return nil
	}

	// Image MIME → <img>
	got := ResolveAttachmentImage("pad-attachment:img-1", "Screenshot", "ws", resolver)
	if !strings.HasPrefix(got, "<img ") {
		t.Errorf("expected <img>, got: %s", got)
	}

	// Non-image MIME → file chip (image syntax over a PDF)
	got = ResolveAttachmentImage("pad-attachment:pdf-1", "doc", "ws", resolver)
	if !strings.HasPrefix(got, `<a class="file-chip"`) {
		t.Errorf("expected file chip for non-image MIME, got: %s", got)
	}

	// Missing → placeholder
	got = ResolveAttachmentImage("pad-attachment:missing-1", "alt", "ws", resolver)
	if !strings.Contains(got, "attachment-missing") {
		t.Errorf("expected missing placeholder, got: %s", got)
	}

	// Non-attachment href → empty (caller should have filtered)
	if got := ResolveAttachmentImage("http://example.com/foo.png", "alt", "ws", resolver); got != "" {
		t.Errorf("non-attachment href should return empty, got: %s", got)
	}
}

func TestResolveAttachmentLink_AlwaysChip(t *testing.T) {
	resolver := func(uuid string) *AttachmentMeta {
		return &AttachmentMeta{ID: uuid, MimeType: "image/png", Filename: "x.png", SizeBytes: 100}
	}
	// Link syntax over an image → still chip
	got := ResolveAttachmentLink("pad-attachment:img-1", "Click me", "ws", resolver)
	if !strings.HasPrefix(got, `<a class="file-chip"`) {
		t.Errorf("link form should always render chip, got: %s", got)
	}
}

func TestResolveAttachmentReferences_BasicReplacement(t *testing.T) {
	resolver := func(uuid string) *AttachmentMeta {
		switch uuid {
		case "img-1":
			return &AttachmentMeta{ID: "img-1", MimeType: "image/png", Filename: "shot.png", SizeBytes: 1024}
		case "pdf-1":
			return &AttachmentMeta{ID: "pdf-1", MimeType: "application/pdf", Filename: "doc.pdf", SizeBytes: 4096}
		}
		return nil
	}
	in := `Here is an image: ![alt text](pad-attachment:img-1)

And a PDF: [Download report](pad-attachment:pdf-1)

Missing: ![](pad-attachment:gone-1)`
	out := ResolveAttachmentReferences(in, "acme", resolver)

	// Image rendered
	if !strings.Contains(out, `<img `) || !strings.Contains(out, `data-attachment-id="img-1"`) {
		t.Errorf("image reference not resolved: %s", out)
	}
	// PDF chip rendered
	if !strings.Contains(out, `class="file-chip"`) || !strings.Contains(out, `data-attachment-id="pdf-1"`) {
		t.Errorf("pdf reference not resolved: %s", out)
	}
	// Missing placeholder rendered
	if !strings.Contains(out, "attachment-missing") || !strings.Contains(out, `data-attachment-id="gone-1"`) {
		t.Errorf("missing reference not resolved: %s", out)
	}
}

func TestResolveAttachmentReferences_SkipsFencedCodeBlocks(t *testing.T) {
	resolver := func(uuid string) *AttachmentMeta {
		return &AttachmentMeta{ID: uuid, MimeType: "image/png", Filename: "x.png", SizeBytes: 1}
	}
	in := "Outside: ![real](pad-attachment:abc)\n\n```markdown\n![docs example](pad-attachment:should-stay)\n[link example](pad-attachment:also-stay)\n```\n\nAfter: ![real2](pad-attachment:def)\n"
	out := ResolveAttachmentReferences(in, "ws", resolver)

	// Outside the fence, references are resolved
	if !strings.Contains(out, `data-attachment-id="abc"`) {
		t.Errorf("expected outer reference resolved, got: %s", out)
	}
	if !strings.Contains(out, `data-attachment-id="def"`) {
		t.Errorf("expected post-fence reference resolved, got: %s", out)
	}

	// Inside the fence, the literal markdown text must be preserved
	if !strings.Contains(out, "![docs example](pad-attachment:should-stay)") {
		t.Errorf("fenced image example was substituted, got: %s", out)
	}
	if !strings.Contains(out, "[link example](pad-attachment:also-stay)") {
		t.Errorf("fenced link example was substituted, got: %s", out)
	}
}

func TestResolveAttachmentReferences_TildeFence(t *testing.T) {
	resolver := func(uuid string) *AttachmentMeta { return &AttachmentMeta{ID: uuid} }
	in := "~~~\n![x](pad-attachment:x)\n~~~\n"
	out := ResolveAttachmentReferences(in, "ws", resolver)
	if !strings.Contains(out, "![x](pad-attachment:x)") {
		t.Errorf("tilde fence not respected: %s", out)
	}
}

func TestResolveAttachmentReferences_RoundTripStable(t *testing.T) {
	// Same input + same metadata must produce identical output every call —
	// the share/export pipeline relies on this for cache validation.
	resolver := func(uuid string) *AttachmentMeta {
		return &AttachmentMeta{ID: uuid, MimeType: "image/png", Filename: "x.png", SizeBytes: 100, Width: intp(10), Height: intp(20)}
	}
	in := `# Title

![ok](pad-attachment:abc)`
	a := ResolveAttachmentReferences(in, "ws", resolver)
	b := ResolveAttachmentReferences(in, "ws", resolver)
	if a != b {
		t.Errorf("non-deterministic output:\n  a=%s\n  b=%s", a, b)
	}
}

func TestResolveAttachmentReferences_NilResolver(t *testing.T) {
	in := `![x](pad-attachment:abc)`
	if got := ResolveAttachmentReferences(in, "ws", nil); got != in {
		t.Errorf("nil resolver should pass-through, got: %s", got)
	}
}

func TestResolveAttachmentReferences_NoFalsePositives(t *testing.T) {
	resolver := func(uuid string) *AttachmentMeta {
		return &AttachmentMeta{ID: uuid, MimeType: "image/png", Filename: "x.png", SizeBytes: 1}
	}
	// References to other URL schemes must not be substituted.
	in := `![alt](http://example.com) and [link](https://example.com) and [ref](pad-attachment-not:abc)`
	out := ResolveAttachmentReferences(in, "ws", resolver)
	if out != in {
		t.Errorf("non-attachment refs were modified:\n  in =%s\n  out=%s", in, out)
	}
}

func TestResolveAttachmentReferences_HandlesTitleSuffix(t *testing.T) {
	// Markdown links allow an optional " title" after the URL.
	resolver := func(uuid string) *AttachmentMeta {
		return &AttachmentMeta{ID: uuid, MimeType: "image/png", Filename: "x.png", SizeBytes: 1}
	}
	in := `![alt](pad-attachment:abc "Some title")`
	out := ResolveAttachmentReferences(in, "ws", resolver)
	if !strings.Contains(out, `data-attachment-id="abc"`) {
		t.Errorf("title-suffixed reference not resolved: %s", out)
	}
}

func TestResolveAttachmentReferences_EscapedBrackets(t *testing.T) {
	// Marked's tokenizer accepts `\]` inside link/image labels and emits the
	// literal `]`. The Go regex must do the same to keep server/client
	// rendering byte-aligned for edge-case labels.
	resolver := func(uuid string) *AttachmentMeta {
		switch uuid {
		case "img-1":
			return &AttachmentMeta{ID: "img-1", MimeType: "image/png", Filename: "a.png", SizeBytes: 1}
		case "doc-1":
			return &AttachmentMeta{ID: "doc-1", MimeType: "application/pdf", Filename: "doc.pdf", SizeBytes: 1}
		}
		return nil
	}
	cases := []struct {
		name     string
		in       string
		wantSubs []string
	}{
		{
			name: "escaped close bracket in image alt",
			in:   `![Q1 \] report](pad-attachment:img-1)`,
			wantSubs: []string{
				`data-attachment-id="img-1"`,
				`alt="Q1 ] report"`,
			},
		},
		{
			name: "escaped close bracket in link text",
			in:   `[A \] B](pad-attachment:doc-1)`,
			wantSubs: []string{
				`data-attachment-id="doc-1"`,
				`><bdi>A ] B</bdi></span>`,
			},
		},
		{
			name: "escaped backslash and bracket combo",
			in:   `[a \\ b \[ c \] d](pad-attachment:doc-1)`,
			wantSubs: []string{
				`><bdi>a \ b [ c ] d</bdi></span>`,
			},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := ResolveAttachmentReferences(c.in, "ws", resolver)
			for _, s := range c.wantSubs {
				if !strings.Contains(got, s) {
					t.Errorf("missing %q in: %s", s, got)
				}
			}
		})
	}
}

func TestUnescapeMarkdownText(t *testing.T) {
	cases := map[string]string{
		"":                  "",
		"plain":             "plain",
		`\\`:                `\`,
		`\]`:                `]`,
		`\[`:                `[`,
		`\(`:                `(`,
		`\)`:                `)`,
		`\!`:                `!`,
		`a \] b`:            `a ] b`,
		`a \\ b \[ c \] d`:  `a \ b [ c ] d`,
		`unaffected: \n \t`: `unaffected: \n \t`, // non-punctuation escapes pass through
		`trailing \`:        `trailing \`,        // dangling backslash preserved
		"\\`":               "`",
		`\<`:                `<`,
		`\|`:                `|`,
		`\*a\_b\~\@\{`:      `*a_b~@{`,
	}
	for in, want := range cases {
		if got := unescapeMarkdownText(in); got != want {
			t.Errorf("unescapeMarkdownText(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSplitCodeFences_NestedAndUnclosed(t *testing.T) {
	// An unclosed fence at end-of-input should not crash. Everything after
	// the opener is treated as inside the fence.
	in := "before\n```\nstill inside\n"
	chunks := splitCodeFences(in)
	if len(chunks) != 2 {
		t.Fatalf("expected 2 chunks, got %d: %#v", len(chunks), chunks)
	}
	if chunks[0].fenced || !strings.Contains(chunks[0].text, "before") {
		t.Errorf("first chunk wrong: %#v", chunks[0])
	}
	if !chunks[1].fenced || !strings.Contains(chunks[1].text, "still inside") {
		t.Errorf("second chunk wrong: %#v", chunks[1])
	}
}

func TestExtractAttachmentRefs(t *testing.T) {
	md := "intro ![a](pad-attachment:id-1) then [f](pad-attachment:id-2)\n\n" +
		"a repeat ![again](pad-attachment:id-1)\n\n" +
		"```\n![fenced](pad-attachment:id-FENCED)\n```\n\n" +
		"![tail](pad-attachment:id-3)"
	got := ExtractAttachmentRefs(md)
	want := []string{"id-1", "id-2", "id-3"} // deduped, first-seen order, fenced skipped
	if len(got) != len(want) {
		t.Fatalf("ExtractAttachmentRefs = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("ExtractAttachmentRefs[%d] = %q, want %q (full: %v)", i, got[i], want[i], got)
		}
	}
	for _, id := range got {
		if id == "id-FENCED" {
			t.Error("a fenced-code reference leaked into the extracted refs")
		}
	}
}

func TestExtractAttachmentRefs_None(t *testing.T) {
	if got := ExtractAttachmentRefs("no attachments here"); got != nil {
		t.Errorf("expected nil for content with no refs, got %v", got)
	}
}

func TestResolveAttachmentReferences_LabelBoundaries(t *testing.T) {
	resolver := func(uuid string) *AttachmentMeta {
		switch uuid {
		case "img-1":
			return &AttachmentMeta{ID: "img-1", MimeType: "image/png", Filename: "a.png", SizeBytes: 1}
		case "doc-1":
			return &AttachmentMeta{ID: "doc-1", MimeType: "application/pdf", Filename: "doc.pdf", SizeBytes: 1}
		}
		return nil
	}

	linkChipImg1 := ResolveAttachmentLink("pad-attachment:img-1", "a", "ws", resolver)

	cases := []struct {
		name          string
		in            string
		wantExact     string
		wantPrefix    string
		wantSubs      []string
		wantNotSubs   []string
		wantAttrCount int
	}{
		{
			name:        "stray bracket",
			in:          `a [b [l](pad-attachment:doc-1)`,
			wantPrefix:  `a [b `,
			wantSubs:    []string{`class="file-chip"`, `data-attachment-id="doc-1"`, `<bdi>l</bdi>`},
			wantNotSubs: []string{`<bdi>b [l</bdi>`},
		},
		{
			name:        "two stray brackets on earlier lines",
			in:          "[ x\n[y [l](pad-attachment:doc-1)",
			wantPrefix:  "[ x\n[y ",
			wantSubs:    []string{`class="file-chip"`, `data-attachment-id="doc-1"`, `<bdi>l</bdi>`},
			wantNotSubs: []string{`<bdi> x`, `<bdi>y [l</bdi>`},
		},
		{
			name:        "blank line",
			in:          "[one\n\ntwo](pad-attachment:doc-1)",
			wantExact:   "[one\n\ntwo](pad-attachment:doc-1)",
			wantNotSubs: []string{`class="file-chip"`, `data-attachment-id=`},
		},
		{
			name:        "blank line with spaces",
			in:          "[one\n  \ntwo](pad-attachment:doc-1)",
			wantExact:   "[one\n  \ntwo](pad-attachment:doc-1)",
			wantNotSubs: []string{`class="file-chip"`, `data-attachment-id=`},
		},
		{
			name:     "single newline allowed",
			in:       "[one\ntwo](pad-attachment:doc-1)",
			wantSubs: []string{`class="file-chip"`, `data-attachment-id="doc-1"`, "<bdi>one\ntwo</bdi>"},
		},
		{
			name:        "escaped open bracket",
			in:          `\[l](pad-attachment:doc-1)`,
			wantExact:   `\[l](pad-attachment:doc-1)`,
			wantNotSubs: []string{`class="file-chip"`, `data-attachment-id=`},
		},
		{
			name:       "escaped backslash then real bracket",
			in:         `\\[l](pad-attachment:doc-1)`,
			wantPrefix: `\\`,
			wantSubs:   []string{`class="file-chip"`, `data-attachment-id="doc-1"`, `<bdi>l</bdi>`},
		},
		{
			name:        "three backslashes",
			in:          `\\\[l](pad-attachment:doc-1)`,
			wantExact:   `\\\[l](pad-attachment:doc-1)`,
			wantNotSubs: []string{`class="file-chip"`, `data-attachment-id=`},
		},
		{
			name:        "escaped bang",
			in:          `\![a](pad-attachment:img-1)`,
			wantExact:   `\!` + linkChipImg1,
			wantPrefix:  `\!`,
			wantSubs:    []string{`class="file-chip"`, `data-attachment-id="img-1"`, `<bdi>a</bdi>`},
			wantNotSubs: []string{`<img`},
		},
		{
			name:        "escaped backslash then real bang",
			in:          `\\![a](pad-attachment:img-1)`,
			wantPrefix:  `\\<img `,
			wantSubs:    []string{`<img `, `data-attachment-id="img-1"`, `alt="a"`},
			wantNotSubs: []string{`class="file-chip"`},
		},
		{
			name:        "empty image alt still works",
			in:          `![](pad-attachment:img-1)`,
			wantSubs:    []string{`<img `, `data-attachment-id="img-1"`},
			wantNotSubs: []string{`class="file-chip"`},
		},
		{
			name:          "adjacent references",
			in:            `[a](pad-attachment:doc-1)[b](pad-attachment:img-1)`,
			wantSubs:      []string{`data-attachment-id="doc-1"`, `data-attachment-id="img-1"`, `<bdi>a</bdi>`, `<bdi>b</bdi>`},
			wantNotSubs:   []string{`<img`},
			wantAttrCount: 2,
		},
		{
			name:          "two references separated by one character",
			in:            `[a](pad-attachment:doc-1)x[b](pad-attachment:img-1)`,
			wantSubs:      []string{`</a>x<a class="file-chip"`, `data-attachment-id="doc-1"`, `data-attachment-id="img-1"`},
			wantNotSubs:   []string{`<img`},
			wantAttrCount: 2,
		},
		{
			name:       "reference at start of text",
			in:         `[a](pad-attachment:doc-1)`,
			wantPrefix: `<a class="file-chip"`,
			wantSubs:   []string{`data-attachment-id="doc-1"`, `<bdi>a</bdi>`},
		},
		{
			name:       "reference after one character",
			in:         `x[a](pad-attachment:doc-1)`,
			wantPrefix: `x<a class="file-chip"`,
			wantSubs:   []string{`data-attachment-id="doc-1"`, `<bdi>a</bdi>`},
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := ResolveAttachmentReferences(c.in, "ws", resolver)
			if c.wantExact != "" && got != c.wantExact {
				t.Errorf("got %q, want %q", got, c.wantExact)
			}
			if c.wantPrefix != "" && !strings.HasPrefix(got, c.wantPrefix) {
				t.Errorf("expected prefix %q in: %q", c.wantPrefix, got)
			}
			for _, s := range c.wantSubs {
				if !strings.Contains(got, s) {
					t.Errorf("missing %q in: %q", s, got)
				}
			}
			for _, s := range c.wantNotSubs {
				if strings.Contains(got, s) {
					t.Errorf("unexpected %q in: %q", s, got)
				}
			}
			if c.wantAttrCount > 0 {
				if n := strings.Count(got, `data-attachment-id=`); n != c.wantAttrCount {
					t.Errorf("data-attachment-id= count = %d, want %d in: %q", n, c.wantAttrCount, got)
				}
			}
		})
	}
}

func TestExtractAttachmentRefs_LabelBoundaries(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want []string
	}{
		{
			name: "stray bracket",
			in:   `a [b [l](pad-attachment:doc-1)`,
			want: []string{"doc-1"},
		},
		{
			name: "blank line",
			in:   "[one\n\ntwo](pad-attachment:doc-1)",
			want: nil,
		},
		{
			name: "escaped open bracket",
			in:   `\[l](pad-attachment:doc-1)`,
			want: nil,
		},
		{
			name: "escaped backslash then real bracket",
			in:   `\\[l](pad-attachment:doc-1)`,
			want: []string{"doc-1"},
		},
		{
			name: "three backslashes",
			in:   `\\\[l](pad-attachment:doc-1)`,
			want: nil,
		},
		{
			name: "escaped bang",
			in:   `\![a](pad-attachment:img-1)`,
			want: []string{"img-1"},
		},
		{
			name: "adjacent references",
			in:   `[a](pad-attachment:doc-1)[b](pad-attachment:img-1)`,
			want: []string{"doc-1", "img-1"},
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := ExtractAttachmentRefs(c.in)
			if len(got) != len(c.want) {
				t.Fatalf("ExtractAttachmentRefs(%q) = %v, want %v", c.in, got, c.want)
			}
			for i := range c.want {
				if got[i] != c.want[i] {
					t.Errorf("ExtractAttachmentRefs(%q)[%d] = %q, want %q (full: %v)", c.in, i, got[i], c.want[i], got)
				}
			}
		})
	}
}

// attachmentParityFixture is shared with web/src/lib/markdown/fileChipParity.test.ts:
// the Go and TS renderers must emit byte-identical chips, images and missing
// placeholders (TASK-4195).
//
// Scope of the URL half (TASK-4195): Go builds download URLs with
// url.PathEscape and TS with encodeURIComponent, which differ on !'()* and
// $&+=:@. The fixture pins parity only for UUID attachment ids (store newID)
// and workspace slugs minted since BUG-3769 ([a-z0-9-], where both encoders are
// the identity). A preserved legacy slug may hold those characters and encode
// differently on each side, but both forms decode to the same route.
type attachmentParityMeta struct {
	ID        string `json:"id"`
	MimeType  string `json:"mime_type"`
	Filename  string `json:"filename"`
	SizeBytes int64  `json:"size_bytes"`
	Width     *int   `json:"width"`
	Height    *int   `json:"height"`
}

func (m attachmentParityMeta) toMeta() *AttachmentMeta {
	return &AttachmentMeta{ID: m.ID, MimeType: m.MimeType, Filename: m.Filename, SizeBytes: m.SizeBytes, Width: m.Width, Height: m.Height}
}

type attachmentParityFixture struct {
	Chips []struct {
		Name        string               `json:"name"`
		Workspace   string               `json:"workspace"`
		Meta        attachmentParityMeta `json:"meta"`
		DisplayText string               `json:"display_text"`
		HTML        string               `json:"html"`
	} `json:"chips"`
	Images []struct {
		Name      string               `json:"name"`
		Workspace string               `json:"workspace"`
		Meta      attachmentParityMeta `json:"meta"`
		Alt       string               `json:"alt"`
		HTML      string               `json:"html"`
	} `json:"images"`
	Missing []struct {
		Name string `json:"name"`
		UUID string `json:"uuid"`
		Alt  string `json:"alt"`
		HTML string `json:"html"`
	} `json:"missing"`
}

func TestRenderAttachment_ParityWithTypeScript(t *testing.T) {
	raw, err := os.ReadFile("../../../web/src/lib/markdown/testdata/file-chip-parity.json")
	if err != nil {
		t.Fatal(err)
	}
	var fx attachmentParityFixture
	if err := json.Unmarshal(raw, &fx); err != nil {
		t.Fatal(err)
	}
	if len(fx.Chips) == 0 || len(fx.Images) == 0 || len(fx.Missing) == 0 {
		t.Fatalf("fixture has an empty case array: chips=%d images=%d missing=%d", len(fx.Chips), len(fx.Images), len(fx.Missing))
	}
	for _, c := range fx.Chips {
		if got := RenderAttachmentChip(c.Meta.toMeta(), c.DisplayText, c.Workspace); got != c.HTML {
			t.Errorf("chip %s:\n got  %s\n want %s", c.Name, got, c.HTML)
		}
	}
	for _, c := range fx.Images {
		if got := RenderAttachmentImage(c.Meta.toMeta(), c.Alt, c.Workspace); got != c.HTML {
			t.Errorf("image %s:\n got  %s\n want %s", c.Name, got, c.HTML)
		}
	}
	for _, c := range fx.Missing {
		if got := RenderAttachmentMissing(c.UUID, c.Alt); got != c.HTML {
			t.Errorf("missing %s:\n got  %s\n want %s", c.Name, got, c.HTML)
		}
	}
}

func TestAttachmentRefs_BalancedBrackets(t *testing.T) {
	pdfResolver := func(uuid string) *AttachmentMeta {
		return &AttachmentMeta{ID: uuid, MimeType: "application/pdf", Filename: uuid + ".pdf", SizeBytes: 1}
	}
	imgResolver := func(uuid string) *AttachmentMeta {
		return &AttachmentMeta{ID: uuid, MimeType: "image/png", Filename: uuid + ".png", SizeBytes: 1}
	}

	chip := func(resolver AttachmentResolver, uuid, label string) string {
		return ResolveAttachmentLink("pad-attachment:"+uuid, label, "ws", resolver)
	}
	img := func(resolver AttachmentResolver, uuid, alt string) string {
		return ResolveAttachmentImage("pad-attachment:"+uuid, alt, "ws", resolver)
	}

	cases := []struct {
		name         string
		in           string
		useImgMeta   bool
		wantResolved string
		wantRefs     []string
	}{
		{
			name:         "single inner bracket pair",
			in:           `[a [b] c](pad-attachment:x)`,
			wantResolved: chip(pdfResolver, "x", "a [b] c"),
			wantRefs:     []string{"x"},
		},
		{
			name:         "inner bracket pair at end",
			in:           `[outer [inner]](pad-attachment:x)`,
			wantResolved: chip(pdfResolver, "x", "outer [inner]"),
			wantRefs:     []string{"x"},
		},
		{
			name:         "deep nesting",
			in:           `[a [b [c] d] e](pad-attachment:x)`,
			wantResolved: chip(pdfResolver, "x", "a [b [c] d] e"),
			wantRefs:     []string{"x"},
		},
		{
			name:         "multiple sibling inner pairs",
			in:           `[a [b] [c] d](pad-attachment:x)`,
			wantResolved: chip(pdfResolver, "x", "a [b] [c] d"),
			wantRefs:     []string{"x"},
		},
		{
			name:         "empty inner brackets",
			in:           `[a [] c](pad-attachment:x)`,
			wantResolved: chip(pdfResolver, "x", "a [] c"),
			wantRefs:     []string{"x"},
		},
		{
			name:         "image with inner brackets",
			in:           `![a [b] c](pad-attachment:x)`,
			useImgMeta:   true,
			wantResolved: img(imgResolver, "x", "a [b] c"),
			wantRefs:     []string{"x"},
		},
		{
			name:         "stray leading open bracket",
			in:           `[stray [a](pad-attachment:x)`,
			wantResolved: `[stray ` + chip(pdfResolver, "x", "a"),
			wantRefs:     []string{"x"},
		},
		{
			name:         "inner pair plus escaped close bracket",
			in:           `[a [b] c\]](pad-attachment:x)`,
			wantResolved: chip(pdfResolver, "x", "a [b] c]"),
			wantRefs:     []string{"x"},
		},
		{
			name:         "escaped open bracket inside label",
			in:           `[a \[b c](pad-attachment:x)`,
			wantResolved: chip(pdfResolver, "x", "a [b c"),
			wantRefs:     []string{"x"},
		},
		{
			name:         "inner external link rejects outer attachment link",
			in:           `[a [b](https://y) c](pad-attachment:x)`,
			wantResolved: `[a [b](https://y) c](pad-attachment:x)`,
			wantRefs:     nil,
		},
		{
			name:         "deeply nested inner link rejects outer attachment link",
			in:           `[a [b [c](https://y) d] e](pad-attachment:x)`,
			wantResolved: `[a [b [c](https://y) d] e](pad-attachment:x)`,
			wantRefs:     nil,
		},
		{
			name:         "nested image keeps inner image and leaves outer literal",
			in:           `[![i](pad-attachment:a)](pad-attachment:b)`,
			useImgMeta:   true,
			wantResolved: `[` + img(imgResolver, "a", "i") + `](pad-attachment:b)`,
			wantRefs:     []string{"a"},
		},
		{
			name:         "blank line inside inner pair does not match",
			in:           "[a [b\n\nc] d](pad-attachment:x)",
			wantResolved: "[a [b\n\nc] d](pad-attachment:x)",
			wantRefs:     nil,
		},
		{
			name:         "crlf blank line inside inner pair does not match",
			in:           "[a [b\r\n\r\nc] d](pad-attachment:x)",
			wantResolved: "[a [b\r\n\r\nc] d](pad-attachment:x)",
			wantRefs:     nil,
		},
		{
			name:         "single newline inside nested label matches",
			in:           "[a [b\nc] d](pad-attachment:x)",
			wantResolved: chip(pdfResolver, "x", "a [b\nc] d"),
			wantRefs:     []string{"x"},
		},
		{
			name:         "escaped outer opener produces no match",
			in:           `\[a [b] c](pad-attachment:x)`,
			wantResolved: `\[a [b] c](pad-attachment:x)`,
			wantRefs:     nil,
		},
		{
			name:         "escaped bang renders link chip not image",
			in:           `\![a [b] c](pad-attachment:x)`,
			useImgMeta:   true,
			wantResolved: `\!` + chip(imgResolver, "x", "a [b] c"),
			wantRefs:     []string{"x"},
		},
		{
			name:         "unbalanced outer open matches inner pair only",
			in:           `[a [b c](pad-attachment:x)`,
			wantResolved: `[a ` + chip(pdfResolver, "x", "b c"),
			wantRefs:     []string{"x"},
		},
		{
			name:         "adjacent balanced bracket references",
			in:           `[a [b]](pad-attachment:x)[c [d]](pad-attachment:y)`,
			wantResolved: chip(pdfResolver, "x", "a [b]") + chip(pdfResolver, "y", "c [d]"),
			wantRefs:     []string{"x", "y"},
		},
		{
			name:         "balanced brackets with title suffix",
			in:           `[a [b] c](pad-attachment:x "Title")`,
			wantResolved: chip(pdfResolver, "x", "a [b] c"),
			wantRefs:     []string{"x"},
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			resolver := pdfResolver
			if c.useImgMeta {
				resolver = imgResolver
			}
			gotResolved := ResolveAttachmentReferences(c.in, "ws", resolver)
			if gotResolved != c.wantResolved {
				t.Errorf("ResolveAttachmentReferences(%q)\n got:  %q\n want: %q", c.in, gotResolved, c.wantResolved)
			}
			gotRefs := ExtractAttachmentRefs(c.in)
			if len(gotRefs) != len(c.wantRefs) {
				t.Fatalf("ExtractAttachmentRefs(%q) = %v, want %v", c.in, gotRefs, c.wantRefs)
			}
			for i := range c.wantRefs {
				if gotRefs[i] != c.wantRefs[i] {
					t.Errorf("ExtractAttachmentRefs(%q)[%d] = %q, want %q (full: %v)", c.in, i, gotRefs[i], c.wantRefs[i], gotRefs)
				}
			}
		})
	}
}

func TestAttachmentRefs_BalancedBrackets_PerformanceGuard(t *testing.T) {
	prefix := strings.Repeat("[", 200000)
	in := prefix + `[a](pad-attachment:x)`
	gotRefs := ExtractAttachmentRefs(in)
	if len(gotRefs) != 1 || gotRefs[0] != "x" {
		t.Fatalf("ExtractAttachmentRefs = %v, want [x]", gotRefs)
	}
	pdfResolver := func(uuid string) *AttachmentMeta {
		return &AttachmentMeta{ID: uuid, MimeType: "application/pdf", Filename: uuid + ".pdf", SizeBytes: 1}
	}
	wantResolved := prefix + ResolveAttachmentLink("pad-attachment:x", "a", "ws", pdfResolver)
	if got := ResolveAttachmentReferences(in, "ws", pdfResolver); got != wantResolved {
		t.Errorf("ResolveAttachmentReferences did not match expected output (len got=%d, want=%d)", len(got), len(wantResolved))
	}
}

// Many bracket pairs whose destinations share one unbroken UUID run: a matcher
// that rescans the run per pair is quadratic (minutes at this size), a linear
// one takes milliseconds. The bound fires long before a quadratic run ends.
func TestAttachmentRefs_SharedDestinationRunIsLinear(t *testing.T) {
	in := strings.Repeat("[](pad-attachment:x", 20000) // ~380 KB
	done := make(chan []string, 1)
	go func() { done <- ExtractAttachmentRefs(in) }()
	select {
	case got := <-done:
		if len(got) != 0 {
			t.Fatalf("ExtractAttachmentRefs = %d refs, want none (no destination is closed)", len(got))
		}
	case <-time.After(10 * time.Second):
		t.Fatal("ExtractAttachmentRefs did not finish within 10s on shared destination runs (quadratic scan)")
	}

	// The same shape closed once at the end: the destination grammar lets the
	// FIRST pair's UUID run to that `)` (a UUID excludes only whitespace and
	// `)`), so exactly one reference matches and covers the whole input.
	closed := in + ")"
	wantUUID := strings.TrimSuffix(strings.TrimPrefix(closed, "[](pad-attachment:"), ")")
	done2 := make(chan []string, 1)
	go func() { done2 <- ExtractAttachmentRefs(closed) }()
	select {
	case got := <-done2:
		if len(got) != 1 || got[0] != wantUUID {
			t.Fatalf("ExtractAttachmentRefs = %d refs, want one whose UUID is the rest of the input", len(got))
		}
	case <-time.After(10 * time.Second):
		t.Fatal("ExtractAttachmentRefs did not finish within 10s on a closed shared run")
	}
}

// The destination matcher must accept exactly what the destination grammar
// `^\(pad-attachment:([^\s)]+)(?:\s+"[^"]*")?\)` accepts, with the same end
// and UUID span.
func TestMatchAttachmentDest_AgreesWithGrammar(t *testing.T) {
	grammar := regexp.MustCompile(`^\(pad-attachment:([^\s)]+)(?:\s+"[^"]*")?\)`)
	inputs := []string{
		`(pad-attachment:x)`,
		`(pad-attachment:x) tail`,
		`(pad-attachment:)`,
		`(pad-attachment:x )`,
		`(pad-attachment:x "t")`,
		`(pad-attachment:x  	"t")`,
		"(pad-attachment:x\n\"t\")",
		"(pad-attachment:x\r\n\"t\")",
		"(pad-attachment:x\f\"t\")",
		"(pad-attachment:x\v\"t\")",
		`(pad-attachment:x "")`,
		`(pad-attachment:x "t" )`,
		`(pad-attachment:x "t`,
		`(pad-attachment:x "t"`,
		`(pad-attachment:x "a)b")`,
		`(pad-attachment:x "a"b")`,
		`(pad-attachment:x t)`,
		`(pad-attachment:x`,
		`(pad-attachment:x `,
		`(pad-attachment:a"b)`,
		`(pad-attachment:a[b](c)`,
		`(pad-attachment:x "t")"u")`,
		`(pad-attachment`,
		`(pad-attachmentx)`,
		`pad-attachment:x)`,
		``,
	}
	// Deterministic generated inputs over the characters that matter.
	alphabet := []byte{'x', ' ', '\t', '\n', '"', ')', '(', 'a', '\v'}
	state := uint32(1)
	for n := 0; n < 3000; n++ {
		var b strings.Builder
		b.WriteString("(pad-attachment:")
		size := n % 9
		for i := 0; i < size; i++ {
			state = state*1664525 + 1013904223
			b.WriteByte(alphabet[(state>>16)%uint32(len(alphabet))])
		}
		inputs = append(inputs, b.String())
	}
	for _, in := range inputs {
		loc := grammar.FindStringSubmatchIndex(in)
		idx := newDestIndex(in)
		end, us, ue, ok := matchAttachmentDest(in, 0, idx)
		if (loc != nil) != ok {
			t.Fatalf("%q: grammar match=%v, matcher ok=%v", in, loc != nil, ok)
		}
		if !ok {
			continue
		}
		if end != loc[1] || us != loc[2] || ue != loc[3] {
			t.Fatalf("%q: grammar end=%d uuid=[%d,%d], matcher end=%d uuid=[%d,%d]", in, loc[1], loc[2], loc[3], end, us, ue)
		}
	}

	// Several destinations per string share runs, whitespace and quotes, so
	// the index's forward-only pointers are exercised across occurrences.
	tokens := []string{"(pad-attachment:", "x", " ", "\t", "\"", ")", "\n", "a", "["}
	for n := 0; n < 5000; n++ {
		var b strings.Builder
		size := 4 + n%14
		for i := 0; i < size; i++ {
			state = state*1664525 + 1013904223
			b.WriteString(tokens[(state>>16)%uint32(len(tokens))])
		}
		in := b.String()
		idx := newDestIndex(in)
		for at := 0; at < len(in); at++ {
			loc := grammar.FindStringSubmatchIndex(in[at:])
			end, us, ue, ok := matchAttachmentDest(in, at, idx)
			if (loc != nil) != ok {
				t.Fatalf("%q at %d: grammar match=%v, matcher ok=%v", in, at, loc != nil, ok)
			}
			if ok && (end != at+loc[1] || us != at+loc[2] || ue != at+loc[3]) {
				t.Fatalf("%q at %d: grammar end=%d uuid=[%d,%d], matcher end=%d uuid=[%d,%d]",
					in, at, at+loc[1], at+loc[2], at+loc[3], end, us, ue)
			}
		}
	}
}

// TestAttachmentAltLabels reads the list the web tests read (web/src/lib/markdown/attachmentLabel.svelte.test.ts),
// where the editor's serializer must produce exactly these labels.
func TestAttachmentAltLabels(t *testing.T) {
	raw, err := os.ReadFile("testdata/attachment_alts.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct{ Name, Alt, Label, Cell string }
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) < 30 {
		t.Fatalf("only %d cases: the shared list looks truncated", len(cases))
	}
	const uuid = "0b1f3c9e-1d2a-4e5f-8a9b-0c1d2e3f4a5b"
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			for where, body := range map[string]struct{ label, format string }{
				"text": {c.Label, "Before ![%s](pad-attachment:%s) after"},
				"cell": {c.Cell, "| a | b |\n| --- | --- |\n| ![%s](pad-attachment:%s) | t |"},
			} {
				md := fmt.Sprintf(body.format, body.label, uuid)
				if got := ExtractAttachmentRefs(md); len(got) != 1 || got[0] != uuid {
					t.Errorf("%s: ExtractAttachmentRefs(%q) = %q, want only %q", where, md, got, uuid)
				}
				matches := findAttachmentRefMatches(md)
				if len(matches) != 1 || !matches[0].isImage || matches[0].label != body.label {
					t.Errorf("%s: findAttachmentRefMatches(%q) = %+v, want one image labeled %q", where, md, matches, body.label)
				}
				if got := unescapeMarkdownText(body.label); got != c.Alt {
					t.Errorf("%s: unescapeMarkdownText(%q) = %q, want %q", where, body.label, got, c.Alt)
				}
			}
		})
	}
}
