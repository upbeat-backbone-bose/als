package config

import (
	"sync"
	"testing"
)

// TestRuntimeFieldsConcurrentAccessIsRaceFree exercises the runtime
// discovered fields the way production does: the discovery goroutines
// write them while the /session handler reads them. Under `go test
// -race` this must stay clean -- without the guarding mutex the
// concurrent read/write is a data race.
func TestRuntimeFieldsConcurrentAccessIsRaceFree(t *testing.T) {
	cfg := &ALSConfig{}

	const iterations = 500

	var wg sync.WaitGroup
	wg.Add(2)

	go func() {
		defer wg.Done()
		for range iterations {
			cfg.SetRuntimePublicIPv4("203.0.113.1")
			cfg.SetRuntimePublicIPv6("2001:db8::1")
			cfg.SetRuntimeLocation("Testville, Testland")
		}
	}()

	go func() {
		defer wg.Done()
		for range iterations {
			_ = cfg.RuntimePublicIPv4()
			_ = cfg.RuntimePublicIPv6()
			_ = cfg.RuntimeLocation()
		}
	}()

	wg.Wait()

	if got := cfg.RuntimePublicIPv4(); got != "203.0.113.1" {
		t.Errorf("PublicIPv4 = %q; want %q", got, "203.0.113.1")
	}
	if got := cfg.RuntimePublicIPv6(); got != "2001:db8::1" {
		t.Errorf("PublicIPv6 = %q; want %q", got, "2001:db8::1")
	}
	if got := cfg.RuntimeLocation(); got != "Testville, Testland" {
		t.Errorf("Location = %q; want %q", got, "Testville, Testland")
	}
}

// TestLoadFromEnvRuntimeFieldsRaceFree pins the N-6 contract: the
// runtime-discovered fields are written through the accessors, so
// LoadFromEnv can never race with a reader of the same fields. Before
// the fix the env loader held raw field pointers for LOCATION,
// PUBLIC_IPV4 and PUBLIC_IPV6 and wrote them unguarded.
func TestLoadFromEnvRuntimeFieldsRaceFree(t *testing.T) {
	prev := Config
	t.Cleanup(func() { Config = prev })
	Config = &ALSConfig{}

	t.Setenv("LOCATION", "Envville, Envland")
	t.Setenv("PUBLIC_IPV4", "192.0.2.10")
	t.Setenv("PUBLIC_IPV6", "2001:db8::10")

	const iterations = 200

	var wg sync.WaitGroup
	wg.Add(2)

	go func() {
		defer wg.Done()
		for range iterations {
			LoadFromEnv()
		}
	}()

	go func() {
		defer wg.Done()
		for range iterations {
			_ = Config.RuntimeLocation()
			_ = Config.RuntimePublicIPv4()
			_ = Config.RuntimePublicIPv6()
		}
	}()

	wg.Wait()

	if got := Config.RuntimePublicIPv4(); got != "192.0.2.10" {
		t.Errorf("PublicIPv4 = %q; want %q", got, "192.0.2.10")
	}
	if got := Config.RuntimePublicIPv6(); got != "2001:db8::10" {
		t.Errorf("PublicIPv6 = %q; want %q", got, "2001:db8::10")
	}
	if got := Config.RuntimeLocation(); got != "Envville, Envland" {
		t.Errorf("Location = %q; want %q", got, "Envville, Envland")
	}
}

// TestRuntimeFieldsOnPackageConfig pins that the accessors operate on
// the package-level Config -- the instance the discovery goroutines
// and the session handler actually share.
func TestRuntimeFieldsOnPackageConfig(t *testing.T) {
	prev := Config
	t.Cleanup(func() { Config = prev })

	Config = &ALSConfig{}

	Config.SetRuntimePublicIPv4("198.51.100.7")
	Config.SetRuntimePublicIPv6("2001:db8::7")
	Config.SetRuntimeLocation("Elsewhere, Elsewhere")

	if got := Config.RuntimePublicIPv4(); got != "198.51.100.7" {
		t.Errorf("RuntimePublicIPv4 = %q; want %q", got, "198.51.100.7")
	}
	if got := Config.RuntimePublicIPv6(); got != "2001:db8::7" {
		t.Errorf("RuntimePublicIPv6 = %q; want %q", got, "2001:db8::7")
	}
	if got := Config.RuntimeLocation(); got != "Elsewhere, Elsewhere" {
		t.Errorf("RuntimeLocation = %q; want %q", got, "Elsewhere, Elsewhere")
	}
}
