package cli

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// Tests for named credential profiles (TASK-5255, #879).

const (
	profileURL      = "https://pad.example"
	profileOtherURL = "https://other.example"
)

// setProfileSelection fixes the three inputs that choose an identity. A nil
// flag means --profile was not given.
func setProfileSelection(t *testing.T, flag *string, envToken, envProfile string) {
	t.Helper()
	t.Setenv("PAD_TOKEN", envToken)
	t.Setenv("PAD_PROFILE", envProfile)
	ClearProfileFlag()
	t.Cleanup(ClearProfileFlag)
	if flag != nil {
		SetProfileFlag(*flag)
	}
}

func strPtr5255(s string) *string { return &s }

func tokenOf(c *Credentials) string {
	if c == nil {
		return ""
	}
	return c.Token
}

func credsFile(t *testing.T) string {
	t.Helper()
	path, err := CredentialsPath()
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func writeCredsBody(t *testing.T, body string) {
	t.Helper()
	path, err := CredentialsPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// saveProfiles writes one entry per name for url, token "tok-<name>".
func saveProfiles(t *testing.T, url string, names ...string) {
	t.Helper()
	if err := UpdateStore(func(s *CredentialStore) error {
		for _, n := range names {
			if err := s.SetProfile(url, n, &Credentials{Token: "tok-" + n}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("save profiles: %v", err)
	}
}

func TestProfiles_RoundTrip(t *testing.T) {
	setTempHome(t)
	setProfileSelection(t, nil, "", "")
	saveProfiles(t, profileURL+"/", "zed", "default", "Bot")
	saveProfiles(t, profileOtherURL, "bot")

	s, err := LoadStore()
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"default", "zed", "Bot"} {
		c := s.GetProfile(profileURL, n)
		if tokenOf(c) != "tok-"+n {
			t.Errorf("GetProfile(%q) = %+v, want tok-%s", n, c, n)
		} else if c.ServerURL != profileURL {
			t.Errorf("GetProfile(%q).ServerURL = %q", n, c.ServerURL)
		}
	}
	if c := s.GetProfile(profileURL, "bot"); c != nil {
		t.Errorf("names must be case-sensitive; bot resolved to %+v", c)
	}
	if c := s.GetProfile(profileOtherURL, "default"); c != nil {
		t.Errorf("the other server has no default, got %+v", c)
	}
	if got, want := s.ProfileNames(profileURL), []string{"default", "Bot", "zed"}; !reflect.DeepEqual(got, want) {
		t.Errorf("ProfileNames = %v, want %v", got, want)
	}
	if got, want := s.ProfileNames(profileOtherURL), []string{"bot"}; !reflect.DeepEqual(got, want) {
		t.Errorf("ProfileNames(other) = %v, want %v", got, want)
	}
	if body := credsFile(t); !strings.Contains(body, `"version": 3`) {
		t.Errorf("a file with named profiles must say version 3:\n%s", body)
	}
}

// oldCredentialStore is CredentialStore as every pad before named profiles
// declares it.
type oldCredentialStore struct {
	Version     int                     `json:"version"`
	Credentials map[string]*Credentials `json:"credentials"`
}

func TestProfiles_SingleProfileFileIsByteIdenticalToV2(t *testing.T) {
	setTempHome(t)
	setProfileSelection(t, nil, "", "")
	saveProfiles(t, profileURL, "default")
	want, err := json.MarshalIndent(oldCredentialStore{Version: 2, Credentials: map[string]*Credentials{
		profileURL: {ServerURL: profileURL, Token: "tok-default"},
	}}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if got := credsFile(t); got != string(want) {
		t.Errorf("file = %s\nwant %s", got, want)
	}
}

func TestProfiles_OlderPadStillReadsTheDefaultLogin(t *testing.T) {
	setTempHome(t)
	setProfileSelection(t, nil, "", "")
	saveProfiles(t, profileURL, "default", "bot")
	var old oldCredentialStore
	if err := json.Unmarshal([]byte(credsFile(t)), &old); err != nil {
		t.Fatal(err)
	}
	if got := tokenOf(old.Credentials[profileURL]); got != "tok-default" {
		t.Errorf("an older pad reads %q, want the default login", got)
	}
}

func TestProfiles_DeletingTheLastNamedReturnsToV2(t *testing.T) {
	setTempHome(t)
	setProfileSelection(t, nil, "", "")
	saveProfiles(t, profileURL, "default")
	before := credsFile(t)
	saveProfiles(t, profileURL, "bot")
	if err := UpdateStore(func(s *CredentialStore) error {
		s.DeleteProfile(profileURL, "bot")
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if got := credsFile(t); got != before {
		t.Errorf("file = %s\nwant %s", got, before)
	}
}

// A single-login file from years ago is the default login, whoever this
// command runs as.
func TestProfiles_V1MigratesIntoDefault(t *testing.T) {
	setTempHome(t)
	setProfileSelection(t, nil, "", "bot")
	writeCredsBody(t, `{"server_url":"`+profileURL+`","token":"v1","user_id":"u","email":"e","name":"n"}`)
	s, err := LoadStore()
	if err != nil {
		t.Fatal(err)
	}
	if got := tokenOf(s.GetProfile(profileURL, DefaultProfile)); got != "v1" {
		t.Errorf("default = %q, want the v1 token", got)
	}
	if c := s.Get(profileURL); c != nil {
		t.Errorf("the selected profile got the v1 login: %+v", c)
	}
}

func TestProfiles_ToleratesNilEntries(t *testing.T) {
	setTempHome(t)
	setProfileSelection(t, nil, "", "")
	writeCredsBody(t, `{"version":3,"credentials":{"`+profileURL+`":null},"profiles":{"`+profileURL+`":{"bot":null},"`+profileOtherURL+`":null}}`)
	s, err := LoadStore()
	if err != nil {
		t.Fatal(err)
	}
	if s.Get(profileURL) != nil || s.GetProfile(profileURL, "bot") != nil || s.GetProfile(profileOtherURL, "bot") != nil {
		t.Error("a null entry must read as no login")
	}
	if n := s.ProfileNames(profileURL); len(n) != 0 {
		t.Errorf("ProfileNames = %v, want none", n)
	}
	s.DeleteProfile(profileOtherURL, "bot")
	if err := s.SetProfile(profileOtherURL, "bot", &Credentials{Token: "t"}); err != nil {
		t.Fatal(err)
	}
	if err := UpdateStore(func(*CredentialStore) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if body := credsFile(t); strings.Contains(body, "profiles") || !strings.Contains(body, `"version": 2`) {
		t.Errorf("null profiles must not keep the file at version 3:\n%s", body)
	}
	var nilStore *CredentialStore
	if nilStore.GetProfile(profileURL, "bot") != nil || nilStore.ProfileNames(profileURL) != nil {
		t.Error("a nil store has no logins")
	}
	nilStore.DeleteProfile(profileURL, "bot")
}

func TestProfiles_MissingNeverFallsBack(t *testing.T) {
	setTempHome(t)
	setProfileSelection(t, nil, "", "")
	saveProfiles(t, profileURL, "default", "bot")
	setProfileSelection(t, strPtr5255("ghost"), "", "bot")
	s, err := LoadStore()
	if err != nil {
		t.Fatal(err)
	}
	if c := s.Get(profileURL); c != nil {
		t.Errorf("profile ghost has nothing saved, Get returned %+v", c)
	}
}

func TestValidateProfileName(t *testing.T) {
	for _, n := range []string{"default", "a", "9", "Bot.1_x-y", strings.Repeat("a", 64)} {
		if err := ValidateProfileName(n); err != nil {
			t.Errorf("%q refused: %v", n, err)
		}
	}
	for _, n := range []string{"", " ", " a", "a ", "-a", ".a", "_a", "a/b", "a b", "a\n", "é", "a;b", strings.Repeat("a", 65)} {
		err := ValidateProfileName(n)
		if err == nil {
			t.Errorf("%q accepted", n)
		} else if !strings.Contains(err.Error(), "invalid") {
			t.Errorf("%q: error %q must say invalid, which the MCP classifier reads", n, err)
		}
	}
}

func TestActiveProfile(t *testing.T) {
	for _, tc := range []struct {
		name    string
		flag    *string
		env     string
		want    string
		wantErr string
	}{
		{"nothing", nil, "", "default", ""},
		{"env", nil, "bot", "bot", ""},
		{"env is trimmed", nil, "  bot\n", "bot", ""},
		{"blank env is unset", nil, "   ", "default", ""},
		{"invalid env", nil, "a b", "", "PAD_PROFILE"},
		{"flag beats env", strPtr5255("me"), "bot", "me", ""},
		{"flag default beats env", strPtr5255("default"), "bot", "default", ""},
		{"flag beats an invalid env", strPtr5255("me"), "a b", "me", ""},
		{"empty flag", strPtr5255(""), "bot", "", "--profile"},
		{"flag is not trimmed", strPtr5255(" me"), "", "", "--profile"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setProfileSelection(t, tc.flag, "", tc.env)
			got, err := ActiveProfile()
			if got != tc.want || (err == nil) != (tc.wantErr == "") || (err != nil && !strings.Contains(err.Error(), tc.wantErr)) {
				t.Errorf("ActiveProfile() = %q, %v; want %q, error naming %q", got, err, tc.want, tc.wantErr)
			}
		})
	}
}

// With an unusable name there is no identity: reads find nothing and a save
// fails, rather than acting on the default login.
func TestInvalidActiveProfile_ReadsNothingAndCannotSave(t *testing.T) {
	setTempHome(t)
	setProfileSelection(t, nil, "", "")
	saveProfiles(t, profileURL, "default")
	before := credsFile(t)

	setProfileSelection(t, nil, "", "a b")
	s, err := LoadStore()
	if err != nil {
		t.Fatal(err)
	}
	if c := s.Get(profileURL); c != nil {
		t.Errorf("Get = %+v, want nil", c)
	}
	called := false
	err = UpdateStore(func(s *CredentialStore) error {
		called = true
		s.Set(profileURL, &Credentials{Token: "stray"})
		s.Delete(profileURL)
		return nil
	})
	if !errors.Is(err, ErrInvalidProfile) || called {
		t.Errorf("UpdateStore err = %v (callback ran: %v), want ErrInvalidProfile before the callback", err, called)
	}
	s.Set(profileURL, &Credentials{Token: "stray"})
	s.Delete(profileURL)
	if got := tokenOf(s.GetProfile(profileURL, DefaultProfile)); got != "tok-default" {
		t.Errorf("Set or Delete reached the default login: %q", got)
	}
	if err := s.Save(); !errors.Is(err, ErrInvalidProfile) {
		t.Errorf("Save err = %v, want ErrInvalidProfile", err)
	}
	if got := credsFile(t); got != before {
		t.Errorf("file changed: %s", got)
	}
	if err := s.SetProfile(profileURL, "a b", &Credentials{Token: "x"}); !errors.Is(err, ErrInvalidProfile) {
		t.Errorf("SetProfile err = %v, want ErrInvalidProfile", err)
	}
}

func TestProfileSelection_AuthorizationHeader(t *testing.T) {
	setTempHome(t)
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Values("Authorization")
		_, _ = w.Write([]byte(`{"id":"u"}`))
	}))
	defer srv.Close()
	setProfileSelection(t, nil, "", "")
	saveProfiles(t, srv.URL, "default", "bot", "me")

	for _, tc := range []struct {
		name       string
		flag       *string
		envToken   string
		envProfile string
		want       string
	}{
		{"nothing selected", nil, "", "", "tok-default"},
		{"PAD_PROFILE", nil, "", "bot", "tok-bot"},
		{"PAD_TOKEN beats PAD_PROFILE", nil, "env", "bot", "env"},
		{"flag beats PAD_PROFILE", strPtr5255("me"), "", "bot", "tok-me"},
		{"flag beats PAD_TOKEN", strPtr5255("me"), "env", "bot", "tok-me"},
		{"flag default beats PAD_TOKEN", strPtr5255("default"), "env", "bot", "tok-default"},
		{"missing flag profile", strPtr5255("ghost"), "", "", ""},
		{"missing flag profile under PAD_TOKEN", strPtr5255("ghost"), "env", "bot", ""},
		{"missing PAD_PROFILE", nil, "", "ghost", ""},
		{"empty flag", strPtr5255(""), "env", "bot", ""},
		{"invalid PAD_PROFILE", nil, "", "a b", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setProfileSelection(t, tc.flag, tc.envToken, tc.envProfile)
			c := NewClientFromURL(srv.URL)
			c.httpClient = srv.Client()
			got = []string{"no request"}
			if _, err := c.GetCurrentUser(); err != nil {
				t.Fatal(err)
			}
			var want []string
			if tc.want != "" {
				want = []string{"Bearer " + tc.want}
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("Authorization = %q, want %q", got, want)
			}
		})
	}
}

func TestAuthCommand(t *testing.T) {
	for _, tc := range []struct {
		name string
		flag *string
		env  string
		want string
	}{
		{"default", nil, "", "pad auth login"},
		{"flag", strPtr5255("bot"), "", "pad auth login --profile bot"},
		{"env", nil, "bot", "pad auth login --profile bot"},
		{"explicit default", strPtr5255("default"), "", "pad auth login"},
		// Here a bare `pad auth login` would sign in PAD_PROFILE's profile.
		{"explicit default over PAD_PROFILE", strPtr5255("default"), "bot", "pad auth login --profile default"},
		{"invalid", strPtr5255("a;b"), "", "pad auth login"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setProfileSelection(t, tc.flag, "", tc.env)
			if got := LoginCommand(); got != tc.want {
				t.Errorf("LoginCommand() = %q, want %q", got, tc.want)
			}
		})
	}
	setProfileSelection(t, strPtr5255("bot"), "", "")
	if got := AuthCommand("logout"); got != "pad auth logout --profile bot" {
		t.Errorf("AuthCommand(logout) = %q", got)
	}
	err := parseErrorBody(403, []byte(`{"error":{"code":"csrf_error","message":"x"}}`))
	if want := "Session authentication error. Run 'pad auth login --profile bot' to re-authenticate."; err.Error() != want {
		t.Errorf("csrf_error = %q, want %q", err, want)
	}
}
