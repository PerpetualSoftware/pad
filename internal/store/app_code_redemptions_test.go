package store

import (
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestRedeemAppCode_Once(t *testing.T) {
	t.Parallel()
	s := testStore(t)

	exp := time.Now().UTC().Add(time.Minute)
	code1 := strings.Repeat("a", 64)
	code2 := strings.Repeat("b", 64)

	first, err := s.RedeemAppCode(code1, exp)
	if err != nil {
		t.Fatalf("first RedeemAppCode: %v", err)
	}
	if !first {
		t.Fatal("first RedeemAppCode returned false, want true")
	}

	second, err := s.RedeemAppCode(code1, exp)
	if err != nil {
		t.Fatalf("second RedeemAppCode: %v", err)
	}
	if second {
		t.Fatal("second RedeemAppCode returned true, want false")
	}

	other, err := s.RedeemAppCode(code2, exp)
	if err != nil {
		t.Fatalf("different code RedeemAppCode: %v", err)
	}
	if !other {
		t.Fatal("different code RedeemAppCode returned false, want true")
	}
}

func TestRedeemAppCode_Concurrent(t *testing.T) {
	t.Parallel()
	s := testStore(t)

	const workers = 16
	codeID := strings.Repeat("c", 64)
	exp := time.Now().UTC().Add(time.Minute)

	start := make(chan struct{})
	var wg sync.WaitGroup
	var wins atomic.Int32
	errs := make(chan error, workers)

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			redeemed, err := s.RedeemAppCode(codeID, exp)
			if err != nil {
				errs <- err
				return
			}
			if redeemed {
				wins.Add(1)
			}
		}()
	}

	close(start)
	wg.Wait()
	close(errs)

	for err := range errs {
		t.Errorf("concurrent RedeemAppCode error: %v", err)
	}
	if got := wins.Load(); got != 1 {
		t.Fatalf("concurrent RedeemAppCode wins = %d, want 1", got)
	}
}

func TestRedeemAppCode_Prune(t *testing.T) {
	t.Parallel()
	s := testStore(t)

	now := time.Now().UTC()
	staleCode := strings.Repeat("1", 64)
	freshCode := strings.Repeat("2", 64)
	triggerCode := strings.Repeat("3", 64)

	staleExp := now.Add(-AppCodeRedemptionRetention - time.Minute).Format(time.RFC3339)
	freshExp := now.Add(-(AppCodeRedemptionRetention - time.Minute)).Format(time.RFC3339)
	redeemedAt := now.Add(-AppCodeRedemptionRetention).Format(time.RFC3339)

	if _, err := s.db.Exec(
		s.q(`INSERT INTO app_code_redemptions (code_id, expires_at, redeemed_at) VALUES (?, ?, ?)`),
		staleCode, staleExp, redeemedAt,
	); err != nil {
		t.Fatalf("seed stale row: %v", err)
	}
	if _, err := s.db.Exec(
		s.q(`INSERT INTO app_code_redemptions (code_id, expires_at, redeemed_at) VALUES (?, ?, ?)`),
		freshCode, freshExp, redeemedAt,
	); err != nil {
		t.Fatalf("seed fresh row: %v", err)
	}

	redeemed, err := s.RedeemAppCode(triggerCode, now.Add(time.Minute))
	if err != nil {
		t.Fatalf("trigger RedeemAppCode: %v", err)
	}
	if !redeemed {
		t.Fatal("trigger RedeemAppCode returned false, want true")
	}

	var staleCount, freshCount int
	if err := s.db.QueryRow(
		s.q(`SELECT COUNT(*) FROM app_code_redemptions WHERE code_id = ?`),
		staleCode,
	).Scan(&staleCount); err != nil {
		t.Fatalf("count stale row: %v", err)
	}
	if staleCount != 0 {
		t.Errorf("stale row survived prune: count = %d, want 0", staleCount)
	}

	if err := s.db.QueryRow(
		s.q(`SELECT COUNT(*) FROM app_code_redemptions WHERE code_id = ?`),
		freshCode,
	).Scan(&freshCount); err != nil {
		t.Fatalf("count fresh row: %v", err)
	}
	if freshCount != 1 {
		t.Errorf("fresh row was pruned early: count = %d, want 1", freshCount)
	}
}
