// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package app

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/centrifugal/centrifuge"
	"github.com/centrifugal/protocol"
	"github.com/stretchr/testify/require"

	"github.com/xantos008/centrifunahuy-na-go/internal/analytics"
	"github.com/xantos008/centrifunahuy-na-go/internal/config"
)

func TestAnalyticsOperation(t *testing.T) {
	now := time.Now()
	channel := "chat:fixture"
	for _, tt := range []struct {
		name        string
		command     *protocol.Command
		reply       *protocol.Reply
		err         error
		wantChannel string
		method      string
		code        uint32
		disconnect  uint32
	}{
		{name: "connect", command: &protocol.Command{Connect: &protocol.ConnectRequest{Token: "fixture-private"}}},
		{name: "rpc", command: &protocol.Command{Rpc: &protocol.RPCRequest{Method: "rpc:echo", Data: []byte("fixture-private")}}, method: "rpc:echo"},
		{name: "publish", command: &protocol.Command{Publish: &protocol.PublishRequest{Channel: channel}},
			wantChannel: channel, reply: &protocol.Reply{Error: &protocol.Error{Code: 111, Message: "fixture-private"}}, code: 111},
		{name: "subscribe", command: &protocol.Command{Subscribe: &protocol.SubscribeRequest{Channel: channel}},
			wantChannel: channel, err: fmt.Errorf("wrapped: %w", centrifuge.DisconnectBadRequest), disconnect: centrifuge.DisconnectBadRequest.Code},
		{name: "unsubscribe", command: &protocol.Command{Unsubscribe: &protocol.UnsubscribeRequest{Channel: channel}},
			wantChannel: channel, err: &centrifuge.DisconnectBadRequest, disconnect: centrifuge.DisconnectBadRequest.Code},
		{name: "map_remove", command: &protocol.Command{Publish: &protocol.PublishRequest{Channel: channel, Type: 1, Removed: true}},
			wantChannel: channel},
		{name: "untrack", command: &protocol.Command{SubRefresh: &protocol.SubRefreshRequest{Channel: channel, Type: 2}},
			wantChannel: channel},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := analyticsOperation(centrifuge.CommandProcessedEvent{
				Command: tt.command, Reply: tt.reply, Error: tt.err, Started: now.Add(-time.Millisecond),
			}, now)
			require.True(t, ok)
			require.Equal(t, analytics.OperationEvent{
				Op: tt.name, Channel: tt.wantChannel, Method: tt.method, Error: tt.code, Disconnect: tt.disconnect,
				Duration: uint64(time.Millisecond), Time: now,
			}, got)
		})
	}
	for _, cmd := range []*protocol.Command{nil, {}, {Ping: &protocol.PingRequest{}}} {
		_, ok := analyticsOperation(centrifuge.CommandProcessedEvent{Command: cmd}, now)
		require.False(t, ok)
	}
}

func TestAnalyticsHTTPHeaderCapture(t *testing.T) {
	cfg := config.DefaultConfig().ClickHouseAnalytics
	cfg.Enabled = true
	cfg.Export.Connections.Enabled = true
	cfg.Export.Connections.HTTPHeaders = []string{"X-Safe", "X-Unsafe", "Authorization"}
	p, err := analytics.NewProjector(cfg, nil, nil)
	require.NoError(t, err)
	a := &App{analyticsProjector: p}
	request := httptest.NewRequest(http.MethodGet, "/", nil)
	request.Header.Set("X-Safe", "fixture")
	request.Header.Set("X-Unsafe", "Bearer fixture-private")
	request.Header.Set("Authorization", "fixture-private")
	request.Header.Set("X-Omitted", "fixture-private")

	next := http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		headers, _ := r.Context().Value(analyticsHeadersKey{}).(http.Header)
		require.Equal(t, http.Header{"x-safe": {"fixture"}}, headers)
		request.Header["X-Safe"][0] = "changed"
		require.Equal(t, http.Header{"x-safe": {"fixture"}}, headers)
	})
	a.captureAnalyticsHeaders(next).ServeHTTP(httptest.NewRecorder(), request)
}
