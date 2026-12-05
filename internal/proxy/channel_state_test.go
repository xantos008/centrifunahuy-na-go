// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package proxy

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
	"github.com/xantos008/centrifunahuy-na-go/internal/proxyproto"
	"github.com/xantos008/centrifunahuy-na-go/internal/tools"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

func TestChannelStateProxyHTTP(t *testing.T) {
	events := []*proxyproto.ChannelEvent{
		{Channel: "state:item", Type: "occupied", TimeMs: 42},
		{Channel: "state:item", Type: "vacated", TimeMs: 43},
	}
	for _, tt := range []struct {
		name string
		code int
		body string
		want string
		fast bool
	}{
		{"acknowledge", http.StatusOK, `{"result":{}}`, "", false},
		{"missing_result", http.StatusOK, `{}`, "returned no result", false},
		{"null_result", http.StatusOK, `{"result":null}`, "returned no result", false},
		{"explicit_error", http.StatusOK, `{"result":{},"error":{"code":471}}`, "rejected events (code 471)", false},
		{"transport_error", http.StatusServiceUnavailable, ``, "unexpected HTTP status code: 503", false},
		{"malformed_response", http.StatusOK, `{"result":`, "unexpected end of JSON input", false},
		{"fast", http.StatusOK, `{"result":{}}`, "", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, http.MethodPost, r.Method)
				assert.Equal(t, "application/json", r.Header.Get("Content-Type"))
				assert.Equal(t, "configured", r.Header.Get("X-Static"))
				assert.Empty(t, r.Header.Get("X-Client"))
				body, err := io.ReadAll(r.Body)
				assert.NoError(t, err)
				assert.JSONEq(t, `{"events":[{"channel":"state:item","type":"occupied","time_ms":42},{"channel":"state:item","type":"vacated","time_ms":43}]}`, string(body))
				w.WriteHeader(tt.code)
				_, _ = io.WriteString(w, tt.body)
			}))
			t.Cleanup(server.Close)
			p, err := NewChannelStateProxy(Config{
				Endpoint: server.URL,
				Timeout:  configtypes.Duration(time.Second),
				ProxyCommon: configtypes.ProxyCommon{
					GrpcMetadata: []string{"x-client"},
					HTTP:         configtypes.ProxyCommonHTTP{UseFastClient: tt.fast, StaticHeaders: map[string]string{"X-Static": "configured"}},
				},
			})
			require.NoError(t, err)
			requireProxyClientMode(t, p.(*httpChannelStateProxy).httpCaller, tt.fast)
			t.Cleanup(func() { assert.NoError(t, p.Close()) })
			ctx := metadata.NewIncomingContext(t.Context(), metadata.Pairs("x-client", "private"))
			err = p.Notify(ctx, events)
			if tt.want == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, tt.want)
			}
		})
	}
}

func TestChannelStateProxyHTTPTimeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
			t.Error("channel state request outlived its deadline")
		}
	}))
	t.Cleanup(server.Close)
	p, err := NewChannelStateProxy(Config{Endpoint: server.URL, Timeout: configtypes.Duration(100 * time.Millisecond)})
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, p.Close()) })
	require.ErrorIs(t, p.Notify(t.Context(), []*proxyproto.ChannelEvent{{Channel: "state:item", Type: "occupied", TimeMs: 42}}), context.DeadlineExceeded)
}

type channelStateGRPCServer struct {
	proxyproto.UnimplementedCentrifugoProxyServer
	onCall func(context.Context, *proxyproto.NotifyChannelStateRequest) (*proxyproto.NotifyChannelStateResponse, error)
}

func (s channelStateGRPCServer) NotifyChannelState(ctx context.Context, req *proxyproto.NotifyChannelStateRequest) (*proxyproto.NotifyChannelStateResponse, error) {
	return s.onCall(ctx, req)
}

func TestChannelStateProxyGRPC(t *testing.T) {
	server := channelStateGRPCServer{onCall: func(ctx context.Context, req *proxyproto.NotifyChannelStateRequest) (*proxyproto.NotifyChannelStateResponse, error) {
		md, _ := metadata.FromIncomingContext(ctx)
		assert.Equal(t, []string{"configured"}, md.Get("x-static"))
		assert.Empty(t, md.Get("x-client"))
		_, ok := ctx.Deadline()
		assert.True(t, ok)
		assert.Len(t, req.Events, 1)
		event := req.GetEvents()[0]
		assert.Equal(t, "state:item", event.Channel)
		assert.Equal(t, int64(42), event.TimeMs)
		switch event.Type {
		case "occupied":
			return &proxyproto.NotifyChannelStateResponse{Result: &proxyproto.NotifyChannelStateResult{}}, nil
		case "vacated":
			return &proxyproto.NotifyChannelStateResponse{Error: &proxyproto.Error{Code: 471}}, nil
		default:
			return nil, status.Error(codes.Unavailable, "callback unavailable")
		}
	}}
	fixture := tools.NewCommonGRPCProxyTestCase(t.Context(), server)
	t.Cleanup(fixture.Teardown)
	cfg := getTestGrpcProxy(fixture)
	cfg.GRPC.StaticMetadata = map[string]string{"x-static": "configured"}
	cfg.GrpcMetadata = []string{"x-client"}
	p, err := NewChannelStateProxy(cfg)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, p.Close()) })
	ctx := metadata.NewIncomingContext(t.Context(), metadata.Pairs("x-client", "private"))
	event := &proxyproto.ChannelEvent{Channel: "state:item", Type: "occupied", TimeMs: 42}
	require.NoError(t, p.Notify(ctx, []*proxyproto.ChannelEvent{event}))
	event.Type = "vacated"
	require.ErrorContains(t, p.Notify(ctx, []*proxyproto.ChannelEvent{event}), "rejected events (code 471)")
	event.Type = "unavailable"
	require.Equal(t, codes.Unavailable, status.Code(p.Notify(ctx, []*proxyproto.ChannelEvent{event})))
}
