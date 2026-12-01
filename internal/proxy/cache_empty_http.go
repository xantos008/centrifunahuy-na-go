// Modified by the Cedrazeka authors, 2026. See NOTICE.

package proxy

import (
	"context"
	"fmt"

	"github.com/xantos008/centrifunahuy-na-go/internal/proxyproto"
)

type HTTPCacheEmptyProxy struct {
	config     Config
	httpCaller HTTPCaller
}

var _ CacheEmptyProxy = (*HTTPCacheEmptyProxy)(nil)

func NewHTTPCacheEmptyProxy(p Config) (*HTTPCacheEmptyProxy, error) {
	httpClient, err := proxyHTTPClient(p, "cache_empty_proxy")
	if err != nil {
		return nil, fmt.Errorf("error creating HTTP client: %w", err)
	}
	return &HTTPCacheEmptyProxy{config: p, httpCaller: NewHTTPCaller(httpClient)}, nil
}

func (p *HTTPCacheEmptyProxy) ProxyCacheEmpty(ctx context.Context, req *proxyproto.NotifyCacheEmptyRequest) (*proxyproto.NotifyCacheEmptyResponse, error) {
	data, err := httpEncoder.EncodeNotifyCacheEmptyRequest(req)
	if err != nil {
		return nil, err
	}
	headers := requestHeaders(ctx, nil, nil, nil, p.config.HTTP.StaticHeaders)
	response, err := p.httpCaller.CallHTTP(ctx, p.config.Endpoint, headers, data)
	if err != nil {
		return nil, err
	}
	return httpDecoder.DecodeNotifyCacheEmptyResponse(response)
}

func (p *HTTPCacheEmptyProxy) Protocol() string {
	return "http"
}

func (p *HTTPCacheEmptyProxy) Close() error {
	return closeHTTPCaller(p.httpCaller)
}
