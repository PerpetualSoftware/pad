package server

import (
	"bytes"
	"fmt"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/PerpetualSoftware/pad/internal/store/storetest"
)

// BUG-5096: New built the rate limiters (each starting a cleanup goroutine)
// and then dropped them when PAD_DISABLE_RATE_LIMITS was set, so Stop could
// never reach them and they outlived the server.

// currentGoroutineID5096 reads the calling goroutine's id from the first
// line of its own stack ("goroutine N [running]:").
func currentGoroutineID5096(t *testing.T) int {
	t.Helper()
	buf := make([]byte, 64)
	buf = buf[:runtime.Stack(buf, false)]
	fields := strings.Fields(string(buf))
	if len(fields) < 2 || fields[0] != "goroutine" {
		t.Fatalf("unexpected stack header %q", buf)
	}
	id, err := strconv.Atoi(fields[1])
	if err != nil {
		t.Fatalf("parse goroutine id from %q: %v", buf, err)
	}
	return id
}

// rateLimiterCleanupsCreatedBy5096 counts live rate-limiter cleanup
// goroutines that goroutine creator started. It keys on the "created by
// ...newIPRateLimiter in goroutine N" line, not the top frame: a goroutine
// that has not run yet shows newIPRateLimiter.gowrap1 there, not
// (*ipRateLimiter).cleanup, and the cleanup is the only goroutine
// newIPRateLimiter starts.
func rateLimiterCleanupsCreatedBy5096(creator int) int {
	buf := make([]byte, 1<<16)
	for {
		n := runtime.Stack(buf, true)
		if n < len(buf) {
			buf = buf[:n]
			break
		}
		buf = make([]byte, 2*len(buf))
	}
	suffix := fmt.Sprintf("/internal/server.newIPRateLimiter in goroutine %d", creator)
	count := 0
	for _, block := range bytes.Split(buf, []byte("\n\n")) {
		for _, line := range strings.Split(string(block), "\n") {
			if strings.HasPrefix(line, "created by ") && strings.HasSuffix(line, suffix) {
				count++
				break
			}
		}
	}
	return count
}

func TestBUG5096_DisabledRateLimitsStartNoCleanupGoroutines(t *testing.T) {
	t.Setenv("PAD_DISABLE_RATE_LIMITS", "1")
	me := currentGoroutineID5096(t)
	srv := New(storetest.NewSQLite(t))
	t.Cleanup(srv.Stop)
	if srv.rateLimiters != nil {
		t.Errorf("rateLimiters = %p, want nil when PAD_DISABLE_RATE_LIMITS is set", srv.rateLimiters)
	}
	if n := rateLimiterCleanupsCreatedBy5096(me); n != 0 {
		t.Fatalf("New started %d rate-limiter cleanup goroutines with PAD_DISABLE_RATE_LIMITS set; nothing can stop them", n)
	}
}

// The control: with rate limits on, the scan does see the cleanup
// goroutines New starts, and Stop ends them.
func TestBUG5096_EnabledRateLimitsCleanupGoroutinesStopped(t *testing.T) {
	t.Setenv("PAD_DISABLE_RATE_LIMITS", "")
	me := currentGoroutineID5096(t)
	srv := New(storetest.NewSQLite(t))
	stopped := false
	t.Cleanup(func() {
		if !stopped {
			srv.Stop()
		}
	})
	if n := rateLimiterCleanupsCreatedBy5096(me); n == 0 {
		t.Fatal("found no rate-limiter cleanup goroutines after New with rate limits on; the scan cannot see them")
	}
	srv.Stop()
	stopped = true
	// Stop returns once each cleanup has run its deferred stopWg.Done, a
	// moment before the goroutine itself exits, so give them that moment.
	deadline := time.Now().Add(5 * time.Second)
	n := rateLimiterCleanupsCreatedBy5096(me)
	for n != 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
		n = rateLimiterCleanupsCreatedBy5096(me)
	}
	if n != 0 {
		t.Fatalf("%d rate-limiter cleanup goroutines remain after Stop", n)
	}
}
