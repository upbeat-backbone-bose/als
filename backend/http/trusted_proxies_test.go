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

// clientIPOf dispatches a request with the given peer address and
// X-Forwarded-For header to a route that echoes c.ClientIP().
func clientIPOf(t *testing.T, s *Server, remoteAddr, forwardedFor string) string {
	t.Helper()
	e := s.GetEngine()
	e.GET("/client-ip", func(c *gin.Context) { c.String(http.StatusOK, c.ClientIP()) })

	req := httptest.NewRequest(http.MethodGet, "/client-ip", http.NoBody)
	req.RemoteAddr = remoteAddr
	if forwardedFor != "" {
		req.Header.Set("X-Forwarded-For", forwardedFor)
	}
	w := httptest.NewRecorder()
	e.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d; want 200; body = %q", w.Code, w.Body.String())
	}
	return w.Body.String()
}

// TestSetTrustedProxiesNoneTrustsNobody pins the fail-closed default: with
// no trusted proxy the client address is the TCP peer and a spoofed
// X-Forwarded-For header is ignored.
func TestSetTrustedProxiesNoneTrustsNobody(t *testing.T) {
	s := CreateServer()
	if err := s.SetTrustedProxies(nil); err != nil {
		t.Fatalf("SetTrustedProxies(nil): %v", err)
	}

	got := clientIPOf(t, s, "10.0.0.1:1234", "1.2.3.4")
	if got != "10.0.0.1" {
		t.Errorf("ClientIP = %q; want 10.0.0.1 (the TCP peer)", got)
	}
}

// TestSetTrustedProxiesUsesForwardedFor pins that a trusted proxy is
// believed: the address the proxy reports wins.
func TestSetTrustedProxiesUsesForwardedFor(t *testing.T) {
	s := CreateServer()
	if err := s.SetTrustedProxies([]string{"10.0.0.0/8"}); err != nil {
		t.Fatalf("SetTrustedProxies: %v", err)
	}

	got := clientIPOf(t, s, "10.0.0.1:1234", "1.2.3.4")
	if got != "1.2.3.4" {
		t.Errorf("ClientIP = %q; want 1.2.3.4 (the forwarded address)", got)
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

	got := clientIPOf(t, s, "10.0.0.1:1234", "1.2.3.4")
	if got != "10.0.0.1" {
		t.Errorf("ClientIP = %q; want 10.0.0.1 (the TCP peer)", got)
	}
}
