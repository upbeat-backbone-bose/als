package http

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/samlm0/als/v2/internal/testutil"
)

func TestCreateServer(t *testing.T) {
	s := CreateServer()
	if s == nil {
		t.Fatal("CreateServer returned nil")
	}
	if s.engine == nil {
		t.Error("engine is nil")
	}
	if s.listen != ":8080" {
		t.Errorf("listen = %q; want :8080", s.listen)
	}
}

func TestGetEngine(t *testing.T) {
	s := CreateServer()
	e := s.GetEngine()
	if e == nil {
		t.Fatal("GetEngine returned nil")
	}

	// Register a route through the returned engine, then dispatch a
	// request. This proves GetEngine returns the live engine.
	e.GET("/probe", func(c *gin.Context) { c.String(http.StatusOK, "ok") })

	req := httptest.NewRequest(http.MethodGet, "/probe", http.NoBody)
	w := httptest.NewRecorder()
	e.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("status = %d; want 200; body = %q", w.Code, w.Body.String())
	}
	if w.Body.String() != "ok" {
		t.Errorf("body = %q; want ok", w.Body.String())
	}
}

func TestSetListen(t *testing.T) {
	s := CreateServer()
	s.SetListen("127.0.0.1:9999")
	if s.listen != "127.0.0.1:9999" {
		t.Errorf("listen = %q; want 127.0.0.1:9999", s.listen)
	}
}

// TestStartReturnsErrorOnBadAddress confirms Start surfaces a bind
// error when the listen address is invalid.
func TestStartReturnsErrorOnBadAddress(t *testing.T) {
	s := CreateServer()
	s.SetListen("invalid-host:99999")

	errCh := make(chan error, 1)
	go func() { errCh <- s.Start() }()

	select {
	case err := <-errCh:
		if err == nil {
			t.Fatal("Start should fail for invalid listen address")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Start did not return within 3s")
	}
}

func TestShutdownWhenServerNotStarted(t *testing.T) {
	s := CreateServer()
	if err := s.Shutdown(context.Background()); err != nil {
		t.Errorf("Shutdown on non-started server: %v", err)
	}
}

func TestStartAndShutdown(t *testing.T) {
	s := CreateServer()
	s.SetListen("127.0.0.1:0")

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		if err := s.Start(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			t.Errorf("Start(): %v", err)
		}
	}()

	testutil.WaitFor(t, 5*time.Second, "httpServer set", func() bool {
		s.mu.Lock()
		ready := s.httpServer != nil
		s.mu.Unlock()
		return ready
	})

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	if err := s.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}

	wg.Wait()
}

// TestStartRejectsDoubleStart pins the contract that calling Start a
// second time returns an error instead of overwriting the first
// http.Server reference (which would orphan the first listener).
func TestStartRejectsDoubleStart(t *testing.T) {
	s := CreateServer()
	s.SetListen("127.0.0.1:0")

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		if err := s.Start(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			t.Errorf("first Start(): %v", err)
		}
	}()

	testutil.WaitFor(t, 5*time.Second, "first httpServer set", func() bool {
		s.mu.Lock()
		ready := s.httpServer != nil
		s.mu.Unlock()
		return ready
	})

	// Capture the first server reference so we can verify it is not
	// replaced by a subsequent double-Start attempt.
	s.mu.Lock()
	first := s.httpServer
	s.mu.Unlock()
	if first == nil {
		t.Fatal("httpServer not set after first Start")
	}

	// Second Start must return an error and must NOT replace first.
	err := s.Start()
	if err == nil {
		t.Fatal("second Start() returned nil; want error")
	}
	if !strings.Contains(err.Error(), "already started") {
		t.Errorf("second Start() error = %q; want it to contain %q", err.Error(), "already started")
	}
	s.mu.Lock()
	if s.httpServer != first {
		t.Error("second Start() replaced the first http.Server reference")
	}
	s.mu.Unlock()

	// Multiple consecutive double-Start attempts must all fail
	// consistently, not just the first one.
	for i := 0; i < 3; i++ {
		if err := s.Start(); err == nil {
			t.Errorf("attempt %d: double Start() returned nil; want error", i)
		}
	}
	s.mu.Lock()
	if s.httpServer != first {
		t.Error("repeated double Start() replaced the first http.Server reference")
	}
	s.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := s.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	wg.Wait()
}

// TestPprofNotRegisteredByDefault pins the contract that the Go pprof
// debug endpoints are NOT mounted unless the operator explicitly asks for
// them. The handlers leak the process command line (the absolute build
// path), the full goroutine stacks (dependency versions and module-cache
// layout) and a CPU-sampling knob whose "seconds" query parameter is
// attacker controlled -- an unauthenticated CPU burn on a public host.
func TestPprofNotRegisteredByDefault(t *testing.T) {
	s := CreateServer()

	for _, r := range s.engine.Routes() {
		if strings.HasPrefix(r.Path, "/debug/pprof") {
			t.Errorf("pprof route %q must not be registered by default", r.Method+" "+r.Path)
		}
	}

	req := httptest.NewRequest(http.MethodGet, "/debug/pprof/", http.NoBody)
	w := httptest.NewRecorder()
	s.engine.ServeHTTP(w, req)

	if w.Code != http.StatusNotFound {
		t.Errorf("GET /debug/pprof/ status = %d; want 404", w.Code)
	}
}

// TestPprofRegisteredWhenEnabled is the counterpart of
// TestPprofNotRegisteredByDefault: after an explicit opt-in the endpoints
// must actually serve, otherwise the opt-in would be pointless.
func TestPprofRegisteredWhenEnabled(t *testing.T) {
	s := CreateServer()
	s.EnablePprof()

	registered := false
	for _, r := range s.engine.Routes() {
		if r.Path == "/debug/pprof/" {
			registered = true
			break
		}
	}
	if !registered {
		t.Error("pprof index route was not registered after EnablePprof()")
	}

	req := httptest.NewRequest(http.MethodGet, "/debug/pprof/", http.NoBody)
	w := httptest.NewRecorder()
	s.engine.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("GET /debug/pprof/ status = %d; want 200", w.Code)
	}
}

// TestEnablePprofIsIdempotent guards the double-registration panic: gin
// panics when the same route is registered twice, and a panic during
// start-up would take the whole process down.
func TestEnablePprofIsIdempotent(t *testing.T) {
	s := CreateServer()
	s.EnablePprof()
	s.EnablePprof() // must not panic

	count := 0
	for _, r := range s.engine.Routes() {
		if r.Path == "/debug/pprof/" {
			count++
		}
	}
	if count != 1 {
		t.Errorf("pprof index route registered %d times; want 1", count)
	}
}

// TestServerNeverUsesDefaultServeMux guards a latent pprof exposure.
//
// Importing net/http/pprof registers its handlers on http.DefaultServeMux
// in an init() function, and that happens whether or not EnablePprof() was
// ever called. The als HTTP server must therefore never route to
// http.DefaultServeMux: if it did, /debug/pprof/* would be served even with
// ENABLE_PPROF unset and the opt-in gate would be silently bypassed.
func TestServerNeverUsesDefaultServeMux(t *testing.T) {
	s := CreateServer()
	s.SetListen("127.0.0.1:0")

	srv := newHTTPServer(s)
	if srv.Handler == nil {
		t.Fatal("http.Server has no Handler")
	}
	if srv.Handler == http.DefaultServeMux {
		t.Error("http.Server must not use http.DefaultServeMux: the net/http/pprof handlers are registered there")
	}
}

// TestWithMaxSecondsClampsTheQuery pins the upper bound on the pprof
// sampling duration. The standard library handlers apply no bound of their
// own, so without the clamp an enabled pprof endpoint would let an
// anonymous caller pin a profiler on the host for an arbitrary time.
//
// The middleware is exercised through a stub route rather than the real
// pprof endpoint: the real one would actually sample for the clamped
// duration. The stub reads the value the way the standard library reads
// it -- r.FormValue("seconds") -- so the test proves the handler sees
// the clamped value, not merely that the query string was rewritten.
//
// The float rows are the regression guard for the trace endpoint:
// pprof.Trace parses "seconds" with strconv.ParseFloat, so a literal
// like "1e9" is a valid duration for it even though strconv.Atoi
// rejects it. An integer-only guard let those literals through
// untouched, and /debug/pprof/trace?seconds=1e9 pinned the tracer for
// years.
func TestWithMaxSecondsClampsTheQuery(t *testing.T) {
	gin.SetMode(gin.TestMode)

	tests := []struct {
		name  string
		query string
		want  string
	}{
		{name: "above the bound is clamped", query: "seconds=999", want: "60"},
		{name: "at the bound is untouched", query: "seconds=60", want: "60"},
		{name: "below the bound is untouched", query: "seconds=5", want: "5"},
		{name: "float above the bound is clamped", query: "seconds=999.9", want: "60"},
		{name: "exponent above the bound is clamped", query: "seconds=1e3", want: "60"},
		{name: "huge exponent above the bound is clamped", query: "seconds=1e9", want: "60"},
		{name: "out of float range is clamped", query: "seconds=1e999", want: "60"},
		{name: "out of int range is clamped", query: "seconds=99999999999999999999", want: "60"},
		{name: "NaN is clamped", query: "seconds=NaN", want: "60"},
		{name: "infinity is clamped", query: "seconds=Inf", want: "60"},
		{name: "negative infinity is untouched", query: "seconds=-Inf", want: "-Inf"},
		{name: "negative is untouched", query: "seconds=-5", want: "-5"},
		{name: "zero is untouched", query: "seconds=0", want: "0"},
		{name: "not a number is untouched", query: "seconds=abc", want: "abc"},
		{name: "absent stays absent", query: "", want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var seen string
			r := gin.New()
			r.GET("/probe", withMaxSeconds(), func(c *gin.Context) {
				seen = c.Request.FormValue("seconds")
			})

			req := httptest.NewRequest(http.MethodGet, "/probe?"+tt.query, http.NoBody)
			r.ServeHTTP(httptest.NewRecorder(), req)

			if seen != tt.want {
				t.Errorf("seconds = %q; want %q", seen, tt.want)
			}
		})
	}
}

// TestWithMaxSecondsKeepsTheRawQuery pins that the clamp rewrites the
// "seconds" parameter alone.
//
// pprof.Symbol (GET) parses the RAW query string as a list of program
// counters, so a blanket re-encode of the query (url.Values.Encode)
// appends "=" to every valueless parameter and breaks the lookup. The
// clamp therefore copies every other parameter byte for byte.
func TestWithMaxSecondsKeepsTheRawQuery(t *testing.T) {
	gin.SetMode(gin.TestMode)

	var rawQuery, seconds string
	r := gin.New()
	r.GET("/probe", withMaxSeconds(), func(c *gin.Context) {
		rawQuery = c.Request.URL.RawQuery
		seconds = c.Request.FormValue("seconds")
	})

	req := httptest.NewRequest(http.MethodGet, "/probe?seconds=999&0x4011b0&debug=1", http.NoBody)
	r.ServeHTTP(httptest.NewRecorder(), req)

	if seconds != "60" {
		t.Errorf("seconds = %q; want %q", seconds, "60")
	}
	if want := "seconds=60&0x4011b0&debug=1"; rawQuery != want {
		t.Errorf("RawQuery = %q; want %q", rawQuery, want)
	}
}

// TestClampSecondsQueryClampsEverySpelling covers the percent-encoded
// spelling of the parameter: the standard library decodes the key, so
// "%73econds" is a valid "seconds" for r.FormValue and has to be clamped
// as well.
func TestClampSecondsQueryClampsEverySpelling(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{name: "plain parameter", in: "seconds=999", want: "seconds=60"},
		{name: "percent-encoded key", in: "%73econds=999", want: "seconds=60"},
		{name: "other parameters are copied", in: "seconds=999&0x4011b0", want: "seconds=60&0x4011b0"},
		{name: "a different parameter is untouched", in: "other=999", want: "other=999"},
		{name: "an empty query is untouched", in: "", want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := clampSecondsQuery(tt.in, 60); got != tt.want {
				t.Errorf("clampSecondsQuery(%q, 60) = %q; want %q", tt.in, got, tt.want)
			}
		})
	}
}

// TestPprofDeltaProfileRoutesAreClamped proves the clamp is wired to the
// whole pprof group, not only to the CPU-profile and the trace endpoint.
//
// The delta-profile handlers honour "seconds" as well: the standard
// library sleeps for the requested duration while holding a profile
// snapshot in memory. A value the standard library cannot parse at all
// ("1e9") is rejected outright with 400, which is fast.
//
// So an unclamped route answers 400 within milliseconds, while a clamped
// route is still sampling after a second. The assertion distinguishes
// the two without waiting for the full 60 second sampling window.
func TestPprofDeltaProfileRoutesAreClamped(t *testing.T) {
	gin.SetMode(gin.TestMode)

	// Lower the bound so the test neither waits 60 seconds nor leaves a
	// sampling goroutine behind after it returns. The bound is atomic, so
	// the restore below cannot race with the middleware's read while the
	// request is still in flight.
	prev := maxProfileSeconds.Load()
	maxProfileSeconds.Store(1)
	t.Cleanup(func() { maxProfileSeconds.Store(prev) })

	s := CreateServer()
	s.EnablePprof()

	done := make(chan int, 1)
	go func() {
		req := httptest.NewRequest(http.MethodGet, "/debug/pprof/heap?seconds=1e9", http.NoBody)
		w := httptest.NewRecorder()
		s.engine.ServeHTTP(w, req)
		done <- w.Code
	}()

	select {
	case code := <-done:
		t.Fatalf("GET /debug/pprof/heap?seconds=1e9 answered %d immediately; "+
			"the seconds clamp is not applied to the delta-profile routes", code)
	case <-time.After(300 * time.Millisecond):
		// Still sampling: the request was clamped instead of rejected.
	}

	// Drain the handler so the goroutine finishes inside this test rather
	// than outliving it with a profile snapshot held.
	select {
	case <-done:
	case <-time.After(15 * time.Second):
		t.Fatal("the clamped delta profile did not finish within 15s")
	}
}

// TestServerTimeoutsAreSet pins the contract that the http.Server built
// by (*Server).Start has non-zero timeouts on every field that protects
// against Slowloris-style attacks (read header hang, slow read, slow
// write, idle keep-alive). gosec G112 reports this as a vulnerability
// when any of these are zero. This test makes the requirement explicit
// and serves as the regression guard for B1 in audit/SPEC.md.
func TestServerTimeoutsAreSet(t *testing.T) {
	s := CreateServer()
	s.SetListen("127.0.0.1:0")

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		if err := s.Start(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			t.Errorf("Start(): %v", err)
		}
	}()

	testutil.WaitFor(t, 5*time.Second, "httpServer set", func() bool {
		s.mu.Lock()
		ready := s.httpServer != nil
		s.mu.Unlock()
		return ready
	})

	s.mu.Lock()
	srv := s.httpServer
	s.mu.Unlock()
	if srv == nil {
		t.Fatal("httpServer not set after Start")
	}

	if srv.ReadHeaderTimeout <= 0 {
		t.Errorf("ReadHeaderTimeout = %v; want > 0 (Slowloris defense)", srv.ReadHeaderTimeout)
	}
	if srv.ReadTimeout <= 0 {
		t.Errorf("ReadTimeout = %v; want > 0", srv.ReadTimeout)
	}
	if srv.WriteTimeout <= 0 {
		t.Errorf("WriteTimeout = %v; want > 0", srv.WriteTimeout)
	}
	if srv.IdleTimeout <= 0 {
		t.Errorf("IdleTimeout = %v; want > 0", srv.IdleTimeout)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := s.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	wg.Wait()
}
