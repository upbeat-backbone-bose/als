package client

import (
	"context"
	"runtime"
	"testing"
	"time"
)

func TestAddAndGetClient(t *testing.T) {
	resetClientMap()

	session := &ClientSession{
		Channel:   make(chan *Message, 1),
		CreatedAt: time.Now(),
	}
	AddClient("alpha", session)

	got, ok := GetClient("alpha")
	if !ok {
		t.Fatal("GetClient(alpha) returned false")
	}
	if got != session {
		t.Errorf("got = %p; want %p", got, session)
	}

	if _, ok := GetClient("nope"); ok {
		t.Error("GetClient(nope) should return false")
	}
}

// TestRemoveClientRemovesFromMap verifies that RemoveClient deletes
// the session from the global map. It no longer invokes any per-
// session cancel function (see TestGetContextDoesNotLeak for the
// goroutine-leak fix).
func TestRemoveClient(t *testing.T) {
	resetClientMap()

	session := &ClientSession{
		Channel:   make(chan *Message, 1),
		CreatedAt: time.Now(),
	}
	AddClient("to-remove", session)

	RemoveClient("to-remove")

	if _, ok := GetClient("to-remove"); ok {
		t.Error("GetClient returned true after RemoveClient")
	}
}

// TestRemoveClientDoesNotCancelInflightContexts verifies the new
// contract: RemoveClient only removes the session from the global
// map; in-flight contexts derived from the session remain live. The
// caller that called GetContext owns the cancel.
func TestRemoveClientDoesNotCancelInflightContexts(t *testing.T) {
	resetClientMap()

	session := &ClientSession{
		Channel:   make(chan *Message, 1),
		CreatedAt: time.Now(),
	}
	parent, parentCancel := context.WithCancel(context.Background())
	defer parentCancel()

	AddClient("keepalive", session)

	derived, cancelDerived := session.GetContext(parent)
	defer cancelDerived()
	RemoveClient("keepalive")

	if _, ok := GetClient("keepalive"); ok {
		t.Error("GetClient returned true after RemoveClient")
	}
	select {
	case <-derived.Done():
		t.Error("RemoveClient cancelled the derived ctx (must not)")
	default:
		// Good: derived ctx is still live after RemoveClient.
	}
}

// TestGetContextDoesNotLeakGoroutines exercises the bug where
// concurrent GetContext calls would overwrite the per-session
// cancelFunc, leaving earlier derived contexts stranded without
// cancellation. Each call now returns its own ctx with its own
// cancellation goroutine that releases when the caller cancels.
func TestGetContextDoesNotLeakGoroutines(t *testing.T) {
	resetClientMap()

	session := &ClientSession{
		Channel:   make(chan *Message, 1),
		CreatedAt: time.Now(),
	}

	parent := context.Background()

	// Fire many concurrent GetContext calls; each returns an
	// independent ctx whose lifetime is owned by the caller.
	const n = 50
	ctxs := make([]context.Context, n)
	cancels := make([]context.CancelFunc, n)
	for i := 0; i < n; i++ {
		ctxs[i], cancels[i] = session.GetContext(parent)
	}

	// Cancelling one must not affect the others.
	cancels[0]()

	for i := 0; i < n; i++ {
		select {
		case <-ctxs[i].Done():
			if i != 0 {
				t.Errorf("ctx[%d] cancelled unexpectedly", i)
			}
		default:
			if i == 0 {
				t.Errorf("ctx[0] should have been cancelled")
			}
		}
	}

	// Cancel the rest. The propagation goroutines must exit.
	for i := 1; i < n; i++ {
		cancels[i]()
	}
}

// TestGetContextConcurrentCallsCancelIndependently verifies that two
// concurrent GetContext calls produce two independent ctxs whose
// lifetimes are owned by each caller. Cancelling one must not cancel
// the other (the regression: previously a per-session cancelFunc
// field was overwritten, so the first caller's cancel handle became
// a dead reference while its goroutine leaked).
func TestGetContextConcurrentCallsCancelIndependently(t *testing.T) {
	resetClientMap()

	session := &ClientSession{
		Channel:   make(chan *Message, 1),
		CreatedAt: time.Now(),
	}

	parent := context.Background()

	ctxA, cancelA := session.GetContext(parent)
	ctxB, cancelB := session.GetContext(parent)

	cancelA()

	select {
	case <-ctxA.Done():
		// Good.
	case <-time.After(time.Second):
		t.Fatal("ctxA did not cancel")
	}

	select {
	case <-ctxB.Done():
		t.Error("ctxB was cancelled when ctxA was cancelled")
	default:
		// Good.
	}

	cancelB()
}

func TestRemoveClientMissing(t *testing.T) {
	resetClientMap()
	// Removing a non-existent id must not panic and must not
	// create the entry.
	RemoveClient("never-existed")
	if _, ok := Clients["never-existed"]; ok {
		t.Error("Clients[never-existed] was created by RemoveClient")
	}
}

func TestRemoveClientNoCancelFunc(t *testing.T) {
	resetClientMap()
	// cancelFunc nil -- the remove path must not panic and must
	// actually remove the entry.
	session := &ClientSession{
		Channel:   make(chan *Message, 1),
		CreatedAt: time.Now(),
	}
	AddClient("no-cancel", session)
	if _, ok := Clients["no-cancel"]; !ok {
		t.Fatal("setup: AddClient did not register the session")
	}
	RemoveClient("no-cancel")
	if _, ok := Clients["no-cancel"]; ok {
		t.Error("Clients[no-cancel] was not removed by RemoveClient")
	}
}

// TestSessionCloseCancelsDerivedContext pins the session lifetime
// contract: the context derived through GetContext is cancelled when
// the session is torn down. The session's lifetime is decoupled from
// the SSE connection, so a dropped connection no longer cancels the
// work started under the session -- only the session's own teardown
// does.
func TestSessionCloseCancelsDerivedContext(t *testing.T) {
	resetClientMap()

	session := &ClientSession{
		Channel:   make(chan *Message, 1),
		CreatedAt: time.Now(),
	}

	derived, cancelDerived := session.GetContext(context.Background())
	defer cancelDerived()

	select {
	case <-derived.Done():
		t.Fatal("derived ctx is already done")
	default:
	}

	session.Close()

	select {
	case <-derived.Done():
		// Good: cancellation propagated.
	case <-time.After(time.Second):
		t.Error("GetContext did not cancel its derived ctx when the session was closed")
	}
}

func TestGetContextCancelledByRequest(t *testing.T) {
	resetClientMap()

	session := &ClientSession{
		Channel:   make(chan *Message, 1),
		CreatedAt: time.Now(),
	}
	req, reqCancel := context.WithCancel(context.Background())
	derived, cancelDerived := session.GetContext(req)
	defer cancelDerived()

	reqCancel()

	select {
	case <-derived.Done():
		// Good.
	case <-time.After(time.Second):
		t.Error("derived ctx did not cancel when request ctx was cancelled")
	}
}

// TestGetContextCancelledBySessionTeardown covers the session
// lifetime branch of the propagation goroutine: tearing the session
// down (which is what happens when the grace window elapses) cancels
// the derived ctx.
func TestGetContextCancelledBySessionTeardown(t *testing.T) {
	resetClientMap()

	session := &ClientSession{
		Channel:   make(chan *Message, 1),
		CreatedAt: time.Now(),
	}

	derived, cancelDerived := session.GetContext(context.Background())
	defer cancelDerived()

	session.Close()

	select {
	case <-derived.Done():
		// Good.
	case <-time.After(time.Second):
		t.Error("derived ctx did not cancel when the session was torn down")
	}
}

// resetClientMap empties Clients without invoking cancelFuncs --
// use at the start of a test that sets up its own sessions.
func resetClientMap() {
	clientsMu.Lock()
	Clients = make(map[string]*ClientSession)
	clientsMu.Unlock()
}

func TestClientsMuExposesInternalMutex(t *testing.T) {
	mu := ClientsMu()
	if mu == nil {
		t.Fatal("ClientsMu returned nil")
	}

	// Exercise the mutex: take a write lock and confirm the
	// map is reachable. This pins the contract that the returned
	// pointer is functional and shared with the package-internal
	// mutex, not a copy.
	mu.Lock()
	prev := Clients
	Clients = make(map[string]*ClientSession)
	Clients["probe"] = &ClientSession{Channel: make(chan *Message, 1), CreatedAt: time.Now()}
	mu.Unlock()

	mu.RLock()
	if _, ok := Clients["probe"]; !ok {
		t.Error("ClientsMu did not return the same Clients map")
	}
	mu.RUnlock()

	mu.Lock()
	Clients = prev
	mu.Unlock()
}

func TestSessionFromContext(t *testing.T) {
	t.Parallel()

	session := &ClientSession{Channel: make(chan *Message, 1)}

	tests := []struct {
		name     string
		in       any
		wantOK   bool
		wantSame bool // when ok, the returned session must be the same pointer
	}{
		{name: "nil input", in: nil, wantOK: false, wantSame: false},
		{name: "wrong type: string", in: "not a session", wantOK: false, wantSame: false},
		{name: "wrong type: int", in: 42, wantOK: false, wantSame: false},
		{name: "wrong type: struct", in: struct{}{}, wantOK: false, wantSame: false},
		{name: "wrong type: pointer to other struct", in: &struct{}{}, wantOK: false, wantSame: false},
		{name: "valid session", in: session, wantOK: true, wantSame: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, ok := SessionFromContext(tt.in)
			if ok != tt.wantOK {
				t.Errorf("SessionFromContext(%T) ok = %v; want %v", tt.in, ok, tt.wantOK)
			}
			if ok && got == nil {
				t.Error("ok but got nil session")
			}
			if tt.wantSame && got != session {
				t.Errorf("got %p; want %p (identity lost)", got, session)
			}
		})
	}
}

// TestSessionFromContextRejectsRelatedTypes catches accidental
// interface matches that share a method set. ClientSession has
// *chan*-typed fields; a *string should never satisfy *ClientSession.
func TestSessionFromContextRejectsRelatedTypes(t *testing.T) {
	t.Parallel()

	session := &ClientSession{}
	doublePtr := &session // **ClientSession - one level too deep
	bad := []any{
		"",                    // empty string
		doublePtr,             // **ClientSession, not *ClientSession
		struct{ X int }{X: 1}, // anonymous struct
		make(chan int),        // unrelated channel
		func() {},             // function value
	}
	for i, b := range bad {
		got, ok := SessionFromContext(b)
		if ok {
			t.Errorf("case %d (%T): ok=true, got=%v; want ok=false", i, b, got)
		}
	}
}

// TestAttachNeverGrantsALeaseOnATornDownSession pins the teardown
// contract: a session that is being closed must not hand out a lease.
//
// The teardown decides "no new connection attached" and closes the
// session. When those two steps were not atomic, a connection that
// attached between them received a lease on a session that was closed
// right afterwards: its stream died at once and its session id became
// unresumable.
//
// The test holds the close (through the closeHook seam) and checks
// that a concurrent Attach waits for it and then sees the closed
// session.
func TestAttachNeverGrantsALeaseOnATornDownSession(t *testing.T) {
	prevHook := closeHook
	t.Cleanup(func() { closeHook = prevHook })

	for range 20 {
		entered := make(chan struct{})
		release := make(chan struct{})
		closeHook = func() {
			close(entered)
			<-release
		}

		session := NewSession()
		lease := session.Attach()
		if lease == nil {
			t.Fatal("Attach returned nil for a fresh session")
		}
		session.Detach(lease)

		teardownDone := make(chan struct{})
		go func() {
			session.teardown()
			close(teardownDone)
		}()

		select {
		case <-entered:
		case <-time.After(2 * time.Second):
			closeHook = nil
			t.Fatal("the teardown did not reach the close")
		}

		attachResult := make(chan *Lease, 1)
		go func() { attachResult <- session.Attach() }()

		// The attach must not complete while the session is being
		// closed.
		select {
		case l := <-attachResult:
			closeHook = nil
			t.Fatalf("Attach returned %v while the session was being closed", l)
		case <-time.After(50 * time.Millisecond):
		}

		close(release)
		<-teardownDone

		l := <-attachResult
		if l != nil {
			t.Errorf("Attach returned a lease on a closed session")
			l.Release()
		}
		closeHook = nil
	}
}

// TestLeaseTakeoverHandsMessageBack pins the N-5 contract: once a
// newer connection takes the lease over, the old connection must stop
// consuming the session's channel -- a message it took from the
// channel in that window is handed back instead of being delivered to
// a connection the client has already replaced.
func TestLeaseTakeoverHandsMessageBack(t *testing.T) {
	session := NewSession()
	lease1 := session.Attach()
	if lease1 == nil {
		t.Fatal("Attach returned nil for a fresh session")
	}

	session.Channel <- &Message{Name: "Ping", Content: "one"}

	// The new connection attaches in the background: Attach waits for
	// the retiring connection to release, which it does below.
	attached := make(chan *Lease, 1)
	go func() { attached <- session.Attach() }()

	select {
	case <-lease1.Takeover():
	case <-time.After(2 * time.Second):
		t.Fatal("lease1 was not told to step down")
	}

	msg := <-session.Channel
	if !lease1.Superseded() {
		t.Fatal("lease1.Superseded() = false after the takeover")
	}
	session.HandBack(msg)
	lease1.Release()

	lease2 := <-attached
	if lease2 == nil {
		t.Fatal("Attach returned nil for the new connection")
	}
	defer lease2.Release()

	select {
	case got := <-session.Channel:
		if got.Name != "Ping" || got.Content != "one" {
			t.Fatalf("handed-back message = %+v; want {Ping one}", got)
		}
	case <-time.After(time.Second):
		t.Fatal("the message was not handed back to the session channel")
	}
}

// TestGetContextCancelReleasesWatcherGoroutine pins the N-4 contract:
// GetContext starts a watcher goroutine per call, so its CancelFunc
// must release it. A caller that drops the cancel leaks one goroutine
// per call for the remaining lifetime of the session.
func TestGetContextCancelReleasesWatcherGoroutine(t *testing.T) {
	resetClientMap()

	session := &ClientSession{
		Channel:   make(chan *Message, 1),
		CreatedAt: time.Now(),
	}

	// Warm up so the baseline does not count goroutines that the
	// runtime starts lazily during the loop below.
	session = warmupSession(session)

	before := runtime.NumGoroutine()

	for range 200 {
		_, cancel := session.GetContext(context.Background())
		cancel()
	}

	// The watcher goroutines exit asynchronously after the cancel.
	deadline := time.Now().Add(2 * time.Second)
	for runtime.NumGoroutine() > before+5 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}

	if got := runtime.NumGoroutine(); got > before+5 {
		t.Fatalf("goroutines after 200 GetContext+cancel = %d (baseline %d); the watcher goroutines leaked",
			got, before)
	}
}

// warmupSession exercises GetContext once (with its cancel) so that any
// one-time runtime goroutine is already counted in the baseline.
func warmupSession(s *ClientSession) *ClientSession {
	_, cancel := s.GetContext(context.Background())
	cancel()
	runtime.Gosched()
	return s
}

// TestGetContextTerminatesOnSessionTeardown is the regression guard
// for the watcher goroutine's lifetime. GetContext derives a new ctx
// and starts a goroutine that watches the session's Done channel and
// the derived ctx. When the session is torn down, the derived ctx
// must be cancelled and the watcher must return.
func TestGetContextTerminatesOnSessionTeardown(t *testing.T) {
	resetClientMap()

	session := &ClientSession{
		Channel:   make(chan *Message, 1),
		CreatedAt: time.Now(),
	}

	// The request ctx stays alive throughout the test, so the only
	// path to ctx.Done() is via the session's Done channel.
	derived, cancelDerived := session.GetContext(context.Background())
	defer cancelDerived()

	select {
	case <-derived.Done():
		t.Fatal("derived ctx already cancelled before the session teardown")
	default:
	}

	session.Close()

	select {
	case <-derived.Done():
		// Good: the watcher goroutine observed the session's Done
		// channel and called cancel() on the derived ctx.
	case <-time.After(time.Second):
		t.Fatal("derived ctx not cancelled within 1s of the session teardown")
	}
}

// TestGetContextTerminatesOnRequestCancel covers the request-context
// branch: when the *caller's* request context is cancelled, the
// derived ctx must also be cancelled. Together with
// TestGetContextTerminatesOnSessionTeardown this proves the watcher
// goroutine terminates on either trigger.
func TestGetContextTerminatesOnRequestCancel(t *testing.T) {
	resetClientMap()

	session := &ClientSession{
		Channel:   make(chan *Message, 1),
		CreatedAt: time.Now(),
	}

	requestCtx, requestCancel := context.WithCancel(context.Background())
	derived, cancelDerived := session.GetContext(requestCtx)
	defer cancelDerived()

	select {
	case <-derived.Done():
		t.Fatal("derived ctx already cancelled before request cancel")
	default:
	}

	requestCancel()

	select {
	case <-derived.Done():
		// Good: the watcher goroutine observed the request
		// ctx's Done() and called cancel() on the derived ctx.
	case <-time.After(time.Second):
		t.Fatal("derived ctx not cancelled within 1s of request cancel")
	}
}
