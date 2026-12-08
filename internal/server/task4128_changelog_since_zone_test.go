package server

import (
	"net/http"
	"testing"
	"time"
	_ "time/tzdata"

	"github.com/PerpetualSoftware/pad/internal/models"
)

// The changelog's since is a calendar day, so it is the viewer's day, not the
// process's. Kiritimati (UTC+14) and Pago_Pago (UTC-11) are 25 hours apart, so
// their days always differ, and a process running UTC agrees with at most one.
//
// Not parallel: it sets time.Local, which every goroutine reads through
// time.Now. Top-level parallel tests start only after the serial ones finish,
// and the zone is set before this test's server starts and restored after it
// stops (cleanups run last-in first-out).
func TestTASK4128_ChangelogSinceIsViewerDay(t *testing.T) {
	old := time.Local
	time.Local = time.UTC
	t.Cleanup(func() { time.Local = old })

	srv := testServer(t)
	kiri, kiriTok := tz4101User(t, srv, "tz4128k")
	pago, pagoTok := tz4101User(t, srv, "tz4128p")
	locs := map[string]*time.Location{}
	for u, z := range map[*models.User]string{kiri: "Pacific/Kiritimati", pago: "Pacific/Pago_Pago"} {
		zz := z
		if _, err := srv.store.UpdateUser(u.ID, models.UserUpdate{Timezone: &zz}); err != nil {
			t.Fatal(err)
		}
		loc, err := time.LoadLocation(z)
		if err != nil {
			t.Fatal(err)
		}
		locs[z] = loc
	}
	ws := mustWorkspace(t, srv, "TZ4128 changelog", kiri.ID)
	if err := srv.store.AddWorkspaceMember(ws.ID, pago.ID, "editor"); err != nil {
		t.Fatal(err)
	}

	changelog := func(token, query string) ChangelogResponse {
		t.Helper()
		rr := doRequestWithCookie(srv, "GET", "/api/v1/workspaces/"+ws.Slug+"/changelog?"+query, nil, token)
		if rr.Code != http.StatusOK {
			t.Fatalf("changelog %s: %d %s", query, rr.Code, rr.Body.String())
		}
		var resp ChangelogResponse
		parseJSON(t, rr, &resp)
		return resp
	}
	sinceDay := func(loc *time.Location) string {
		return time.Now().AddDate(0, 0, -7).In(loc).Format("2006-01-02")
	}

	got := map[string]string{}
	for z, token := range map[string]string{"Pacific/Kiritimati": kiriTok, "Pacific/Pago_Pago": pagoTok} {
		before := sinceDay(locs[z])
		resp := changelog(token, "days=7")
		after := sinceDay(locs[z])
		if resp.Since != before && resp.Since != after {
			t.Errorf("%s viewer: since = %q, want %q (or %q across midnight)", z, resp.Since, before, after)
		}
		got[z] = resp.Since
	}
	if got["Pacific/Kiritimati"] == got["Pacific/Pago_Pago"] {
		t.Errorf("Kiritimati and Pago_Pago viewers got the same since %q; it must be each viewer's day", got["Pacific/Kiritimati"])
	}

	// An explicit since is reported as given, never shifted through the
	// viewer's zone (it parses as UTC midnight; UTC-11 would show the day before).
	if resp := changelog(pagoTok, "since=2026-03-01"); resp.Since != "2026-03-01" {
		t.Errorf("explicit since as Pago_Pago viewer: since = %q, want 2026-03-01", resp.Since)
	}
}
