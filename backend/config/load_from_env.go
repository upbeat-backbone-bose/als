package config

import (
	"errors"
	"fmt"
	"log"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
)

// LoadFromEnv fills the configuration from the environment.
//
// LOCATION, PUBLIC_IPV4 and PUBLIC_IPV6 are the runtime-discovered
// fields: they are guarded by the config mutex because the discovery
// goroutines write them while the session handler reads them. They are
// therefore set through the accessors below -- never through a raw
// field pointer -- so that this write cannot race with a concurrent
// reader (a discovery goroutine).
//
// The guard covers the fields, not the Config pointer itself: a
// reload replaces Config without synchronisation, so LoadFromEnv must
// not run while the server is serving.
func LoadFromEnv() {
	envVarsString := map[string]*string{
		"LISTEN_IP":       &Config.ListenHost,
		"HTTP_PORT":       &Config.ListenPort,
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

	// The runtime-discovered fields go through the guarded accessors.
	if v := os.Getenv("LOCATION"); v != "" {
		Config.SetRuntimeLocation(v)
	}
	if v := os.Getenv("PUBLIC_IPV4"); v != "" {
		Config.SetRuntimePublicIPv4(v)
	}
	if v := os.Getenv("PUBLIC_IPV6"); v != "" {
		Config.SetRuntimePublicIPv6(v)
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

	// The externally reachable base address of this server. It is
	// optional: an empty value keeps the links derived from the detected
	// public IP.
	Config.PublicBaseURL = ""
	if v := os.Getenv("PUBLIC_BASE_URL"); v != "" {
		if base, err := parsePublicBaseURL(v); err != nil {
			log.Default().Printf("WARN: invalid PUBLIC_BASE_URL %q: %v; ignoring it", v, err)
		} else {
			Config.PublicBaseURL = base
		}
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

	// The configured list is validated against the cap, but it is NOT
	// replaced by the filtered result: the raw list is the base the filter
	// is applied to, and LoadFromEnv has to stay idempotent -- a call that
	// follows an earlier call with a lowered cap must not inherit the
	// entries that call dropped.
	//
	// The effective list (what is served and what the client is offered)
	// is derived from the raw list by SpeedtestFiles() on every use.
	logDroppedSpeedtestFiles(Config.SpeedtestFileList, MaxSpeedtestFileSize())

	// The origin allow-list of the shell WebSocket. It is reset first so
	// LoadFromEnv stays idempotent: a call that follows an earlier call with
	// ALLOWED_ORIGINS set must not inherit that list when the variable is
	// gone or malformed.
	Config.AllowedOrigins = parseAllowedOrigins(os.Getenv("ALLOWED_ORIGINS"))

	// The session cap and the per-address creation rate limit. Both are
	// reset first, for the same idempotency reason.
	Config.MaxSessions = parseSessionLimit("MAX_SESSIONS", DefaultMaxSessions)
	Config.SessionRateLimit = parseSessionLimit("SESSION_RATE_LIMIT", DefaultSessionRateLimit)

	// The reverse proxies whose X-Forwarded-For is believed. Reset first,
	// for the same idempotency reason.
	Config.TrustedProxies = parseTrustedProxies(os.Getenv("TRUSTED_PROXIES"))

	if !IsInternalCall {
		log.Default().Println("Loading config from environment variables...")
	}
}

// parseAllowedOrigins parses the ALLOWED_ORIGINS value into the normalized
// origin list.
//
// Every entry has to be an absolute http(s) URL with a host: the origin of a
// WebSocket handshake is compared against it as "scheme://host[:port]". A
// single trailing slash is accepted and dropped; any other path, a query
// string or a fragment makes the entry invalid, because such an entry could
// never match an Origin header.
//
// The remaining checks reject the entries that look usable but could never
// match a browser's Origin header: an empty host, a userinfo part (the
// "https://trusted.example@evil.example" trap), a port outside 1-65535 and
// a non-ASCII host (the browser sends the punycode form). The scheme's
// default port is dropped, because the browser omits it.
//
// An invalid entry is logged and skipped -- one bad entry does not
// invalidate the whole list.
func parseAllowedOrigins(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var origins []string
	for _, entry := range strings.Split(raw, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		u, err := url.Parse(entry)
		if err != nil {
			log.Default().Printf("WARN: invalid ALLOWED_ORIGINS entry %q: %v; skipping it", redactUserinfo(entry), err)
			continue
		}
		if u.Scheme != "http" && u.Scheme != "https" {
			log.Default().Printf("WARN: invalid ALLOWED_ORIGINS entry %q: the scheme must be http or https; skipping it", redactUserinfo(entry))
			continue
		}
		// Hostname() is the host without the port: "https://:8443" has a
		// non-empty Host but no host at all.
		host := u.Hostname()
		if host == "" {
			log.Default().Printf("WARN: invalid ALLOWED_ORIGINS entry %q: the host is missing; skipping it", redactUserinfo(entry))
			continue
		}
		if u.User != nil {
			log.Default().Printf("WARN: invalid ALLOWED_ORIGINS entry %q: a userinfo part is not allowed; skipping it", redactUserinfo(entry))
			continue
		}
		if !isASCIIHost(host) {
			log.Default().Printf("WARN: invalid ALLOWED_ORIGINS entry %q: the host must be ASCII (the browser sends the punycode form); skipping it", redactUserinfo(entry))
			continue
		}
		port := u.Port()
		if port != "" {
			n, convErr := strconv.Atoi(port)
			if convErr != nil || n < 1 || n > 65535 {
				log.Default().Printf("WARN: invalid ALLOWED_ORIGINS entry %q: the port is out of range; skipping it", redactUserinfo(entry))
				continue
			}
			if (u.Scheme == "http" && n == 80) || (u.Scheme == "https" && n == 443) {
				// The browser omits the scheme's default port.
				port = ""
			}
		}
		if u.Path != "" && u.Path != "/" {
			log.Default().Printf("WARN: invalid ALLOWED_ORIGINS entry %q: a path is not allowed; skipping it", redactUserinfo(entry))
			continue
		}
		if u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
			log.Default().Printf("WARN: invalid ALLOWED_ORIGINS entry %q: a query string or a fragment is not allowed; skipping it", redactUserinfo(entry))
			continue
		}
		// An IPv6 literal must keep its brackets.
		if strings.Contains(host, ":") {
			host = "[" + host + "]"
		}
		origin := u.Scheme + "://" + host
		if port != "" {
			origin += ":" + port
		}
		origins = append(origins, strings.ToLower(origin))
	}
	if len(origins) == 0 {
		return nil
	}
	return origins
}

// isASCIIHost reports whether the host consists of ASCII characters only.
// A non-ASCII host is sent by the browser in its punycode form, so the
// configured spelling could never match.
func isASCIIHost(host string) bool {
	for _, r := range host {
		if r > 127 {
			return false
		}
	}
	return true
}

// redactUserinfo removes the "user:password@" part of an entry so that a
// secret in the configured value never reaches the log.
func redactUserinfo(raw string) string {
	scheme := ""
	rest := raw
	if i := strings.Index(rest, "://"); i >= 0 {
		scheme = rest[:i+3]
		rest = rest[i+3:]
	}
	authority := rest
	tail := ""
	if i := strings.IndexAny(rest, "/?#"); i >= 0 {
		authority = rest[:i]
		tail = rest[i:]
	}
	at := strings.LastIndex(authority, "@")
	if at < 0 {
		return raw
	}
	return scheme + authority[at+1:] + tail
}

// parseSessionLimit parses a non-negative integer limit from the
// environment. An unparsable or negative value is logged and the default is
// kept: a limit that silently became zero would disable the protection it
// was meant to provide.
func parseSessionLimit(name string, def int) int {
	v := strings.TrimSpace(os.Getenv(name))
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		log.Default().Printf("WARN: invalid %s %q; keeping %d", name, v, def)
		return def
	}
	return n
}

// parseTrustedProxies parses the TRUSTED_PROXIES value into the list of
// proxy addresses whose X-Forwarded-For header is believed.
//
// An entry is either a single IP address or a CIDR block. An entry that is
// neither is logged and skipped -- one bad entry does not invalidate the
// whole list.
func parseTrustedProxies(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var proxies []string
	for _, entry := range strings.Split(raw, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		if net.ParseIP(entry) != nil {
			proxies = append(proxies, entry)
			continue
		}
		if _, _, err := net.ParseCIDR(entry); err == nil {
			proxies = append(proxies, entry)
			continue
		}
		log.Default().Printf("WARN: invalid TRUSTED_PROXIES entry %q: it is neither an IP address nor a CIDR block; skipping it", entry)
	}
	if len(proxies) == 0 {
		return nil
	}
	return proxies
}

// parsePublicBaseURL validates the configured base address and returns it
// in its normalized form.
//
// The address has to be an absolute http(s) URL with a host: the UI
// concatenates it with the path of a download link, so a relative or
// scheme-less value would produce a broken link. A trailing slash is
// dropped, because the links are built as "<base>/session/...". A query
// string or a fragment is rejected: the links would carry it into the
// path of every download.
func parsePublicBaseURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	trimmed = strings.TrimRight(trimmed, "/")
	if trimmed == "" {
		return "", errors.New("the value is empty")
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return "", err
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return "", fmt.Errorf("the scheme %q is not http or https", parsed.Scheme)
	}
	if parsed.Host == "" {
		return "", errors.New("the value has no host")
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", errors.New("the value must not carry a query string or a fragment")
	}
	return trimmed, nil
}

// filterSpeedtestFiles drops every configured test-file size that is
// invalid or larger than the per-response byte cap.
//
// It is silent: the accessor calls it on every request. The dropped
// entries are reported once, when the configuration is loaded (see
// logDroppedSpeedtestFiles).
func filterSpeedtestFiles(files []string, maxSize int64) []string {
	kept, _ := splitSpeedtestFiles(files, maxSize)
	return kept
}

// speedtestFileDrop describes a configured tier that will not be served.
type speedtestFileDrop struct {
	label string
	size  int64
	err   error
}

// splitSpeedtestFiles partitions the configured tiers into the ones that
// fit the cap and the ones that will not be served, with the reason for
// every drop.
func splitSpeedtestFiles(files []string, maxSize int64) ([]string, []speedtestFileDrop) {
	if len(files) == 0 {
		return files, nil
	}

	kept := make([]string, 0, len(files))
	var dropped []speedtestFileDrop
	for _, item := range files {
		size, err := ParseSize(item)
		switch {
		case err != nil:
			dropped = append(dropped, speedtestFileDrop{label: item, err: err})
		case size > maxSize:
			dropped = append(dropped, speedtestFileDrop{label: item, size: size})
		default:
			kept = append(kept, item)
		}
	}
	return kept, dropped
}

// logDroppedSpeedtestFiles reports every configured tier that will not be
// served: an invalid label, or one that does not fit the cap.
//
// The tiers the client is offered are the effective list
// (SpeedtestFiles), so a dropped entry disappears from the UI instead of
// turning into a button that 404s. Each drop is logged: an operator who
// asked for a 100GB file must learn why it is missing.
func logDroppedSpeedtestFiles(files []string, maxSize int64) {
	_, dropped := splitSpeedtestFiles(files, maxSize)
	for _, d := range dropped {
		switch {
		case d.err != nil:
			log.Default().Printf("WARN: invalid SPEEDTEST_FILE_LIST entry %q: %v; dropped", d.label, d.err)
		case d.size > MaxSupportedSpeedtestFileSize:
			// The cap can never be raised above the supported maximum, so
			// "raise the cap" would be advice the operator cannot follow.
			log.Default().Printf("WARN: SPEEDTEST_FILE_LIST entry %q (%d bytes) is above the supported maximum of %d bytes (1GB); dropped and never served", d.label, d.size, MaxSupportedSpeedtestFileSize)
		default:
			log.Default().Printf("WARN: SPEEDTEST_FILE_LIST entry %q (%d bytes) exceeds SPEEDTEST_MAX_FILE_SIZE (%d bytes); dropped. Raise SPEEDTEST_MAX_FILE_SIZE to keep it.", d.label, d.size, maxSize)
		}
	}
}
