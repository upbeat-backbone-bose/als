package config

import (
	"context"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"time"
)

var Config *ALSConfig
var IsInternalCall bool

// MaxSupportedSpeedtestFileSize is the largest per-response byte cap the
// speedtest endpoints support: one gibibyte.
//
// The ceiling is also the default, so it does not make the shipped
// deployment any smaller than before -- what it does is retire the 100GB
// tier this project used to ship, because a single response larger than a
// gibibyte buys nothing measurable while it multiplies the egress one
// anonymous request can pull out of the host. It also keeps the two
// speedtest endpoints in step: the LibreSpeed garbage chunks are capped by
// the protocol at 1024 MiB anyway, so a cap above 1 GiB could never be
// honoured by both of them.
//
// SPEEDTEST_MAX_FILE_SIZE may therefore only lower the cap; a larger value
// is refused.
const MaxSupportedSpeedtestFileSize int64 = 1024 * 1024 * 1024

// DefaultSpeedtestMaxFileSize is the per-response byte cap applied to the
// speedtest endpoints when the operator does not override it. One gibibyte
// is enough for an accurate bandwidth measurement and bounds what a single
// anonymous request can push out of the host.
const DefaultSpeedtestMaxFileSize int64 = MaxSupportedSpeedtestFileSize

// DefaultMaxSessions is the number of concurrent sessions a server keeps
// before it refuses to mint new ones (HTTP 503).
//
// The cap bounds the memory a single anonymous visitor can pin: every live
// session holds a channel, a context and its pending requests. Zero means
// unlimited, which is what an operator who knows the traffic pattern opts
// into explicitly.
const DefaultMaxSessions = 2048

// DefaultSessionRateLimit is the number of new sessions one client address
// may create per minute.
//
// A browser opens a session per tab and a crawler opens one per request, so
// the limit only bites when a single address is creating sessions in bulk.
// Zero means unlimited.
const DefaultSessionRateLimit = 30

type ALSConfig struct {
	ListenHost string `json:"-"`
	ListenPort string `json:"-"`

	Location string `json:"location"`

	PublicIPv4 string `json:"public_ipv4"`
	PublicIPv6 string `json:"public_ipv6"`

	Iperf3StartPort int `json:"-"`
	Iperf3EndPort   int `json:"-"`

	// SpeedtestFileList holds the CONFIGURED test-file tiers, exactly as
	// the operator set them (SPEEDTEST_FILE_LIST, or the default list).
	// The effective list -- the tiers that are actually served and that
	// the client is offered -- is config.SpeedtestFiles(), which drops
	// every entry that is invalid or above SpeedtestMaxFileSize.
	SpeedtestFileList []string `json:"speedtest_files"`

	// SpeedtestMaxFileSize caps the number of bytes a single speedtest
	// response may carry (the fake-file download and the LibreSpeed
	// garbage chunks). json:"-" because it is an internal limit the UI
	// does not need to know: the frontend builds its size picker from
	// the effective list (config.SpeedtestFiles()), which is filtered
	// against this cap.
	SpeedtestMaxFileSize int64 `json:"-"`

	// PublicBaseURL is the externally reachable base address of this
	// server ("http://als.example.com:8000"). The UI uses it for the
	// links it builds as absolute URLs -- the file speedtest links --
	// because the auto-detected public IP is not reachable from every
	// client: a server behind NAT, behind a tunnel or behind a CDN
	// answers on its domain, not on the address ipify reports.
	//
	// Empty means "derive the links from the detected public IP", which
	// is the behaviour of the deployments that never set it.
	PublicBaseURL string `json:"public_base_url"`

	SponsorMessage string `json:"sponsor_message"`

	FeaturePing            bool `json:"feature_ping"`
	FeatureShell           bool `json:"feature_shell"`
	FeatureLibrespeed      bool `json:"feature_librespeed"`
	FeatureFileSpeedtest   bool `json:"feature_filespeedtest"`
	FeatureSpeedtestDotNet bool `json:"feature_speedtest_dot_net"`
	FeatureIperf3          bool `json:"feature_iperf3"`
	FeatureMTR             bool `json:"feature_mtr"`
	FeatureTraceroute      bool `json:"feature_traceroute"`
	FeatureIfaceTraffic    bool `json:"feature_iface_traffic"`

	// FeaturePprof gates the /debug/pprof/* debug endpoints. It is an
	// internal switch, never exposed to clients: the pprof handlers leak
	// the build path, the dependency versions and a CPU-sampling DoS knob
	// (the "seconds" query parameter is attacker controlled). It carries
	// json:"-" for the same reason ListenHost / ListenPort / the iperf3
	// port range do -- it must never reach the client-facing projection.
	FeaturePprof bool `json:"-"`

	// AllowedOrigins is the allow-list of origins that may open the shell
	// WebSocket, in the normalized "scheme://host[:port]" form. It is
	// json:"-" because it is an internal limit: it must never reach the
	// client-facing projection.
	//
	// An empty list means same-origin only: the upgrade request has to
	// carry an Origin whose host equals the request Host.
	AllowedOrigins []string `json:"-"`

	// MaxSessions caps the number of live sessions. Zero means unlimited.
	// Internal limit, never exposed to clients.
	MaxSessions int `json:"-"`

	// SessionRateLimit caps the number of new sessions one client address
	// may create per minute. Zero means unlimited. Internal limit, never
	// exposed to clients.
	SessionRateLimit int `json:"-"`

	// TrustedProxies lists the IPs / CIDRs whose X-Forwarded-For header is
	// believed. An empty list trusts no proxy: the client address is
	// always the TCP peer. Internal limit, never exposed to clients.
	TrustedProxies []string `json:"-"`
}

func GetDefaultConfig() *ALSConfig {
	defaultConfig := &ALSConfig{
		ListenHost:      "0.0.0.0",
		ListenPort:      "80",
		Location:        "",
		Iperf3StartPort: 30000,
		Iperf3EndPort:   31000,

		SpeedtestFileList: []string{"1MB", "10MB", "100MB", "1GB"},
		PublicIPv4:        "",
		PublicIPv6:        "",

		SpeedtestMaxFileSize: DefaultSpeedtestMaxFileSize,

		MaxSessions:      DefaultMaxSessions,
		SessionRateLimit: DefaultSessionRateLimit,

		FeaturePing:            true,
		FeatureShell:           true,
		FeatureLibrespeed:      true,
		FeatureFileSpeedtest:   true,
		FeatureSpeedtestDotNet: true,
		FeatureIperf3:          true,
		FeatureMTR:             true,
		FeatureTraceroute:      true,
		FeatureIfaceTraffic:    true,

		// pprof is OFF by default. Enable it explicitly with
		// ENABLE_PPROF=true when a production incident needs a heap or
		// goroutine dump.
		FeaturePprof: false,
	}

	return defaultConfig
}

func Load() {
	// default config
	Config = GetDefaultConfig()
	LoadFromEnv()
}

// MaxSpeedtestFileSize returns the per-response byte cap for the speedtest
// endpoints. It is nil-safe: before the configuration is loaded (the
// --shell mode, unit tests) it falls back to the default.
func MaxSpeedtestFileSize() int64 {
	return maxSpeedtestFileSizeOf(Config)
}

// maxSpeedtestFileSizeOf returns the effective cap of the given
// configuration: an unset or non-positive value falls back to the default.
func maxSpeedtestFileSizeOf(cfg *ALSConfig) int64 {
	if cfg == nil || cfg.SpeedtestMaxFileSize <= 0 {
		return DefaultSpeedtestMaxFileSize
	}
	return cfg.SpeedtestMaxFileSize
}

// SpeedtestFiles returns the effective list of servable test-file sizes of
// the global configuration: the configured tiers minus every entry that is
// invalid or larger than the cap.
//
// The filter runs on every call, so the list the client is offered and the
// list the fake-file handler serves can never disagree with the cap -- not
// even when the configuration is replaced at runtime. Nil-safe for the same
// reason as above.
func SpeedtestFiles() []string {
	return SpeedtestFilesOf(Config)
}

// SpeedtestFilesOf returns the effective list of servable test-file sizes
// of the given configuration: the configured tiers minus every entry that
// is invalid or larger than the cap of that configuration.
func SpeedtestFilesOf(cfg *ALSConfig) []string {
	if cfg == nil {
		return nil
	}
	return filterSpeedtestFiles(cfg.SpeedtestFileList, maxSpeedtestFileSizeOf(cfg))
}

// ConfiguredSpeedtestFiles returns the test-file tiers exactly as they
// were configured (SPEEDTEST_FILE_LIST, or the default list), without the
// cap filter.
//
// The fake-file handler uses this list as its allow list and enforces the
// cap itself, so the limit is applied where the bytes are produced. The
// client is offered the effective list (SpeedtestFiles) instead.
func ConfiguredSpeedtestFiles() []string {
	if Config == nil {
		return nil
	}
	return Config.SpeedtestFileList
}
func LoadWebConfig() {
	Load()
	LoadSponsorMessage()
	log.Default().Println("Loading config for web services...")

	_, err := exec.LookPath("iperf3")
	if err != nil {
		log.Default().Println("WARN: Disable iperf3 due to not found")
		Config.FeatureIperf3 = false
	}

	if Config.RuntimePublicIPv4() == "" && Config.RuntimePublicIPv6() == "" {
		go func() {
			updatePublicIP()
			if Config.RuntimeLocation() == "" {
				updateLocation()
			}
		}()
	}

}

func LoadSponsorMessage() {
	if Config.SponsorMessage == "" {
		return
	}

	log.Default().Println("Loading sponsor message...")

	if _, err := os.Stat(Config.SponsorMessage); err == nil {
		content, err := os.ReadFile(Config.SponsorMessage)
		if err == nil {
			Config.SponsorMessage = string(content)
			return
		}
	}

	httpClient := &http.Client{Timeout: 5 * time.Second}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, Config.SponsorMessage, http.NoBody)
	if err == nil {
		resp, err := httpClient.Do(req)
		if err == nil {
			defer func() { _ = resp.Body.Close() }()
			if resp.StatusCode != http.StatusOK {
				log.Default().Println("ERROR: Failed to load sponsor message.")
				return
			}
			content, err := io.ReadAll(resp.Body)
			if err == nil {
				log.Default().Println("Loaded sponsor message from url.")
				Config.SponsorMessage = string(content)
				return
			}
		}
	}

	log.Default().Println("ERROR: Failed to load sponsor message.")
}
