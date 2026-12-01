// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package proxy

import (
	"context"
	"encoding/json"

	"github.com/xantos008/centrifunahuy-na-go/internal/proxyproto"
)

type httpChannelStateProxy struct {
	config     Config
	httpCaller HTTPCaller
}

func newHTTPChannelStateProxy(p Config) (*httpChannelStateProxy, error) {
	client, err := proxyHTTPClient(p, "channel_state_proxy")
	if err != nil {
		return nil, err
	}
	return &httpChannelStateProxy{config: p, httpCaller: NewHTTPCaller(client)}, nil
}

func (p *httpChannelStateProxy) Notify(ctx context.Context, events []*proxyproto.ChannelEvent) error {
	ctx, cancel := context.WithTimeout(ctx, p.config.Timeout.ToDuration())
	defer cancel()
	data, err := json.Marshal(&proxyproto.NotifyChannelStateRequest{Events: events})
	if err != nil {
		return err
	}
	headers := requestHeaders(ctx, nil, nil, nil, p.config.HTTP.StaticHeaders)
	body, err := p.httpCaller.CallHTTP(ctx, p.config.Endpoint, headers, data)
	if err != nil {
		return err
	}
	var response proxyproto.NotifyChannelStateResponse
	if err := json.Unmarshal(body, &response); err != nil {
		return err
	}
	return checkChannelStateAcknowledgement(&response)
}

func (p *httpChannelStateProxy) Close() error {
	return closeHTTPCaller(p.httpCaller)
}

func (*httpChannelStateProxy) Protocol() string { return "http" }
