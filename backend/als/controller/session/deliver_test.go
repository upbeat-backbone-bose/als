package session

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/samlm0/als/v2/als/client"
)

// TestDeliverMessageHandsBackAfterTakeover pins the N-5 contract at
// the handler level: when a newer connection took the session's lease
// over, the message the retiring connection picked up belongs to the
// new connection. The retiring handler must hand it back to the
// session channel instead of delivering it to a client that has
// already been replaced -- otherwise the message is lost.
func TestDeliverMessageHandsBackAfterTakeover(t *testing.T) {
	gin.SetMode(gin.TestMode)

	session := client.NewSession()

	lease1 := session.Attach()
	if lease1 == nil {
		t.Fatal("Attach returned nil for a fresh session")
	}

	// Release the retiring connection before the new one attaches:
	// Attach waits for the previous lease to be released (up to the
	// handover timeout), so releasing it afterwards would stall the
	// test for the whole timeout.
	lease1.Release()

	// A newer connection takes the lease over.
	lease2 := session.Attach()
	if lease2 == nil {
		t.Fatal("Attach returned nil for the second connection")
	}
	defer lease2.Release()

	if !lease1.Superseded() {
		t.Fatal("lease1 was not superseded by the second connection")
	}

	msg := &client.Message{Name: "Ping", Content: "pong"}

	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodGet, "/session", http.NoBody)

	if deliverMessage(c, session, lease1, msg) {
		t.Fatal("deliverMessage = true; want false for a superseded lease")
	}

	// The message went back to the session channel, so the new
	// connection can deliver it.
	select {
	case got := <-session.Channel:
		if got != msg {
			t.Fatalf("handed-back message = %+v; want %+v", got, msg)
		}
	case <-time.After(time.Second):
		t.Fatal("the message was not handed back to the session channel")
	}
}

// TestDeliverMessageWritesWhenLeaseIsCurrent is the positive half: the
// message is written to the SSE stream while the lease is current.
func TestDeliverMessageWritesWhenLeaseIsCurrent(t *testing.T) {
	gin.SetMode(gin.TestMode)

	session := client.NewSession()

	lease := session.Attach()
	if lease == nil {
		t.Fatal("Attach returned nil for a fresh session")
	}
	defer lease.Release()

	msg := &client.Message{Name: "Ping", Content: "pong"}

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/session", http.NoBody)

	if !deliverMessage(c, session, lease, msg) {
		t.Fatal("deliverMessage = false; want true for the current lease")
	}

	body := rec.Body.String()
	if body == "" {
		t.Fatal("nothing was written to the SSE stream")
	}
	if want := "event:Ping"; !strings.Contains(body, want) {
		t.Errorf("SSE body = %q; want it to contain %q", body, want)
	}
	if want := "data:pong"; !strings.Contains(body, want) {
		t.Errorf("SSE body = %q; want it to contain %q", body, want)
	}

	// The message was delivered, not handed back.
	select {
	case got := <-session.Channel:
		t.Fatalf("the message was handed back instead of delivered: %+v", got)
	default:
		// Good.
	}
}
