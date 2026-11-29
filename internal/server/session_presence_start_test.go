package server

import (
	"fmt"
	"github.com/PerpetualSoftware/pad/internal/redisns"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type startPresence interface {
	StartState(userID, workerID, workspaceID string) (string, error)
	MarkStart(userID, workerID, workspaceID, playbookID string) error
	ClaimStartOffer(userID, workerID, workspaceID, playbookID string) (bool, error)
}

func testStartPresence(t *testing.T, p startPresence) {
	t.Helper()
	if err := p.MarkStart("u", "w", "ws", "pb"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ u, w, ws, want string }{{"u", "w", "ws", "pb"}, {"other", "w", "ws", ""}, {"u", "other", "ws", ""}, {"u", "w", "other", ""}} {
		got, err := p.StartState(tc.u, tc.w, tc.ws)
		if err != nil || got != tc.want {
			t.Fatalf("state %v: %q %v", tc, got, err)
		}
	}
	var count atomic.Int32
	var wg sync.WaitGroup
	for range 10 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ok, err := p.ClaimStartOffer("u", "w", "ws", "offer")
			if err != nil {
				t.Error(err)
			}
			if ok {
				count.Add(1)
			}
		}()
	}
	wg.Wait()
	if count.Load() != 1 {
		t.Fatalf("claims: %d", count.Load())
	}
	if ok, err := p.ClaimStartOffer("u", "w", "ws", "other"); err != nil || !ok {
		t.Fatalf("new designation: %v %v", ok, err)
	}
}
func TestSessionPresence_StartState(t *testing.T) {
	p, ok := any(NewMemorySessionPresence()).(startPresence)
	if !ok {
		t.Fatal("start presence missing")
	}
	testStartPresence(t, p)
}
func TestRedisSessionPresence_StartState(t *testing.T) {
	a, b, mr := newRedisPresencePair(t)
	p, ok := any(a).(startPresence)
	if !ok {
		t.Fatal("start presence missing")
	}
	testStartPresence(t, p)
	q := any(b).(startPresence)
	got, err := q.StartState("u", "w", "ws")
	if err != nil || got != "pb" {
		t.Fatalf("cross-instance: %s %v", got, err)
	}
	mr.FastForward(23 * time.Hour)
	if _, err := q.StartState("u", "w", "ws"); err != nil {
		t.Fatal(err)
	}
	if ok, err := q.ClaimStartOffer("u", "w", "ws", "offer"); err != nil || ok {
		t.Fatalf("repeat: %v %v", ok, err)
	}
	mr.FastForward(2 * time.Hour)
	got, err = q.StartState("u", "w", "ws")
	if err != nil || got != "pb" {
		t.Fatalf("read did not refresh: %s %v", got, err)
	}
	if ok, err := q.ClaimStartOffer("u", "w", "ws", "offer"); err != nil || ok {
		t.Fatalf("offer read did not refresh: %v %v", ok, err)
	}
	mr.FastForward(25 * time.Hour)
	got, err = q.StartState("u", "w", "ws")
	if err != nil || got != "" {
		t.Fatalf("expired: %s %v", got, err)
	}
	if ok, err := q.ClaimStartOffer("u", "w", "ws", "offer"); err != nil || !ok {
		t.Fatalf("expired claim: %v %v", ok, err)
	}
}
func TestSessionPresence_StartExpiryAndCap(t *testing.T) {
	m := NewMemorySessionPresence()
	now := time.Now()
	m.now = func() time.Time { return now }
	p, ok := any(m).(startPresence)
	if !ok {
		t.Fatal("start presence missing")
	}
	if err := p.MarkStart("u", "old", "ws", "pb"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 9999; i++ {
		now = now.Add(time.Millisecond)
		if err := p.MarkStart("u", fmt.Sprint(i), "ws", "pb"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := p.StartState("u", "old", "ws"); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Second)
	if err := p.MarkStart("u", "new", "ws", "pb"); err != nil {
		t.Fatal(err)
	}
	for worker, want := range map[string]string{"0": "", "old": "pb", "new": "pb"} {
		got, err := p.StartState("u", worker, "ws")
		if err != nil || got != want {
			t.Fatalf("%s: %s %v", worker, got, err)
		}
	}
	now = now.Add(23 * time.Hour)
	_, _ = p.StartState("u", "old", "ws")
	now = now.Add(2 * time.Hour)
	got, _ := p.StartState("u", "old", "ws")
	if got != "pb" {
		t.Fatal("read did not refresh")
	}
	now = now.Add(25 * time.Hour)
	got, _ = p.StartState("u", "old", "ws")
	if got != "" {
		t.Fatal("did not expire")
	}
}

func TestRedisSessionPresence_StartNamespace(t *testing.T) {
	a, _, mr := newRedisPresencePair(t)
	keys, err := redisns.Parse("start-instance")
	if err != nil {
		t.Fatal(err)
	}
	p := NewRedisSessionPresenceWithKeys(a.client, keys)
	t.Cleanup(p.Close)
	if err := p.MarkStart("u", "w", "ws", "pb"); err != nil {
		t.Fatal(err)
	}
	if _, err := p.ClaimStartOffer("u", "w", "ws", "pb"); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"pad:start-instance:start:u:w:ws", "pad:start-instance:start:u:w:ws:offer:pb"} {
		if !mr.Exists(key) {
			t.Fatalf("missing %s: %v", key, mr.Keys())
		}
	}
	if got, err := a.StartState("u", "w", "ws"); err != nil || got != "" {
		t.Fatalf("cross namespace: %s %v", got, err)
	}
}
