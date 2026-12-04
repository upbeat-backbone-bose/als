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
// The handler is exercised through a stub rather than the real pprof
// endpoint: the real one would actually profile for the clamped duration.
func TestWithMaxSecondsClampsTheQuery(t *testing.T) {
	var seen string
	h := withMaxSeconds(func(w http.ResponseWriter, r *http.Request) {
		seen = r.URL.Query().Get("seconds")
	})

	tests := []struct {
		name  string
		query string
		want  string
	}{
		{name: "above the bound is clamped", query: "seconds=999", want: "60"},
		{name: "at the bound is untouched", query: "seconds=60", want: "60"},
		{name: "below the bound is untouched", query: "seconds=5", want: "5"},
		{name: "not a number is untouched", query: "seconds=abc", want: "abc"},
		{name: "absent stays absent", query: "", want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			seen = ""
			req := httptest.NewRequest(http.MethodGet, "/debug/pprof/profile?"+tt.query, http.NoBody)
			h(httptest.NewRecorder(), req)
			if seen != tt.want {
				t.Errorf("seconds = %q; want %q", seen, tt.want)
			}
		})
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
