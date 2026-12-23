package config

import (
	"reflect"
	"testing"
)

// The security settings -- the origin allow-list, the session cap, the
// session creation rate limit and the trusted proxy list -- are internal
// limits. They are parsed strictly: a malformed value is refused and the
// default is kept, because a limit that silently degraded to zero would
// disable the protection it was meant to provide.

// TestSecuritySettingsDefaults pins the shipped defaults.
func TestSecuritySettingsDefaults(t *testing.T) {
	got := GetDefaultConfig()

	if got.MaxSessions != DefaultMaxSessions {
		t.Errorf("MaxSessions = %d; want %d", got.MaxSessions, DefaultMaxSessions)
	}
	if got.SessionRateLimit != DefaultSessionRateLimit {
		t.Errorf("SessionRateLimit = %d; want %d", got.SessionRateLimit, DefaultSessionRateLimit)
	}
	if got.AllowedOrigins != nil {
		t.Errorf("AllowedOrigins = %v; want nil", got.AllowedOrigins)
	}
	if got.TrustedProxies != nil {
		t.Errorf("TrustedProxies = %v; want nil", got.TrustedProxies)
	}
}

// TestLoadFromEnvAllowedOrigins covers the parsing and the normalization
// of the origin allow-list: the scheme and the host are lower-cased, a
// single trailing slash is dropped.
func TestLoadFromEnvAllowedOrigins(t *testing.T) {
	withConfig(t, GetDefaultConfig())
	withInternalCall(t, true)

	withEnv(t, map[string]string{
		"ALLOWED_ORIGINS": "HTTPS://A.example.com/, https://b.example.com",
	})
	LoadFromEnv()

	want := []string{"https://a.example.com", "https://b.example.com"}
	if !reflect.DeepEqual(Config.AllowedOrigins, want) {
		t.Errorf("AllowedOrigins = %v; want %v", Config.AllowedOrigins, want)
	}
}

// TestLoadFromEnvAllowedOriginsInvalidEntriesSkipped pins that one bad
// entry does not invalidate the whole list.
func TestLoadFromEnvAllowedOriginsInvalidEntriesSkipped(t *testing.T) {
	withConfig(t, GetDefaultConfig())
	withInternalCall(t, true)

	withEnv(t, map[string]string{
		"ALLOWED_ORIGINS": "ftp://a.example.com, https://good.example.com, https://bad.example.com/path, https://q.example.com?x=1, https://f.example.com#frag",
	})
	LoadFromEnv()

	want := []string{"https://good.example.com"}
	if !reflect.DeepEqual(Config.AllowedOrigins, want) {
		t.Errorf("AllowedOrigins = %v; want %v", Config.AllowedOrigins, want)
	}
}

// TestLoadFromEnvAllowedOriginsEmptyIsNil pins that an unset (or fully
// invalid) allow-list means "same-origin only", not "allow everything".
func TestLoadFromEnvAllowedOriginsEmptyIsNil(t *testing.T) {
	withConfig(t, GetDefaultConfig())
	withInternalCall(t, true)

	withEnv(t, map[string]string{"ALLOWED_ORIGINS": ""})
	LoadFromEnv()

	if Config.AllowedOrigins != nil {
		t.Errorf("AllowedOrigins = %v; want nil", Config.AllowedOrigins)
	}
}

// TestLoadFromEnvMaxSessions covers the session cap: 0 is legal and means
// unlimited.
func TestLoadFromEnvMaxSessions(t *testing.T) {
	withConfig(t, GetDefaultConfig())
	withInternalCall(t, true)

	withEnv(t, map[string]string{"MAX_SESSIONS": "0"})
	LoadFromEnv()
	if Config.MaxSessions != 0 {
		t.Errorf("MaxSessions = %d; want 0 (unlimited)", Config.MaxSessions)
	}

	withEnv(t, map[string]string{"MAX_SESSIONS": "42"})
	LoadFromEnv()
	if Config.MaxSessions != 42 {
		t.Errorf("MaxSessions = %d; want 42", Config.MaxSessions)
	}
}

// TestLoadFromEnvMaxSessionsInvalidKeepsDefault pins that a malformed or
// negative cap keeps the default instead of disabling the cap.
func TestLoadFromEnvMaxSessionsInvalidKeepsDefault(t *testing.T) {
	for _, value := range []string{"not-a-number", "-1"} {
		withConfig(t, GetDefaultConfig())
		withInternalCall(t, true)

		withEnv(t, map[string]string{"MAX_SESSIONS": value})
		LoadFromEnv()

		if Config.MaxSessions != DefaultMaxSessions {
			t.Errorf("MAX_SESSIONS=%q gave MaxSessions = %d; want the default %d",
				value, Config.MaxSessions, DefaultMaxSessions)
		}
	}
}

// TestLoadFromEnvSessionRateLimit covers the per-address creation rate
// limit, including the unlimited case.
func TestLoadFromEnvSessionRateLimit(t *testing.T) {
	withConfig(t, GetDefaultConfig())
	withInternalCall(t, true)

	withEnv(t, map[string]string{"SESSION_RATE_LIMIT": "0"})
	LoadFromEnv()
	if Config.SessionRateLimit != 0 {
		t.Errorf("SessionRateLimit = %d; want 0 (unlimited)", Config.SessionRateLimit)
	}

	withEnv(t, map[string]string{"SESSION_RATE_LIMIT": "5"})
	LoadFromEnv()
	if Config.SessionRateLimit != 5 {
		t.Errorf("SessionRateLimit = %d; want 5", Config.SessionRateLimit)
	}
}

// TestLoadFromEnvSessionRateLimitInvalidKeepsDefault pins that a malformed
// limit keeps the default instead of disabling the limit.
func TestLoadFromEnvSessionRateLimitInvalidKeepsDefault(t *testing.T) {
	for _, value := range []string{"nope", "-3"} {
		withConfig(t, GetDefaultConfig())
		withInternalCall(t, true)

		withEnv(t, map[string]string{"SESSION_RATE_LIMIT": value})
		LoadFromEnv()

		if Config.SessionRateLimit != DefaultSessionRateLimit {
			t.Errorf("SESSION_RATE_LIMIT=%q gave SessionRateLimit = %d; want the default %d",
				value, Config.SessionRateLimit, DefaultSessionRateLimit)
		}
	}
}

// TestLoadFromEnvTrustedProxies covers the parsing of the trusted proxy
// list: single addresses and CIDR blocks are kept, anything else is
// skipped.
func TestLoadFromEnvTrustedProxies(t *testing.T) {
	withConfig(t, GetDefaultConfig())
	withInternalCall(t, true)

	withEnv(t, map[string]string{
		"TRUSTED_PROXIES": "127.0.0.1, 10.0.0.0/8, ::1, not-an-ip",
	})
	LoadFromEnv()

	want := []string{"127.0.0.1", "10.0.0.0/8", "::1"}
	if !reflect.DeepEqual(Config.TrustedProxies, want) {
		t.Errorf("TrustedProxies = %v; want %v", Config.TrustedProxies, want)
	}
}

// TestLoadFromEnvTrustedProxiesEmptyIsNil pins that an unset proxy list
// trusts no proxy at all.
func TestLoadFromEnvTrustedProxiesEmptyIsNil(t *testing.T) {
	withConfig(t, GetDefaultConfig())
	withInternalCall(t, true)

	withEnv(t, map[string]string{"TRUSTED_PROXIES": ""})
	LoadFromEnv()

	if Config.TrustedProxies != nil {
		t.Errorf("TrustedProxies = %v; want nil", Config.TrustedProxies)
	}
}

// TestSecuritySettingsResetBetweenCalls pins that LoadFromEnv is
// idempotent for the security settings: a call that follows an earlier
// call with the variables set must not inherit them when the variables are
// gone.
func TestSecuritySettingsResetBetweenCalls(t *testing.T) {
	withConfig(t, GetDefaultConfig())
	withInternalCall(t, true)

	withEnv(t, map[string]string{
		"ALLOWED_ORIGINS":    "https://a.example.com",
		"MAX_SESSIONS":       "7",
		"SESSION_RATE_LIMIT": "3",
		"TRUSTED_PROXIES":    "127.0.0.1",
	})
	LoadFromEnv()

	if Config.MaxSessions != 7 || Config.SessionRateLimit != 3 {
		t.Fatalf("the first call did not apply the settings: MaxSessions=%d SessionRateLimit=%d",
			Config.MaxSessions, Config.SessionRateLimit)
	}

	for _, key := range []string{"ALLOWED_ORIGINS", "MAX_SESSIONS", "SESSION_RATE_LIMIT", "TRUSTED_PROXIES"} {
		unsetenv(key)
	}
	LoadFromEnv()

	if Config.MaxSessions != DefaultMaxSessions {
		t.Errorf("MaxSessions = %d after the variable was removed; want the default %d",
			Config.MaxSessions, DefaultMaxSessions)
	}
	if Config.SessionRateLimit != DefaultSessionRateLimit {
		t.Errorf("SessionRateLimit = %d after the variable was removed; want the default %d",
			Config.SessionRateLimit, DefaultSessionRateLimit)
	}
	if Config.AllowedOrigins != nil {
		t.Errorf("AllowedOrigins = %v after the variable was removed; want nil", Config.AllowedOrigins)
	}
	if Config.TrustedProxies != nil {
		t.Errorf("TrustedProxies = %v after the variable was removed; want nil", Config.TrustedProxies)
	}
}
