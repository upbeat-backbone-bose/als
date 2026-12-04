package config

import (
	"log"
	"os"
	"strconv"
	"strings"
)

func LoadFromEnv() {
	envVarsString := map[string]*string{
		"LISTEN_IP":       &Config.ListenHost,
		"HTTP_PORT":       &Config.ListenPort,
		"LOCATION":        &Config.Location,
		"PUBLIC_IPV4":     &Config.PublicIPv4,
		"PUBLIC_IPV6":     &Config.PublicIPv6,
		"SPONSOR_MESSAGE": &Config.SponsorMessage,
	}

	envVarsInt := map[string]*int{
		"UTILITIES_IPERF3_PORT_MIN": &Config.Iperf3StartPort,
		"UTILITIES_IPERF3_PORT_MAX": &Config.Iperf3EndPort,
	}

	envVarsBool := map[string]*bool{
		"DISPLAY_TRAFFIC":           &Config.FeatureIfaceTraffic,
		"ENABLE_SPEEDTEST":          &Config.FeatureLibrespeed,
		"ENABLE_PPROF":              &Config.FeaturePprof,
		"UTILITIES_SPEEDTESTDOTNET": &Config.FeatureSpeedtestDotNet,
		"UTILITIES_PING":            &Config.FeaturePing,
		"UTILITIES_FAKESHELL":       &Config.FeatureShell,
		"UTILITIES_IPERF3":          &Config.FeatureIperf3,
		"UTILITIES_MTR":             &Config.FeatureMTR,
		"UTILITIES_FILESPEEDTEST":   &Config.FeatureFileSpeedtest,
		"UTILITIES_TRACEROUTE":      &Config.FeatureTraceroute,
	}

	for envVar, configField := range envVarsString {
		if v := os.Getenv(envVar); v != "" {
			*configField = v
		}
	}

	for envVar, configField := range envVarsInt {
		if v := os.Getenv(envVar); v != "" {
			v, err := strconv.Atoi(v)
			if err != nil {
				continue
			}
			*configField = v
		}
	}

	for envVar, configField := range envVarsBool {
		if v := os.Getenv(envVar); v != "" {
			*configField = v == "true"
		}
	}

	if v := os.Getenv("SPEEDTEST_FILE_LIST"); v != "" {
		fileLists := strings.Split(v, " ")
		Config.SpeedtestFileList = fileLists
	}

	// The per-response byte cap has to be resolved before the file list is
	// filtered, because the filter compares against it.
	//
	// The field is reset first so LoadFromEnv stays idempotent: a call
	// that follows an earlier call with SPEEDTEST_MAX_FILE_SIZE set must
	// not inherit that value when the variable is gone or malformed.
	Config.SpeedtestMaxFileSize = DefaultSpeedtestMaxFileSize
	if v := os.Getenv("SPEEDTEST_MAX_FILE_SIZE"); v != "" {
		size, err := ParseSize(v)
		switch {
		case err != nil:
			log.Default().Printf("WARN: invalid SPEEDTEST_MAX_FILE_SIZE %q: %v; keeping %d bytes", v, err, Config.SpeedtestMaxFileSize)
		case size > MaxSupportedSpeedtestFileSize:
			log.Default().Printf("WARN: SPEEDTEST_MAX_FILE_SIZE %q (%d bytes) exceeds the supported maximum of %d bytes (1GB); keeping %d bytes", v, size, MaxSupportedSpeedtestFileSize, Config.SpeedtestMaxFileSize)
		default:
			Config.SpeedtestMaxFileSize = size
		}
	}

	// The filter compares against the accessor, so the list and the
	// request handlers always agree on the effective cap even when the
	// raw field was left unset.
	Config.SpeedtestFileList = filterSpeedtestFiles(Config.SpeedtestFileList, MaxSpeedtestFileSize())

	if !IsInternalCall {
		log.Default().Println("Loading config from environment variables...")
	}
}

// filterSpeedtestFiles drops every configured test-file size that is
// invalid or larger than the per-response byte cap.
//
// The list is the frontend's size picker (it is shipped to the client as
// the "speedtest_files" field), so a dropped entry disappears from the UI
// instead of turning into a button that 404s. Each drop is logged: an
// operator who asked for a 100GB file must learn that the cap removed
// it -- 100GB is above the supported maximum of 1GB and is never
// served.
func filterSpeedtestFiles(files []string, maxSize int64) []string {
	if len(files) == 0 {
		return files
	}

	kept := make([]string, 0, len(files))
	for _, item := range files {
		size, err := ParseSize(item)
		if err != nil {
			log.Default().Printf("WARN: invalid SPEEDTEST_FILE_LIST entry %q: %v; dropped", item, err)
			continue
		}
		if size > maxSize {
			log.Default().Printf("WARN: SPEEDTEST_FILE_LIST entry %q (%d bytes) exceeds SPEEDTEST_MAX_FILE_SIZE (%d bytes); dropped. Raise SPEEDTEST_MAX_FILE_SIZE to keep it.", item, size, maxSize)
			continue
		}
		kept = append(kept, item)
	}
	return kept
}
