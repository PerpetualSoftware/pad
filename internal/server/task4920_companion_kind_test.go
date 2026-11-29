package server

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/store"
)

// TASK-4920: an app companion collection cannot become the playbook kind,
// through a trait update or by a reinstall adopting one that already is.
func task4920ClearPlaybookKind(t *testing.T, e *appsEnv) {
	t.Helper()
	// So the only refusal left is the companion rule, not the one-kind rule.
	if _, err := e.srv.store.DB().Exec(`UPDATE collections SET traits = '{}' WHERE workspace_id = ? AND traits LIKE '%"playbook"%'`, e.wsID); err != nil {
		t.Fatal(err)
	}
}

func TestTask4920_CompanionRefusesPlaybookKind(t *testing.T) {
	e := newProvisionEnv(t)
	p := e.stagePreview(t)
	if rr := e.confirm(t, p, p.ManifestSHA256); rr.Code != http.StatusCreated {
		t.Fatalf("install: %d %s", rr.Code, rr.Body.String())
	}
	task4920ClearPlaybookKind(t, e)
	before, err := e.srv.store.GetCollectionBySlug(e.wsID, "portal-tickets")
	if err != nil || before == nil {
		t.Fatal(err)
	}
	patch := func(traits any) *http.Response {
		rr := doRequestWithCookie(e.srv, "PATCH", "/api/v1/workspaces/"+e.ws+"/collections/portal-tickets", map[string]any{"traits": traits}, e.token)
		return rr.Result()
	}
	rr := doRequestWithCookie(e.srv, "PATCH", "/api/v1/workspaces/"+e.ws+"/collections/portal-tickets", map[string]any{"traits": map[string]any{"artifact_kind": map[string]any{"kind": "playbook"}}}, e.token)
	if rr.Code != http.StatusConflict || !strings.Contains(rr.Body.String(), "belongs to an app") {
		t.Fatalf("playbook kind on a companion: %d %s", rr.Code, rr.Body.String())
	}
	after, _ := e.srv.store.GetCollectionBySlug(e.wsID, "portal-tickets")
	if after.Traits != before.Traits {
		t.Fatalf("traits changed: %s -> %s", before.Traits, after.Traits)
	}
	if res := patch(map[string]any{}); res.StatusCode != http.StatusOK {
		t.Fatalf("control trait update: %d", res.StatusCode)
	}
}

func TestTask4920_AdoptionRefusesPlaybookKind(t *testing.T) {
	e := newProvisionEnv(t)
	p := e.stagePreview(t)
	rr := e.confirm(t, p, p.ManifestSHA256)
	if rr.Code != http.StatusCreated {
		t.Fatalf("install: %d %s", rr.Code, rr.Body.String())
	}
	var out appInstallConfirmResponse
	parseJSON(t, rr, &out)
	if _, err := e.srv.store.DB().Exec(`UPDATE app_installs SET state = 'uninstalled' WHERE id = ?`, out.InstallID); err != nil {
		t.Fatal(err)
	}
	p2 := e.stagePreview(t)
	if !p2.Collections[0].Adopt {
		t.Fatalf("preview did not adopt: %+v", p2.Collections)
	}
	req, derive := prepareProvision(t, e, p2)
	reviewed, err := derive(e.srv.store.DB())
	if err != nil {
		t.Fatal(err)
	}
	// By the time the owner confirms, the orphaned companion carries the
	// playbook kind (a row written before the trait-update refusal existed).
	// The derivation is the reviewed one, so the adoption itself must refuse.
	task4920ClearPlaybookKind(t, e)
	if _, err := e.srv.store.DB().Exec(`UPDATE collections SET traits = ? WHERE workspace_id = ? AND slug = 'portal-tickets'`, `{"artifact_kind":{"kind":"playbook"}}`, e.wsID); err != nil {
		t.Fatal(err)
	}
	before := provisionCensus(t, e)
	_, err = e.srv.store.ProvisionAppInstall(*req, func(store.Queryer) (*store.ProvisionDerived, error) { return reviewed, nil })
	var pc *store.ProvisionConflictError
	if !errors.As(err, &pc) || !strings.Contains(pc.Error(), "playbook") {
		t.Fatalf("adopting a playbook-kind companion: %v, want a provision conflict", err)
	}
	assertCensusUnchanged(t, before, provisionCensus(t, e))
}
