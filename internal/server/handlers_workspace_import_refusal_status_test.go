package server

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/models"
)

// BUG-2951, the fourth door. The workspace-import path answered 500
// import_failed for EVERY failure, including the prefix-grammar refusal —
// whose message names the offending collection and tells the caller to edit
// the prefix in the export and import again. An actionable instruction
// delivered under a status that says "the server broke, try later" is a
// refusal a caller cannot act on and a retry loop for anything automated.
//
// The sibling bundle-import door already answered 400 for this class, so the
// two doors onto one refusal disagreed; this pins the alignment.
func TestImportWorkspace_UnimportablePrefixIs400WithTheReason(t *testing.T) {
	t.Parallel()
	srv, user := importLimitFixture(t, 0)

	// A collection whose prefix cannot be derived OR validated: "!!" is not a
	// legal prefix, and a name of "!!" leaves DerivePrefix nothing to work
	// with either, so the import must refuse rather than seed a workspace
	// whose ids could never be formed.
	body, err := json.Marshal(models.WorkspaceExport{
		Version:   1,
		Workspace: models.WorkspaceExportMeta{Name: "Imported", Slug: "imported"},
		Collections: []models.CollectionExport{{
			Name:   "!!",
			Slug:   "bad-prefix",
			Prefix: "!!",
			Schema: `{"fields":[]}`,
		}},
	})
	if err != nil {
		t.Fatalf("marshal export: %v", err)
	}

	rr := importRequest(t, srv, user, "application/json", body)

	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body = %s", rr.Code, rr.Body.String())
	}
	var env struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode error envelope: %v (body=%s)", err, rr.Body.String())
	}
	if env.Error.Code != "import_failed" {
		t.Errorf("code = %q, want import_failed (unchanged — only the status moved)", env.Error.Code)
	}
	// The instruction is the point: a caller must learn WHICH collection to
	// edit and what to edit it to. Status alone would pass with an empty body.
	if strings.Contains(env.Error.Message, "store: validation") {
		t.Errorf("message leaks the internal sentinel prefix: %q (render ValidationError.Reason, not Error())", env.Error.Message)
	}
	for _, want := range []string{"import collection", "edit the prefix"} {
		if !strings.Contains(env.Error.Message, want) {
			t.Errorf("message = %q, want it to contain %q", env.Error.Message, want)
		}
	}
}

// importErrorEnvelope decodes the error envelope of an import response.
func importErrorEnvelope(t *testing.T, body []byte) (code, message string) {
	t.Helper()
	var env struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		t.Fatalf("decode error envelope: %v (body=%s)", err, body)
	}
	return env.Error.Code, env.Error.Message
}

// TestImportWorkspace_UnsupportedVersionIs400 pins that an export of a version
// this server does not read is the caller's mistake, not a server fault: a 500
// would tell an automated client to retry a request that can never succeed.
func TestImportWorkspace_UnsupportedVersionIs400(t *testing.T) {
	t.Parallel()
	srv, user := importLimitFixture(t, 0)

	body, err := json.Marshal(models.WorkspaceExport{
		Workspace: models.WorkspaceExportMeta{Name: "Imported", Slug: "imported"},
	})
	if err != nil {
		t.Fatalf("marshal export: %v", err)
	}

	rr := importRequest(t, srv, user, "application/json", body)

	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 for an unsupported export version; body = %s", rr.Code, rr.Body.String())
	}
	code, msg := importErrorEnvelope(t, rr.Body.Bytes())
	if code != "import_failed" {
		t.Errorf("code = %q, want import_failed", code)
	}
	if !strings.Contains(msg, "unsupported export version: 0") {
		t.Errorf("message = %q, want it to name the unsupported version", msg)
	}
	if strings.Contains(msg, "store: validation") {
		t.Errorf("message leaks the internal sentinel prefix: %q", msg)
	}
}

// TestImportWorkspace_V1WithV2MembersIs400 pins the mixed-version refusal: a
// version 1 export that carries a version 2 schedule member (here an explicit
// empty journal, which only a version 2 writer emits) is malformed input.
func TestImportWorkspace_V1WithV2MembersIs400(t *testing.T) {
	t.Parallel()
	srv, user := importLimitFixture(t, 0)

	body := []byte(`{"version":1,"workspace":{"name":"Imported","slug":"imported"},"schedule_changes":[]}`)

	rr := importRequest(t, srv, user, "application/json", body)

	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 for a mixed-version export; body = %s", rr.Code, rr.Body.String())
	}
	code, msg := importErrorEnvelope(t, rr.Body.Bytes())
	if code != "import_failed" {
		t.Errorf("code = %q, want import_failed", code)
	}
	if !strings.Contains(msg, "export version 1 contains version 2 schedule members") {
		t.Errorf("message = %q, want the mixed-version reason", msg)
	}
	if strings.Contains(msg, "store: validation") {
		t.Errorf("message leaks the internal sentinel prefix: %q", msg)
	}
}

// TestImportBundle_UnsupportedVersionIsBadBundle is the same refusal through
// the tar.gz door, which renders a bundle the store refuses as bad_bundle.
func TestImportBundle_UnsupportedVersionIsBadBundle(t *testing.T) {
	t.Parallel()
	srv, _ := testServerWithAttachments(t)
	user, uerr := srv.store.CreateUser(models.UserCreate{
		Email: "bundle-version@example.com", Name: "Importer",
		Password: "correct-horse-battery-staple", Role: "member",
	})
	if uerr != nil {
		t.Fatalf("create user: %v", uerr)
	}

	exportJSON, err := json.Marshal(models.WorkspaceExport{
		Workspace: models.WorkspaceExportMeta{Name: "Bundled", Slug: "bundled"},
	})
	if err != nil {
		t.Fatalf("marshal export: %v", err)
	}

	rr := importRequest(t, srv, user, "application/gzip", tarGzipOneFile(t, "pad-export.json", exportJSON))

	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body = %s", rr.Code, rr.Body.String())
	}
	code, msg := importErrorEnvelope(t, rr.Body.Bytes())
	if code != "bad_bundle" {
		t.Errorf("code = %q, want bad_bundle", code)
	}
	if !strings.Contains(msg, "unsupported export version: 0") {
		t.Errorf("message = %q, want it to name the unsupported version", msg)
	}
	if strings.Contains(msg, "store: validation") {
		t.Errorf("message leaks the internal sentinel prefix: %q", msg)
	}
}

// tarGzipOneFile builds a gzipped tar holding one file.
func tarGzipOneFile(t *testing.T, name string, data []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: int64(len(data))}); err != nil {
		t.Fatalf("tar header: %v", err)
	}
	if _, err := tw.Write(data); err != nil {
		t.Fatalf("tar write: %v", err)
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("tar close: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("gzip close: %v", err)
	}
	return buf.Bytes()
}

// TestImportBundle_UnimportablePrefixKeepsTheReasonClean is the consumer:
// the tar.gz door renders a bundle failure through its
// own envelope, and its fallback path wraps err.Error(). Making the JSON door
// actionable moved the sentinel prefix INTO that text, so the change that
// improved one door would have made its sibling's message worse — the producer
// change was not finished until the consumers had been read.
func TestImportBundle_UnimportablePrefixKeepsTheReasonClean(t *testing.T) {
	t.Parallel()
	// The bundle door needs attachment storage configured — without it the
	// request is refused 503 before it reaches the import at all, which is how
	// the first version of this test "failed" for a reason unrelated to what
	// it asserts.
	srv, _ := testServerWithAttachments(t)
	user, uerr := srv.store.CreateUser(models.UserCreate{
		Email: "bundle-importer@example.com", Name: "Importer",
		Password: "correct-horse-battery-staple", Role: "member",
	})
	if uerr != nil {
		t.Fatalf("create user: %v", uerr)
	}

	export := models.WorkspaceExport{
		Version:   1,
		Workspace: models.WorkspaceExportMeta{Name: "Bundled", Slug: "bundled"},
		Collections: []models.CollectionExport{{
			Name:   "!!",
			Slug:   "bad-prefix",
			Prefix: "!!",
			Schema: `{"fields":[]}`,
		}},
	}
	exportJSON, err := json.Marshal(export)
	if err != nil {
		t.Fatalf("marshal export: %v", err)
	}

	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: "pad-export.json", Mode: 0o600, Size: int64(len(exportJSON))}); err != nil {
		t.Fatalf("tar header: %v", err)
	}
	if _, err := tw.Write(exportJSON); err != nil {
		t.Fatalf("tar write: %v", err)
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("tar close: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("gzip close: %v", err)
	}

	rr := importRequest(t, srv, user, "application/gzip", buf.Bytes())

	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body = %s", rr.Code, rr.Body.String())
	}
	var env struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode error envelope: %v (body=%s)", err, rr.Body.String())
	}
	if strings.Contains(env.Error.Message, "store: validation") {
		t.Errorf("message leaks the internal sentinel prefix: %q", env.Error.Message)
	}
	if !strings.Contains(env.Error.Message, "edit the prefix") {
		t.Errorf("message = %q, want the actionable instruction", env.Error.Message)
	}
}
