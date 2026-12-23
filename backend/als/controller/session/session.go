package session

import (
	"encoding/json"
	"log"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/samlm0/als/v2/als/client"
	"github.com/samlm0/als/v2/als/timer"
	"github.com/samlm0/als/v2/config"
)

// ClientConfig is the minimal projection of ALSConfig that the UI consumes.
// Internal fields (listen_host/port, iperf3 port range) are intentionally
// excluded; the UI must never see them.
type ClientConfig struct {
	// PublicBaseURL is the externally reachable base address of the
	// server, when the operator configured one. The UI builds the
	// absolute download links from it; an empty value means "derive the
	// links from the detected public IP".
	PublicBaseURL string `json:"public_base_url"`

	ClientIP               string   `json:"my_ip"`
	Location               string   `json:"location"`
	PublicIPv4             string   `json:"public_ipv4"`
	PublicIPv6             string   `json:"public_ipv6"`
	SpeedtestFileList      []string `json:"speedtest_files"`
	SponsorMessage         string   `json:"sponsor_message"`
	FeaturePing            bool     `json:"feature_ping"`
	FeatureShell           bool     `json:"feature_shell"`
	FeatureLibrespeed      bool     `json:"feature_librespeed"`
	FeatureFileSpeedtest   bool     `json:"feature_filespeedtest"`
	FeatureSpeedtestDotNet bool     `json:"feature_speedtest_dot_net"`
	FeatureIperf3          bool     `json:"feature_iperf3"`
	FeatureMTR             bool     `json:"feature_mtr"`
	FeatureTraceroute      bool     `json:"feature_traceroute"`
	FeatureIfaceTraffic    bool     `json:"feature_iface_traffic"`
}

func buildClientConfig(cfg *config.ALSConfig, clientIP string) ClientConfig {
	return ClientConfig{
		ClientIP:               clientIP,
		Location:               cfg.RuntimeLocation(),
		PublicIPv4:             cfg.RuntimePublicIPv4(),
		PublicIPv6:             cfg.RuntimePublicIPv6(),
		PublicBaseURL:          cfg.PublicBaseURL,
		SpeedtestFileList:      config.SpeedtestFilesOf(cfg),
		SponsorMessage:         cfg.SponsorMessage,
		FeaturePing:            cfg.FeaturePing,
		FeatureShell:           cfg.FeatureShell,
		FeatureLibrespeed:      cfg.FeatureLibrespeed,
		FeatureFileSpeedtest:   cfg.FeatureFileSpeedtest,
		FeatureSpeedtestDotNet: cfg.FeatureSpeedtestDotNet,
		FeatureIperf3:          cfg.FeatureIperf3,
		FeatureMTR:             cfg.FeatureMTR,
		FeatureTraceroute:      cfg.FeatureTraceroute,
		FeatureIfaceTraffic:    cfg.FeatureIfaceTraffic,
	}
}

// configGetter is overridable in tests; production reads config.Config directly.
var configGetter = func() *config.ALSConfig { return config.Config }

// createSession registers a new session and returns its id and object. It
// adopts the client's resume id when that id is a well-formed UUID that no
// live session holds (the client's existing references stay valid across
// an expiry), otherwise a fresh UUID. ok is false once the session cap is
// reached, after one expiry sweep.
//
// The cap and the installation are checked under one lock (see
// client.TryAddClient), so concurrent callers cannot blow past the cap.
func createSession(resumeID string) (id string, s *client.ClientSession, ok bool) {
	s = client.NewSession()
	limit := maxSessions()

	// The resume id is adopted only when it is a well-formed UUID and no
	// live session holds it: an id that is not a UUID could never have
	// been minted by this server.
	if resumeID != "" && uuid.Validate(resumeID) == nil {
		if client.TryAddClient(resumeID, s, limit) {
			return resumeID, s, true
		}
	}

	id = uuid.New().String()
	if client.TryAddClient(id, s, limit) {
		return id, s, true
	}

	// The map may be full of expired sessions. Sweep them once and
	// retry: an expired session is dead weight anyway.
	if client.RemoveExpiredClients() > 0 {
		if client.TryAddClient(id, s, limit) {
			return id, s, true
		}
	}
	return "", nil, false
}

// keepaliveInterval is the cadence at which Handle emits an SSE comment
// frame ("\n:keepalive\n\n") so that proxy / TCP idle timeouts do not
// close an otherwise-idle stream mid-chunk. The production value is
// 15s; tests override keepaliveIntervalForTest to drive the cadence
// down to a few milliseconds so they can observe keepalive frames.
const keepaliveInterval = 15 * time.Second

// keepaliveIntervalForTest, when non-zero, replaces keepaliveInterval
// for the duration of a test. Production code never sets it.
var keepaliveIntervalForTest time.Duration

func resolveKeepaliveInterval() time.Duration {
	if keepaliveIntervalForTest > 0 {
		return keepaliveIntervalForTest
	}
	return keepaliveInterval
}

func Handle(c *gin.Context) {
	// Resume path: if the client sends ?resume=<sessionId> for a
	// session that is still live AND presents that session's resume
	// token, reuse it instead of minting a new UUID. The session -- and
	// the long-running work started under it -- outlives the SSE
	// connection: the reconnecting client takes over the previous
	// connection's lease, while the session object, its message channel
	// and its in-flight work stay untouched.
	//
	// The token is the credential: the session id alone is not. It is
	// minted with the session and only ever leaves this server through
	// the SSE stream of that very session. A resume request with a
	// missing or wrong token never touches the live session: it falls
	// through to a brand new session.
	resumeID := c.Query("resume")
	resumeToken := c.Query("token")
	var sessionID string
	var clientSession *client.ClientSession
	if resumeID != "" {
		if old, ok := client.GetClient(resumeID); ok && old.MatchesResumeToken(resumeToken) {
			clientSession = old
			sessionID = resumeID
		}
	}
	// rateLimited records whether this request already consumed a slot of
	// the per-address creation budget: a request may create at most one
	// session, so the budget is charged exactly once.
	rateLimited := false
	if clientSession == nil {
		// New session: the address is rate limited and the total number
		// of live sessions is capped. Both limits apply to the creation
		// only -- a resume of a live session is never rate limited.
		if !allowSessionCreation(c.ClientIP()) {
			c.JSON(http.StatusTooManyRequests, gin.H{"success": false, "error": "too many sessions"})
			return
		}
		rateLimited = true
		var ok bool
		sessionID, clientSession, ok = createSession(resumeID)
		if !ok {
			c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "error": "session limit reached"})
			return
		}
	}

	// Attach the connection to the session. When the session was torn
	// down concurrently, Attach returns nil and we start a fresh
	// session. That fresh session is a creation like any other, so it is
	// charged to the per-address budget (unless this request already
	// created a session above).
	lease := clientSession.Attach()
	if lease == nil {
		if !rateLimited {
			if !allowSessionCreation(c.ClientIP()) {
				c.JSON(http.StatusTooManyRequests, gin.H{"success": false, "error": "too many sessions"})
				return
			}
		}
		var ok bool
		sessionID, clientSession, ok = createSession(sessionID)
		if !ok {
			c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "error": "session limit reached"})
			return
		}
		lease = clientSession.Attach()
	}
	// Release runs before Detach (defers are LIFO): the next connection
	// waits for the release before it reads from the shared channel,
	// and only then the session may enter its grace window.
	defer clientSession.Detach(lease)
	defer lease.Release()

	c.Writer.Header().Set("Content-Type", "text/event-stream")
	c.Writer.Header().Set("Cache-Control", "no-cache")
	c.Writer.Header().Set("Connection", "keep-alive")
	// Tell nginx (and similar proxies) to forward our response
	// immediately instead of buffering it -- otherwise keepalive
	// frames can sit in the proxy buffer and never reach the client.
	c.Writer.Header().Set("X-Accel-Buffering", "no")
	c.SSEvent("SessionId", sessionID)
	// The resume token travels with the session id: the client has to
	// send it back to resume the session. On a resume the same token is
	// sent again -- a reloaded page has no memory of it, and the client
	// simply starts a new session instead.
	c.SSEvent("SessionToken", clientSession.ResumeToken())

	clientCfg := buildClientConfig(configGetter(), c.ClientIP())
	configJson, err := json.Marshal(clientCfg)
	if err != nil {
		log.Default().Printf("session: marshal client config failed: %v", err)
		c.AbortWithStatus(http.StatusInternalServerError)
		return
	}
	c.SSEvent("Config", string(configJson))
	c.Writer.Flush()

	interfaceCacheJson, err := json.Marshal(timer.GetInterfaceCachesSnapshot())
	if err != nil {
		log.Default().Printf("session: marshal interface cache failed: %v", err)
		c.AbortWithStatus(http.StatusInternalServerError)
		return
	}
	c.SSEvent("InterfaceCache", string(interfaceCacheJson))
	c.Writer.Flush()

	keepalive := time.NewTicker(resolveKeepaliveInterval())
	defer keepalive.Stop()

	for {
		select {
		case <-c.Request.Context().Done():
			// The client dropped the connection. The session itself
			// stays alive for the grace window so a reconnect can
			// resume it; only this connection ends here.
			return
		case <-lease.Takeover():
			// A newer connection took over this session (the resume
			// path on /session). Drop out so we don't keep emitting
			// on a writer that the new handler now owns.
			return
		case <-clientSession.Done():
			// The session was torn down (grace window elapsed or a
			// higher-level teardown). Stop emitting.
			return
		case <-keepalive.C:
			// SSE comment frame ("\n:keepalive\n\n"). Browsers and
			// EventSource clients ignore lines that start with ":" so
			// this is a no-op from their POV, but the bytes still
			// flow through the chunked stream -- which is enough to
			// keep http.Server's WriteDeadline fresh and to keep any
			// upstream proxy from idle-timing out the connection.
			if _, err := c.Writer.WriteString(":keepalive\n\n"); err != nil {
				// Client socket is gone (or the writer has been
				// closed for some other reason). Stop the goroutine
				// so we no longer pin a session entry in the global
				// map.
				log.Default().Printf("session: keepalive write failed, closing: %v", err)
				return
			}
			c.Writer.Flush()
		case msg, ok := <-clientSession.Channel:
			if !ok {
				return
			}
			if !deliverMessage(c, clientSession, lease, msg) {
				return
			}
		}
	}
}

// deliverMessage writes a session message to the SSE stream.
//
// It returns false when the lease was superseded in the meantime: the
// message then belongs to the newer connection, so it is handed back to
// the session channel instead of being delivered to a client that has
// already been replaced. The caller must stop streaming in that case.
func deliverMessage(c *gin.Context, clientSession *client.ClientSession, lease *client.Lease, msg *client.Message) bool {
	// Give the takeover priority over delivery: when a newer
	// connection took the lease over while the select was parked on
	// the channel, the message belongs to the new connection.
	if lease.Superseded() {
		clientSession.HandBack(msg)
		return false
	}
	c.SSEvent(msg.Name, msg.Content)
	c.Writer.Flush()
	return true
}
