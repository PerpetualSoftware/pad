package main

import (
	"net/http"
	"strings"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/models"
)

// TASK-5384: only `--format json --full` prints bodies, so only it may ask the
// server for them.
func TestItemListAsksForPreviewsUnlessFull(t *testing.T) {
	var got string
	setupFormatRoutingTest(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/items") {
			http.NotFound(w, r)
			return
		}
		got = r.Header.Get(models.ContentPreviewHeader)
		_, _ = w.Write([]byte(`[{"title":"A","slug":"a","content":"","content_preview":"First line"}]`))
	}))
	for _, tc := range []struct {
		format string
		args   []string
		want   string
	}{
		{"json", nil, models.ContentPreviewValue},
		{"table", nil, models.ContentPreviewValue},
		{"json", []string{"--full"}, ""},
	} {
		got = "no request"
		out, _, err := runItemList(t, tc.format, tc.args...)
		if err != nil {
			t.Fatal(err)
		}
		if got != tc.want {
			t.Errorf("%s %v sent %q, want %q", tc.format, tc.args, got, tc.want)
		}
		if tc.format == "json" && tc.want != "" && decodeSummaries(t, out)[0]["content_preview"] != "First line" {
			t.Errorf("the server's preview was lost: %s", out)
		}
	}
}
