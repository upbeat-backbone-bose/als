package session

import (
	"bufio"
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/samlm0/als/v2/als/client"
	"github.com/samlm0/als/v2/config"
	"github.com/samlm0/als/v2/internal/testutil"
)

// stubConfigGetter replaces configGetter for the duration of t.
func stubConfigGetter(t *testing.T, cfg *config.ALSConfig) {
	t.Helper()
	prev := configGetter
	configGetter = func() *config.ALSConfig { return cfg }
	t.Cleanup(func() { configGetter = prev })
}

// resetSessions isolates a test from the sessions left behind by other
// tests: a disconnected session survives for the grace window, so the
// global map is not empty between tests.
func resetSessions(t *testing.T) {
	t.Helper()
	client.RemoveAllClients()
	t.Cleanup(client.RemoveAllClients)
	// The rate limiter counts the sessions of every address: without a
	// reset a test would inherit the budget of an earlier one.
	resetRateLimiter()
	t.Cleanup(resetRateLimiter)
}

// shortenGrace shortens the session grace window so a test can observe
// the teardown without waiting a minute.
func shortenGrace(t *testing.T, d time.Duration) {
	t.Helper()
	prev := client.StaleGrace
	client.StaleGrace = d
	t.Cleanup(func() { client.StaleGrace = prev })
}

func TestHandleSSEConfigEventOmitsInternalFields(t *testing.T) {
	gin.SetMode(gin.TestMode)

	cfg := &config.ALSConfig{
		ListenHost:             "127.0.0.1",
		ListenPort:             "8080",
		Location:               "Earth",
		PublicIPv4:             "1.2.3.4",
		PublicIPv6:             "::1",
		Iperf3StartPort:        30000,
		Iperf3EndPort:          31000,
		SpeedtestFileList:      []string{"1MB", "10MB"},
		SponsorMessage:         "hi",
		FeaturePing:            true,
		FeatureShell:           true,
		FeatureLibrespeed:      true,
		FeatureFileSpeedtest:   true,
		FeatureSpeedtestDotNet: true,
		FeatureIperf3:          true,
		FeatureMTR:             true,
		FeatureTraceroute:      true,
		FeatureIfaceTraffic:    true,
	}
	stubConfigGetter(t, cfg)

	router := gin.New()
	router.GET("/session", Handle)

	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()

	req := httptest.NewRequest(http.MethodGet, "/session", http.NoBody).WithContext(ctx)
	w := httptest.NewRecorder()

	done := make(chan struct{})
	go func() {
		router.ServeHTTP(w, req)
		close(done)
	}()
	<-done

	body := w.Body.String()

	// Headers: SSE
	if got := w.Header().Get("Content-Type"); !strings.HasPrefix(got, "text/event-stream") {
		t.Errorf("Content-Type = %q; want prefix text/event-stream", got)
	}

	// Parse SSE events; find the Config event and decode its data payload.
	cfgEvent := parseSSEEvent(t, body, "Config")
	if cfgEvent == "" {
		t.Fatalf("Config event not found in body:\n%s", body)
	}

	var got ClientConfig
	if err := json.Unmarshal([]byte(cfgEvent), &got); err != nil {
		t.Fatalf("Config event is not valid JSON: %v\npayload: %s", err, cfgEvent)
	}

	// Spot-check fields propagate from configGetter.
	if got.Location != "Earth" || got.PublicIPv4 != "1.2.3.4" || got.PublicIPv6 != "::1" {
		t.Errorf("Config event missing server info: %+v", got)
	}
	if !got.FeaturePing || !got.FeatureIperf3 {
		t.Errorf("Config event missing feature flags: %+v", got)
	}
	if got.SponsorMessage != "hi" {
		t.Errorf("SponsorMessage = %q; want hi", got.SponsorMessage)
	}
	if len(got.SpeedtestFileList) != 2 || got.SpeedtestFileList[0] != "1MB" {
		t.Errorf("SpeedtestFileList = %v; want [1MB 10MB]", got.SpeedtestFileList)
	}

	// Hard guarantee: no internal field appears anywhere in the response.
	for _, leaked := range []string{
		"listen_host", "listen_port",
		"iperf3_start_port", "iperf3_end_port",
	} {
		if strings.Contains(body, leaked) {
			t.Errorf("internal field %q leaked into SSE response:\n%s", leaked, body)
		}
	}
}

// TestHandleRegistersSessionAndRemovesAfterGrace pins the session
// lifetime contract: the session is registered while the connection is
// live, survives the disconnection for the grace window (so a
// reconnecting client can resume it), and is removed from the global
// map once the grace window elapses.
func TestHandleRegistersSessionAndRemovesAfterGrace(t *testing.T) {
	gin.SetMode(gin.TestMode)
	stubConfigGetter(t, &config.ALSConfig{})
	resetSessions(t)
	shortenGrace(t, 50*time.Millisecond)

	router := gin.New()
	router.GET("/session", Handle)

	parentCtx, parentCancel := context.WithCancel(context.Background())
	defer parentCancel()

	bodyBuf := &threadSafeBuffer{}
	w := &safeResponseRecorder{ResponseRecorder: httptest.NewRecorder(), buf: bodyBuf}

	done := make(chan struct{})
	go func() {
		defer close(done)
		router.ServeHTTP(w, reqWithCtx(parentCtx))
	}()

	// Phase 1: the session must be registered in the global map.
	testutil.WaitFor(t, time.Second, "Handle registered a session", func() bool {
		client.ClientsMu().RLock()
		defer client.ClientsMu().RUnlock()
		return len(client.Clients) > 0
	})

	// Phase 2: cancel the request and wait for the handler to return.
	// The session must still be there -- it outlives the connection.
	parentCancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Handle did not exit after ctx cancel")
	}

	client.ClientsMu().RLock()
	n := len(client.Clients)
	client.ClientsMu().RUnlock()
	if n != 1 {
		t.Fatalf("sessions in map = %d; want 1 (the session must survive the disconnect)", n)
	}

	// Phase 3: after the grace window the session is torn down and
	// removed from the map.
	testutil.WaitFor(t, 2*time.Second, "session removed after grace", func() bool {
		client.ClientsMu().RLock()
		defer client.ClientsMu().RUnlock()
		return len(client.Clients) == 0
	})

	if !strings.Contains(bodyBuf.String(), "event:SessionId") {
		t.Errorf("SessionId event missing from body: %s", bodyBuf.String())
	}
}

// TestHandleStreamsCustomEvent verifies that a message pushed onto
// the ClientSession channel after Handle has registered the session
// is delivered to the SSE response.
func TestHandleStreamsCustomEvent(t *testing.T) {
	gin.SetMode(gin.TestMode)
	stubConfigGetter(t, &config.ALSConfig{})
	resetSessions(t)

	router := gin.New()
	router.GET("/session", Handle)

	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()

	// Use a safe body wrapper since httptest.ResponseRecorder is not
	// safe for concurrent reads.
	bodyBuf := &threadSafeBuffer{}
	w := &safeResponseRecorder{ResponseRecorder: httptest.NewRecorder(), buf: bodyBuf}

	// Run the handler on a goroutine; once it has registered the
	// session, push a message through the channel and observe the
	// SSE body.
	done := make(chan struct{})
	go func() {
		defer close(done)
		router.ServeHTTP(w, reqWithCtx(ctx))
	}()

	// Wait until Handle has registered the session in the global map.
	var session *client.ClientSession
	testutil.WaitFor(t, time.Second, "Handle registered a session", func() bool {
		client.ClientsMu().RLock()
		defer client.ClientsMu().RUnlock()
		for _, s := range client.Clients {
			if s != nil {
				session = s
				return true
			}
		}
		return false
	})

	// Push a message. The handler picks it up and emits it as an SSE
	// event named after msg.Name.
	select {
	case session.Channel <- &client.Message{Name: "Ping", Content: "pong"}:
	case <-time.After(time.Second):
		t.Fatal("could not enqueue message -- channel full or session gone")
	}

	// Wait until the SSE body contains our event.
	testutil.WaitFor(t, time.Second, "Ping event streamed", func() bool {
		body := bodyBuf.String()
		return strings.Contains(body, "event:Ping") &&
			strings.Contains(body, "data:pong")
	})

	// Cancel to let the handler return.
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Handle did not exit after ctx cancel")
	}
}

// TestHandleExitsWhenChannelCloses covers the path where Handle
// receives a zero-value message on its channel (channel closed)
// and returns without writing further SSE events.
func TestHandleExitsWhenChannelCloses(t *testing.T) {
	gin.SetMode(gin.TestMode)
	stubConfigGetter(t, &config.ALSConfig{})
	resetSessions(t)

	r := gin.New()
	r.GET("/session", Handle)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	bodyBuf := &threadSafeBuffer{}
	w := &safeResponseRecorder{ResponseRecorder: httptest.NewRecorder(), buf: bodyBuf}

	done := make(chan struct{})
	go func() {
		defer close(done)
		r.ServeHTTP(w, reqWithCtx(ctx))
	}()

	// Wait for the session to be registered, then close its channel.
	var session *client.ClientSession
	testutil.WaitFor(t, time.Second, "Handle registered a session", func() bool {
		client.ClientsMu().RLock()
		defer client.ClientsMu().RUnlock()
		for _, s := range client.Clients {
			if s != nil {
				session = s
				return true
			}
		}
		return false
	})
	close(session.Channel)

	// Handle should observe the closed channel and return.
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Handle did not exit after channel close")
	}

	// SessionId and Config events must have been written before the
	// exit; the body must contain them.
	body := bodyBuf.String()
	if !strings.Contains(body, "event:SessionId") {
		t.Error("SessionId event missing")
	}
	if !strings.Contains(body, "event:Config") {
		t.Error("Config event missing")
	}
}

// threadSafeBuffer wraps bytes.Buffer with a mutex so the test thread
// can snapshot the SSE response body while the handler goroutine
// continues to write.
type threadSafeBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *threadSafeBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *threadSafeBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// safeResponseRecorder captures SSE writes through a thread-safe buffer
// while delegating other methods to the standard httptest recorder.
//
// Only Write and WriteString are wrapped. Other methods (Header, Code,
// Flush) still go to the embedded *httptest.ResponseRecorder, which is
// NOT safe for concurrent access. Tests using this wrapper must only
// assert on body content; do not assert on Header or Code after the
// handler goroutine has started writing.
type safeResponseRecorder struct {
	*httptest.ResponseRecorder
	buf *threadSafeBuffer
}

func (r *safeResponseRecorder) Write(p []byte) (int, error) { return r.buf.Write(p) }
func (r *safeResponseRecorder) WriteString(s string) (int, error) {
	return r.buf.Write([]byte(s))
}

func reqWithCtx(ctx context.Context) *http.Request {
	return httptest.NewRequest(http.MethodGet, "/session", http.NoBody).WithContext(ctx)
}

// parseSSEEvent scans a SSE-formatted body and returns the data payload of
// the named event. Fails the test if the event is not present.
func parseSSEEvent(t *testing.T, body, name string) string {
	t.Helper()
	scanner := bufio.NewScanner(strings.NewReader(body))
	scanner.Buffer(make([]byte, 1<<20), 1<<20)

	var (
		currentEvent string
		dataLines    []string
	)
	flush := func() {
		currentEvent = ""
		dataLines = nil
	}

	for scanner.Scan() {
		line := scanner.Text()
		switch {
		case strings.HasPrefix(line, "event:"):
			flush()
			currentEvent = strings.TrimPrefix(line, "event:")
		case strings.HasPrefix(line, "data:"):
			dataLines = append(dataLines, strings.TrimPrefix(line, "data:"))
		case line == "":
			if currentEvent == name {
				return strings.Join(dataLines, "\n")
			}
			currentEvent = ""
			dataLines = nil
		}
	}
	// Tolerate trailing event without blank-line separator.
	if currentEvent == name {
		return strings.Join(dataLines, "\n")
	}
	return ""
}

// TestHandleStreamsKeepaliveCommentFrames verifies that the SSE handler
// emits a comment frame (":keepalive\n\n") on a fixed cadence even when
// no client-side events are pushed through the channel. Browsers /
// EventSource ignore those lines, but the bytes still flow through
// the chunked stream, which keeps http.Server's WriteDeadline fresh
// and prevents proxy idle timeouts from closing the connection.
//
// We drive the cadence down to 20ms via keepaliveIntervalForTest so
// the test completes in well under a second. We also assert the SSE
// response was flushed with X-Accel-Buffering turned off so an
// upstream nginx-style proxy will not buffer the keepalive bytes.
func TestHandleStreamsKeepaliveCommentFrames(t *testing.T) {
	gin.SetMode(gin.TestMode)
	stubConfigGetter(t, &config.ALSConfig{})

	keepaliveIntervalForTest = 20 * time.Millisecond
	t.Cleanup(func() { keepaliveIntervalForTest = 0 })

	router := gin.New()
	router.GET("/session", Handle)

	// Run the handler with a timeout just slightly longer than the
	// span over which we expect several keepalive frames to arrive.
	ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()

	bodyBuf := &threadSafeBuffer{}
	w := &safeResponseRecorder{ResponseRecorder: httptest.NewRecorder(), buf: bodyBuf}

	done := make(chan struct{})
	go func() {
		defer close(done)
		router.ServeHTTP(w, reqWithCtx(ctx))
	}()
	<-done

	body := bodyBuf.String()

	// 250ms / 20ms = up to 12 ticks; allow plenty of slack.
	const minExpected = 3
	count := strings.Count(body, ":keepalive")
	if count < minExpected {
		t.Errorf("expected >= %d keepalive frames in body, got %d.\nbody:\n%s", minExpected, count, body)
	}

	// verify the proxy-bypass header is set so future proxies don't
	// sit on the keepalive frames.
	if got := w.Header().Get("X-Accel-Buffering"); got != "no" {
		t.Errorf(`X-Accel-Buffering = %q; want "no"`, got)
	}

	// keepalive bytes must still be interleaved with the regular SSE
	// prefix events, not in place of them.
	for _, want := range []string{"event:SessionId", "event:Config", "event:InterfaceCache"} {
		if !strings.Contains(body, want) {
			t.Errorf("expected %q in body; full body:\n%s", want, body)
		}
	}
}

// TestHandleResumeReusesSession verifies the resume path: a /session
// request carrying ?resume=<id>&token=<token> for a still-live session
// must reuse that id AND the very same session object -- same message
// channel, same lifetime. The old SSE handler is told to step down
// through the lease takeover; the session itself (and the work running
// under it) stays untouched.
//
// The token is part of the resume: it is the credential that proves the
// caller owns the session.
func TestHandleResumeReusesSession(t *testing.T) {
	gin.SetMode(gin.TestMode)
	stubConfigGetter(t, &config.ALSConfig{})
	resetSessions(t)

	// Short keepalive so the handlers actually unblock in test
	// time without us sleeping for the full 15s production value.
	keepaliveIntervalForTest = 20 * time.Millisecond
	t.Cleanup(func() { keepaliveIntervalForTest = 0 })

	router := gin.New()
	router.GET("/session", Handle)

	// --- 1st connection: open, capture the SessionId.
	firstBody := &threadSafeBuffer{}
	firstWriter := &safeResponseRecorder{ResponseRecorder: httptest.NewRecorder(), buf: firstBody}
	firstCtx, firstCancel := context.WithCancel(context.Background())
	defer firstCancel()

	firstDone := make(chan struct{})
	go func() {
		defer close(firstDone)
		router.ServeHTTP(firstWriter, reqWithCtx(firstCtx))
	}()

	// Wait for the first handler to publish its SessionId and its
	// resume token.
	var firstSessionID string
	var firstToken string
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		id := parseSSEEvent(t, firstBody.String(), "SessionId")
		token := parseSSEEvent(t, firstBody.String(), "SessionToken")
		if id != "" && token != "" {
			firstSessionID = id
			firstToken = token
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if firstSessionID == "" || firstToken == "" {
		firstCancel()
		<-firstDone
		t.Fatalf("first /session never emitted SessionId/SessionToken; body=%q", firstBody.String())
	}

	client.ClientsMu().RLock()
	firstEntry := client.Clients[firstSessionID]
	client.ClientsMu().RUnlock()
	if firstEntry == nil {
		firstCancel()
		<-firstDone
		t.Fatalf("Clients[%q] missing after the first /session", firstSessionID)
	}
	firstChannel := firstEntry.Channel

	// --- 2nd connection: ?resume=<originalID>.
	secondBody := &threadSafeBuffer{}
	secondWriter := &safeResponseRecorder{ResponseRecorder: httptest.NewRecorder(), buf: secondBody}
	secondCtx, secondCancel := context.WithCancel(context.Background())
	defer secondCancel()

	secondDone := make(chan struct{})
	go func() {
		defer close(secondDone)
		req := httptest.NewRequest(http.MethodGet, "/session?resume="+firstSessionID+"&token="+firstToken, http.NoBody).WithContext(secondCtx)
		router.ServeHTTP(secondWriter, req)
	}()

	// The first handler must observe ClientSession.Done() closing
	// and return promptly.
	select {
	case <-firstDone:
	case <-time.After(2 * time.Second):
		firstCancel()
		<-firstDone
		t.Fatal("first /session handler did not exit after resume; takeover via Done() failed")
	}

	// Wait for the second handler to publish its SessionId.
	var secondSessionID string
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if id := parseSSEEvent(t, secondBody.String(), "SessionId"); id != "" {
			secondSessionID = id
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if secondSessionID == "" {
		secondCancel()
		<-secondDone
		t.Fatalf("second /session?resume=... never emitted SessionId; body=%q", secondBody.String())
	}

	if secondSessionID != firstSessionID {
		t.Errorf("resume minted a new session id: first=%q second=%q; want equal", firstSessionID, secondSessionID)
	}

	// The map must still hold the session -- and it must be the very
	// same object the first connection used, so that the work running
	// under it keeps its channel.
	client.ClientsMu().RLock()
	entry, ok := client.Clients[firstSessionID]
	client.ClientsMu().RUnlock()
	if !ok {
		secondCancel()
		<-secondDone
		t.Fatalf("Clients[%q] missing after resume: the session entry was not preserved", firstSessionID)
	}
	if entry != firstEntry {
		secondCancel()
		<-secondDone
		t.Fatalf("resume replaced the session object; want the same pointer")
	}
	if entry.Channel != firstChannel {
		secondCancel()
		<-secondDone
		t.Errorf("resume replaced the message channel; want the same channel")
	}

	// Cancel the second request; the second handler exits. The
	// session survives the disconnect (grace window), so the map
	// entry is expected to be there for now.
	secondCancel()
	select {
	case <-secondDone:
	case <-time.After(2 * time.Second):
		t.Fatal("second /session handler did not exit on context cancel")
	}
}

// TestResumeDoesNotCancelInflightWork is the B-02 regression guard:
// the resume path must not cancel the work that is running under the
// session. Before the fix, the resume replaced the session object and
// cancelled the old SSE request context, which killed every long
// running operation (iperf3, librespeed upload, shell) the moment the
// client reconnected.
func TestResumeDoesNotCancelInflightWork(t *testing.T) {
	gin.SetMode(gin.TestMode)
	stubConfigGetter(t, &config.ALSConfig{})
	resetSessions(t)

	keepaliveIntervalForTest = 20 * time.Millisecond
	t.Cleanup(func() { keepaliveIntervalForTest = 0 })

	router := gin.New()
	router.GET("/session", Handle)

	firstBody := &threadSafeBuffer{}
	firstWriter := &safeResponseRecorder{ResponseRecorder: httptest.NewRecorder(), buf: firstBody}
	firstCtx, firstCancel := context.WithCancel(context.Background())
	defer firstCancel()

	firstDone := make(chan struct{})
	go func() {
		defer close(firstDone)
		router.ServeHTTP(firstWriter, reqWithCtx(firstCtx))
	}()

	var firstSessionID string
	var firstToken string
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		id := parseSSEEvent(t, firstBody.String(), "SessionId")
		token := parseSSEEvent(t, firstBody.String(), "SessionToken")
		if id != "" && token != "" {
			firstSessionID = id
			firstToken = token
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if firstSessionID == "" || firstToken == "" {
		firstCancel()
		<-firstDone
		t.Fatalf("first /session never emitted SessionId/SessionToken; body=%q", firstBody.String())
	}

	client.ClientsMu().RLock()
	entry := client.Clients[firstSessionID]
	client.ClientsMu().RUnlock()
	if entry == nil {
		t.Fatalf("Clients[%q] missing after the first /session", firstSessionID)
	}

	// A long running operation started under this session.
	sessionCtx, cancelSession := entry.GetContext(context.Background())
	defer cancelSession()
	workCtx, cancelWork := context.WithCancel(sessionCtx)
	defer cancelWork()

	// Reconnect with ?resume=<id>.
	secondBody := &threadSafeBuffer{}
	secondWriter := &safeResponseRecorder{ResponseRecorder: httptest.NewRecorder(), buf: secondBody}
	secondCtx, secondCancel := context.WithCancel(context.Background())
	defer secondCancel()

	secondDone := make(chan struct{})
	go func() {
		defer close(secondDone)
		req := httptest.NewRequest(http.MethodGet, "/session?resume="+firstSessionID+"&token="+firstToken, http.NoBody).WithContext(secondCtx)
		router.ServeHTTP(secondWriter, req)
	}()

	// Give the resumed handler time to take the session over.
	time.Sleep(200 * time.Millisecond)

	select {
	case <-workCtx.Done():
		t.Fatal("resume cancelled the in-flight work context")
	default:
		// Good: the long running operation survived the reconnect.
	}

	secondCancel()
	select {
	case <-secondDone:
	case <-time.After(2 * time.Second):
		t.Fatal("second /session handler did not exit on context cancel")
	}
}

// TestDisconnectKeepsSessionThenTearsDownAfterGrace pins the grace
// window: a dropped connection keeps the session (and the work under
// it) alive; once the window elapses the session is torn down, the
// in-flight context is cancelled and the session leaves the map.
func TestDisconnectKeepsSessionThenTearsDownAfterGrace(t *testing.T) {
	gin.SetMode(gin.TestMode)
	stubConfigGetter(t, &config.ALSConfig{})
	resetSessions(t)
	shortenGrace(t, 50*time.Millisecond)

	keepaliveIntervalForTest = 20 * time.Millisecond
	t.Cleanup(func() { keepaliveIntervalForTest = 0 })

	router := gin.New()
	router.GET("/session", Handle)

	bodyBuf := &threadSafeBuffer{}
	writer := &safeResponseRecorder{ResponseRecorder: httptest.NewRecorder(), buf: bodyBuf}
	ctx, cancel := context.WithCancel(context.Background())

	done := make(chan struct{})
	go func() {
		defer close(done)
		router.ServeHTTP(writer, reqWithCtx(ctx))
	}()

	var sessionID string
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if id := parseSSEEvent(t, bodyBuf.String(), "SessionId"); id != "" {
			sessionID = id
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if sessionID == "" {
		cancel()
		<-done
		t.Fatalf("/session never emitted SessionId; body=%q", bodyBuf.String())
	}

	client.ClientsMu().RLock()
	entry := client.Clients[sessionID]
	client.ClientsMu().RUnlock()
	if entry == nil {
		cancel()
		<-done
		t.Fatalf("Clients[%q] missing after /session", sessionID)
	}

	sessionCtx, cancelSession := entry.GetContext(context.Background())
	defer cancelSession()
	workCtx, cancelWork := context.WithCancel(sessionCtx)
	defer cancelWork()

	// Drop the connection.
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Handle did not exit after ctx cancel")
	}

	// The session is still alive right after the disconnect.
	client.ClientsMu().RLock()
	_, stillThere := client.Clients[sessionID]
	client.ClientsMu().RUnlock()
	if !stillThere {
		t.Fatal("session was removed immediately after the disconnect; want it kept for the grace window")
	}
	select {
	case <-workCtx.Done():
		t.Fatal("in-flight work was cancelled by the disconnect; want it kept alive")
	default:
	}

	// After the grace window the session is torn down.
	testutil.WaitFor(t, 2*time.Second, "session torn down after grace", func() bool {
		client.ClientsMu().RLock()
		defer client.ClientsMu().RUnlock()
		_, ok := client.Clients[sessionID]
		return !ok
	})

	select {
	case <-workCtx.Done():
		// Good: the teardown cancelled the in-flight work.
	case <-time.After(time.Second):
		t.Fatal("in-flight work was not cancelled by the session teardown")
	}
}

// TestHandleResumeUnknownIdCreatesNew covers the fallback: a
// ?resume=<id> for an id that no longer exists must mint a fresh
// UUID and install a new entry. The client cannot accidentally
// inherit a stale session.
func TestHandleResumeUnknownIdCreatesNew(t *testing.T) {
	gin.SetMode(gin.TestMode)
	stubConfigGetter(t, &config.ALSConfig{})

	keepaliveIntervalForTest = 20 * time.Millisecond
	t.Cleanup(func() { keepaliveIntervalForTest = 0 })

	router := gin.New()
	router.GET("/session", Handle)

	body := &threadSafeBuffer{}
	writer := &safeResponseRecorder{ResponseRecorder: httptest.NewRecorder(), buf: body}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan struct{})
	go func() {
		defer close(done)
		req := httptest.NewRequest(http.MethodGet, "/session?resume=definitely-not-a-live-id", http.NoBody).WithContext(ctx)
		router.ServeHTTP(writer, req)
	}()

	// Wait for the handler to publish its SessionId and then
	// cancel so it exits cleanly.
	var newID string
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if id := parseSSEEvent(t, body.String(), "SessionId"); id != "" {
			newID = id
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-done

	if newID == "" {
		t.Fatalf("/session?resume=unknown never emitted SessionId; body=%q", body.String())
	}
	if newID == "definitely-not-a-live-id" {
		t.Errorf("expected a fresh UUID, got the unknown resume id back: %q", newID)
	}

	// Cleanup so the test's leftover entry doesn't leak into
	// other tests in the package.
	client.RemoveClient(newID)
}

// TestHandleRateLimitsNewSessions pins the per-address creation rate
// limit: the second new session of the same address is refused with 429,
// while a resume of the live session still works (the limit applies to
// the creation, not to the resume).
func TestHandleRateLimitsNewSessions(t *testing.T) {
	gin.SetMode(gin.TestMode)
	stubConfigGetter(t, &config.ALSConfig{SessionRateLimit: 1, MaxSessions: 0})
	resetSessions(t)

	keepaliveIntervalForTest = 20 * time.Millisecond
	t.Cleanup(func() { keepaliveIntervalForTest = 0 })

	router := gin.New()
	router.GET("/session", Handle)

	first := startSessionStream(t, router, "")
	defer first.stop()

	// The second new session of the same address is refused. The request
	// carries a bounded context: should the server answer with a stream
	// instead of a refusal, the request must not block the test forever.
	refused := httptest.NewRecorder()
	refusedCtx, refusedCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer refusedCancel()
	router.ServeHTTP(refused, reqWithCtx(refusedCtx))

	if refused.Code != http.StatusTooManyRequests {
		t.Errorf("status = %d; want %d", refused.Code, http.StatusTooManyRequests)
	}
	if strings.Contains(refused.Body.String(), "SessionId") {
		t.Errorf("the refused request emitted a SessionId; body=%q", refused.Body.String())
	}
	var payload map[string]any
	if err := json.Unmarshal(refused.Body.Bytes(), &payload); err != nil {
		t.Fatalf("the refused response is not JSON: %v; body=%q", err, refused.Body.String())
	}
	if payload["success"] != false {
		t.Errorf("the refused response does not carry success=false; body=%q", refused.Body.String())
	}

	// The live session can still be resumed with its token: the limit
	// applies to the creation only.
	resumed := startSessionStream(t, router, "resume="+first.id+"&token="+first.token)
	defer resumed.stop()
	if resumed.id != first.id {
		t.Errorf("the resume minted a new session id: got %q, want %q", resumed.id, first.id)
	}
}

// TestHandleSessionCap pins the cap on live sessions: the second new
// session is refused with 503, and the request succeeds again once a
// session is released.
func TestHandleSessionCap(t *testing.T) {
	gin.SetMode(gin.TestMode)
	stubConfigGetter(t, &config.ALSConfig{SessionRateLimit: 0, MaxSessions: 1})
	resetSessions(t)

	keepaliveIntervalForTest = 20 * time.Millisecond
	t.Cleanup(func() { keepaliveIntervalForTest = 0 })

	router := gin.New()
	router.GET("/session", Handle)

	first := startSessionStream(t, router, "")
	defer first.stop()

	// A second session from another address hits the cap. The request
	// carries a bounded context: should the server answer with a stream
	// instead of a refusal, the request must not block the test forever.
	refused := httptest.NewRecorder()
	refusedCtx, refusedCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer refusedCancel()
	req := httptest.NewRequest(http.MethodGet, "/session", http.NoBody).WithContext(refusedCtx)
	req.RemoteAddr = "198.51.100.7:1234"
	router.ServeHTTP(refused, req)

	if refused.Code != http.StatusServiceUnavailable {
		t.Errorf("status = %d; want %d", refused.Code, http.StatusServiceUnavailable)
	}
	var payload map[string]any
	if err := json.Unmarshal(refused.Body.Bytes(), &payload); err != nil {
		t.Fatalf("the refused response is not JSON: %v; body=%q", err, refused.Body.String())
	}
	if payload["success"] != false {
		t.Errorf("the refused response does not carry success=false; body=%q", refused.Body.String())
	}
	if payload["error"] != "session limit reached" {
		t.Errorf("error = %v; want %q", payload["error"], "session limit reached")
	}

	// Releasing the first session makes room again.
	client.RemoveClient(first.id)

	after := startSessionStream(t, router, "")
	defer after.stop()
	if after.id == "" {
		t.Error("the session was not created after the cap was released")
	}
}

// TestHandleResumeExpiredIDReusesID pins the id reuse: a resume id whose
// session has expired is adopted by the new session, so the references the
// client holds stay valid. The old session is closed.
func TestHandleResumeExpiredIDReusesID(t *testing.T) {
	gin.SetMode(gin.TestMode)
	stubConfigGetter(t, &config.ALSConfig{SessionRateLimit: 0, MaxSessions: 0})
	resetSessions(t)

	keepaliveIntervalForTest = 20 * time.Millisecond
	t.Cleanup(func() { keepaliveIntervalForTest = 0 })

	router := gin.New()
	router.GET("/session", Handle)

	first := startSessionStream(t, router, "")
	// The handler exits; the session stays in the map for the grace
	// window, so the entry is still there when the id is resumed.
	first.stop()

	// Age the session past the expiry window. The helper takes the
	// session's own mutex -- the one that guards CreatedAt.
	if !client.AgeSessionForTest(first.id, 25*time.Hour) {
		t.Fatalf("Clients[%q] missing after the first /session", first.id)
	}
	client.ClientsMu().RLock()
	entry := client.Clients[first.id]
	client.ClientsMu().RUnlock()
	if entry == nil {
		t.Fatalf("Clients[%q] missing after the first /session", first.id)
	}

	second := startSessionStream(t, router, "resume="+first.id)
	defer second.stop()

	if second.id != first.id {
		t.Errorf("the expired resume id was not reused: got %q, want %q", second.id, first.id)
	}
	if second.token == first.token {
		t.Error("the new session reuses the expired session's resume token")
	}
	if !entry.IsClosed() {
		t.Error("the expired session was not closed when its id was reclaimed")
	}
}

// sessionStream is one open /session request in a test.
type sessionStream struct {
	// id is the session id the handler published.
	id string
	// token is the resume token the handler published.
	token string
	// done is closed when the handler returned.
	done chan struct{}
	// stop cancels the request and waits for the handler to exit.
	stop func()
}

// startSessionStream opens a /session request in the background and waits
// until the handler published its SessionId and its resume token.
func startSessionStream(t *testing.T, router *gin.Engine, query string) *sessionStream {
	t.Helper()

	body := &threadSafeBuffer{}
	writer := &safeResponseRecorder{ResponseRecorder: httptest.NewRecorder(), buf: body}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		url := "/session"
		if query != "" {
			url += "?" + query
		}
		req := httptest.NewRequest(http.MethodGet, url, http.NoBody).WithContext(ctx)
		router.ServeHTTP(writer, req)
	}()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		id := parseSSEEvent(t, body.String(), "SessionId")
		tok := parseSSEEvent(t, body.String(), "SessionToken")
		if id != "" && tok != "" {
			return &sessionStream{
				id:    id,
				token: tok,
				done:  done,
				stop: func() {
					cancel()
					select {
					case <-done:
					case <-time.After(2 * time.Second):
						t.Error("the /session handler did not exit on context cancel")
					}
				},
			}
		}
		time.Sleep(5 * time.Millisecond)
	}

	cancel()
	<-done
	t.Fatalf("/session?%s never emitted SessionId/SessionToken; body=%q", query, body.String())
	return nil
}

// TestNewSessionEmitsDistinctResumeToken pins that every fresh session
// gets its own resume token, and that the token is hex encoded.
func TestNewSessionEmitsDistinctResumeToken(t *testing.T) {
	gin.SetMode(gin.TestMode)
	stubConfigGetter(t, &config.ALSConfig{})
	resetSessions(t)

	keepaliveIntervalForTest = 20 * time.Millisecond
	t.Cleanup(func() { keepaliveIntervalForTest = 0 })

	router := gin.New()
	router.GET("/session", Handle)

	first := startSessionStream(t, router, "")
	defer first.stop()
	second := startSessionStream(t, router, "")
	defer second.stop()

	if first.token == second.token {
		t.Errorf("two sessions share the resume token %q", first.token)
	}
	for _, token := range []string{first.token, second.token} {
		if len(token) != 64 {
			t.Errorf("the resume token is %d characters long; want 64 (%q)", len(token), token)
		}
		if _, err := hex.DecodeString(token); err != nil {
			t.Errorf("the resume token %q is not hex: %v", token, err)
		}
	}

	// The token belongs to the session it was minted for.
	client.ClientsMu().RLock()
	entry := client.Clients[first.id]
	client.ClientsMu().RUnlock()
	if entry == nil {
		t.Fatalf("Clients[%q] missing after the first /session", first.id)
	}
	if entry.ResumeToken() != first.token {
		t.Errorf("the session reports the token %q; want %q", entry.ResumeToken(), first.token)
	}
}

// TestResumeWrongTokenDoesNotTakeOver pins the core of the resume token:
// a resume request that presents the wrong token must not take the live
// session over. The live session keeps its id, its token and its lease.
func TestResumeWrongTokenDoesNotTakeOver(t *testing.T) {
	gin.SetMode(gin.TestMode)
	stubConfigGetter(t, &config.ALSConfig{})
	resetSessions(t)

	keepaliveIntervalForTest = 20 * time.Millisecond
	t.Cleanup(func() { keepaliveIntervalForTest = 0 })

	router := gin.New()
	router.GET("/session", Handle)

	first := startSessionStream(t, router, "")
	defer first.stop()

	second := startSessionStream(t, router, "resume="+first.id+"&token=wrong")
	defer second.stop()

	if second.id == first.id {
		t.Errorf("a wrong token took the session over: the new session id is %q", second.id)
	}

	// The live session is untouched: same entry, same token.
	client.ClientsMu().RLock()
	entry, ok := client.Clients[first.id]
	client.ClientsMu().RUnlock()
	if !ok {
		t.Fatalf("Clients[%q] missing after the rejected resume", first.id)
	}
	if entry.ResumeToken() != first.token {
		t.Errorf("the live session reports the token %q; want %q", entry.ResumeToken(), first.token)
	}

	// The first handler was not superseded: it is still running.
	select {
	case <-first.done:
		t.Fatal("the first handler exited; the rejected resume took the lease over")
	default:
	}
}

// TestResumeMissingTokenStartsNewSession pins that a resume request
// without a token starts a new session and leaves the live one alone.
func TestResumeMissingTokenStartsNewSession(t *testing.T) {
	gin.SetMode(gin.TestMode)
	stubConfigGetter(t, &config.ALSConfig{})
	resetSessions(t)

	keepaliveIntervalForTest = 20 * time.Millisecond
	t.Cleanup(func() { keepaliveIntervalForTest = 0 })

	router := gin.New()
	router.GET("/session", Handle)

	first := startSessionStream(t, router, "")
	defer first.stop()

	second := startSessionStream(t, router, "resume="+first.id)
	defer second.stop()

	if second.id == first.id {
		t.Errorf("a resume without a token took the session over: the new session id is %q", second.id)
	}

	client.ClientsMu().RLock()
	entry, ok := client.Clients[first.id]
	client.ClientsMu().RUnlock()
	if !ok {
		t.Fatalf("Clients[%q] missing after the rejected resume", first.id)
	}
	if entry.ResumeToken() != first.token {
		t.Errorf("the live session reports the token %q; want %q", entry.ResumeToken(), first.token)
	}
}
