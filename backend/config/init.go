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
// The ceiling exists because a larger response buys nothing measurable --
// a bandwidth test needs far less than a gibibyte to saturate a link --
// while it multiplies the egress an anonymous visitor can pull out of the
// host. It also keeps the two speedtest endpoints in step: the LibreSpeed
// garbage chunks are capped by the protocol at 1024 MiB anyway, so a cap
// above 1 GiB could never be honoured by both of them.
const MaxSupportedSpeedtestFileSize int64 = 1024 * 1024 * 1024

// DefaultSpeedtestMaxFileSize is the per-response byte cap applied to the
// speedtest endpoints when the operator does not override it. One gibibyte
// is enough for an accurate bandwidth measurement and bounds what a single
// anonymous request can push out of the host.
const DefaultSpeedtestMaxFileSize int64 = MaxSupportedSpeedtestFileSize

type ALSConfig struct {
	ListenHost string `json:"-"`
	ListenPort string `json:"-"`

	Location string `json:"location"`

	PublicIPv4 string `json:"public_ipv4"`
	PublicIPv6 string `json:"public_ipv6"`

	Iperf3StartPort int `json:"-"`
	Iperf3EndPort   int `json:"-"`

	SpeedtestFileList []string `json:"speedtest_files"`

	// SpeedtestMaxFileSize caps the number of bytes a single speedtest
	// response may carry (the fake-file download and the LibreSpeed
	// garbage chunks). json:"-" because it is an internal limit the UI
	// does not need to know: the frontend builds its size picker from
	// SpeedtestFileList, which is already filtered against this cap.
	SpeedtestMaxFileSize int64 `json:"-"`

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
	if Config == nil || Config.SpeedtestMaxFileSize <= 0 {
		return DefaultSpeedtestMaxFileSize
	}
	return Config.SpeedtestMaxFileSize
}

// SpeedtestFiles returns the effective list of servable test-file sizes.
// Entries that exceed MaxSpeedtestFileSize are dropped when the
// configuration is loaded, so the frontend never offers a size the backend
// would refuse. Nil-safe for the same reason as above.
func SpeedtestFiles() []string {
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

	if Config.PublicIPv4 == "" && Config.PublicIPv6 == "" {
		go func() {
			updatePublicIP()
			if Config.Location == "" {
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
