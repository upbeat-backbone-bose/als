package session

import (
	"sync"
	"time"

	"github.com/samlm0/als/v2/config"
)

// sessionRateWindow is the length of the fixed window the per-address
// session creation rate limit uses. The window is fixed (not sliding):
// a burst at the end of one window and the start of the next is allowed,
// which is the behaviour an operator expects from "30 per minute".
const sessionRateWindow = time.Minute

// rateWindowSweepThreshold is the number of tracked addresses above which
// the stale windows are swept. Without it the map would grow with every
// address that ever created a session.
const rateWindowSweepThreshold = 4096

// rateWindowSweepBudget is the number of windows the sweep may examine
// per call. The sweep must not turn every request into an O(n) scan: an
// attacker who rotates through many client addresses could otherwise
// make each request walk the whole map.
const rateWindowSweepBudget = 64

// rateWindowHardCap bounds the size of the tracker. When it is exceeded,
// the oldest window is evicted -- that address loses its counter and
// starts a fresh budget, which is a bounded loss: the cap exists to keep
// the memory footprint finite, not to be an accounting ledger.
const rateWindowHardCap = 8192

// rateClock is the clock the rate limiter reads. It is a test seam: tests
// move it forward to exercise the window expiry.
var rateClock = time.Now

// rateWindow is one address's creation counter inside a window.
type rateWindow struct {
	start time.Time
	count int
}

var (
	rateMu      sync.Mutex
	rateWindows = make(map[string]*rateWindow)
)

// resetRateLimiter clears the rate limiter state. Test-only.
func resetRateLimiter() {
	rateMu.Lock()
	defer rateMu.Unlock()
	rateWindows = make(map[string]*rateWindow)
}

// sessionRateLimit returns the effective number of new sessions one
// address may create per minute. A configuration that is not loaded falls
// back to the default; a limit of zero (or less) means unlimited.
func sessionRateLimit() int {
	cfg := configGetter()
	if cfg == nil {
		return config.DefaultSessionRateLimit
	}
	return cfg.SessionRateLimit
}

// maxSessions returns the effective cap of live sessions. A configuration
// that is not loaded falls back to the default; a cap of zero means
// unlimited.
func maxSessions() int {
	cfg := configGetter()
	if cfg == nil {
		return config.DefaultMaxSessions
	}
	return cfg.MaxSessions
}

// evictOldestRateWindow drops the oldest tracked window so that the
// tracker stays within rateWindowHardCap. The caller holds rateMu.
func evictOldestRateWindow() {
	var oldestKey string
	var oldestStart time.Time
	for key, w := range rateWindows {
		if oldestKey == "" || w.start.Before(oldestStart) {
			oldestKey = key
			oldestStart = w.start
		}
	}
	if oldestKey != "" {
		delete(rateWindows, oldestKey)
	}
}

// allowSessionCreation reports whether ip may create another session now
// and counts it.
//
// The window is fixed: it starts with the first creation of the window
// and lasts for sessionRateWindow. An address that created limit sessions
// inside the window is refused until the window elapses.
func allowSessionCreation(ip string) bool {
	limit := sessionRateLimit()
	if limit <= 0 {
		return true
	}

	now := rateClock()

	rateMu.Lock()
	defer rateMu.Unlock()

	// Drop the windows that are older than the current one, so the map
	// does not grow with every address that ever visited. The sweep is
	// bounded: it examines at most rateWindowSweepBudget entries per
	// call, so a large map cannot turn every request into a long scan.
	if len(rateWindows) > rateWindowSweepThreshold {
		examined := 0
		for key, w := range rateWindows {
			if examined >= rateWindowSweepBudget {
				break
			}
			examined++
			if now.Sub(w.start) >= sessionRateWindow {
				delete(rateWindows, key)
			}
		}
	}

	w, ok := rateWindows[ip]
	if !ok || now.Sub(w.start) >= sessionRateWindow {
		if len(rateWindows) >= rateWindowHardCap {
			evictOldestRateWindow()
		}
		rateWindows[ip] = &rateWindow{start: now, count: 1}
		return true
	}
	if w.count < limit {
		w.count++
		return true
	}
	return false
}
