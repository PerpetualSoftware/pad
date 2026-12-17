package server

import (
	"strconv"
	"strings"
	"testing"
)

func TestItemHistoryAvailability(t *testing.T) {
	t.Setenv("PAD_DISABLE_RATE_LIMITS", "1")
	srv := testServer(t)
	admin := bootstrapFirstUser(t, srv, "history@example.test", "History")
	for _, tc := range []struct {
		name, value string
		cloud, want bool
	}{
		{"cloud unset", "", true, false},
		{"cloud false", "false", true, false},
		{"cloud uppercase", "TRUE", true, false},
		{"cloud number", "1", true, false},
		{"cloud enabled", "true", true, true},
		{"self-hosted", "false", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv.cloudMode = tc.cloud
			if tc.value == "true" {
				rr := doRequestWithCookie(srv, "PATCH", "/api/v1/admin/settings", map[string]string{"item_history": tc.value}, admin)
				if rr.Code != 200 {
					t.Fatalf("PATCH settings returned %d", rr.Code)
				}
			} else if tc.value != "" {
				if err := srv.store.SetPlatformSetting("item_history", tc.value); err != nil {
					t.Fatal(err)
				}
			}
			for _, token := range []string{"", admin} {
				rr := doRequestWithCookie(srv, "GET", "/api/v1/auth/session", nil, token)
				var session map[string]any
				parseJSON(t, rr, &session)
				if rr.Code != 200 || session["item_history_available"] != tc.want {
					t.Errorf("anonymous=%t, availability = %v, want %t", token == "", session["item_history_available"], tc.want)
				}
			}
			rr := doRequestWithCookie(srv, "GET", "/api/v1/admin/settings", nil, admin)
			var settings map[string]string
			parseJSON(t, rr, &settings)
			if rr.Code != 200 || settings["item_history"] != strconv.FormatBool(tc.want) {
				t.Errorf("admin setting = %q, want %t", settings["item_history"], tc.want)
			}
		})
	}
}

func TestItemHistoryPreference(t *testing.T) {
	bothBackends(t, func(t *testing.T, srv *Server) {
		_, a := tz4101User(t, srv, "historya")
		b, other := tz4101User(t, srv, "historyb")
		if got := tz4101Me(t, srv, a)["item_history"]; got != true {
			t.Errorf("default = %v", got)
		}
		for _, bad := range []any{"false", 1, []bool{true}} {
			rr := doRequestWithCookie(srv, "PATCH", "/api/v1/auth/me", map[string]any{"item_history": bad}, a)
			if rr.Code != 400 {
				t.Errorf("PATCH %v returned %d", bad, rr.Code)
			}
		}
		rr := doRequestWithCookie(srv, "PATCH", "/api/v1/auth/me", map[string]any{"item_history": false, "id": b.ID}, a)
		var updated map[string]any
		parseJSON(t, rr, &updated)
		if rr.Code != 200 || updated["item_history"] != false {
			t.Errorf("PATCH returned %d, value %v", rr.Code, updated["item_history"])
		}
		rr = doRequestWithCookie(srv, "GET", "/api/v1/auth/session", nil, a)
		var session struct{ User map[string]any }
		parseJSON(t, rr, &session)
		if session.User["item_history"] != false || tz4101Me(t, srv, a)["item_history"] != false || tz4101Me(t, srv, other)["item_history"] != true {
			t.Error("session and profile must reflect each account's own preference")
		}
	})
}

func TestItemHistoryPrivate(t *testing.T) {
	srv := testServer(t)
	admin := bootstrapFirstUser(t, srv, "admin5196@example.test", "History")
	_, token := tz4101User(t, srv, "private5196")
	if tz4101Me(t, srv, token)["item_history"] != true {
		t.Error("profile missing default preference")
	}
	rr := doRequestWithCookie(srv, "GET", "/api/v1/admin/users", nil, admin)
	if rr.Code != 200 || !strings.Contains(rr.Body.String(), "private5196@example.com") || strings.Contains(rr.Body.String(), "item_history") {
		t.Error("admin list must show the user without item_history")
	}
}
