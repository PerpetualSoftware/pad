package billing

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// TASK-3577: the billing mode and the sidecar's offer.

func TestResolveMode(t *testing.T) {
	cases := []struct {
		name        string
		pad         string
		padSet      bool
		legacy      string
		legacySet   bool
		want        string
		wantWarning bool
	}{
		{"both unset: auto", "", false, "", false, ModeAuto, false},
		{"PAD_BILLING=auto", "auto", true, "", false, ModeAuto, false},
		{"PAD_BILLING=off", "off", true, "", false, ModeOff, false},
		{"PAD_BILLING trimmed, any case", " Off ", true, "", false, ModeOff, false},
		{"PAD_BILLING wins over the alias", "off", true, "true", true, ModeOff, false},
		{"PAD_BILLING unreadable: off", "yes", true, "", false, ModeOff, true},
		{"PAD_BILLING empty but set: off", "", true, "", false, ModeOff, true},
		{"alias true: auto", "", false, "true", true, ModeAuto, true},
		{"alias 1: auto", "", false, "1", true, ModeAuto, true},
		{"alias false: off", "", false, "false", true, ModeOff, true},
		{"alias empty but set: off", "", false, "", true, ModeOff, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, warning := ResolveMode(tc.pad, tc.padSet, tc.legacy, tc.legacySet)
			if got != tc.want || (warning != "") != tc.wantWarning {
				t.Fatalf("ResolveMode = %q, warning %q; want %q, warning %v", got, warning, tc.want, tc.wantWarning)
			}
		})
	}
}

type fetchFunc func(ctx context.Context) (*BillingConfig, error)

func (f fetchFunc) GetBillingConfig(ctx context.Context) (*BillingConfig, error) { return f(ctx) }

var served = &BillingConfig{
	Available: true,
	Intervals: []OfferInterval{
		{Interval: "monthly", LookupKey: "pad_pro_monthly", UnitAmount: 800, Currency: "usd"},
		{Interval: "annual", LookupKey: "pad_pro_annual", UnitAmount: 8000, Currency: "usd"},
	},
	TrialDays: 14,
}

func TestOfferCache_UnavailableUntilTheSidecarAnswers(t *testing.T) {
	c := NewOfferCache(fetchFunc(func(context.Context) (*BillingConfig, error) { return served, nil }))
	if c.Current().Available {
		t.Fatal("available before any fetch")
	}
	if wait := c.Refresh(context.Background()); wait != offerRefresh {
		t.Fatalf("next refresh in %v, want %v", wait, offerRefresh)
	}
	got := c.Current()
	if !got.Available || len(got.Intervals) != 2 || got.Intervals[0].UnitAmount != 800 || got.TrialDays != 14 {
		t.Fatalf("Current = %+v", got)
	}
}

// Fail closed: an error after a good answer takes the offer away, it does
// not keep showing a price nothing can currently sell.
func TestOfferCache_AFailedRefreshFailsClosed(t *testing.T) {
	fail := false
	c := NewOfferCache(fetchFunc(func(context.Context) (*BillingConfig, error) {
		if fail {
			return nil, errors.New("sidecar down")
		}
		return served, nil
	}))
	c.Refresh(context.Background())
	fail = true
	if wait := c.Refresh(context.Background()); wait != offerRetry {
		t.Fatalf("after a failure, next refresh in %v, want %v", wait, offerRetry)
	}
	if c.Current().Available {
		t.Fatal("still available after a failed refresh")
	}
}

func TestOfferCache_ServesTheSidecarsPrice(t *testing.T) {
	price := int64(800)
	c := NewOfferCache(fetchFunc(func(context.Context) (*BillingConfig, error) {
		return &BillingConfig{Available: true, Intervals: []OfferInterval{{Interval: "monthly", LookupKey: "k", UnitAmount: price, Currency: "USD"}}}, nil
	}))
	c.Refresh(context.Background())
	price = 1200
	c.Refresh(context.Background())
	got := c.Current()
	if got.Intervals[0].UnitAmount != 1200 || got.Intervals[0].Currency != "usd" {
		t.Fatalf("Current = %+v, want the new price, currency lowercased", got)
	}
}

func TestOfferCache_UnusableAnswersReadAsUnavailable(t *testing.T) {
	cases := map[string]*BillingConfig{
		"unavailable":            {Available: false, Intervals: served.Intervals},
		"available, no interval": {Available: true},
		"unknown interval":       {Available: true, Intervals: []OfferInterval{{Interval: "weekly", UnitAmount: 100, Currency: "usd"}}},
		"zero amount":            {Available: true, Intervals: []OfferInterval{{Interval: "monthly", UnitAmount: 0, Currency: "usd"}}},
		"no currency":            {Available: true, Intervals: []OfferInterval{{Interval: "monthly", UnitAmount: 800}}},
		"nil":                    nil,
	}
	for name, cfg := range cases {
		t.Run(name, func(t *testing.T) {
			c := NewOfferCache(fetchFunc(func(context.Context) (*BillingConfig, error) { return cfg, nil }))
			if wait := c.Refresh(context.Background()); wait != offerRetry {
				t.Fatalf("next refresh in %v, want the retry %v", wait, offerRetry)
			}
			if got := c.Current(); got.Available || len(got.Intervals) != 0 {
				t.Fatalf("Current = %+v, want unavailable", got)
			}
		})
	}
}

func TestOfferCache_DropsDuplicateAndBadIntervalsButKeepsGoodOnes(t *testing.T) {
	c := NewOfferCache(fetchFunc(func(context.Context) (*BillingConfig, error) {
		return &BillingConfig{Available: true, TrialDays: -3, Intervals: []OfferInterval{
			{Interval: "monthly", UnitAmount: 800, Currency: "usd"},
			{Interval: "monthly", UnitAmount: 1, Currency: "usd"},
			{Interval: "annual", UnitAmount: -1, Currency: "usd"},
		}}, nil
	}))
	c.Refresh(context.Background())
	got := c.Current()
	if !got.Available || len(got.Intervals) != 1 || got.Intervals[0].UnitAmount != 800 || got.TrialDays != 0 {
		t.Fatalf("Current = %+v", got)
	}
}

type offerWarning struct {
	Level     string   `json:"level"`
	Message   string   `json:"msg"`
	Rejected  []string `json:"rejected"`
	Accepted  []string `json:"accepted"`
	Available *bool    `json:"available"`
}

// Tests capturing the default logger must not run in parallel.
func captureOfferWarnings(t *testing.T) func() []offerWarning {
	t.Helper()
	var buf bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return func() []offerWarning {
		t.Helper()
		var warnings []offerWarning
		decoder := json.NewDecoder(bytes.NewReader(buf.Bytes()))
		for decoder.More() {
			var record offerWarning
			if err := decoder.Decode(&record); err != nil {
				t.Fatalf("decode log: %v", err)
			}
			if record.Level == "WARN" {
				warnings = append(warnings, record)
			}
		}
		return warnings
	}
}

func TestOfferCache_WarnsNamingEachRejectedInterval(t *testing.T) {
	warnings := captureOfferWarnings(t)
	c := NewOfferCache(fetchFunc(func(context.Context) (*BillingConfig, error) {
		return &BillingConfig{Available: true, Intervals: []OfferInterval{
			{Interval: "month", UnitAmount: 800, Currency: "usd"},
			{Interval: "year", UnitAmount: 8000, Currency: "usd"},
		}}, nil
	}))
	c.Refresh(context.Background())
	if got := c.Current(); got.Available || len(got.Intervals) != 0 {
		t.Fatalf("Current = %+v, want unavailable", got)
	}
	logs := warnings()
	if len(logs) != 1 {
		t.Fatalf("got %d warnings, want 1", len(logs))
	}
	want := []string{`interval "month" is not one checkout sells`, `interval "year" is not one checkout sells`}
	if !slices.Equal(logs[0].Rejected, want) {
		t.Errorf("rejected = %q, want %q", logs[0].Rejected, want)
	}
	if !slices.Equal(logs[0].Accepted, []string{"annual", "monthly"}) {
		t.Errorf("accepted = %q, want [annual monthly]", logs[0].Accepted)
	}
	if logs[0].Available == nil || *logs[0].Available {
		t.Errorf("warning must report available=false: %+v", logs[0])
	}
	if !strings.Contains(logs[0].Message, "billing is not offered") {
		t.Errorf("warning must explain billing is not offered: %q", logs[0].Message)
	}
}

func TestOfferCache_WarnsWhenSomeIntervalsAreDropped(t *testing.T) {
	warnings := captureOfferWarnings(t)
	c := NewOfferCache(fetchFunc(func(context.Context) (*BillingConfig, error) {
		return &BillingConfig{Available: true, Intervals: []OfferInterval{
			{Interval: "monthly", UnitAmount: 800, Currency: "usd"},
			{Interval: "weekly", UnitAmount: 200, Currency: "usd"},
			{Interval: "monthly", UnitAmount: 1, Currency: "usd"},
			{Interval: "annual", UnitAmount: 0, Currency: "usd"},
		}}, nil
	}))
	c.Refresh(context.Background())
	if got := c.Current(); !got.Available || len(got.Intervals) != 1 || got.Intervals[0].Interval != "monthly" || got.Intervals[0].UnitAmount != 800 {
		t.Fatalf("Current = %+v, want only the good monthly interval", got)
	}
	logs := warnings()
	if len(logs) != 1 {
		t.Fatalf("got %d warnings, want 1", len(logs))
	}
	want := []string{
		`interval "weekly" is not one checkout sells`,
		`interval "monthly" is a duplicate interval`,
		`interval "annual" has non-positive unit_amount`,
	}
	if !slices.Equal(logs[0].Rejected, want) {
		t.Errorf("rejected = %q, want %q", logs[0].Rejected, want)
	}
	if !slices.Equal(logs[0].Accepted, []string{"annual", "monthly"}) {
		t.Errorf("accepted = %q, want [annual monthly]", logs[0].Accepted)
	}
	if logs[0].Available == nil || !*logs[0].Available {
		t.Errorf("warning must report available=true: %+v", logs[0])
	}
}

func TestOfferCache_DoesNotRepeatTheSameWarning(t *testing.T) {
	warnings := captureOfferWarnings(t)
	bad := &BillingConfig{Available: true, Intervals: []OfferInterval{{Interval: "month", UnitAmount: 800, Currency: "usd"}}}
	cfg := bad
	var fetchErr error
	c := NewOfferCache(fetchFunc(func(context.Context) (*BillingConfig, error) { return cfg, fetchErr }))
	for range 3 {
		c.Refresh(context.Background())
	}
	if got := len(warnings()); got != 1 {
		t.Fatalf("after repeated bad answers: got %d warnings, want 1", got)
	}
	// A fetch error warns separately, but must not reset rejection deduplication.
	cfg, fetchErr = nil, errors.New("sidecar down")
	c.Refresh(context.Background())
	if logs := warnings(); len(logs) != 2 || len(logs[1].Rejected) != 0 {
		t.Fatalf("after fetch error: warnings = %+v, want rejection then fetch warning", logs)
	}
	cfg, fetchErr = bad, nil
	c.Refresh(context.Background())
	if got := len(warnings()); got != 2 {
		t.Fatalf("after error then same bad answer: got %d warnings, want 2", got)
	}
	cfg = served
	c.Refresh(context.Background())
	if got := len(warnings()); got != 2 {
		t.Fatalf("after clean answer: got %d warnings, want 2", got)
	}
	cfg = bad
	c.Refresh(context.Background())
	if logs := warnings(); len(logs) != 3 || !slices.Equal(logs[0].Rejected, logs[2].Rejected) {
		t.Fatalf("after recurrence: warnings = %+v, want two rejection warnings and one fetch warning", logs)
	}
}

func TestOfferCache_WarnsAgainWhenTheRejectionsChange(t *testing.T) {
	warnings := captureOfferWarnings(t)
	cfg := &BillingConfig{Available: true, Intervals: []OfferInterval{{Interval: "month", UnitAmount: 800, Currency: "usd"}}}
	c := NewOfferCache(fetchFunc(func(context.Context) (*BillingConfig, error) { return cfg, nil }))
	c.Refresh(context.Background())
	cfg = &BillingConfig{Available: true, Intervals: []OfferInterval{{Interval: "monthly", UnitAmount: 800, Currency: " \t"}}}
	c.Refresh(context.Background())
	logs := warnings()
	if len(logs) != 2 {
		t.Fatalf("got %d warnings, want 2", len(logs))
	}
	if !slices.Equal(logs[0].Rejected, []string{`interval "month" is not one checkout sells`}) ||
		!slices.Equal(logs[1].Rejected, []string{`interval "monthly" has empty currency`}) {
		t.Errorf("warnings must describe each changed rejection: %+v", logs)
	}
}

func TestOfferCache_UnavailableAnswerWarnsNothing(t *testing.T) {
	warnings := captureOfferWarnings(t)
	cfg := &BillingConfig{Available: false, Intervals: []OfferInterval{{Interval: "month", UnitAmount: 800, Currency: "usd"}}}
	c := NewOfferCache(fetchFunc(func(context.Context) (*BillingConfig, error) { return cfg, nil }))
	c.Refresh(context.Background())
	if got := len(warnings()); got != 0 {
		t.Fatalf("unavailable answer: got %d warnings, want 0", got)
	}
	// Positive control: only the sidecar's availability flag changes.
	cfg.Available = true
	c.Refresh(context.Background())
	if got := len(warnings()); got != 1 {
		t.Fatalf("available answer with the same bad intervals: got %d warnings, want 1", got)
	}
	cfg.Available = false
	c.Refresh(context.Background())
	if got := len(warnings()); got != 1 {
		t.Fatalf("unavailable answer after rejection: got %d warnings, want 1", got)
	}
	cfg.Available = true
	c.Refresh(context.Background())
	if got := len(warnings()); got != 2 {
		t.Fatalf("recurrence after unavailable answer: got %d warnings, want 2", got)
	}
}

func TestGetBillingConfig_SendsTheSecretAndFailsOnNon200(t *testing.T) {
	var gotSecret, gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotSecret, gotPath = r.Header.Get("X-Cloud-Secret"), r.URL.Path
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	_, err := NewCloudClient(srv.URL, "s3cret").GetBillingConfig(context.Background())
	var se *SidecarError
	if !errors.As(err, &se) || se.Status != http.StatusServiceUnavailable {
		t.Fatalf("err = %v, want a 503 SidecarError", err)
	}
	if gotSecret != "s3cret" || gotPath != "/billing/config" {
		t.Fatalf("request: secret %q path %q", gotSecret, gotPath)
	}
}

// The sidecar contract: GET /billing/config as pad-cloud's real handler
// shapes it (generated there by TestSidecarContract_BillingConfig and copied
// here), decoded by the real client.
func TestSidecarContract_BillingConfig(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("testdata", "sidecar_contract", "billing_config.json"))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	}))
	defer srv.Close()
	c := NewOfferCache(NewCloudClient(srv.URL, "secret"))
	c.Refresh(context.Background())
	got := c.Current()
	if !got.Available || len(got.Intervals) != 2 || got.TrialDays != 14 {
		t.Fatalf("Current = %+v", got)
	}
	m := got.Intervals[0]
	if m.Interval != "monthly" || m.LookupKey != "pad_pro_monthly" || m.UnitAmount != 800 || m.Currency != "usd" {
		t.Fatalf("monthly = %+v", m)
	}
	if a := got.Intervals[1]; a.Interval != "annual" || a.UnitAmount != 8000 {
		t.Fatalf("annual = %+v", a)
	}
}
