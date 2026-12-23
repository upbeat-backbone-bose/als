package als

import (
	"context"
	"errors"
	"log"
	nethttp "net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/samlm0/als/v2/als/client"
	"github.com/samlm0/als/v2/als/timer"
	"github.com/samlm0/als/v2/config"
	alsHttp "github.com/samlm0/als/v2/http"
)

// Test-only injection points. nil means "use the production default".
var (
	cleanupContext   context.Context
	cleanupInterval  time.Duration
	newTickerForTest <-chan time.Time
)

func Init() {
	aHttp := alsHttp.CreateServer()

	// Only the configured proxies may supply the client address. With an
	// empty list no proxy is trusted and the client address is always the
	// TCP peer -- otherwise any client could spoof its address with an
	// X-Forwarded-For header and escape the per-address rate limit.
	if err := aHttp.SetTrustedProxies(config.Config.TrustedProxies); err != nil {
		log.Default().Printf("WARN: invalid TRUSTED_PROXIES %v: %v; trusting no proxy", config.Config.TrustedProxies, err)
	}

	// The pprof debug endpoints are opt-in: they leak the build path and
	// the dependency versions, and their "seconds" parameter lets an
	// anonymous caller pin a CPU profiler on this host. Only register them
	// when the operator explicitly asked for them.
	if config.Config.FeaturePprof {
		aHttp.EnablePprof()
		log.Default().Println("pprof debug endpoints enabled at /debug/pprof/*")
	}

	log.Default().Println("Listen on: " + config.Config.ListenHost + ":" + config.Config.ListenPort)
	aHttp.SetListen(config.Config.ListenHost + ":" + config.Config.ListenPort)

	SetupHttpRoute(aHttp.GetEngine())

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	if config.Config.FeatureIfaceTraffic {
		go timer.SetupInterfaceBroadcastContext(ctx)
	}
	go timer.UpdateSystemResourceContext(ctx)
	go client.HandleQueue(ctx)
	// The cleanup sweep must stop with the server: it is bound to
	// Init's context, not to a background context of its own.
	go cleanupExpiredClients(ctx)

	go func() {
		quit := make(chan os.Signal, 1)
		signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
		<-quit
		log.Default().Println("Shutting down server...")
		cancel()
		// Release callers parked in WaitQueue immediately, even if their
		// parent context (e.g. a 60s speedtest timeout) is still alive.
		// HandleQueue will also call this on its own ctx.Done, but the
		// goroutine may be blocked inside a notify callback.
		client.ShutdownQueue()
		shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer shutdownCancel()
		if err := aHttp.Shutdown(shutdownCtx); err != nil {
			log.Default().Printf("Server forced to shutdown: %v", err)
		}
	}()

	if err := aHttp.Start(); err != nil {
		reportServerExit(err)
	}
}

// reportServerExit classifies the error returned by the HTTP server's
// Start(). http.ErrServerClosed is the normal outcome of a graceful
// shutdown (the server was told to stop), not a start-up failure.
func reportServerExit(err error) {
	if err == nil {
		return
	}
	if errors.Is(err, nethttp.ErrServerClosed) {
		log.Default().Println("Server stopped")
		return
	}
	log.Default().Printf("Server failed to start: %v", err)
}

// cleanupExpiredClients polls every cleanupInterval (default 1h) and
// removes any client sessions whose age exceeds the package-defined
// expiry. It exits when ctx is cancelled.
//
// In production the context is Init's context, so the sweep stops
// together with the server. The context and the ticker factory are
// overridable in tests via cleanupContext / cleanupInterval /
// newTickerForTest.
func cleanupExpiredClients(ctx context.Context) {
	if cleanupContext != nil {
		ctx = cleanupContext
	}
	interval := cleanupInterval
	if interval == 0 {
		interval = time.Hour
	}
	tickerC := newTickerForTest
	if tickerC == nil {
		t := time.NewTicker(interval)
		defer t.Stop()
		tickerC = t.C
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-tickerC:
			removed := client.RemoveExpiredClients()
			if removed > 0 {
				log.Default().Printf("Cleaned up %d expired sessions\n", removed)
			}
		}
	}
}
