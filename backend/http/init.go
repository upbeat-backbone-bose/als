package http

import (
	"context"
	"errors"
	"log"
	"net/http"
	"net/http/pprof"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"
)

// HTTP server timeout knobs. Defaults are chosen for a public-facing
// network-diagnostic server:
//
//   - ReadHeaderTimeout: 10s. Bounds the Slowloris-style "open a TCP
//     connection and trickle bytes one at a time" attack that would
//     otherwise keep file descriptors pinned forever.
//   - ReadTimeout: 30s. Caps the entire request body read.
//   - WriteTimeout: 10m. Bounds the overall response-write window.
//     Note: this is misleadingly named, it is *not* an idle / per-write
//     timeout -- it is a cap on the time from the first response byte
//     to the handler returning. It IS shared with long-lived
//     streaming endpoints (SSE, long file downloads).
//     Previously this was 30s, which empirically killed idle SSE
//     streams every 30s and surfaced to browsers as
//     ERR_INCOMPLETE_CHUNKED_ENCODING. We extend it to 10m so an
//     accident in the SSE keepalive cadence (every 15s by default)
//     cannot under any circumstance kill a single session early.
//     WebSocket still escapes this because it hijacks the connection
//     before the response writer goes live.
//   - IdleTimeout: 120s. Reaps keep-alive connections that go quiet
//     between sequential requests; it does not apply inside an
//     in-flight streaming response.
//
// gosec G112 flags any zero timeouts here. We deliberately keep
// WriteTimeout > 0 so the Slowloris regression guard
// TestServerTimeoutsAreSet in init_test.go stays green without a nolint.
const (
	httpReadHeaderTimeout = 10 * time.Second
	httpReadTimeout       = 30 * time.Second
	httpWriteTimeout      = 10 * time.Minute
	httpIdleTimeout       = 120 * time.Second
)

type Server struct {
	engine     *gin.Engine
	listen     string
	httpServer *http.Server
	mu         sync.Mutex
	// pprofOnce makes EnablePprof idempotent. Registering the same route
	// twice makes gin panic, and a panic during start-up would take the
	// whole process down.
	pprofOnce sync.Once
}

func CreateServer() *Server {
	gin.SetMode(gin.ReleaseMode)
	e := &Server{
		engine: gin.Default(),
		listen: ":8080",
	}
	// Fail closed: gin trusts every proxy by default, so the client
	// address could be spoofed with an X-Forwarded-For header. A server
	// that exists without an explicit trusted-proxy list must trust
	// nobody; SetTrustedProxies installs the operator's list later.
	_ = e.engine.SetTrustedProxies(nil)
	return e
}

// EnablePprof registers the Go pprof debug endpoints under /debug/pprof.
//
// The endpoints are deliberately NOT registered by CreateServer(): the
// default deployment must not expose them. The handlers leak the process
// command line (the absolute build path), the full goroutine stacks
// (dependency versions and module-cache layout) and a CPU-sampling knob
// whose "seconds" query parameter is attacker controlled -- an
// unauthenticated CPU burn on a public-facing host. A caller that needs a
// heap or goroutine dump during an incident must opt in explicitly.
func (e *Server) EnablePprof() {
	e.pprofOnce.Do(func() {
		e.registerPprof()
	})
}

// SetTrustedProxies configures which reverse proxies may supply the client
// address (X-Forwarded-For / X-Real-IP). An empty list trusts no proxy: the
// client address is then always the TCP peer. An invalid list is refused as a
// whole and the engine falls back to trusting no proxy.
func (e *Server) SetTrustedProxies(proxies []string) error {
	if len(proxies) == 0 {
		return e.engine.SetTrustedProxies(nil)
	}
	if err := e.engine.SetTrustedProxies(proxies); err != nil {
		// gin keeps the entries it managed to parse when it fails, so the
		// engine has to be reset explicitly: a half-installed list would
		// still trust a proxy the operator did not intend to trust.
		_ = e.engine.SetTrustedProxies(nil)
		return err
	}
	return nil
}

func (e *Server) registerPprof() {
	// The clamp is a group middleware on purpose: the handlers that read
	// the "seconds" query parameter -- the CPU profile, the execution
	// trace and the six delta profiles -- apply no upper bound of their
	// own, so an anonymous caller could pin a profiler on the host. One
	// middleware covers every path of the group, including a route added
	// later.
	//
	// Only those handlers read "seconds": Cmdline, Symbol and Index
	// ignore it. The clamp rewrites the "seconds" parameter alone and
	// copies the rest of the query byte for byte, so the symbol lookup
	// (which parses the RAW query string) keeps working.
	g := e.engine.Group("/debug/pprof", withMaxSeconds())
	g.GET("/", gin.WrapH(http.HandlerFunc(pprof.Index)))
	g.GET("/cmdline", gin.WrapH(http.HandlerFunc(pprof.Cmdline)))
	g.GET("/profile", gin.WrapH(http.HandlerFunc(pprof.Profile)))
	g.POST("/symbol", gin.WrapH(http.HandlerFunc(pprof.Symbol)))
	g.GET("/symbol", gin.WrapH(http.HandlerFunc(pprof.Symbol)))
	g.GET("/trace", gin.WrapH(http.HandlerFunc(pprof.Trace)))
	g.GET("/allocs", gin.WrapH(pprof.Handler("allocs")))
	g.GET("/block", gin.WrapH(pprof.Handler("block")))
	g.GET("/goroutine", gin.WrapH(pprof.Handler("goroutine")))
	g.GET("/heap", gin.WrapH(pprof.Handler("heap")))
	g.GET("/mutex", gin.WrapH(pprof.Handler("mutex")))
	g.GET("/threadcreate", gin.WrapH(pprof.Handler("threadcreate")))
}

// defaultMaxProfileSeconds is the production bound of the pprof sampling
// duration.
const defaultMaxProfileSeconds = 60

// maxProfileSeconds bounds how long a pprof sampling handler may run.
//
// The standard library handlers read the duration straight from the
// "seconds" query parameter and apply no upper bound of their own, so
// /debug/pprof/profile?seconds=999 would pin a profiler on the host for
// 999 seconds -- and the delta-profile handlers sleep for the requested
// duration while holding a profile snapshot in memory. The pprof group
// is opt-in, but an operator who flipped the switch for a short incident
// should not silently publish an unbounded CPU-burn knob to the world.
//
// It is atomic rather than a plain int so a test can lower it while a
// request is still in flight: a plain write would race with the
// middleware's read, and the race detector would report it exactly on the
// failure path, where the request has not finished yet. Production code
// never assigns to it.
var maxProfileSeconds atomic.Int64

func init() {
	maxProfileSeconds.Store(defaultMaxProfileSeconds)
}

// withMaxSeconds clamps the "seconds" query parameter of every pprof
// handler to maxProfileSeconds.
//
// The value is parsed the way the standard library parses it, because the
// handlers do not agree on the format:
//
//   - pprof.Profile and the delta profiles use strconv.ParseInt(.., 64)
//   - pprof.Trace uses strconv.ParseFloat(.., 64)
//
// A float literal ("1e9", "999.9") is therefore a valid duration for
// /debug/pprof/trace even though strconv.Atoi rejects it. An
// integer-only guard would let those literals through untouched and the
// handler would honour them, so the clamp parses with ParseFloat and
// recognises both notations. strconv.ErrRange (a literal too large to
// represent) counts as "too large" as well, so no literal can slip past.
//
// The comparison is "not (<= max)" instead of "> max" on purpose: every
// comparison against NaN is false, so "seconds=NaN" would slip through a
// "greater than" guard. pprof.Trace parses it with ParseFloat (no error)
// and keeps it, and the NaN-to-duration conversion that follows is
// implementation defined -- it must not reach the handler.
func withMaxSeconds() gin.HandlerFunc {
	return func(c *gin.Context) {
		if v := c.Request.URL.Query().Get("seconds"); v != "" {
			sec, err := strconv.ParseFloat(v, 64)
			limit := maxProfileSeconds.Load()
			if (err == nil || errors.Is(err, strconv.ErrRange)) && !(sec <= float64(limit)) {
				c.Request.URL.RawQuery = clampSecondsQuery(c.Request.URL.RawQuery, int(limit))
			}
		}
		c.Next()
	}
}

// clampSecondsQuery replaces every "seconds" parameter in the raw query
// string with the clamped value and copies every other parameter byte for
// byte.
//
// The query is not re-encoded wholesale (url.Values.Encode) on purpose:
// pprof.Symbol (GET) parses the RAW query string as a list of program
// counters, and a blanket re-encode appends "=" to every valueless
// parameter ("0x4011b0" becomes "0x4011b0="), which breaks the lookup.
func clampSecondsQuery(rawQuery string, maxSeconds int) string {
	clamped := strconv.Itoa(maxSeconds)
	tokens := strings.Split(rawQuery, "&")
	changed := false
	for i, token := range tokens {
		key, _, _ := strings.Cut(token, "=")
		// The key is percent-decoded because the standard library decodes
		// it too: "%73econds" is a valid spelling of "seconds" for
		// r.FormValue, so it has to be clamped as well.
		decoded, err := url.QueryUnescape(key)
		if err != nil || decoded != "seconds" {
			continue
		}
		tokens[i] = "seconds=" + clamped
		changed = true
	}
	if !changed {
		return rawQuery
	}
	return strings.Join(tokens, "&")
}

func (e *Server) GetEngine() *gin.Engine {
	return e.engine
}

func (e *Server) SetListen(listen string) {
	e.listen = listen
}

// newHTTPServer builds the *http.Server that Start binds. Indirected
// through a package-level var so tests can inspect the configured
// timeouts without binding a port. Production code never overrides it.
func newHTTPServer(s *Server) *http.Server {
	return &http.Server{
		Addr:              s.listen,
		Handler:           s.engine,
		ReadHeaderTimeout: httpReadHeaderTimeout,
		ReadTimeout:       httpReadTimeout,
		WriteTimeout:      httpWriteTimeout,
		IdleTimeout:       httpIdleTimeout,
	}
}

func (e *Server) Start() error {
	e.mu.Lock()
	if e.httpServer != nil {
		e.mu.Unlock()
		return errors.New("server already started")
	}
	e.httpServer = newHTTPServer(e)
	srv := e.httpServer
	e.mu.Unlock()
	return srv.ListenAndServe()
}

func (e *Server) Shutdown(ctx context.Context) error {
	e.mu.Lock()
	srv := e.httpServer
	e.mu.Unlock()
	if srv == nil {
		return nil
	}
	log.Default().Println("Shutting down HTTP server...")
	return srv.Shutdown(ctx)
}
