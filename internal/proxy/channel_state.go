// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package proxy

import (
	"context"
	"errors"
	"fmt"

	"github.com/xantos008/centrifunahuy-na-go/internal/proxyproto"
)

// ChannelStateProxy sends channel events without a client connection context.
type ChannelStateProxy interface {
	Protocol() string
	Notify(context.Context, []*proxyproto.ChannelEvent) error
	Close() error
}

func NewChannelStateProxy(p Config) (ChannelStateProxy, error) {
	if isHttpEndpoint(p.Endpoint) {
		return newHTTPChannelStateProxy(p)
	}
	return newGRPCChannelStateProxy(p)
}

func checkChannelStateAcknowledgement(response *proxyproto.NotifyChannelStateResponse) error {
	if proxyError := response.GetError(); proxyError != nil {
		return fmt.Errorf("channel state proxy rejected events (code %d)", proxyError.Code)
	}
	if response.GetResult() == nil {
		return errors.New("channel state proxy returned no result")
	}
	return nil
}
