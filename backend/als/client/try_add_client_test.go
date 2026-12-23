package client

import (
	"testing"
	"time"
)

// TryAddClient is the atomic gate in front of the global session map: it
// enforces the session cap and refuses to overwrite a live session.

// TestTryAddClientEnforcesTheCap pins the cap: with max=2 the third id is
// refused.
func TestTryAddClientEnforcesTheCap(t *testing.T) {
	clearClients()

	if !TryAddClient("a", NewSession(), 2) {
		t.Fatal("the first session was refused")
	}
	if !TryAddClient("b", NewSession(), 2) {
		t.Fatal("the second session was refused")
	}
	if TryAddClient("c", NewSession(), 2) {
		t.Error("the third session was accepted; the cap is 2")
	}

	clientsMu.RLock()
	defer clientsMu.RUnlock()
	if _, ok := Clients["c"]; ok {
		t.Error("the refused session was installed anyway")
	}
}

// TestTryAddClientUnlimitedCap pins that a cap of zero (or less) means
// unlimited.
func TestTryAddClientUnlimitedCap(t *testing.T) {
	clearClients()

	for _, id := range []string{"a", "b", "c", "d", "e"} {
		if !TryAddClient(id, NewSession(), 0) {
			t.Fatalf("the session %q was refused; the cap is unlimited", id)
		}
	}
	if !TryAddClient("f", NewSession(), -1) {
		t.Error("the session was refused; a negative cap means unlimited")
	}
}

// TestTryAddClientRefusesALiveSession pins that a live session is never
// overwritten: the id stays bound to its session.
func TestTryAddClientRefusesALiveSession(t *testing.T) {
	clearClients()

	first := NewSession()
	if !TryAddClient("a", first, 0) {
		t.Fatal("the first session was refused")
	}
	if TryAddClient("a", NewSession(), 0) {
		t.Error("a live session was overwritten")
	}

	clientsMu.RLock()
	defer clientsMu.RUnlock()
	if Clients["a"] != first {
		t.Error("the map entry was replaced")
	}
}

// TestTryAddClientReclaimsAnExpiredSession pins the reclaim: an expired
// entry no longer holds its id, so the id can be reused -- and the old
// session is closed, so the work running under it does not outlive it.
func TestTryAddClientReclaimsAnExpiredSession(t *testing.T) {
	clearClients()

	old := NewSession()
	old.mu.Lock()
	old.CreatedAt = time.Now().Add(-25 * time.Hour)
	old.mu.Unlock()
	Clients["a"] = old

	fresh := NewSession()
	if !TryAddClient("a", fresh, 1) {
		t.Fatal("the expired session did not release its id")
	}

	clientsMu.RLock()
	entry := Clients["a"]
	clientsMu.RUnlock()
	if entry != fresh {
		t.Error("the map entry was not replaced by the new session")
	}
	if !old.IsClosed() {
		t.Error("the expired session was not closed")
	}
}

// TestCloseIfExpiredRefusesAFreshSession pins the re-check the reclaim path
// relies on: a session that is still inside the expiry window (a
// connection attached in the meantime refreshed CreatedAt) must not be
// closed, and the caller must be told so.
func TestCloseIfExpiredRefusesAFreshSession(t *testing.T) {
	fresh := NewSession()
	if fresh.closeIfExpired() {
		t.Error("closeIfExpired closed a session that is not expired")
	}
	if fresh.IsClosed() {
		t.Error("a fresh session was closed")
	}

	old := NewSession()
	old.mu.Lock()
	old.CreatedAt = time.Now().Add(-25 * time.Hour)
	old.mu.Unlock()
	if !old.closeIfExpired() {
		t.Error("closeIfExpired did not close an expired session")
	}
	if !old.IsClosed() {
		t.Error("the expired session was not closed")
	}
}

// TestTryAddClientCountsTheReclaimedEntryOnce pins that the reclaimed
// entry does not count against the cap: the map holds one entry, not two.
func TestTryAddClientCountsTheReclaimedEntryOnce(t *testing.T) {
	clearClients()

	old := NewSession()
	old.mu.Lock()
	old.CreatedAt = time.Now().Add(-25 * time.Hour)
	old.mu.Unlock()
	Clients["a"] = old

	if !TryAddClient("a", NewSession(), 1) {
		t.Fatal("the expired session did not release its id")
	}
	if TryAddClient("b", NewSession(), 1) {
		t.Error("a second session was accepted; the cap is 1")
	}
}
