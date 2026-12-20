package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestAPIErrorDecodesHint(t *testing.T) {
	body := []byte(`{"error":{"code":"not_found","message":"Collection not found","hint":"did you mean collection \"tasks\"?","details":{"scope":"collection"}}}`)
	err := parseErrorBody(http.StatusNotFound, body)
	apiErr, ok := err.(*APIError)
	if !ok {
		t.Fatalf("expected *APIError, got %T (%v)", err, err)
	}
	wantHint := `did you mean collection "tasks"?`
	if apiErr.Hint != wantHint {
		t.Errorf("Hint = %q, want %q", apiErr.Hint, wantHint)
	}
	if apiErr.Code != "not_found" || apiErr.Message != "Collection not found" {
		t.Errorf("unexpected Code/Message: %+v", apiErr)
	}
}

func TestWrapNotFoundKeepsHint(t *testing.T) {
	t.Run("wrapItemNotFound keeps Hint and all other fields", func(t *testing.T) {
		orig := &APIError{
			Code:              "not_found",
			Message:           "Item not found",
			Hint:              `did you mean "TASK-42"?`,
			Details:           json.RawMessage(`{"scope":"item"}`),
			Status:            http.StatusNotFound,
			RetryAfterSeconds: 3,
			RequestPath:       "/api/v1/workspaces/acme/items/TASK-43",
		}
		wrapped := wrapItemNotFound(orig, "TASK-43", "acme")
		got, ok := wrapped.(*APIError)
		if !ok {
			t.Fatalf("expected concrete *APIError, got %T", wrapped)
		}
		if got.Message != "item TASK-43 not found in workspace acme" {
			t.Errorf("Message = %q", got.Message)
		}
		if got.Hint != orig.Hint {
			t.Errorf("Hint = %q, want %q", got.Hint, orig.Hint)
		}
		if got.Code != orig.Code || string(got.Details) != string(orig.Details) || got.Status != orig.Status || got.RetryAfterSeconds != orig.RetryAfterSeconds || got.RequestPath != orig.RequestPath {
			t.Errorf("fields lost in wrapItemNotFound: got %+v, orig %+v", got, orig)
		}
	})

	t.Run("wrapCollectionNotFound keeps Hint and all other fields", func(t *testing.T) {
		orig := &APIError{
			Code:              "not_found",
			Message:           "Collection not found",
			Hint:              `did you mean collection "tasks"?`,
			Details:           json.RawMessage(`{"scope":"collection"}`),
			Status:            http.StatusNotFound,
			RetryAfterSeconds: 2,
			RequestPath:       "/api/v1/workspaces/acme/collections/taks/items",
		}
		wrapped := wrapCollectionNotFound(orig, "taks")
		got, ok := wrapped.(*APIError)
		if !ok {
			t.Fatalf("expected concrete *APIError, got %T", wrapped)
		}
		if got.Message != `collection "taks" not found` {
			t.Errorf("Message = %q", got.Message)
		}
		if got.Hint != orig.Hint {
			t.Errorf("Hint = %q, want %q", got.Hint, orig.Hint)
		}
		if got.Code != orig.Code || string(got.Details) != string(orig.Details) || got.Status != orig.Status || got.RetryAfterSeconds != orig.RetryAfterSeconds || got.RequestPath != orig.RequestPath {
			t.Errorf("fields lost in wrapCollectionNotFound: got %+v, orig %+v", got, orig)
		}
	})
}

func TestClientSendsHintsOff(t *testing.T) {
	var gotHeader string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotHeader = r.Header.Get("X-Pad-Hints")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	defer srv.Close()

	t.Run("absent by default", func(t *testing.T) {
		t.Setenv("PAD_NO_HINTS", "")
		gotHeader = ""
		c := NewClientFromURL(srv.URL)
		c.SetHTTPClient(srv.Client())
		if err := c.Health(); err != nil {
			t.Fatal(err)
		}
		if gotHeader != "" {
			t.Errorf("X-Pad-Hints = %q, want empty when hints enabled", gotHeader)
		}
	})

	for _, val := range []string{"1", "true", "YES"} {
		t.Run("env PAD_NO_HINTS="+val, func(t *testing.T) {
			t.Setenv("PAD_NO_HINTS", val)
			gotHeader = ""
			c := NewClientFromURL(srv.URL)
			c.SetHTTPClient(srv.Client())
			if err := c.Health(); err != nil {
				t.Fatal(err)
			}
			if gotHeader != "off" {
				t.Errorf("X-Pad-Hints = %q, want \"off\"", gotHeader)
			}
		})
	}

	t.Run("SetHintsDisabled on client", func(t *testing.T) {
		t.Setenv("PAD_NO_HINTS", "")
		gotHeader = ""
		c := NewClientFromURL(srv.URL)
		c.SetHTTPClient(srv.Client())
		c.SetHintsDisabled(true)
		if err := c.Health(); err != nil {
			t.Fatal(err)
		}
		if gotHeader != "off" {
			t.Errorf("X-Pad-Hints = %q, want \"off\"", gotHeader)
		}
	})
}
