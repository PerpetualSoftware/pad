package server

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func checkActivityLease(t *testing.T, lease string, refreshAfter, checkAfter time.Duration) {
	t.Helper()
	for _, backend := range []string{"memory", "redis"} {
		t.Run(backend, func(t *testing.T) {
			now := time.Now().UTC()
			clock := func() time.Time { return now }
			var p SessionPresence
			var advanceRedis func(time.Duration)
			if backend == "redis" {
				r, _, mr := newRedisPresencePair(t)
				r.now = clock
				p, advanceRedis = r, mr.FastForward
			} else {
				m := NewMemorySessionPresence()
				m.now = clock
				p = m
			}
			advance := func(d time.Duration) {
				now = now.Add(d)
				if advanceRedis != nil {
					advanceRedis(d)
				}
			}
			report := func() {
				if err := p.SetActivity("A", presenceWorkerA, true, now, nil, lease); err != nil {
					t.Fatal(err)
				}
			}
			report()
			if refreshAfter > 0 {
				advance(refreshAfter)
				report()
			}
			receipt := now
			advance(checkAfter - refreshAfter)
			workers := []string{presenceWorkerA}
			records, err := p.WorkerActivity("A", workers)
			got := records[presenceWorkerA]
			if err != nil || !got.Busy || got.Lease != lease || !got.At.Equal(receipt) {
				t.Fatalf("activity after %s = %+v, %v", checkAfter, got, err)
			}
			window := 5 * time.Minute
			if lease == "" {
				window = 30 * time.Minute
			}
			advance(window - now.Sub(receipt))
			if records, err := p.WorkerActivity("A", workers); err != nil || len(records) != 0 {
				t.Fatalf("at expiry: %+v, %v", records, err)
			}
		})
	}
}

func TestActivityShortLeaseExpiresAtFiveMinutes(t *testing.T) {
	checkActivityLease(t, "short", 0, 5*time.Minute-time.Second)
}

func TestActivityLegacyLeaseKeepsThirtyMinutes(t *testing.T) {
	checkActivityLease(t, "", 0, 29*time.Minute)
}

func TestActivityHeartbeatExtendsShortLease(t *testing.T) {
	checkActivityLease(t, "short", 4*time.Minute, 8*time.Minute)
}

func TestActivityLeaseValidation(t *testing.T) {
	srv := testServerWithPresence(t)
	_, _, tok, _ := setupWatchTestUser(t, srv)
	for _, lease := range []string{`"long"`, `""`, "null", "5"} {
		rr := presenceRequest(t, srv, "POST", tok.Token, presenceWorkerA, `{"state":"busy","lease":`+lease+`}`)
		if rr.Code != 400 || !strings.Contains(rr.Body.String(), `"code":"validation_error"`) || !strings.Contains(rr.Body.String(), "lease must be short") {
			t.Errorf("lease %s: %d %s", lease, rr.Code, rr.Body.String())
		}
	}
}

func TestListSessionsActivityOnlyForShortLease(t *testing.T) {
	srv := testServerWithPresence(t)
	_, _, tok, user := setupWatchTestUser(t, srv)
	for _, worker := range []string{presenceWorkerA, presenceWorkerB} {
		srv.sessionPresence.Add(user.ID, SessionIdentity{WorkerID: worker, Armed: true}, SessionOrigin{})
	}
	post := func(worker, body string) {
		t.Helper()
		if rr := presenceRequest(t, srv, "POST", tok.Token, worker, body); rr.Code != 204 {
			t.Fatalf("report: %d %s", rr.Code, rr.Body.String())
		}
	}
	post(presenceWorkerA, `{"state":"busy"}`)
	for _, state := range []string{"busy", "idle"} {
		start := time.Now().UTC()
		post(presenceWorkerB, `{"state":"`+state+`","lease":"short","at":"2001-01-01T00:00:00Z"}`)
		rr := presenceRequest(t, srv, "GET", tok.Token, "", "")
		var body struct{ Sessions []map[string]any }
		if rr.Code != 200 || json.Unmarshal(rr.Body.Bytes(), &body) != nil || len(body.Sessions) != 2 ||
			strings.Contains(rr.Body.String(), presenceWorkerA) || strings.Contains(rr.Body.String(), presenceWorkerB) {
			t.Fatalf("list: %d %s", rr.Code, rr.Body.String())
		}
		for _, row := range body.Sessions {
			if row["worker"] == "wk_aaaa" {
				if _, ok := row["activity"]; ok || row["state"] != "busy" {
					t.Errorf("legacy row: %v", row)
				}
				continue
			}
			wantState := "busy"
			if state == "idle" {
				wantState = "online"
			}
			activity, _ := row["activity"].(map[string]any)
			raw, _ := activity["at"].(string)
			at, err := time.Parse(time.RFC3339Nano, raw)
			if row["worker"] != "wk_bbbb" || row["state"] != wantState || len(activity) != 3 || activity["state"] != state ||
				activity["window_seconds"] != float64(300) || err != nil || at.Before(start) || at.After(time.Now()) {
				t.Errorf("short %s row: %v", state, row)
			}
		}
	}
}
