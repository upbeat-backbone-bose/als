package speedtest

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/samlm0/als/v2/als/client"
)

// TestQueuePositionPayloadSkipsReleasedEntry pins the N-3 guard: an
// entry that already left the queue reports position 0, and the
// browser must not be told "position 0 of N". The update is skipped
// instead.
func TestQueuePositionPayloadSkipsReleasedEntry(t *testing.T) {
	client.ResetQueueForTest()
	t.Cleanup(client.ResetQueueForTest)

	// A context that was never queued.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	payload, ok := queuePositionPayload(ctx)
	if ok {
		t.Fatalf("queuePositionPayload = %q, true; want the update to be skipped for a context that is not queued", payload)
	}
	if payload != "" {
		t.Errorf("payload = %q; want an empty payload when the update is skipped", payload)
	}
}

// TestQueuePositionPayloadReportsQueuedPosition is the positive half:
// a queued context still reports its 1-based position.
func TestQueuePositionPayloadReportsQueuedPosition(t *testing.T) {
	client.ResetQueueForTest()
	t.Cleanup(client.ResetQueueForTest)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// The queue handler is not running in this test binary, so the
	// entry stays queued until the context is cancelled.
	queued := make(chan struct{})
	go func() {
		client.WaitQueue(ctx, nil)
		close(queued)
	}()

	// Wait until the entry is visible in the queue.
	deadline := time.Now().Add(2 * time.Second)
	var pos int
	for time.Now().Before(deadline) {
		if pos, _ = client.GetQueuePositionByCtx(ctx); pos != 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if pos == 0 {
		t.Fatal("the context never entered the queue")
	}

	payload, ok := queuePositionPayload(ctx)
	if !ok {
		t.Fatal("queuePositionPayload reported no update for a queued context")
	}

	var got struct {
		Type     string `json:"type"`
		Pos      int    `json:"pos"`
		TotalPos int    `json:"totalPos"`
	}
	if err := json.Unmarshal([]byte(payload), &got); err != nil {
		t.Fatalf("payload is not valid JSON: %v\npayload: %s", err, payload)
	}
	if got.Type != "queue" {
		t.Errorf("payload type = %q; want %q", got.Type, "queue")
	}
	if got.Pos != pos {
		t.Errorf("payload pos = %d; want %d", got.Pos, pos)
	}
	if got.TotalPos < 1 {
		t.Errorf("payload totalPos = %d; want at least 1", got.TotalPos)
	}

	cancel()
	select {
	case <-queued:
	case <-time.After(2 * time.Second):
		t.Fatal("WaitQueue did not return after the context was cancelled")
	}
}
