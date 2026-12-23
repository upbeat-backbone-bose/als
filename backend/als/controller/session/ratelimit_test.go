package session

import (
	"testing"
	"time"

	"github.com/samlm0/als/v2/config"
)

// The rate limiter bounds how many sessions one address may create. It is
// the answer to "a single client can mint an unbounded number of
// sessions".

// TestAllowSessionCreationEnforcesTheLimit pins the counter: with a limit
// of 2 the third creation of the same address is refused.
func TestAllowSessionCreationEnforcesTheLimit(t *testing.T) {
	stubConfigGetter(t, &config.ALSConfig{SessionRateLimit: 2})
	resetRateLimiter()
	t.Cleanup(resetRateLimiter)

	now := time.Now()
	rateClock = func() time.Time { return now }
	t.Cleanup(func() { rateClock = time.Now })

	if !allowSessionCreation("1.2.3.4") {
		t.Fatal("the first creation was refused")
	}
	if !allowSessionCreation("1.2.3.4") {
		t.Fatal("the second creation was refused")
	}
	if allowSessionCreation("1.2.3.4") {
		t.Error("the third creation was allowed; the limit is 2")
	}
}

// TestAllowSessionCreationIsPerAddress pins that the limit is counted per
// address: another address has its own budget.
func TestAllowSessionCreationIsPerAddress(t *testing.T) {
	stubConfigGetter(t, &config.ALSConfig{SessionRateLimit: 2})
	resetRateLimiter()
	t.Cleanup(resetRateLimiter)

	now := time.Now()
	rateClock = func() time.Time { return now }
	t.Cleanup(func() { rateClock = time.Now })

	allowSessionCreation("1.2.3.4")
	allowSessionCreation("1.2.3.4")
	if allowSessionCreation("1.2.3.4") {
		t.Error("the third creation of the same address was allowed")
	}
	if !allowSessionCreation("5.6.7.8") {
		t.Error("another address was refused; the limit is counted per address")
	}
}

// TestAllowSessionCreationWindowExpires pins that the budget is restored
// once the window elapsed.
func TestAllowSessionCreationWindowExpires(t *testing.T) {
	stubConfigGetter(t, &config.ALSConfig{SessionRateLimit: 2})
	resetRateLimiter()
	t.Cleanup(resetRateLimiter)

	now := time.Now()
	rateClock = func() time.Time { return now }
	t.Cleanup(func() { rateClock = time.Now })

	allowSessionCreation("1.2.3.4")
	allowSessionCreation("1.2.3.4")
	if allowSessionCreation("1.2.3.4") {
		t.Fatal("the third creation was allowed; the limit is 2")
	}

	// Move the clock past the window.
	now = now.Add(sessionRateWindow + time.Second)
	if !allowSessionCreation("1.2.3.4") {
		t.Error("the creation was refused after the window elapsed")
	}
}

// TestAllowSessionCreationUnlimited pins that a limit of zero means
// unlimited: nothing is counted and nothing is refused.
func TestAllowSessionCreationUnlimited(t *testing.T) {
	stubConfigGetter(t, &config.ALSConfig{SessionRateLimit: 0})
	resetRateLimiter()
	t.Cleanup(resetRateLimiter)

	for i := range 100 {
		if !allowSessionCreation("1.2.3.4") {
			t.Fatalf("the creation #%d was refused; the limit is unlimited", i+1)
		}
	}
}

// TestEvictOldestRateWindow pins the hard-cap eviction: it drops the
// oldest window, leaving the newer ones alone.
func TestEvictOldestRateWindow(t *testing.T) {
	resetRateLimiter()
	t.Cleanup(resetRateLimiter)

	now := time.Now()
	rateMu.Lock()
	rateWindows["oldest"] = &rateWindow{start: now.Add(-2 * time.Minute), count: 3}
	rateWindows["middle"] = &rateWindow{start: now.Add(-time.Minute), count: 2}
	rateWindows["newest"] = &rateWindow{start: now, count: 1}
	evictOldestRateWindow()
	kept := map[string]bool{}
	for key := range rateWindows {
		kept[key] = true
	}
	rateMu.Unlock()

	if kept["oldest"] {
		t.Error("the oldest window was not evicted")
	}
	if !kept["middle"] || !kept["newest"] {
		t.Errorf("evictOldestRateWindow dropped a newer window; kept=%v", kept)
	}
}

// TestMaxSessionsReadsTheConfig pins the cap accessor.
func TestMaxSessionsReadsTheConfig(t *testing.T) {
	stubConfigGetter(t, &config.ALSConfig{MaxSessions: 7})
	if got := maxSessions(); got != 7 {
		t.Errorf("maxSessions() = %d; want 7", got)
	}

	// A configuration that is not loaded falls back to the default.
	prev := configGetter
	configGetter = func() *config.ALSConfig { return nil }
	t.Cleanup(func() { configGetter = prev })
	if got := maxSessions(); got != config.DefaultMaxSessions {
		t.Errorf("maxSessions() = %d; want the default %d", got, config.DefaultMaxSessions)
	}
}
