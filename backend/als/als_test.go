package als

import (
	"bytes"
	"errors"
	"log"
	nethttp "net/http"
	"strings"
	"testing"
)

// captureDefaultLog redirects the default logger into a buffer for the
// duration of the test.
func captureDefaultLog(t *testing.T) *bytes.Buffer {
	t.Helper()

	buf := &bytes.Buffer{}
	logger := log.Default()
	prevOut := logger.Writer()
	prevFlags := logger.Flags()
	prevPrefix := logger.Prefix()
	logger.SetOutput(buf)
	logger.SetFlags(0)
	logger.SetPrefix("")
	t.Cleanup(func() {
		logger.SetOutput(prevOut)
		logger.SetFlags(prevFlags)
		logger.SetPrefix(prevPrefix)
	})
	return buf
}

// TestReportServerExitTreatsClosedServerAsNormalStop is the B-10
// regression guard: a graceful shutdown makes ListenAndServe return
// http.ErrServerClosed, which is the normal end of the server -- not a
// failure to start.
func TestReportServerExitTreatsClosedServerAsNormalStop(t *testing.T) {
	buf := captureDefaultLog(t)

	reportServerExit(nethttp.ErrServerClosed)

	out := buf.String()
	if !strings.Contains(out, "Server stopped") {
		t.Errorf("log = %q; want it to mention %q", out, "Server stopped")
	}
	if strings.Contains(out, "failed to start") {
		t.Errorf("log = %q; want no start-up failure message for a closed server", out)
	}
}

// TestReportServerExitReportsRealFailures keeps the start-up failure
// path intact: any other error is still reported as a failure.
func TestReportServerExitReportsRealFailures(t *testing.T) {
	buf := captureDefaultLog(t)

	reportServerExit(errors.New("listen tcp :80: bind: address already in use"))

	out := buf.String()
	if !strings.Contains(out, "Server failed to start") {
		t.Errorf("log = %q; want it to mention %q", out, "Server failed to start")
	}
}
