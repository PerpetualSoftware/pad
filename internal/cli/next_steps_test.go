package cli

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/hints"
)

func TestNewRequest_NextOnlyWhenWanted(t *testing.T) {
	var gotHeader string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotHeader = r.Header.Get("X-Pad-Hints")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	defer srv.Close()

	t.Run("default sends nothing", func(t *testing.T) {
		t.Setenv("PAD_NO_HINTS", "")
		gotHeader = "sentinel"
		c := NewClientFromURL(srv.URL)
		c.SetHTTPClient(srv.Client())
		if err := c.Health(); err != nil {
			t.Fatal(err)
		}
		if gotHeader != "" {
			t.Errorf("X-Pad-Hints = %q, want empty", gotHeader)
		}
	})

	t.Run("SetWantNextSteps(true) sends next", func(t *testing.T) {
		t.Setenv("PAD_NO_HINTS", "")
		gotHeader = ""
		c := NewClientFromURL(srv.URL)
		c.SetHTTPClient(srv.Client())
		c.SetWantNextSteps(true)
		if err := c.Health(); err != nil {
			t.Fatal(err)
		}
		if gotHeader != "next" {
			t.Errorf("X-Pad-Hints = %q, want \"next\"", gotHeader)
		}
	})

	t.Run("hints disabled overrides SetWantNextSteps", func(t *testing.T) {
		t.Setenv("PAD_NO_HINTS", "1")
		gotHeader = ""
		c := NewClientFromURL(srv.URL)
		c.SetHTTPClient(srv.Client())
		c.SetWantNextSteps(true)
		if err := c.Health(); err != nil {
			t.Fatal(err)
		}
		if gotHeader != "off" {
			t.Errorf("X-Pad-Hints = %q, want \"off\"", gotHeader)
		}
	})

	t.Run("SetHintsDisabled overrides SetWantNextSteps", func(t *testing.T) {
		t.Setenv("PAD_NO_HINTS", "")
		gotHeader = ""
		c := NewClientFromURL(srv.URL)
		c.SetHTTPClient(srv.Client())
		c.SetWantNextSteps(true)
		c.SetHintsDisabled(true)
		if err := c.Health(); err != nil {
			t.Fatal(err)
		}
		if gotHeader != "off" {
			t.Errorf("X-Pad-Hints = %q, want \"off\"", gotHeader)
		}
	})
}

func TestItemListPage_DecodesNext_MalformedNil(t *testing.T) {
	encoded, ok := hints.EncodeHeader(hints.NextSet{
		WS: "acme",
		Next: []hints.Next{
			{Action: hints.ActionDeps, Count: 2, Args: map[string]string{"ref": "TASK-9", "scope": "list"}},
		},
	})
	if !ok {
		t.Fatal("EncodeHeader failed")
	}

	h := make(http.Header)
	h.Set("X-Pad-Has-More", "false")
	h.Set("X-Pad-Next-Steps", encoded)
	page := itemListPage(h)
	if page.Next == nil || page.Next.WS != "acme" || len(page.Next.Next) != 1 || page.Next.Next[0].Args["ref"] != "TASK-9" {
		t.Fatalf("page.Next = %+v, want decoded deps step", page.Next)
	}

	// Malformed header decodes to nil without error.
	bad := make(http.Header)
	bad.Set("X-Pad-Has-More", "false")
	bad.Set("X-Pad-Next-Steps", "{not valid json")
	badPage := itemListPage(bad)
	if badPage.Next != nil {
		t.Fatalf("malformed page.Next = %+v, want nil", badPage.Next)
	}

	// Absent header decodes to nil.
	emptyPage := itemListPage(make(http.Header))
	if emptyPage.Next != nil {
		t.Fatalf("empty page.Next = %+v, want nil", emptyPage.Next)
	}
}
