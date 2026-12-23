package http

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

// The client address decides which rate-limit bucket a request falls into
// and what the UI reports as "my IP". It must therefore come from the TCP
// peer unless a proxy was explicitly trusted -- an X-Forwarded-For header
// that anybody can set must never decide it.

// newClientIPServer builds a server whose only route echoes
// c.ClientIP(), with the given trusted proxy list installed.
func newClientIPServer(t *testing.T, proxies []string) *Server {
	t.Helper()
	s := CreateServer()
	if err := s.SetTrustedProxies(proxies); err != nil {
		t.Fatalf("SetTrustedProxies(%v): %v", proxies, err)
	}
	s.GetEngine().GET("/client-ip", func(c *gin.Context) { c.String(http.StatusOK, c.ClientIP()) })
	return s
}

// clientIPOf dispatches a request with the given peer address and a
// spoofed X-Forwarded-For header to a route that echoes c.ClientIP().
func clientIPOf(t *testing.T, s *Server, remoteAddr string) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/client-ip", http.NoBody)
	req.RemoteAddr = remoteAddr
	req.Header.Set("X-Forwarded-For", "1.2.3.4")
	w := httptest.NewRecorder()
	s.GetEngine().ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d; want 200; body = %q", w.Code, w.Body.String())
	}
	return w.Body.String()
}

// TestCreateServerTrustsNoProxyByDefault pins that a freshly created
// Server is already fail-closed, without any SetTrustedProxies call: gin
// trusts every proxy by default, and a server that exists without an
// explicit list must not believe an X-Forwarded-For header.
func TestCreateServerTrustsNoProxyByDefault(t *testing.T) {
	s := CreateServer()
	s.GetEngine().GET("/client-ip", func(c *gin.Context) { c.String(http.StatusOK, c.ClientIP()) })

	if got := clientIPOf(t, s, "10.0.0.1:1234"); got != "10.0.0.1" {
		t.Errorf("ClientIP = %q; want 10.0.0.1 (a fresh server must trust nobody)", got)
	}
}

// TestSetTrustedProxiesNoneTrustsNobody pins the fail-closed default: with
// no trusted proxy the client address is the TCP peer and a spoofed
// X-Forwarded-For header is ignored.
func TestSetTrustedProxiesNoneTrustsNobody(t *testing.T) {
	s := newClientIPServer(t, nil)

	got := clientIPOf(t, s, "10.0.0.1:1234")
	if got != "10.0.0.1" {
		t.Errorf("ClientIP = %q; want 10.0.0.1 (the TCP peer)", got)
	}
}

// TestSetTrustedProxiesUsesForwardedFor pins that a trusted proxy is
// believed: the address the proxy reports wins.
//
// The second case matters as much as the first: gin trusts every proxy by
// default, so a method that installed nothing would still believe the
// forwarded address. A peer outside the trusted range must be believed
// instead -- that is what proves the list was actually installed.
func TestSetTrustedProxiesUsesForwardedFor(t *testing.T) {
	s := newClientIPServer(t, []string{"10.0.0.0/8"})

	got := clientIPOf(t, s, "10.0.0.1:1234")
	if got != "1.2.3.4" {
		t.Errorf("ClientIP = %q; want 1.2.3.4 (the forwarded address)", got)
	}

	got = clientIPOf(t, s, "203.0.113.9:1234")
	if got != "203.0.113.9" {
		t.Errorf("ClientIP = %q; want 203.0.113.9 (an untrusted peer is not believed)", got)
	}
}

// TestSetTrustedProxiesInvalidRefusedAndFallsBackToNoProxy pins that an
// invalid list is refused as a whole: the engine must not keep the entries
// it managed to parse, and the client address must be the TCP peer again.
func TestSetTrustedProxiesInvalidRefusedAndFallsBackToNoProxy(t *testing.T) {
	s := CreateServer()
	if err := s.SetTrustedProxies([]string{"10.0.0.0/8", "not-an-ip"}); err == nil {
		t.Fatal("SetTrustedProxies with an invalid entry should return an error")
	}
	s.GetEngine().GET("/client-ip", func(c *gin.Context) { c.String(http.StatusOK, c.ClientIP()) })

	got := clientIPOf(t, s, "10.0.0.1:1234")
	if got != "10.0.0.1" {
		t.Errorf("ClientIP = %q; want 10.0.0.1 (the TCP peer)", got)
	}
}
