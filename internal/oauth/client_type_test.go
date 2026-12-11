package oauth

import (
	"testing"

	"github.com/ory/fosite"

	"github.com/PerpetualSoftware/pad/internal/models"
)

// fosite parses a JWT from the authorize request only for an
// OpenIDConnectClient. Reopen scripts/accepted-advisories-go.txt before a
// client becomes one (TASK-5124).
func TestModelClientToFosite_IsNoOpenIDConnectClient(t *testing.T) {
	t.Parallel()
	s := NewStorage(nil, "https://mcp.test.example/mcp")
	public := &models.OAuthClient{ID: "public"}
	install := &models.OAuthClient{ID: "install", AppInstallID: "inst"}
	if public.IsInstallClient() || !install.IsInstallClient() {
		t.Fatal("the two clients do not cover both branches")
	}
	for _, c := range []*models.OAuthClient{public, install} {
		if got, ok := s.modelClientToFosite(c).(fosite.OpenIDConnectClient); ok {
			t.Errorf("%s client is an OpenIDConnectClient (%T)", c.ID, got)
		}
	}
}
