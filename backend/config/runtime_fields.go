package config

import "sync"

// runtimeFieldsMu guards the runtime-discovered fields of an
// ALSConfig -- Location, PublicIPv4 and PublicIPv6.
//
// Those three fields are written by the background discovery goroutines
// (updatePublicIP / updateLocation) while the /session handler reads
// them to build the client configuration. Without the mutex the
// concurrent access is a data race.
//
// The mutex is package-wide although the guarded memory belongs to the
// concrete ALSConfig instance: in production every access goes through
// the package-level Config, and the test/config stubs that replace it
// with their own instance are only touched from a single goroutine.
var runtimeFieldsMu sync.RWMutex

// SetRuntimeLocation stores the discovered location.
func (c *ALSConfig) SetRuntimeLocation(location string) {
	runtimeFieldsMu.Lock()
	defer runtimeFieldsMu.Unlock()
	c.Location = location
}

// RuntimeLocation returns the discovered location.
func (c *ALSConfig) RuntimeLocation() string {
	runtimeFieldsMu.RLock()
	defer runtimeFieldsMu.RUnlock()
	return c.Location
}

// SetRuntimePublicIPv4 stores the discovered public IPv4 address.
func (c *ALSConfig) SetRuntimePublicIPv4(addr string) {
	runtimeFieldsMu.Lock()
	defer runtimeFieldsMu.Unlock()
	c.PublicIPv4 = addr
}

// RuntimePublicIPv4 returns the discovered public IPv4 address.
func (c *ALSConfig) RuntimePublicIPv4() string {
	runtimeFieldsMu.RLock()
	defer runtimeFieldsMu.RUnlock()
	return c.PublicIPv4
}

// SetRuntimePublicIPv6 stores the discovered public IPv6 address.
func (c *ALSConfig) SetRuntimePublicIPv6(addr string) {
	runtimeFieldsMu.Lock()
	defer runtimeFieldsMu.Unlock()
	c.PublicIPv6 = addr
}

// RuntimePublicIPv6 returns the discovered public IPv6 address.
func (c *ALSConfig) RuntimePublicIPv6() string {
	runtimeFieldsMu.RLock()
	defer runtimeFieldsMu.RUnlock()
	return c.PublicIPv6
}
