package client

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"sync"
	"time"
)

const sessionExpireDuration = 24 * time.Hour

var (
	clientsMu sync.RWMutex
	Clients   = make(map[string]*ClientSession)
)

// StaleGrace is the window during which a session whose SSE connection
// has been dropped is kept alive, so that a client which reconnects
// (the browser's EventSource auto-reconnect) can resume the very same
// session -- and with it the long-running work that was started under
// that session. When the window elapses without a reconnect, the
// session is torn down: the contexts derived from it are cancelled and
// the session is removed from the global map.
//
// The production value is 60s; tests shorten it to exercise the
// teardown path.
var StaleGrace = 60 * time.Second

// leaseHandoverTimeout bounds how long Attach waits for the previous
// connection to release the shared message channel before it proceeds
// anyway. It only matters if the old handler is stuck in a blocking
// socket write; the session stays alive either way.
const leaseHandoverTimeout = 5 * time.Second

// ClientsMu exposes the package-internal mutex to tests in other
// packages that need to seed/inspect Clients without racing. Production
// code should use the higher-level helpers (AddClient, GetClient,
// RemoveExpiredClients, etc.) instead.
func ClientsMu() *sync.RWMutex { return &clientsMu }

// AgeSessionForTest backdates the session stored under id so that it looks
// expired to the expiry sweep, and reports whether the session was found.
//
// It takes the session's own mutex -- the one that guards CreatedAt -- so
// it stays consistent with the reads in expired() and the writes in
// Attach(). It exists for tests in other packages that need an expired
// session; production code must not use it.
func AgeSessionForTest(id string, age time.Duration) bool {
	clientsMu.RLock()
	session, ok := Clients[id]
	clientsMu.RUnlock()
	if !ok {
		return false
	}
	session.mu.Lock()
	session.CreatedAt = time.Now().Add(-age)
	session.mu.Unlock()
	return true
}

type Message struct {
	Name    string
	Content string
}

// Lease represents one SSE connection attached to a session. The
// session outlives its connections: a reconnecting client takes over
// the lease of the previous connection (which is told to step down)
// while the session itself -- and the work running under it -- stays
// untouched.
type Lease struct {
	takeover     chan struct{}
	released     chan struct{}
	takeoverOnce sync.Once
	releaseOnce  sync.Once
}

// Takeover returns a channel that is closed when a newer connection
// takes this lease over. The holder of the lease must stop using the
// session's message channel once this channel is closed.
func (l *Lease) Takeover() <-chan struct{} {
	return l.takeover
}

// Release reports that the holder of the lease has stopped using the
// session (its handler returned). A newer connection waits for this
// signal before it starts reading from the shared channel, so that two
// connections never consume the same messages.
func (l *Lease) Release() {
	l.releaseOnce.Do(func() { close(l.released) })
}

func (l *Lease) supersede() {
	l.takeoverOnce.Do(func() { close(l.takeover) })
}

// Superseded reports whether a newer connection has taken this lease
// over. A superseded connection must stop consuming the session's
// message channel: the messages belong to the new connection now.
func (l *Lease) Superseded() bool {
	select {
	case <-l.takeover:
		return true
	default:
		return false
	}
}

// ClientSession is the server-side identity of one client. It is
// deliberately decoupled from the SSE connection that carries its
// events: the session (and the long-running work started under it)
// survives a dropped connection and a resume reconnect.
type ClientSession struct {
	// Channel carries the server-side events to the connected client.
	// It is shared by every connection attached to this session.
	Channel chan *Message

	// CreatedAt is the moment the session was created. It is refreshed
	// on every attach, so a session that keeps reconnecting is not
	// mistaken for an expired one by the cleanup sweep.
	CreatedAt time.Time

	mu    sync.Mutex
	id    string
	lease *Lease
	timer *time.Timer

	// resumeToken is the secret a client has to present to resume this
	// session. It is generated once, at session creation, and never
	// changes: the session id alone is not a credential.
	resumeToken string

	// done is closed by Close to signal that the session has been torn
	// down. It is the session's lifetime signal: every context derived
	// through GetContext is cancelled when it is closed.
	done      chan struct{}
	initOnce  sync.Once
	closeOnce sync.Once
}

// NewSession creates a session with the standard channel capacity.
//
// The session also gets a resume token: a random secret that only reaches
// the client through the SSE stream of this very session. The session id
// alone is not a credential -- anybody who learns it could otherwise take
// over the session and read its events.
func NewSession() *ClientSession {
	return &ClientSession{
		Channel:     make(chan *Message, 64),
		CreatedAt:   time.Now(),
		resumeToken: newResumeToken(),
	}
}

// newResumeToken returns a random 256-bit secret, hex encoded.
//
// crypto/rand.Read never fails on the platforms this project supports (Go
// documents it as always succeeding); a failure would mean the process has
// no usable entropy source, and a session without a secret would be
// unresumable, so the generator panics instead of degrading.
func newResumeToken() string {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		panic("client: cannot read random bytes for the resume token: " + err.Error())
	}
	return hex.EncodeToString(buf)
}

// ResumeToken returns the secret a client has to present to resume this
// session. It is safe to call on a session without a secret (a bare struct
// literal): the empty string matches nothing.
func (c *ClientSession) ResumeToken() string {
	return c.resumeToken
}

// MatchesResumeToken reports whether token is this session's resume
// secret. A session without a secret (a bare struct literal) matches
// nothing.
func (c *ClientSession) MatchesResumeToken(token string) bool {
	if c.resumeToken == "" || token == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(c.resumeToken), []byte(token)) == 1
}

// ensureDone lazily creates the done channel. Idempotent and safe
// under concurrent first-callers thanks to initOnce. It keeps the
// "struct literal + AddClient" call sites working without changes.
func (c *ClientSession) ensureDone() {
	c.initOnce.Do(func() {
		c.done = make(chan struct{})
	})
}

// Done returns a channel that is closed when the session is torn down.
// Consumers (the SSE handler in particular) select on it to break out
// of their read loop when the session no longer exists.
func (c *ClientSession) Done() <-chan struct{} {
	c.ensureDone()
	return c.done
}

// IsClosed reports whether the session has already been torn down.
func (c *ClientSession) IsClosed() bool {
	select {
	case <-c.Done():
		return true
	default:
		return false
	}
}

// Attach registers a new connection with the session and returns its
// lease. The previous connection (if any) is told to step down and is
// waited for, so that only one connection reads from the shared
// channel at a time.
//
// Attach returns nil when the session has already been torn down; the
// caller must then start a fresh session.
func (c *ClientSession) Attach() *Lease {
	c.ensureDone()

	lease := &Lease{
		takeover: make(chan struct{}),
		released: make(chan struct{}),
	}

	c.mu.Lock()
	if c.IsClosed() {
		c.mu.Unlock()
		return nil
	}
	prev := c.lease
	c.lease = lease
	c.CreatedAt = time.Now()
	if c.timer != nil {
		c.timer.Stop()
		c.timer = nil
	}
	c.mu.Unlock()

	if prev != nil {
		prev.supersede()
		// Wait for the previous handler to stop reading from the
		// shared channel before this connection starts.
		select {
		case <-prev.released:
		case <-time.After(leaseHandoverTimeout):
		}
	}
	return lease
}

// Detach reports that the connection holding the lease has ended. When
// the lease is still the session's current one, the session enters the
// grace window: if no new connection attaches within StaleGrace, the
// session is torn down (in-flight work is cancelled and the session
// leaves the global map). A lease that has been superseded is ignored
// -- the session belongs to the newer connection by then.
func (c *ClientSession) Detach(lease *Lease) {
	if lease == nil {
		return
	}

	c.mu.Lock()
	if c.lease != lease {
		c.mu.Unlock()
		return
	}
	c.lease = nil
	if c.timer != nil {
		c.timer.Stop()
		c.timer = nil
	}
	grace := StaleGrace
	c.timer = time.AfterFunc(grace, func() { c.teardown() })
	c.mu.Unlock()
}

// teardown destroys the session: it cancels every context derived from
// it and removes it from the global map. It is a no-op when a new
// connection attached in the meantime.
func (c *ClientSession) teardown() {
	c.mu.Lock()
	if c.lease != nil {
		// A new connection took over while the grace timer was
		// running -- keep the session alive.
		c.mu.Unlock()
		return
	}
	if c.timer != nil {
		c.timer.Stop()
		c.timer = nil
	}
	id := c.id
	// Close the session while still holding the lock. A connection
	// that attaches in this window must see the closed session and
	// start a fresh one -- otherwise it would get a lease on a session
	// that this teardown closes right afterwards, and its stream would
	// die immediately while the session id became unresumable.
	c.closeLocked()
	c.mu.Unlock()

	if id == "" {
		return
	}
	clientsMu.Lock()
	if Clients[id] == c {
		delete(Clients, id)
	}
	clientsMu.Unlock()
}

// closeHook is a test-only seam: it runs inside the close, so a test
// can hold the close and observe how a concurrent Attach behaves.
var closeHook func()

// closeLocked closes the session's Done channel and stops its grace
// timer. The caller must hold c.mu, so that the close is atomic with
// the lease check that decides whether the session survives.
func (c *ClientSession) closeLocked() {
	c.ensureDone()
	if closeHook != nil {
		closeHook()
	}
	c.closeOnce.Do(func() { close(c.done) })
	if c.timer != nil {
		c.timer.Stop()
		c.timer = nil
	}
}

// Close tears the session down: the Done channel is closed, which
// cancels every context derived through GetContext. Subsequent calls
// are no-ops.
//
// The close happens under the session lock: a connection that attaches
// at the same time either gets the lease before the close (and the
// teardown then keeps the session alive) or sees the closed session
// and starts a fresh one.
func (c *ClientSession) Close() {
	c.mu.Lock()
	c.closeLocked()
	c.mu.Unlock()
}

// GetContext returns a derived context that is cancelled when either
// the caller's request context is cancelled or the session is torn
// down. The returned CancelFunc MUST be called when the work that uses
// the context is done: the watcher goroutine that propagates the
// session teardown lives until then, so a caller that drops the cancel
// leaks one goroutine per call for the lifetime of the session.
//
// The session's lifetime is deliberately NOT tied to the SSE
// connection: a dropped connection does not cancel the work started
// under this session, so a reconnecting client can pick it up again.
func (c *ClientSession) GetContext(requestCtx context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(requestCtx)
	done := c.Done()
	go func() {
		select {
		case <-done:
			cancel()
		case <-ctx.Done():
		}
	}()
	return ctx, cancel
}

// TrySend delivers a message to the connected client without blocking.
// It reports false when the session's channel is full.
func (c *ClientSession) TrySend(msg *Message) bool {
	select {
	case c.Channel <- msg:
		return true
	default:
		return false
	}
}

// HandBack returns a message to the session's channel so the next
// connection can deliver it. It is used when a connection takes a
// message from the channel just as its lease is superseded: delivering
// it from a connection the client already replaced would lose it.
//
// The message goes to the tail of the channel, so it can be delivered
// after the events that were already queued behind it: a Ping handed
// back after a queued PingEnd reaches the browser in the wrong order.
// The event is not lost -- that is the property this call protects --
// but a strictly ordered stream would need a per-session message
// queue with sequence numbers instead of a plain channel.
func (c *ClientSession) HandBack(msg *Message) {
	select {
	case c.Channel <- msg:
	case <-time.After(time.Second):
		// The channel stayed full for a whole second: the session is
		// gone or nobody is draining it. Dropping is better than
		// blocking the retiring handler.
	}
}

// SessionFromContext extracts the ClientSession previously stored under
// the "clientSession" key by the session middleware. It returns the
// session and true on success, or (nil, false) if the value is missing
// or has an unexpected type. Callers should treat the false case as a
// programming error (middleware not installed) and return 500.
func SessionFromContext(v any) (*ClientSession, bool) {
	s, ok := v.(*ClientSession)
	return s, ok
}

// AddClient installs the session under id and records the id on the
// session so that a later teardown can remove it from the map again.
func AddClient(id string, session *ClientSession) {
	clientsMu.Lock()
	defer clientsMu.Unlock()
	Clients[id] = session

	session.mu.Lock()
	session.id = id
	session.mu.Unlock()
}

// TryAddClient installs session under id when the caller may create a new
// session: it refuses when a live session already holds id, or when limit > 0
// and the map is at limit entries (limit <= 0 = unlimited). An expired entry
// under id is reclaimed (it can no longer be resumed and is closed) so the
// id can be reused.
//
// The check and the insertion happen under one lock, so two concurrent
// callers cannot both pass the cap check and blow past it.
func TryAddClient(id string, session *ClientSession, limit int) bool {
	clientsMu.Lock()
	defer clientsMu.Unlock()

	existing, exists := Clients[id]
	// An expired session can no longer be resumed, so its id is free to
	// be reused. The entry is closed and dropped below.
	reclaim := exists && existing.expired()
	if exists && !reclaim {
		return false
	}

	count := len(Clients)
	if reclaim {
		count--
	}
	if limit > 0 && count >= limit {
		return false
	}

	if reclaim {
		// The expiry verdict above is a snapshot: a connection that
		// attached in between refreshed CreatedAt and the session is
		// back in use. Re-check and close under the session lock, so a
		// live session is never closed by mistake.
		if !existing.closeIfExpired() {
			return false
		}
		delete(Clients, id)
	}

	Clients[id] = session

	session.mu.Lock()
	session.id = id
	session.mu.Unlock()
	return true
}

// closeIfExpired closes the session when it is still past the expiry
// window and reports whether it closed it.
//
// The check and the close happen under the session lock, so a connection
// that attaches in between (Attach refreshes CreatedAt) is never closed by
// mistake.
func (c *ClientSession) closeIfExpired() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if time.Since(c.CreatedAt) <= sessionExpireDuration {
		return false
	}
	c.closeLocked()
	return true
}

func GetClient(id string) (*ClientSession, bool) {
	clientsMu.RLock()
	defer clientsMu.RUnlock()
	session, ok := Clients[id]
	if ok && session.expired() {
		return nil, false
	}
	return session, ok
}

// expired reports whether the session is older than the expiry
// window. Access to CreatedAt is guarded by the session's own mutex
// because Attach refreshes it.
func (c *ClientSession) expired() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return time.Since(c.CreatedAt) > sessionExpireDuration
}

// RemoveClient deletes the session from the global map. It does NOT
// cancel any in-flight contexts derived from this session: the caller
// that called GetContext owns the returned context and is expected to
// defer its cancel.
//
// The session teardown is a separate step (see ClientSession.Close):
// it is triggered by the grace timer or by RemoveExpiredClients, and
// it is the only thing that cancels the in-flight contexts of a
// session. RemoveClient just drops the map entry -- a session that is
// still referenced by a live connection keeps working.
func RemoveClient(id string) {
	clientsMu.Lock()
	defer clientsMu.Unlock()
	delete(Clients, id)
}

// RemoveAllClients empties the global Clients map. Test-only: used
// to isolate tests that broadcast, since the package-level map is
// otherwise shared across the test binary. Holding the write lock
// is required to avoid racing with AddClient, RemoveClient, and
// any code that iterates the map under clientsMu.
func RemoveAllClients() {
	clientsMu.Lock()
	defer clientsMu.Unlock()
	Clients = make(map[string]*ClientSession)
}

// RemoveExpiredClients deletes sessions older than sessionExpireDuration
// from the global map and tears them down, so that the work running
// under an abandoned session does not outlive it.
func RemoveExpiredClients() int {
	clientsMu.Lock()
	defer clientsMu.Unlock()
	removed := 0
	for id, session := range Clients {
		if session.expired() {
			delete(Clients, id)
			removed++
			session.Close()
		}
	}
	return removed
}

func SnapshotClients() []*ClientSession {
	clientsMu.RLock()
	defer clientsMu.RUnlock()
	list := make([]*ClientSession, 0, len(Clients))
	for _, c := range Clients {
		list = append(list, c)
	}
	return list
}

func BroadCastMessage(name, content string) {
	msg := &Message{
		Name:    name,
		Content: content,
	}
	for _, client := range SnapshotClients() {
		client.TrySend(msg)
	}
}
