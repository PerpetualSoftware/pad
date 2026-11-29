package cli

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestBootstrapStartRoleQuery(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("role") != "reviewer & planner" || r.URL.Path != "/api/v1/workspaces/demo/agent/bootstrap" {
			t.Errorf("URL: %s", r.URL)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	c := NewClientFromURL(srv.URL)
	c.httpClient = srv.Client()
	if _, err := c.GetAgentBootstrap("demo", "reviewer & planner"); err != nil {
		t.Fatal(err)
	}
}
