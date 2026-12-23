package config

import "testing"

// The externally reachable base address of the server. It is optional:
// when it is not configured the UI keeps deriving the absolute links from
// the detected public IP.
func TestPublicBaseURLDefaultsToEmpty(t *testing.T) {
	if got := GetDefaultConfig().PublicBaseURL; got != "" {
		t.Fatalf("default PublicBaseURL = %q; want empty", got)
	}
}

func TestPublicBaseURLIsReadFromTheEnvironment(t *testing.T) {
	withEnv(t, map[string]string{"PUBLIC_BASE_URL": "http://als.example.com:8000"})

	withConfig(t, GetDefaultConfig())
	LoadFromEnv()

	if Config.PublicBaseURL != "http://als.example.com:8000" {
		t.Fatalf("PublicBaseURL = %q; want %q", Config.PublicBaseURL, "http://als.example.com:8000")
	}
}

func TestPublicBaseURLDropsATrailingSlash(t *testing.T) {
	withEnv(t, map[string]string{"PUBLIC_BASE_URL": "https://als.example.com/"})

	withConfig(t, GetDefaultConfig())
	LoadFromEnv()

	if Config.PublicBaseURL != "https://als.example.com" {
		t.Fatalf("PublicBaseURL = %q; want %q", Config.PublicBaseURL, "https://als.example.com")
	}
}

func TestPublicBaseURLRejectsAnUnusableValue(t *testing.T) {
	// A relative or scheme-less value would produce a broken link, and a
	// value without a host cannot be used at all: the configuration keeps
	// the empty default instead.
	for _, raw := range []string{
		"als.example.com",
		"ftp://als.example.com",
		"/als",
		"://als.example.com",
		"http://als.example.com:8000?token=x",
		"http://als.example.com:8000#top",
	} {
		withEnv(t, map[string]string{"PUBLIC_BASE_URL": raw})

		withConfig(t, GetDefaultConfig())
		LoadFromEnv()

		if Config.PublicBaseURL != "" {
			t.Errorf("PUBLIC_BASE_URL=%q was accepted as %q; want it ignored", raw, Config.PublicBaseURL)
		}
	}
}

func TestPublicBaseURLIsIdempotent(t *testing.T) {
	withEnv(t, map[string]string{"PUBLIC_BASE_URL": "http://als.example.com:8000"})

	withConfig(t, GetDefaultConfig())
	LoadFromEnv()
	if Config.PublicBaseURL == "" {
		t.Fatal("the first load did not pick the value up")
	}

	// A second load without the variable must not inherit the value: the
	// configuration is NOT reset here, so the second LoadFromEnv runs
	// against the config the first call populated.
	unsetenv("PUBLIC_BASE_URL")
	LoadFromEnv()
	if Config.PublicBaseURL != "" {
		t.Fatalf("PublicBaseURL = %q after the variable was removed; want empty", Config.PublicBaseURL)
	}
}

func TestParsePublicBaseURL(t *testing.T) {
	tests := []struct {
		raw     string
		want    string
		wantErr bool
	}{
		{raw: "http://als.example.com:8000", want: "http://als.example.com:8000"},
		{raw: "https://als.example.com", want: "https://als.example.com"},
		{raw: "  http://als.example.com/  ", want: "http://als.example.com"},
		{raw: "http://als.example.com///", want: "http://als.example.com"},
		{raw: "als.example.com", wantErr: true},
		{raw: "ftp://als.example.com", wantErr: true},
		{raw: "http://", wantErr: true},
		{raw: "", wantErr: true},
		{raw: "   ", wantErr: true},
		// A query string or a fragment would be carried into the path of
		// every download link, so it is refused.
		{raw: "http://als.example.com:8000?token=x", wantErr: true},
		{raw: "http://als.example.com:8000#top", wantErr: true},
	}

	for _, tt := range tests {
		got, err := parsePublicBaseURL(tt.raw)
		if tt.wantErr {
			if err == nil {
				t.Errorf("parsePublicBaseURL(%q) = %q; want an error", tt.raw, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("parsePublicBaseURL(%q) failed: %v", tt.raw, err)
			continue
		}
		if got != tt.want {
			t.Errorf("parsePublicBaseURL(%q) = %q; want %q", tt.raw, got, tt.want)
		}
	}
}
