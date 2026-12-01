package server

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/attachments"
	"github.com/PerpetualSoftware/pad/internal/models"
)

// BUG-4939: a successful attachment GET/HEAD is cacheable but must be
// revalidated on every use (private, no-cache), and carries a strong ETag
// from the SERVED row's content hash so the revalidation is a cheap 304.
// The old private, max-age=3600 let a browser keep showing a deleted (or
// newly forbidden) attachment for up to an hour, hard reload included.

func attachmentGet(srv *Server, method, urlPath, ifNoneMatch string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, urlPath, nil)
	req.RemoteAddr = "127.0.0.1:1234"
	if ifNoneMatch != "" {
		req.Header.Set("If-None-Match", ifNoneMatch)
	}
	rr := httptest.NewRecorder()
	srv.ServeHTTP(rr, req)
	return rr
}

func servedRowETag(t *testing.T, srv *Server, id string) string {
	t.Helper()
	att, err := srv.store.GetAttachment(id)
	if err != nil || att == nil {
		t.Fatalf("GetAttachment(%s): %v", id, err)
	}
	if att.ContentHash == "" {
		t.Fatalf("fixture row %s has no content hash", id)
	}
	return `"` + att.ContentHash + `"`
}

func assertNotModified(t *testing.T, rr *httptest.ResponseRecorder, wantETag, label string) {
	t.Helper()
	if rr.Code != http.StatusNotModified {
		t.Fatalf("%s: status = %d, want 304; body = %q", label, rr.Code, rr.Body.String())
	}
	if rr.Body.Len() != 0 {
		t.Errorf("%s: 304 carried a %d-byte body", label, rr.Body.Len())
	}
	if got := rr.Header().Get("ETag"); got != wantETag {
		t.Errorf("%s: 304 ETag = %q, want %q", label, got, wantETag)
	}
	if got := rr.Header().Get("Cache-Control"); got != "private, no-cache" {
		t.Errorf("%s: 304 Cache-Control = %q, want private, no-cache", label, got)
	}
}

func TestAttachmentCache_GETETagAndNotModified(t *testing.T) {
	t.Parallel()
	srv, slug := testServerWithAttachments(t)
	body := realPNG()
	id, _, urlPath := uploadHelper(t, srv, slug, "screen.png", body)
	want := servedRowETag(t, srv, id)

	rr := attachmentGet(srv, http.MethodGet, urlPath, "")
	if rr.Code != http.StatusOK {
		t.Fatalf("GET status = %d, want 200", rr.Code)
	}
	if got := rr.Header().Get("ETag"); got != want {
		t.Fatalf("GET ETag = %q, want %q (the served row's quoted content hash)", got, want)
	}
	if got := rr.Header().Get("Cache-Control"); got != "private, no-cache" {
		t.Errorf("GET Cache-Control = %q, want private, no-cache", got)
	}
	if !equalBytes(rr.Body.Bytes(), body) {
		t.Errorf("GET body mismatch")
	}

	assertNotModified(t, attachmentGet(srv, http.MethodGet, urlPath, want), want, "GET If-None-Match")

	// A different validator is a miss: full 200.
	rr = attachmentGet(srv, http.MethodGet, urlPath, `"not-the-hash"`)
	if rr.Code != http.StatusOK || !equalBytes(rr.Body.Bytes(), body) {
		t.Errorf("GET with a stale validator: status = %d, body %d bytes; want 200 with the blob", rr.Code, rr.Body.Len())
	}
}

func TestAttachmentCache_HEADETagAndNotModified(t *testing.T) {
	t.Parallel()
	srv, slug := testServerWithAttachments(t)
	id, _, urlPath := uploadHelper(t, srv, slug, "screen.png", realPNG())
	want := servedRowETag(t, srv, id)

	rr := attachmentGet(srv, http.MethodHead, urlPath, "")
	if rr.Code != http.StatusOK {
		t.Fatalf("HEAD status = %d, want 200", rr.Code)
	}
	if got := rr.Header().Get("ETag"); got != want {
		t.Fatalf("HEAD ETag = %q, want %q", got, want)
	}
	assertNotModified(t, attachmentGet(srv, http.MethodHead, urlPath, want), want, "HEAD If-None-Match")
}

// The ETag names the bytes actually served: the variant row's hash when the
// variant exists, the original's when the request fell back to it.
func TestAttachmentCache_VariantETagIsServedRow(t *testing.T) {
	t.Parallel()
	srv, slug := testServerWithAttachments(t)
	id, _, urlPath := uploadHelper(t, srv, slug, "with-thumb.png", realPNG())
	originalETag := servedRowETag(t, srv, id)

	// Absent variant → original served → original's hash.
	rr := attachmentGet(srv, http.MethodGet, urlPath+"?variant=thumb-md", "")
	if rr.Code != http.StatusOK {
		t.Fatalf("fallback status = %d", rr.Code)
	}
	if got := rr.Header().Get("X-Pad-Attachment-Variant"); got != models.AttachmentVariantOriginal {
		t.Fatalf("fixture: expected the fallback to serve the original, got variant %q", got)
	}
	if got := rr.Header().Get("ETag"); got != originalETag {
		t.Errorf("fallback ETag = %q, want the original's %q", got, originalETag)
	}

	// Now give it a thumb-md row with a distinct hash (same blob, so the
	// FS store can serve it).
	att, _ := srv.store.GetAttachment(id)
	parentID := att.ID
	variant := models.AttachmentVariantThumbMd
	variantHash := strings.Repeat("ab", 32)
	derived := &models.Attachment{
		WorkspaceID: att.WorkspaceID,
		UploadedBy:  "system",
		StorageKey:  att.StorageKey,
		ContentHash: variantHash,
		MimeType:    att.MimeType,
		SizeBytes:   att.SizeBytes,
		Filename:    "thumb-md.png",
		ParentID:    &parentID,
		Variant:     &variant,
	}
	if err := srv.store.CreateAttachment(derived); err != nil {
		t.Fatal(err)
	}
	rr = attachmentGet(srv, http.MethodGet, urlPath+"?variant=thumb-md", "")
	if rr.Code != http.StatusOK {
		t.Fatalf("variant status = %d", rr.Code)
	}
	if got, want := rr.Header().Get("ETag"), `"`+variantHash+`"`; got != want {
		t.Errorf("variant ETag = %q, want the VARIANT row's %q", got, want)
	}
	// The cached original's validator no longer matches once the thumb exists.
	rr = attachmentGet(srv, http.MethodGet, urlPath+"?variant=thumb-md", originalETag)
	if rr.Code != http.StatusOK {
		t.Errorf("variant with the original's validator: status = %d, want 200 (the bytes changed)", rr.Code)
	}
}

// No content hash on the served row → no ETag, rather than an invented one.
func TestAttachmentCache_EmptyHashSendsNoETag(t *testing.T) {
	t.Parallel()
	srv, slug := testServerWithAttachments(t)
	id, _, urlPath := uploadHelper(t, srv, slug, "nohash.png", realPNG())
	if _, err := srv.store.DB().Exec(`UPDATE attachments SET content_hash = '' WHERE id = ?`, id); err != nil {
		t.Fatal(err)
	}
	rr := attachmentGet(srv, http.MethodGet, urlPath, "")
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d", rr.Code)
	}
	if got := rr.Header().Get("ETag"); got != "" {
		t.Errorf("ETag = %q, want none for a row with no content hash", got)
	}
	if got := rr.Header().Get("Cache-Control"); got != "private, no-cache" {
		t.Errorf("Cache-Control = %q, want private, no-cache", got)
	}
}

// A revalidation after the delete reaches the server and gets the denial,
// never a 304 that would let the browser keep showing the deleted image.
func TestAttachmentCache_DeletedRevalidationIsDenied(t *testing.T) {
	t.Parallel()
	srv, slug := testServerWithAttachments(t)
	id, _, urlPath := uploadHelper(t, srv, slug, "doomed.png", realPNG())
	etag := servedRowETag(t, srv, id)

	if rr := doRequest(srv, "DELETE", "/api/v1/workspaces/"+slug+"/attachments/"+id, nil); rr.Code != http.StatusNoContent {
		t.Fatalf("delete: status = %d body = %s", rr.Code, rr.Body.String())
	}
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		rr := attachmentGet(srv, method, urlPath, etag)
		if rr.Code != http.StatusNotFound {
			t.Errorf("%s after delete with old If-None-Match: status = %d, want 404", method, rr.Code)
		}
		if got := rr.Header().Get("Cache-Control"); got != "private, no-store" {
			t.Errorf("%s after delete: Cache-Control = %q, want private, no-store", method, got)
		}
		if got := rr.Header().Get("ETag"); got != "" {
			t.Errorf("%s after delete: ETag = %q, want none on a denial", method, got)
		}
	}
}

// nonSeekingStore wraps the FS store so Get returns a plain ReadCloser,
// forcing handleGetAttachment onto its streaming (non-ServeContent) path.
type nonSeekingStore struct {
	*attachments.FSStore
}

type readCloserOnly struct {
	io.Reader
	io.Closer
}

func (s nonSeekingStore) Get(ctx context.Context, key string) (io.ReadCloser, error) {
	rc, err := s.FSStore.Get(ctx, key)
	if err != nil {
		return nil, err
	}
	return readCloserOnly{Reader: rc, Closer: rc}, nil
}

func testServerWithStreamingAttachments(t *testing.T) (*Server, string) {
	t.Helper()
	srv := testServer(t)
	fs, err := attachments.NewFSStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewFSStore: %v", err)
	}
	reg := attachments.NewRegistry()
	reg.Register(attachments.FSPrefix, nonSeekingStore{fs})
	srv.SetAttachments(reg, 0)
	wireTestImageProcessor(srv)
	return srv, createWSForTest(t, srv)
}

func TestAttachmentCache_StreamingPathHonoursIfNoneMatch(t *testing.T) {
	t.Parallel()
	srv, slug := testServerWithStreamingAttachments(t)
	body := realPNG()
	id, _, urlPath := uploadHelper(t, srv, slug, "stream.png", body)
	want := servedRowETag(t, srv, id)

	rr := attachmentGet(srv, http.MethodGet, urlPath, "")
	if rr.Code != http.StatusOK {
		t.Fatalf("GET status = %d", rr.Code)
	}
	if got := rr.Header().Get("Accept-Ranges"); got != "" {
		t.Fatalf("fixture: Accept-Ranges = %q — the request took the ServeContent path, not the stream", got)
	}
	if got := rr.Header().Get("ETag"); got != want {
		t.Fatalf("stream GET ETag = %q, want %q", got, want)
	}
	if !equalBytes(rr.Body.Bytes(), body) {
		t.Errorf("stream GET body mismatch")
	}

	hits := map[string]string{
		"exact":         want,
		"weak form":     "W/" + want,
		"in a list":     `"nope", ` + "W/" + want + `, "other"`,
		"wildcard":      "*",
		"no space list": `"nope",` + want,
	}
	for label, inm := range hits {
		for _, method := range []string{http.MethodGet, http.MethodHead} {
			rr := attachmentGet(srv, method, urlPath, inm)
			assertNotModified(t, rr, want, "stream "+method+" "+label)
			if got := rr.Header().Get("Content-Length"); got != "" {
				t.Errorf("stream %s %s: 304 Content-Length = %q, want none", method, label, got)
			}
			if got := rr.Header().Get("Content-Type"); got != "" {
				t.Errorf("stream %s %s: 304 Content-Type = %q, want none", method, label, got)
			}
		}
	}

	misses := map[string]string{
		"other tag":      `"nope"`,
		"unquoted hash":  strings.Trim(want, `"`),
		"list of others": `"a", W/"b"`,
	}
	for label, inm := range misses {
		rr := attachmentGet(srv, http.MethodGet, urlPath, inm)
		if rr.Code != http.StatusOK || !equalBytes(rr.Body.Bytes(), body) {
			t.Errorf("stream GET %s: status = %d, body %d bytes; want 200 with the blob", label, rr.Code, rr.Body.Len())
		}
	}
}

func TestIfNoneMatchHits(t *testing.T) {
	t.Parallel()
	const tag = `"abc"`
	cases := []struct {
		header, etag string
		want         bool
	}{
		{`"abc"`, tag, true},
		{`W/"abc"`, tag, true},
		{` "x" , "abc" `, tag, true},
		{`"x","abc"`, tag, true},
		{`*`, tag, true},
		{`*`, "", true},
		{`"abc"`, "", false},
		{`"abcd"`, tag, false},
		{`abc`, tag, false},
		{``, tag, false},
		{`"x", garbage, "abc"`, tag, false},
		{`"a,b", "abc"`, tag, true},
	}
	for _, c := range cases {
		if got := ifNoneMatchHits([]string{c.header}, c.etag); got != c.want {
			t.Errorf("ifNoneMatchHits(%q, %q) = %v, want %v", c.header, c.etag, got, c.want)
		}
	}
	// Multiple header lines combine as one list.
	if !ifNoneMatchHits([]string{`"x"`, `"abc"`}, tag) {
		t.Errorf("a match on the second If-None-Match line was missed")
	}
}
