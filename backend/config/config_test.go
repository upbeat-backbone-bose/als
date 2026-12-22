package config

import (
	"reflect"
	"testing"
)

// withEnv sets env vars for the duration of t, restoring originals after.
// Returns a cleanup function for use with t.Cleanup.
func withEnv(t *testing.T, vars map[string]string) {
	t.Helper()
	originals := make(map[string]string, len(vars))
	missing := make(map[string]struct{}, len(vars))
	for k := range vars {
		if v, ok := lookup(k); ok {
			originals[k] = v
		} else {
			missing[k] = struct{}{}
		}
	}
	for k, v := range vars {
		setenv(k, v)
	}
	t.Cleanup(func() {
		for k := range vars {
			if _, was := missing[k]; was {
				unsetenv(k)
			} else {
				setenv(k, originals[k])
			}
		}
	})
}

func TestGetDefaultConfig(t *testing.T) {

	got := GetDefaultConfig()

	checks := []struct {
		name string
		got  any
		want any
	}{
		{"ListenHost", got.ListenHost, "0.0.0.0"},
		{"ListenPort", got.ListenPort, "80"},
		{"Location", got.Location, ""},
		{"Iperf3StartPort", got.Iperf3StartPort, 30000},
		{"Iperf3EndPort", got.Iperf3EndPort, 31000},
		{"SpeedtestFileList", got.SpeedtestFileList, []string{"1MB", "10MB", "100MB", "1GB"}},
		{"SpeedtestMaxFileSize", got.SpeedtestMaxFileSize, DefaultSpeedtestMaxFileSize},
		{"FeaturePing", got.FeaturePing, true},
		{"FeatureShell", got.FeatureShell, true},
		{"FeatureLibrespeed", got.FeatureLibrespeed, true},
		{"FeatureFileSpeedtest", got.FeatureFileSpeedtest, true},
		{"FeatureSpeedtestDotNet", got.FeatureSpeedtestDotNet, true},
		{"FeatureIperf3", got.FeatureIperf3, true},
		{"FeatureMTR", got.FeatureMTR, true},
		{"FeatureTraceroute", got.FeatureTraceroute, true},
		{"FeatureIfaceTraffic", got.FeatureIfaceTraffic, true},
		{"FeaturePprof", got.FeaturePprof, false},
	}
	for _, c := range checks {
		if !equalish(c.got, c.want) {
			t.Errorf("%s = %v; want %v", c.name, c.got, c.want)
		}
	}
}

// equalish compares two values, falling back to reflect.DeepEqual for
// slices and maps (which `==` rejects).
func equalish(a, b any) bool {
	if _, ok := a.([]string); ok {
		return reflect.DeepEqual(a, b)
	}
	return a == b
}

func TestLoadFromEnvStringFields(t *testing.T) {
	withEnv(t, map[string]string{
		"LISTEN_IP":       "127.0.0.1",
		"HTTP_PORT":       "8080",
		"LOCATION":        "Earth",
		"PUBLIC_IPV4":     "1.2.3.4",
		"PUBLIC_IPV6":     "::1",
		"SPONSOR_MESSAGE": "hi",
	})
	Config = GetDefaultConfig()
	prevInternal := IsInternalCall
	IsInternalCall = true
	t.Cleanup(func() {
		IsInternalCall = prevInternal
	})

	LoadFromEnv()

	if Config.ListenHost != "127.0.0.1" {
		t.Errorf("ListenHost = %q", Config.ListenHost)
	}
	if Config.ListenPort != "8080" {
		t.Errorf("ListenPort = %q", Config.ListenPort)
	}
	if got := Config.RuntimeLocation(); got != "Earth" {
		t.Errorf("Location = %q", got)
	}
	if got := Config.RuntimePublicIPv4(); got != "1.2.3.4" {
		t.Errorf("PublicIPv4 = %q", got)
	}
	if got := Config.RuntimePublicIPv6(); got != "::1" {
		t.Errorf("PublicIPv6 = %q", got)
	}
	if Config.SponsorMessage != "hi" {
		t.Errorf("SponsorMessage = %q", Config.SponsorMessage)
	}
}

func TestLoadFromEnvIntFields(t *testing.T) {
	withEnv(t, map[string]string{
		"UTILITIES_IPERF3_PORT_MIN": "40000",
		"UTILITIES_IPERF3_PORT_MAX": "50000",
	})
	withConfig(t, GetDefaultConfig())
	withInternalCall(t, true)

	LoadFromEnv()

	if Config.Iperf3StartPort != 40000 {
		t.Errorf("Iperf3StartPort = %d", Config.Iperf3StartPort)
	}
	if Config.Iperf3EndPort != 50000 {
		t.Errorf("Iperf3EndPort = %d", Config.Iperf3EndPort)
	}
}

func TestLoadFromEnvIntFieldsInvalidIgnored(t *testing.T) {
	// Invalid integer env vars must not overwrite the default; the loop
	// continues to the next entry.
	withEnv(t, map[string]string{
		"UTILITIES_IPERF3_PORT_MIN": "not-a-number",
	})
	withConfig(t, GetDefaultConfig())
	withInternalCall(t, true)

	LoadFromEnv()

	if Config.Iperf3StartPort != 30000 {
		t.Errorf("invalid int must be ignored; got %d", Config.Iperf3StartPort)
	}
}

func TestLoadFromEnvBoolFields(t *testing.T) {
	tests := []struct {
		name  string
		value string
		want  bool
	}{
		{"true sets true", "true", true},
		{"empty stays default (set via default)", "true", true},
		{"anything else sets false", "false", false},
		{"true is exact match only", "True", false}, // case-sensitive
		{"numeric 1 is false", "1", false},
		{"empty string", "", false},
		{"random text", "yes", false},
		{"uppercase TRUE", "TRUE", false},
		{"numeric 0", "0", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			withEnv(t, map[string]string{"UTILITIES_PING": tt.value})
			// Start from a zero config so bool default is false; tests
			// using "true" that depends on GetDefaultConfig have their
			// own dedicated cases.
			if tt.value == "true" && tt.want {
				withConfig(t, GetDefaultConfig())
			} else {
				withConfig(t, &ALSConfig{})
			}
			withInternalCall(t, true)

			LoadFromEnv()

			if Config.FeaturePing != tt.want {
				t.Errorf("FeaturePing = %v; want %v", Config.FeaturePing, tt.want)
			}
		})
	}
}

func TestLoadFromEnvAllBoolFields(t *testing.T) {
	// Toggle every bool field via env and verify propagation.
	withEnv(t, map[string]string{
		"DISPLAY_TRAFFIC":           "true",
		"ENABLE_SPEEDTEST":          "true",
		"ENABLE_PPROF":              "true",
		"UTILITIES_SPEEDTESTDOTNET": "true",
		"UTILITIES_PING":            "true",
		"UTILITIES_FAKESHELL":       "true",
		"UTILITIES_IPERF3":          "true",
		"UTILITIES_MTR":             "true",
		"UTILITIES_FILESPEEDTEST":   "true",
		"UTILITIES_TRACEROUTE":      "true",
	})
	// Start from a config where everything is false.
	withConfig(t, &ALSConfig{})
	withInternalCall(t, true)

	LoadFromEnv()

	want := []bool{
		Config.FeatureIfaceTraffic,
		Config.FeatureLibrespeed,
		Config.FeatureSpeedtestDotNet,
		Config.FeaturePing,
		Config.FeatureShell,
		Config.FeatureIperf3,
		Config.FeatureMTR,
		Config.FeatureFileSpeedtest,
		Config.FeatureTraceroute,
		Config.FeaturePprof,
	}
	for i, w := range want {
		if !w {
			t.Errorf("bool field %d not set to true after LoadFromEnv", i)
		}
	}
}

// TestLoadFromEnvPprofIsOffByDefault pins the fail-closed contract for the
// pprof debug endpoints: without ENABLE_PPROF the switch must stay false,
// so the endpoints are never mounted.
func TestLoadFromEnvPprofIsOffByDefault(t *testing.T) {
	withEnv(t, map[string]string{})
	withConfig(t, GetDefaultConfig())
	withInternalCall(t, true)

	LoadFromEnv()

	if Config.FeaturePprof {
		t.Error("FeaturePprof = true without ENABLE_PPROF; pprof must be opt-in")
	}
}

// TestLoadFromEnvPprofOptIn covers the explicit opt-in path.
func TestLoadFromEnvPprofOptIn(t *testing.T) {
	withEnv(t, map[string]string{"ENABLE_PPROF": "true"})
	withConfig(t, GetDefaultConfig())
	withInternalCall(t, true)

	LoadFromEnv()

	if !Config.FeaturePprof {
		t.Error("FeaturePprof = false with ENABLE_PPROF=true")
	}
}

func TestLoadFromEnvSpeedtestFileList(t *testing.T) {
	withEnv(t, map[string]string{
		"SPEEDTEST_FILE_LIST": "1MB 10MB 100MB",
	})
	withConfig(t, GetDefaultConfig())
	withInternalCall(t, true)

	LoadFromEnv()

	if len(Config.SpeedtestFileList) != 3 {
		t.Fatalf("SpeedtestFileList len = %d; want 3", len(Config.SpeedtestFileList))
	}
	if Config.SpeedtestFileList[0] != "1MB" || Config.SpeedtestFileList[2] != "100MB" {
		t.Errorf("SpeedtestFileList = %v", Config.SpeedtestFileList)
	}
}

func TestLoadFromEnvEmptyVarsKeepDefaults(t *testing.T) {
	// No env vars set: Config should equal GetDefaultConfig() after Load().
	withConfig(t, GetDefaultConfig())
	withInternalCall(t, true)

	LoadFromEnv()

	def := GetDefaultConfig()
	if Config.ListenHost != def.ListenHost {
		t.Errorf("ListenHost changed despite empty env")
	}
	if Config.Iperf3StartPort != def.Iperf3StartPort {
		t.Errorf("Iperf3StartPort changed despite empty env")
	}
	if !Config.FeaturePing {
		t.Errorf("FeaturePing became false despite empty env")
	}
}

func TestLoadFromEnvLogsWhenNotInternalCall(t *testing.T) {
	// When IsInternalCall is false the function logs -- we just verify it
	// does not panic; the log is a side effect we cannot easily assert.
	withConfig(t, GetDefaultConfig())
	withInternalCall(t, false)

	LoadFromEnv()
}

func TestLoad(t *testing.T) {
	// Load must reset to defaults then apply env. With no env vars set,
	// the result equals GetDefaultConfig().
	withEnv(t, map[string]string{
		"LISTEN_IP": "10.0.0.1",
	})
	withInternalCall(t, true)

	Load()

	if Config.ListenHost != "10.0.0.1" {
		t.Errorf("ListenHost = %q", Config.ListenHost)
	}
	if Config.Iperf3StartPort != 30000 {
		t.Errorf("default port not restored before LoadFromEnv; got %d", Config.Iperf3StartPort)
	}
}

func TestLoadFromEnvSpeedtestFileListEmpty(t *testing.T) {
	withEnv(t, map[string]string{"SPEEDTEST_FILE_LIST": ""})
	withConfig(t, GetDefaultConfig())
	withInternalCall(t, true)

	LoadFromEnv()

	if len(Config.SpeedtestFileList) == 0 {
		t.Error("empty env var must not overwrite default SpeedtestFileList")
	}
}

func TestLoadFromEnvSpeedtestFileListSingleItem(t *testing.T) {
	withEnv(t, map[string]string{"SPEEDTEST_FILE_LIST": "1GB"})
	withConfig(t, GetDefaultConfig())
	withInternalCall(t, true)

	LoadFromEnv()

	if len(Config.SpeedtestFileList) != 1 {
		t.Fatalf("len = %d; want 1", len(Config.SpeedtestFileList))
	}
	if Config.SpeedtestFileList[0] != "1GB" {
		t.Errorf("SpeedtestFileList[0] = %q", Config.SpeedtestFileList[0])
	}
}

// TestLoadFromEnvSpeedtestMaxFileSize covers the per-response byte cap.
func TestLoadFromEnvSpeedtestMaxFileSize(t *testing.T) {
	withEnv(t, map[string]string{"SPEEDTEST_MAX_FILE_SIZE": "512MB"})
	withConfig(t, GetDefaultConfig())
	withInternalCall(t, true)

	LoadFromEnv()

	if Config.SpeedtestMaxFileSize != 512*1024*1024 {
		t.Errorf("SpeedtestMaxFileSize = %d; want %d", Config.SpeedtestMaxFileSize, 512*1024*1024)
	}
}

// TestLoadFromEnvSpeedtestMaxFileSizeInvalidKeepsDefault pins the
// fail-safe behaviour: a malformed value must not silently disable the
// cap.
func TestLoadFromEnvSpeedtestMaxFileSizeInvalidKeepsDefault(t *testing.T) {
	withEnv(t, map[string]string{"SPEEDTEST_MAX_FILE_SIZE": "not-a-size"})
	withConfig(t, GetDefaultConfig())
	withInternalCall(t, true)

	LoadFromEnv()

	if Config.SpeedtestMaxFileSize != DefaultSpeedtestMaxFileSize {
		t.Errorf("invalid size must keep the default; got %d", Config.SpeedtestMaxFileSize)
	}
}

// TestLoadFromEnvSpeedtestMaxFileSizeAboveSupportedMaximumIsRejected
// pins the supported ceiling: a cap above 1 GiB is refused, so the
// per-response limit can never exceed what the LibreSpeed protocol and
// the default file list can deliver.
func TestLoadFromEnvSpeedtestMaxFileSizeAboveSupportedMaximumIsRejected(t *testing.T) {
	withEnv(t, map[string]string{"SPEEDTEST_MAX_FILE_SIZE": "4GB"})
	withConfig(t, GetDefaultConfig())
	withInternalCall(t, true)

	LoadFromEnv()

	if Config.SpeedtestMaxFileSize != DefaultSpeedtestMaxFileSize {
		t.Errorf("SpeedtestMaxFileSize = %d; want the default %d (the supported maximum is %d)",
			Config.SpeedtestMaxFileSize, DefaultSpeedtestMaxFileSize, MaxSupportedSpeedtestFileSize)
	}
}

// TestLoadFromEnvSpeedtestMaxFileSizeResetsBetweenCalls pins that
// LoadFromEnv is idempotent: a call that follows an earlier call with
// SPEEDTEST_MAX_FILE_SIZE set must not inherit that value when the
// variable is gone.
func TestLoadFromEnvSpeedtestMaxFileSizeResetsBetweenCalls(t *testing.T) {
	withConfig(t, GetDefaultConfig())
	withInternalCall(t, true)

	withEnv(t, map[string]string{"SPEEDTEST_MAX_FILE_SIZE": "512MB"})
	LoadFromEnv()
	if Config.SpeedtestMaxFileSize != 512*1024*1024 {
		t.Fatalf("SpeedtestMaxFileSize = %d; want %d", Config.SpeedtestMaxFileSize, 512*1024*1024)
	}

	unsetenv("SPEEDTEST_MAX_FILE_SIZE")
	LoadFromEnv()
	if Config.SpeedtestMaxFileSize != DefaultSpeedtestMaxFileSize {
		t.Errorf("SpeedtestMaxFileSize = %d after the variable was removed; want the default %d",
			Config.SpeedtestMaxFileSize, DefaultSpeedtestMaxFileSize)
	}
}

// TestFilterSpeedtestFilesUsesEffectiveCap pins that the list filter and
// the request handlers agree on the effective cap: the filter drops
// everything above the accessor value, so a config whose raw field was
// left unset does not lose its whole list.
func TestFilterSpeedtestFilesUsesEffectiveCap(t *testing.T) {
	withConfig(t, &ALSConfig{
		SpeedtestFileList:    []string{"1MB", "1GB"},
		SpeedtestMaxFileSize: 0,
	})

	got := filterSpeedtestFiles(Config.SpeedtestFileList, MaxSpeedtestFileSize())
	want := []string{"1MB", "1GB"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("filterSpeedtestFiles = %v; want %v", got, want)
	}
}

// TestLoadFromEnvSpeedtestFileListFilteredByCap covers the list filter:
// sizes larger than the cap are dropped from the effective list so the
// frontend never offers a file the backend would refuse.
func TestLoadFromEnvSpeedtestFileListFilteredByCap(t *testing.T) {
	withEnv(t, map[string]string{
		"SPEEDTEST_FILE_LIST":     "1MB 10MB 100MB 1GB 100GB",
		"SPEEDTEST_MAX_FILE_SIZE": "1GB",
	})
	withConfig(t, GetDefaultConfig())
	withInternalCall(t, true)

	LoadFromEnv()

	want := []string{"1MB", "10MB", "100MB", "1GB"}
	if got := SpeedtestFiles(); !reflect.DeepEqual(got, want) {
		t.Errorf("SpeedtestFiles() = %v; want %v", got, want)
	}
	// The configured list keeps the raw entry: it is the base the filter
	// is applied to, so LoadFromEnv stays idempotent.
	if got := Config.SpeedtestFileList; len(got) != 5 {
		t.Errorf("SpeedtestFileList = %v; want the 5 configured entries", got)
	}
}

// TestLoadFromEnvSpeedtestFileListIsIdempotent pins that a second
// LoadFromEnv call does not inherit the entries the first call dropped:
// the cap is reset to its default, so the tier that fits again must come
// back.
func TestLoadFromEnvSpeedtestFileListIsIdempotent(t *testing.T) {
	withConfig(t, GetDefaultConfig())
	withInternalCall(t, true)

	withEnv(t, map[string]string{
		"SPEEDTEST_FILE_LIST":     "1MB 10MB 100MB 1GB 100GB",
		"SPEEDTEST_MAX_FILE_SIZE": "512MB",
	})
	LoadFromEnv()
	if got, want := SpeedtestFiles(), []string{"1MB", "10MB", "100MB"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("SpeedtestFiles() = %v; want %v", got, want)
	}

	unsetenv("SPEEDTEST_MAX_FILE_SIZE")
	LoadFromEnv()
	if got, want := SpeedtestFiles(), []string{"1MB", "10MB", "100MB", "1GB"}; !reflect.DeepEqual(got, want) {
		t.Errorf("SpeedtestFiles() = %v after the cap was removed; want %v", got, want)
	}
}

// TestSpeedtestFilesFiltersAgainstTheCap pins that the accessor itself
// enforces the cap: a configuration built in code (not through
// LoadFromEnv) must not offer a tier the backend would refuse.
func TestSpeedtestFilesFiltersAgainstTheCap(t *testing.T) {
	withConfig(t, &ALSConfig{
		SpeedtestFileList:    []string{"1MB", "100GB", "bogus"},
		SpeedtestMaxFileSize: 1024 * 1024 * 1024,
	})

	if got, want := SpeedtestFiles(), []string{"1MB"}; !reflect.DeepEqual(got, want) {
		t.Errorf("SpeedtestFiles() = %v; want %v", got, want)
	}
}

// TestLoadFromEnvSpeedtestFileListFilteredByLoweredCap proves the filter
// follows the cap in both directions: a cap below the supported maximum
// keeps only the tiers that fit.
func TestLoadFromEnvSpeedtestFileListFilteredByLoweredCap(t *testing.T) {
	withEnv(t, map[string]string{
		"SPEEDTEST_FILE_LIST":     "1MB 10MB 100MB 1GB 100GB",
		"SPEEDTEST_MAX_FILE_SIZE": "512MB",
	})
	withConfig(t, GetDefaultConfig())
	withInternalCall(t, true)

	LoadFromEnv()

	want := []string{"1MB", "10MB", "100MB"}
	if got := SpeedtestFiles(); !reflect.DeepEqual(got, want) {
		t.Errorf("SpeedtestFiles() = %v; want %v", got, want)
	}
}

// TestLoadFromEnvSpeedtestFileListDropsEntryAboveSupportedMaximum pins
// the supported ceiling end to end: 100GB is above the maximum cap of
// 1GB, so it is never served and never offered to the frontend -- even
// when the operator asks for it explicitly.
func TestLoadFromEnvSpeedtestFileListDropsEntryAboveSupportedMaximum(t *testing.T) {
	withEnv(t, map[string]string{
		"SPEEDTEST_FILE_LIST":     "1GB 100GB",
		"SPEEDTEST_MAX_FILE_SIZE": "100GB",
	})
	withConfig(t, GetDefaultConfig())
	withInternalCall(t, true)

	LoadFromEnv()

	if Config.SpeedtestMaxFileSize != DefaultSpeedtestMaxFileSize {
		t.Errorf("SpeedtestMaxFileSize = %d; want the default %d (100GB is above the supported maximum %d)",
			Config.SpeedtestMaxFileSize, DefaultSpeedtestMaxFileSize, MaxSupportedSpeedtestFileSize)
	}
	want := []string{"1GB"}
	if got := SpeedtestFiles(); !reflect.DeepEqual(got, want) {
		t.Errorf("SpeedtestFiles() = %v; want %v", got, want)
	}
}

// TestLoadFromEnvSpeedtestFileListDropsInvalidEntry covers a malformed
// entry: it is dropped instead of being shipped to the frontend as a size
// the backend would refuse.
func TestLoadFromEnvSpeedtestFileListDropsInvalidEntry(t *testing.T) {
	withEnv(t, map[string]string{"SPEEDTEST_FILE_LIST": "1MB bogus 10MB"})
	withConfig(t, GetDefaultConfig())
	withInternalCall(t, true)

	LoadFromEnv()

	want := []string{"1MB", "10MB"}
	if got := SpeedtestFiles(); !reflect.DeepEqual(got, want) {
		t.Errorf("SpeedtestFiles() = %v; want %v", got, want)
	}
}

// TestFilterSpeedtestFiles covers the filter directly, including the
// "cap is not yet applied" edge where the cap is smaller than every
// configured size.
func TestFilterSpeedtestFiles(t *testing.T) {
	tests := []struct {
		name    string
		files   []string
		maxSize int64
		want    []string
	}{
		{
			name:    "everything fits",
			files:   []string{"1MB", "10MB"},
			maxSize: DefaultSpeedtestMaxFileSize,
			want:    []string{"1MB", "10MB"},
		},
		{
			name:    "oversized entry dropped",
			files:   []string{"1MB", "100GB"},
			maxSize: DefaultSpeedtestMaxFileSize,
			want:    []string{"1MB"},
		},
		{
			name:    "exactly at the cap is kept",
			files:   []string{"1GB"},
			maxSize: DefaultSpeedtestMaxFileSize,
			want:    []string{"1GB"},
		},
		{
			name:    "invalid entry dropped",
			files:   []string{"1MB", "oops"},
			maxSize: DefaultSpeedtestMaxFileSize,
			want:    []string{"1MB"},
		},
		{
			name:    "empty list stays empty",
			files:   []string{},
			maxSize: DefaultSpeedtestMaxFileSize,
			want:    []string{},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := filterSpeedtestFiles(tt.files, tt.maxSize)
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("filterSpeedtestFiles(%v, %d) = %v; want %v", tt.files, tt.maxSize, got, tt.want)
			}
		})
	}
}

// TestMaxSpeedtestFileSizeFallbacks covers the nil-safe accessors used by
// the request handlers.
func TestMaxSpeedtestFileSizeFallbacks(t *testing.T) {
	withConfig(t, nil)
	if got := MaxSpeedtestFileSize(); got != DefaultSpeedtestMaxFileSize {
		t.Errorf("MaxSpeedtestFileSize() with no config = %d; want %d", got, DefaultSpeedtestMaxFileSize)
	}
	if got := SpeedtestFiles(); got != nil {
		t.Errorf("SpeedtestFiles() with no config = %v; want nil", got)
	}

	withConfig(t, &ALSConfig{SpeedtestMaxFileSize: 0})
	if got := MaxSpeedtestFileSize(); got != DefaultSpeedtestMaxFileSize {
		t.Errorf("MaxSpeedtestFileSize() with a zero cap = %d; want %d", got, DefaultSpeedtestMaxFileSize)
	}

	withConfig(t, &ALSConfig{SpeedtestMaxFileSize: 4096})
	if got := MaxSpeedtestFileSize(); got != 4096 {
		t.Errorf("MaxSpeedtestFileSize() = %d; want 4096", got)
	}
}

func TestLoadFromEnvIntValidValues(t *testing.T) {
	tests := []struct {
		name  string
		value string
		want  int
	}{
		{"positive", "50000", 50000},
		{"zero", "0", 0},
		{"large", "65535", 65535},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			withEnv(t, map[string]string{"UTILITIES_IPERF3_PORT_MIN": tt.value})
			withConfig(t, GetDefaultConfig())
			withInternalCall(t, true)

			LoadFromEnv()

			if Config.Iperf3StartPort != tt.want {
				t.Errorf("Iperf3StartPort = %d; want %d", Config.Iperf3StartPort, tt.want)
			}
		})
	}
}

func TestLoadPreservesEnvOverrides(t *testing.T) {
	withEnv(t, map[string]string{
		"LISTEN_IP":   "127.0.0.1",
		"HTTP_PORT":   "9090",
		"LOCATION":    "TestCity",
		"PUBLIC_IPV4": "9.9.9.9",
		"PUBLIC_IPV6": "fe80::1",
	})
	withInternalCall(t, true)

	Load()

	if Config.ListenHost != "127.0.0.1" {
		t.Errorf("ListenHost = %q", Config.ListenHost)
	}
	if Config.ListenPort != "9090" {
		t.Errorf("ListenPort = %q", Config.ListenPort)
	}
	if Config.Location != "TestCity" {
		t.Errorf("Location = %q", Config.Location)
	}
	if Config.PublicIPv4 != "9.9.9.9" {
		t.Errorf("PublicIPv4 = %q", Config.PublicIPv4)
	}
	if Config.PublicIPv6 != "fe80::1" {
		t.Errorf("PublicIPv6 = %q", Config.PublicIPv6)
	}
}
