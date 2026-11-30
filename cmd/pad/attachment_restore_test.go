package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/cli"
)

// `pad attachment restore` (TASK-4937): sends only to a server advertising
// attachment_restore, attempts every id, and a lone failing id returns the
// server's error so its code reaches the structured marker.

type restoreStub struct {
	caps    string          // "new": advertises; "old": 404
	expired map[string]bool // ids answered 410 attachment_expired
	missing map[string]bool // ids answered 404

	mu     sync.Mutex
	writes []string
}

func (s *restoreStub) handler(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if strings.HasSuffix(r.URL.Path, "/server/capabilities") {
		if s.caps == "old" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"attachment_restore": true})
		return
	}
	s.writes = append(s.writes, r.Method+" "+r.URL.Path)
	id := strings.TrimSuffix(r.URL.Path, "/restore")
	id = id[strings.LastIndex(id, "/")+1:]
	switch {
	case s.expired[id]:
		w.WriteHeader(http.StatusGone)
		_, _ = w.Write([]byte(`{"error":{"code":"attachment_expired","message":"past the restore window","details":{"restore_window_seconds":60}}}`))
	case s.missing[id]:
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":{"code":"not_found","message":"Attachment not found"}}`))
	default:
		_ = json.NewEncoder(w).Encode(map[string]any{"id": id, "filename": id + ".png", "size_bytes": 2048})
	}
}

func runAttachmentRestore(t *testing.T, stub *restoreStub, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	setupPushTest(t, http.HandlerFunc(stub.handler))
	cmd := attachmentRestoreCmd()
	cmd.SetArgs(args)
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	var errBuf strings.Builder
	cmd.SetErr(&errBuf)
	stdout = captureStdout(t, func() { err = cmd.Execute() })
	return stdout, errBuf.String(), err
}

func TestAttachmentRestore_PostsEachID(t *testing.T) {
	stub := &restoreStub{caps: "new"}
	out, _, err := runAttachmentRestore(t, stub, "a-1", "a-2")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"POST /api/v1/workspaces/demo/attachments/a-1/restore",
		"POST /api/v1/workspaces/demo/attachments/a-2/restore",
	}
	if strings.Join(stub.writes, "\n") != strings.Join(want, "\n") {
		t.Fatalf("writes = %v, want %v", stub.writes, want)
	}
	if !strings.Contains(out, "a-1.png") || !strings.Contains(out, "a-2.png") {
		t.Errorf("stdout = %q, want both restored files named", out)
	}
}

func TestAttachmentRestore_UnadvertisedServer_SendsNothing(t *testing.T) {
	stub := &restoreStub{caps: "old"}
	_, _, err := runAttachmentRestore(t, stub, "a-1")
	if !errors.Is(err, errAttachmentRestoreUnsupported) {
		t.Fatalf("err = %v, want the capability refusal", err)
	}
	if len(stub.writes) != 0 {
		t.Fatalf("sent %v to a server that did not advertise restore", stub.writes)
	}
}

// One id that fails returns the server's own error, so its code survives to
// the root's structured marker.
func TestAttachmentRestore_SingleFailureKeepsTheCode(t *testing.T) {
	stub := &restoreStub{caps: "new", expired: map[string]bool{"old-1": true}}
	_, _, err := runAttachmentRestore(t, stub, "old-1")
	var apiErr *cli.APIError
	if !errors.As(err, &apiErr) || apiErr.Code != "attachment_expired" {
		t.Fatalf("err = %#v, want the attachment_expired APIError", err)
	}
	var marker bytes.Buffer
	writeRootStructuredError(&marker, err)
	if !strings.Contains(marker.String(), cli.StructuredErrorMarker) || !strings.Contains(marker.String(), `"code":"attachment_expired"`) {
		t.Fatalf("root marker = %q, want attachment_expired", marker.String())
	}
}

func TestAttachmentRestore_SeveralFailuresSummarize(t *testing.T) {
	stub := &restoreStub{caps: "new", expired: map[string]bool{"b": true}, missing: map[string]bool{"c": true}}
	_, errOut, err := runAttachmentRestore(t, stub, "a", "b", "c")
	if err == nil || !strings.Contains(err.Error(), "2 of 3") {
		t.Fatalf("err = %v, want a 2 of 3 failure", err)
	}
	if len(stub.writes) != 3 {
		t.Fatalf("writes = %v, want every id attempted", stub.writes)
	}
	if !strings.Contains(errOut, "b: past the restore window") || !strings.Contains(errOut, "c: attachment c not found") {
		t.Errorf("stderr = %q, want both failures", errOut)
	}
}

// --yes sends the DELETE even when the HEAD lookup fails: HEAD answers 404
// for an attachment on an archived item, which delete still accepts.
func TestAttachmentDelete_YesDeletesWhenHeadFails(t *testing.T) {
	stub := &headlessDeleteStub{}
	setupPushTest(t, http.HandlerFunc(stub.handler))
	cmd := attachmentDeleteCmd()
	cmd.SetArgs([]string{"--yes", "arch-1"})
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	cmd.SetErr(&strings.Builder{})
	var err error
	out := captureStdout(t, func() { err = cmd.Execute() })
	if err != nil {
		t.Fatal(err)
	}
	if len(stub.deletes) != 1 || stub.deletes[0] != "/api/v1/workspaces/demo/attachments/arch-1" {
		t.Fatalf("deletes = %v, want one DELETE for arch-1", stub.deletes)
	}
	if !strings.Contains(out, "arch-1") {
		t.Errorf("stdout = %q, want the deleted id", out)
	}
}

// Without --yes a failed HEAD still stops that id: there is nothing to show
// in the prompt.
func TestAttachmentDelete_NoYesSkipsWhenHeadFails(t *testing.T) {
	stub := &attachDeleteStub{missing: map[string]bool{"gone": true}}
	_, _, err := runAttachmentDelete(t, stub, "y\n", "gone")
	if err == nil {
		t.Fatal("want an error for a missing attachment")
	}
	if d := stub.deletes(); len(d) != 0 {
		t.Errorf("sent %v for an attachment HEAD could not find, without --yes", d)
	}
}

// A lone failing delete returns the server's error, code intact.
func TestAttachmentDelete_SingleFailureKeepsTheCode(t *testing.T) {
	stub := &attachDeleteStub{denied: map[string]bool{"c-denied": true}}
	_, _, err := runAttachmentDelete(t, stub, "", "-y", "c-denied")
	var apiErr *cli.APIError
	if !errors.As(err, &apiErr) || apiErr.Code != "forbidden" {
		t.Fatalf("err = %#v, want the forbidden APIError", err)
	}
}

// headlessDeleteStub answers 404 to every HEAD and 204 to every DELETE.
type headlessDeleteStub struct {
	mu      sync.Mutex
	deletes []string
}

func (s *headlessDeleteStub) handler(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch r.Method {
	case http.MethodHead:
		w.WriteHeader(http.StatusNotFound)
	case http.MethodDelete:
		s.deletes = append(s.deletes, r.URL.Path)
		w.WriteHeader(http.StatusNoContent)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}
