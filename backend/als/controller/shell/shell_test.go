package shell

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

// TestCheckOriginSameOriginPolicy pins the default policy: same-origin
// only, and a missing Origin is refused.
//
// Two cases deserve a word:
//   - A missing Origin is refused. Browsers always send it on a WebSocket
//     handshake, so refusing it only blocks non-browser clients -- which is
//     the point: the Origin header is what makes CSWSH detectable.
//   - A forged Host header still passes the same-origin comparison, because
//     the comparison is made against r.Host. Only a misbehaving proxy can
//     forge the Host header, and ALLOWED_ORIGINS is the pin for that case:
//     it replaces the same-origin rule entirely.
func TestCheckOriginSameOriginPolicy(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		host      string
		origin    string
		wantAllow bool
	}{
		// Empty origin (e.g. curl, native app, no Origin header at all).
		{name: "empty origin is rejected", host: "als.example.com", origin: "", wantAllow: false},

		// Same host with default port handling: u.Host is "als.example.com"
		// for both http and https.
		{name: "same host http", host: "als.example.com", origin: "http://als.example.com", wantAllow: true},
		{name: "same host https", host: "als.example.com", origin: "https://als.example.com", wantAllow: true},
		{name: "same host case-insensitive", host: "ALS.example.com", origin: "https://als.example.com", wantAllow: true},
		{name: "origin scheme dropped", host: "als.example.com", origin: "https://als.example.com", wantAllow: true},

		// Different host.
		{name: "different host rejected", host: "als.example.com", origin: "https://evil.com", wantAllow: false},
		{name: "subdomain rejected", host: "als.example.com", origin: "https://api.als.example.com", wantAllow: false},
		{name: "case-insensitive host comparison", host: "als.example.com", origin: "https://ALS.example.com", wantAllow: true},

		// Host header smuggling scenarios: the comparison trusts r.Host,
		// which an attacker can set to match Origin via a misbehaving proxy.
		{name: "host header smuggle matches origin", host: "evil.com", origin: "https://evil.com", wantAllow: true},

		// Malformed Origin URL.
		{name: "malformed origin rejected", host: "als.example.com", origin: "ht!tp://als.example.com", wantAllow: false},

		// Port differences.
		{name: "port mismatch rejected", host: "als.example.com:8080", origin: "https://als.example.com:9090", wantAllow: false},
		{name: "default port 443 vs explicit", host: "als.example.com", origin: "https://als.example.com:443", wantAllow: false},

		// File / data schemes: url.Host is the part after "//", so a
		// file:// scheme with a matching hostname would match the Host
		// header. The policy requires an http(s) origin, so it is refused.
		{name: "file scheme with matching host rejected", host: "als.example.com", origin: "file://als.example.com", wantAllow: false},
		{name: "file scheme with different host rejected", host: "als.example.com", origin: "file://evil.com", wantAllow: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			req := httptest.NewRequest(http.MethodGet, "/", http.NoBody)
			req.Host = tt.host
			if tt.origin != "" {
				req.Header.Set("Origin", tt.origin)
			}

			got := checkOrigin(req)
			if got != tt.wantAllow {
				t.Errorf("checkOrigin(host=%q, origin=%q) = %v; want %v",
					tt.host, tt.origin, got, tt.wantAllow)
			}
		})
	}
}

// TestCheckOriginAllowList pins the ALLOWED_ORIGINS policy: the allow-list
// replaces the same-origin rule, so an origin that is not listed is refused
// even when it is same-origin.
//
// The test must not run in parallel: it swaps the package-level allow-list
// provider and restores it on cleanup.
func TestCheckOriginAllowList(t *testing.T) {
	prev := allowedOrigins
	allowedOrigins = func() []string { return []string{"https://a.example.com"} }
	t.Cleanup(func() { allowedOrigins = prev })

	tests := []struct {
		name      string
		host      string
		origin    string
		wantAllow bool
	}{
		{name: "listed origin allowed with any host", host: "other.example.com", origin: "https://a.example.com", wantAllow: true},
		{name: "same-origin but unlisted rejected", host: "b.example.com", origin: "https://b.example.com", wantAllow: false},
		{name: "listed origin case-insensitive", host: "other.example.com", origin: "https://A.EXAMPLE.COM", wantAllow: true},
		{name: "listed host with other scheme rejected", host: "other.example.com", origin: "http://a.example.com", wantAllow: false},
		{name: "empty origin rejected", host: "a.example.com", origin: "", wantAllow: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/", http.NoBody)
			req.Host = tt.host
			if tt.origin != "" {
				req.Header.Set("Origin", tt.origin)
			}

			got := checkOrigin(req)
			if got != tt.wantAllow {
				t.Errorf("checkOrigin(host=%q, origin=%q) = %v; want %v",
					tt.host, tt.origin, got, tt.wantAllow)
			}
		})
	}
}

func TestUpgraderUsesCheckOrigin(t *testing.T) {
	// Sanity: the upgrader is wired to the checkOrigin function so the
	// policy above actually applies during real WebSocket upgrades.
	if upgrader.CheckOrigin == nil {
		t.Fatal("upgrader.CheckOrigin must not be nil")
	}

	req := httptest.NewRequest(http.MethodGet, "/", http.NoBody)
	req.Host = "als.example.com"
	req.Header.Set("Origin", "https://als.example.com")

	// Two calls must agree -- if upgrader wires a different function, this
	// catches it.
	direct := checkOrigin(req)
	wired := upgrader.CheckOrigin(req)
	if direct != wired {
		t.Errorf("upgrader.CheckOrigin=%v != checkOrigin=%v", wired, direct)
	}
}

// TestCheckOriginReturnsFalseOnInvalidURL is a focused regression test:
// if url.Parse fails, checkOrigin must return false (never true). This
// guards against a future refactor accidentally widening the policy.
func TestCheckOriginReturnsFalseOnInvalidURL(t *testing.T) {
	t.Parallel()

	tests := []string{
		// Control characters that url.Parse rejects.
		"http://\x7f",
		// Scheme-only with control chars.
		"http://foo\x00bar",
	}

	for _, origin := range tests {
		t.Run(strings.ReplaceAll(origin, "\x00", "_NUL_"), func(t *testing.T) {
			t.Parallel()

			req := httptest.NewRequest(http.MethodGet, "/", http.NoBody)
			req.Host = "als.example.com"
			req.Header.Set("Origin", origin)

			if checkOrigin(req) {
				t.Errorf("checkOrigin(%q) = true; want false", origin)
			}
		})
	}
}

// TestHandleNewShellMissingSession covers the 500 path when no
// clientSession is set on the gin context. Previously the handler
// would have nil-pointer-dereferenced on the unchecked type
// assertion v.(*client.ClientSession).
func TestHandleNewShellMissingSession(t *testing.T) {
	t.Parallel()
	gin.SetMode(gin.TestMode)

	r := gin.New()
	r.GET("/shell", HandleNewShell)

	req := httptest.NewRequest(http.MethodGet, "/shell", http.NoBody)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	// The handler closes the websocket (which never opened) and
	// returns without writing any HTTP response. We assert that the
	// call did not panic and that no 200 was emitted.
	if w.Code == http.StatusOK {
		t.Errorf("got 200; handler should not produce 200 without a session")
	}
}

func TestUpgraderBufferSizes(t *testing.T) {
	t.Parallel()

	if upgrader.ReadBufferSize != 4096 {
		t.Errorf("ReadBufferSize = %d; want 4096", upgrader.ReadBufferSize)
	}
	if upgrader.WriteBufferSize != 4096 {
		t.Errorf("WriteBufferSize = %d; want 4096", upgrader.WriteBufferSize)
	}
}

func TestCheckOriginLocalhost(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		host      string
		origin    string
		wantAllow bool
	}{
		{name: "localhost same port", host: "localhost:8080", origin: "http://localhost:8080", wantAllow: true},
		{name: "127.0.0.1 same", host: "127.0.0.1:8080", origin: "http://127.0.0.1:8080", wantAllow: true},
		{name: "localhost vs 127.0.0.1 rejected", host: "localhost:8080", origin: "http://127.0.0.1:8080", wantAllow: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			req := httptest.NewRequest(http.MethodGet, "/", http.NoBody)
			req.Host = tt.host
			if tt.origin != "" {
				req.Header.Set("Origin", tt.origin)
			}

			got := checkOrigin(req)
			if got != tt.wantAllow {
				t.Errorf("checkOrigin(host=%q, origin=%q) = %v; want %v",
					tt.host, tt.origin, got, tt.wantAllow)
			}
		})
	}
}
