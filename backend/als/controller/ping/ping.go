package ping

import (
	"context"
	"encoding/json"

	"github.com/gin-gonic/gin"
	"github.com/samlm0/als/v2/als/client"
	"github.com/samlm0/go-ping"
)

// pinger is the part of *ping.Pinger the handler uses. It exists so
// the run can be tested without touching the network.
type pinger interface {
	Start(ctx context.Context)
	GetStatistic() ping.PacketStatistic
}

// runPing executes the pinger and emits the final PingEnd event.
//
// It owns the cancel returned by ClientSession.GetContext: releasing
// it ends the watcher goroutine that GetContext started. Dropping it
// leaks one goroutine per ping call for the rest of the session's
// life -- so the cancel is deferred here, at the end of the run.
func runPing(ctx context.Context, cancel context.CancelFunc, p pinger, ch chan *client.Message) {
	// Release the watcher goroutine that GetContext started for this
	// run. Without it one goroutine stays alive per ping call for the
	// remaining lifetime of the session.
	defer cancel()

	// Swallow panics from the pinger: the SSE consumer is gone
	// by the time ctx is cancelled, and a panic on the cleanup
	// path would crash the whole process.
	func() {
		defer func() { _ = recover() }()
		p.Start(ctx)
	}()
	// Emit a final PingEnd event carrying the packet statistic so
	// the SSE consumer (Ping.vue) knows when the run has finished
	// naturally. The HTTP 200 of /method/ping returns immediately
	// while the pinger runs in the background, so the frontend
	// cannot use that to decide when to stop listening.
	//
	// Best-effort: SafeChannelSend drops on a full channel. The
	// frontend still recovers via Stop or session disconnect.
	statContent, err := json.Marshal(p.GetStatistic())
	if err != nil {
		return
	}
	client.SafeChannelSend(ctx, ch, &client.Message{
		Name:    "PingEnd",
		Content: string(statContent),
	})
}

func Handle(c *gin.Context) {
	v, _ := c.Get("clientSession")
	clientSession, ok := client.SessionFromContext(v)
	if !ok {
		c.JSON(500, &gin.H{"success": false, "error": "Invalid session"})
		return
	}
	ip, ok := c.GetQuery("ip")
	if !ok {
		c.JSON(400, &gin.H{
			"success": false,
			"error":   "Invalid IP Address",
		})
		return
	}

	p, err := ping.New(ip)
	if err != nil {
		c.JSON(400, &gin.H{
			"success": false,
			"error":   "Invalid IP Address",
		})
		return
	}

	p.Count = 10
	// We pass context.Background() rather than c.Request.Context():
	// gin cancels c.Request.Context() the moment this handler
	// returns, which would happen immediately after c.JSON(200)
	// below and cascade into the pinger's ctx, killing the run
	// after only the first packet. The session's own lifetime is
	// still tracked by GetContext: when the session is torn down
	// the pinger is cancelled as a side effect.
	//
	// The cancel returned here MUST be called: it releases the
	// watcher goroutine inside GetContext. It runs at the end of the
	// pinger goroutine below -- cancelling it from the handler would
	// kill the run that has not started yet.
	ctx, cancel := clientSession.GetContext(context.Background())
	p.OnEvent = func(event *ping.PacketEvent, _ error) {
		content, err := json.Marshal(event)
		if err != nil {
			return
		}
		client.SafeChannelSend(ctx, clientSession.Channel, &client.Message{
			Name:    "Ping",
			Content: string(content),
		})
	}

	// Start blocks until Count packets are sent or ctx is cancelled, so
	// it must run in a goroutine.
	go runPing(ctx, cancel, p, clientSession.Channel)

	c.JSON(200, &gin.H{
		"success": true,
	})
}
