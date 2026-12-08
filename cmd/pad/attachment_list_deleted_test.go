package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"testing"
)

const deletedListEnvelope = `{"attachments":[{"id":"12345678-abcd","size_bytes":2048,"filename":"image.png","item_title":"Task","item_deleted":true,"deleted_at":"2026-12-01T12:00:00Z","restore_until":"2026-12-30T11:45:00Z","purge_at":"2026-12-30T12:00:00Z","can_restore":true},{"id":"87654321-abcd","size_bytes":1,"filename":"note.txt","deleted_at":"raw-date","restore_until":"raw-until","can_restore":false,"restore_blocked_reason":"needs_edit_permission"}],"total":7,"limit":5,"offset":2,"restore_window_seconds":2591100}`

type deletedListStub struct {
	caps     string
	body     string
	mu       sync.Mutex
	requests []string
}

func (s *deletedListStub) handler(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if strings.HasSuffix(r.URL.Path, "/server/capabilities") {
		_, _ = w.Write([]byte(s.caps))
		return
	}
	s.requests = append(s.requests, r.URL.RequestURI())
	_, _ = w.Write([]byte(s.body))
}

func runAttachmentList(t *testing.T, stub *deletedListStub, args ...string) (out string, err error) {
	t.Helper()
	setupPushTest(t, http.HandlerFunc(stub.handler))
	previousFormat := formatFlag
	t.Cleanup(func() { formatFlag = previousFormat })
	cmd := attachmentListCmd()
	cmd.Flags().StringVar(&formatFlag, "format", "table", "output format")
	cmd.SetArgs(args)
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	out = captureStdout(t, func() { err = cmd.Execute() })
	return
}

func TestAttachmentListDeleted_HitsDeletedRoute(t *testing.T) {
	s := &deletedListStub{caps: `{"attachment_deleted_list":true}`, body: deletedListEnvelope}
	_, err := runAttachmentList(t, s, "--deleted", "--format", "json", "--category", "image", "--sort", "deleted_at", "--limit", "5", "--offset", "2", "--unattached", "--collection", "collection-id")
	if err != nil {
		t.Fatal(err)
	}
	if len(s.requests) != 1 {
		t.Fatalf("requests = %v", s.requests)
	}
	u, err := url.Parse(s.requests[0])
	if err != nil {
		t.Fatal(err)
	}
	want := url.Values{"category": {"image"}, "sort": {"deleted_at"}, "limit": {"5"}, "offset": {"2"}, "item": {"unattached"}, "collection": {"collection-id"}}
	if u.Path != "/api/v1/workspaces/demo/deleted-attachments" || !reflect.DeepEqual(u.Query(), want) {
		t.Fatalf("request = %s, want deleted route with %v", u, want)
	}
}

func TestAttachmentListDeleted_UnadvertisedServer_SendsNothing(t *testing.T) {
	s := &deletedListStub{caps: `{}`}
	_, err := runAttachmentList(t, s, "--deleted", "--item", "TASK-5")
	// Refuse before resolving an item or sending the list request.
	want := "this server does not support listing deleted attachments (it does not advertise attachment_deleted_list); upgrade the server"
	if !errors.Is(err, errAttachmentDeletedListUnsupported) || err.Error() != want {
		t.Fatalf("err = %v, want %s", err, want)
	}
	if len(s.requests) != 0 {
		t.Fatalf("requests = %v, want none", s.requests)
	}
}

func TestAttachmentListDeleted_TableShowsRestoreColumns(t *testing.T) {
	for _, format := range []string{"table", "markdown"} {
		t.Run(format, func(t *testing.T) {
			s := &deletedListStub{caps: `{"attachment_deleted_list":true}`, body: deletedListEnvelope}
			out, err := runAttachmentList(t, s, "--deleted", "--format", format)
			if err != nil {
				t.Fatal(err)
			}
			for _, want := range []string{"ID", "SIZE", "FILENAME", "ITEM", "DELETED", "RESTORE UNTIL", "RESTORABLE", "12345678-abcd", "87654321-abcd", "Task (deleted)", "—", "yes", "no (needs_edit_permission)", "raw-date", "raw-until", "2 of 7 (limit 5, offset 2)"} {
				if !strings.Contains(out, want) {
					t.Errorf("output missing %q: %s", want, out)
				}
			}
			if format == "table" && !strings.Contains(out, "Restore with: pad attachment restore <id>") {
				t.Errorf("missing restore hint: %s", out)
			}
			if format == "markdown" && strings.Contains(out, "Restore with:") {
				t.Errorf("unexpected text hint: %s", out)
			}
		})
	}
}

func TestAttachmentListDeleted_JSONPassesEnvelope(t *testing.T) {
	s := &deletedListStub{caps: `{"attachment_deleted_list":true}`, body: deletedListEnvelope}
	out, err := runAttachmentList(t, s, "--deleted", "--format", "json")
	if err != nil {
		t.Fatal(err)
	}
	var got, want any
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(deletedListEnvelope), &want); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("JSON = %s, want %s", out, deletedListEnvelope)
	}
}

func TestAttachmentListDeleted_Empty(t *testing.T) {
	s := &deletedListStub{caps: `{"attachment_deleted_list":true}`, body: `{"attachments":[],"total":0,"limit":50,"offset":0,"restore_window_seconds":2591100}`}
	out, err := runAttachmentList(t, s, "--deleted")
	if err != nil {
		t.Fatal(err)
	}
	if out != "No deleted attachments.\n" {
		t.Fatalf("output = %q", out)
	}
}

func TestAttachmentList_LiveUnchanged(t *testing.T) {
	s := &deletedListStub{body: `{"attachments":[],"total":0,"limit":50,"offset":0}`}
	out, err := runAttachmentList(t, s, "--format", "json")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(s.requests, []string{"/api/v1/workspaces/demo/attachments"}) {
		t.Fatalf("requests = %v", s.requests)
	}
	if strings.Contains(out, "restore_window_seconds") {
		t.Fatalf("live JSON changed: %s", out)
	}
	if out != "{\n  \"attachments\": [],\n  \"total\": 0,\n  \"limit\": 50,\n  \"offset\": 0\n}\n" {
		t.Fatalf("live JSON = %q", out)
	}
}
