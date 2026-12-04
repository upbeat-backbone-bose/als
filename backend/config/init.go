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

type ALSConfig struct {
	ListenHost string `json:"-"`
	ListenPort string `json:"-"`

	Location string `json:"location"`

	PublicIPv4 string `json:"public_ipv4"`
	PublicIPv6 string `json:"public_ipv6"`

	Iperf3StartPort int `json:"-"`
	Iperf3EndPort   int `json:"-"`

	SpeedtestFileList []string `json:"speedtest_files"`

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

		SpeedtestFileList: []string{"1MB", "10MB", "100MB", "1GB", "100GB"},
		PublicIPv4:        "",
		PublicIPv6:        "",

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
