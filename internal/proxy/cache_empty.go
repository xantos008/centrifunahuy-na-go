// Modified by the Cedrazeka authors, 2026. See NOTICE.

package proxy

import (
	"context"

	"github.com/xantos008/centrifunahuy-na-go/internal/proxyproto"
)

// CacheEmptyProxy sends cache-miss notifications to an application backend.
type CacheEmptyProxy interface {
	ProxyCacheEmpty(context.Context, *proxyproto.NotifyCacheEmptyRequest) (*proxyproto.NotifyCacheEmptyResponse, error)
	Protocol() string
}

// GetCacheEmptyProxy creates a cache-empty proxy for the configured transport.
func GetCacheEmptyProxy(name string, p Config) (CacheEmptyProxy, error) {
	if isHttpEndpoint(p.Endpoint) {
		return NewHTTPCacheEmptyProxy(p)
	}
	return NewGRPCCacheEmptyProxy(name, p)
}
