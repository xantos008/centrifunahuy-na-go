// Modified by the Cedrazeka authors, 2026. See NOTICE.

package jwks

import (
	"crypto/tls"
	"net/http"
)

// Option is used for configuring key manager.
type Option func(m *Manager)

// WithCache sets custom cache. Default is TTLCache.
func WithCache(c Cache) Option {
	return func(m *Manager) { m.cache = c }
}

// WithHTTPClient sets a custom HTTP client. The manager adds its redirect policy
// to a copy of the client. The default client has a one-second timeout.
func WithHTTPClient(c *http.Client) Option {
	return func(m *Manager) { m.client = c }
}

// WithTLSConfig sets the TLS configuration for the default HTTP client.
func WithTLSConfig(c *tls.Config) Option {
	return func(m *Manager) { m.transport.TLSClientConfig = c.Clone() }
}

// WithUseCache defines useCache option. Default is true.
func WithUseCache(flag bool) Option {
	return func(m *Manager) { m.useCache = flag }
}

// WithMaxRetries defines max retries count if request has been failed. Default is 2.
func WithMaxRetries(n uint) Option {
	return func(m *Manager) { m.retries = n }
}

// WithPrivateIPBlock restricts each outgoing connection to global unicast
// addresses outside private and shared address space.
func WithPrivateIPBlock(enabled bool) Option {
	return func(m *Manager) { m.blockPrivateIPs = enabled }
}
