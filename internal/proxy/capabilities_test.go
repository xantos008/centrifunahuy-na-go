// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package proxy

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/centrifugal/centrifuge"
	"github.com/stretchr/testify/require"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
	"github.com/xantos008/centrifunahuy-na-go/internal/pro/capability"
	"github.com/xantos008/centrifunahuy-na-go/internal/proxyproto"
	"github.com/xantos008/centrifunahuy-na-go/internal/tools"
	"google.golang.org/grpc"
)

func TestConnectProxyCapabilities(t *testing.T) {
	for _, tc := range []struct {
		name   string
		body   string
		grants bool
		err    error
	}{
		{
			name:   "grants",
			body:   `{"result":{"user":"42","caps":[{"channels":["news:*"],"match":"wildcard","allow":["sub","hst"]}]}}`,
			grants: true,
		},
		{
			name: "invalid matcher",
			body: `{"result":{"caps":[{"channels":["["],"match":"regex","allow":["sub"]}]}}`,
			err:  centrifuge.ErrorInternal,
		},
		{
			name: "null rule",
			body: `{"result":{"caps":[null]}}`,
			err:  centrifuge.ErrorInternal,
		},
		{
			name: "no capabilities",
			body: `{"result":{"user":"42"}}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := newConnHandleHTTPTestCase(t.Context(), "/connect")
			t.Cleanup(fixture.Teardown)
			fixture.Mux.HandleFunc("/connect", func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(tc.body))
			})

			reply, extra, err := fixture.connectProxyHandler.Handle()(t.Context(), centrifuge.ConnectEvent{
				Transport: tools.NewTestTransport(),
			})
			if tc.err != nil {
				require.ErrorIs(t, err, tc.err)
				require.Nil(t, reply.Credentials)
				require.Nil(t, extra.Caps)
				return
			}
			require.NoError(t, err)
			require.NotNil(t, reply.Credentials)
			require.Equal(t, "42", reply.Credentials.UserID)
			if tc.grants {
				require.NotNil(t, extra.Caps)
				require.True(t, extra.Caps.Allows("news:room", capability.Sub))
				require.True(t, extra.Caps.Allows("news:room", capability.Hst))
				require.False(t, extra.Caps.Allows("news:room", capability.Pub))
				require.False(t, extra.Caps.Allows("room", capability.Sub))
			} else {
				require.Nil(t, extra.Caps)
			}
		})
	}
}

func TestRefreshProxyCapabilities(t *testing.T) {
	for _, tc := range []struct {
		name      string
		body      string
		grants    bool
		outage    bool
		expired   bool
		checkCaps bool
		err       error
	}{
		{
			name:      "success with grants",
			body:      `{"result":{"expire_at":200,"caps":[{"channels":["room"],"allow":["sub"]}]}}`,
			grants:    true,
			checkCaps: true,
		},
		{
			name:      "success without grants",
			body:      `{"result":{"expire_at":200}}`,
			checkCaps: true,
		},
		{
			name:    "expired",
			body:    `{"result":{"expired":true}}`,
			expired: true,
		},
		{
			name:    "no result",
			body:    `{}`,
			expired: true,
		},
		{
			name:   "outage",
			outage: true,
		},
		{
			name: "invalid matcher",
			body: `{"result":{"caps":[{"channels":["["],"match":"regex","allow":["sub"]}]}}`,
			err:  centrifuge.ErrorInternal,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := newRefreshHandlerHTTPTestCase(t.Context(), "/refresh")
			t.Cleanup(fixture.Teardown)
			fixture.Mux.HandleFunc("/refresh", func(w http.ResponseWriter, _ *http.Request) {
				if tc.outage {
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				_, _ = w.Write([]byte(tc.body))
			})

			reply, extra, err := fixture.refreshProxyHandler.Handle()(fixture.Client, centrifuge.RefreshEvent{}, PerCallData{})
			if tc.err != nil {
				require.ErrorIs(t, err, tc.err)
			} else {
				require.NoError(t, err)
			}
			require.Equal(t, tc.expired, reply.Expired)
			require.Equal(t, tc.checkCaps, extra.CheckCaps)
			if tc.grants {
				require.NotNil(t, extra.Caps)
				require.True(t, extra.Caps.Allows("room", capability.Sub))
				require.False(t, extra.Caps.Allows("other", capability.Sub))
			} else {
				require.Nil(t, extra.Caps)
			}
			if tc.outage {
				require.Greater(t, reply.ExpireAt, time.Now().Unix())
			}
		})
	}
}

func TestSubscribeProxyCapabilities(t *testing.T) {
	for _, tc := range []struct {
		name  string
		body  string
		allow []string
		code  uint32
	}{
		{
			name:  "grants",
			body:  `{"result":{"allow":["pub","hst","prs"]}}`,
			allow: []string{"pub", "hst", "prs"},
		},
		{
			name: "no capabilities",
			body: `{"result":{}}`,
		},
		{
			name: "error takes precedence",
			body: `{"result":{"allow":["pub"]},"error":{"code":470,"message":"denied"}}`,
			code: 470,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts := configtypes.ChannelOptions{SubscribeProxyEnabled: true, SubscribeProxyName: "test"}
			fixture := newSubscribeHandleHTTPTestCase(t.Context(), "/subscribe", opts)
			t.Cleanup(fixture.Teardown)
			fixture.Mux.HandleFunc("/subscribe", func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(tc.body))
			})
			_, extra, err := fixture.subscribeProxyHandler.Handle()(fixture.Client, centrifuge.SubscribeEvent{}, opts, PerCallData{})
			if tc.code == 0 {
				require.NoError(t, err)
			} else {
				var replyErr *centrifuge.Error
				require.ErrorAs(t, err, &replyErr)
				require.Equal(t, tc.code, replyErr.Code)
			}
			require.Equal(t, capability.Grants(tc.allow), extra.Allow)
		})
	}
}

type capabilityStreamTestServer struct {
	proxyproto.UnimplementedCentrifugoProxyServer
}

func (capabilityStreamTestServer) SubscribeUnidirectional(_ *proxyproto.SubscribeRequest, stream grpc.ServerStreamingServer[proxyproto.StreamSubscribeResponse]) error {
	return sendStreamCapabilities(stream)
}

func (capabilityStreamTestServer) SubscribeBidirectional(stream grpc.BidiStreamingServer[proxyproto.StreamSubscribeRequest, proxyproto.StreamSubscribeResponse]) error {
	if _, err := stream.Recv(); err != nil {
		return err
	}
	return sendStreamCapabilities(stream)
}

func sendStreamCapabilities(stream grpc.ServerStreamingServer[proxyproto.StreamSubscribeResponse]) error {
	if err := stream.Send(&proxyproto.StreamSubscribeResponse{
		SubscribeResponse: &proxyproto.SubscribeResponse{
			Result: &proxyproto.SubscribeResult{Allow: []string{"hst", "prs"}},
		},
	}); err != nil {
		return err
	}
	<-stream.Context().Done()
	return stream.Context().Err()
}

func TestSubscribeStreamProxyCapabilities(t *testing.T) {
	fixture := tools.NewCommonGRPCProxyTestCase(context.Background(), capabilityStreamTestServer{})
	t.Cleanup(fixture.Teardown)
	streamProxy, err := NewSubscribeStreamProxy("test", getTestGrpcProxy(fixture))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, streamProxy.Close()) })
	handler := NewSubscribeStreamHandler(SubscribeStreamHandlerConfig{
		Proxies: map[string]*SubscribeStreamProxy{"test": streamProxy},
	}).Handle()
	opts := configtypes.ChannelOptions{
		SubscribeStreamProxyEnabled: true,
		SubscribeStreamProxyName:    "test",
	}
	for _, tc := range []struct {
		name          string
		bidirectional bool
	}{
		{name: "unidirectional"},
		{name: "bidirectional", bidirectional: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var extra SubscribeExtra
			reply, _, closeStream, err := handler(fixture.Client, tc.bidirectional, centrifuge.SubscribeEvent{Channel: "room"}, opts, PerCallData{SubscribeExtra: &extra})
			require.NoError(t, err)
			defer closeStream()
			close(reply.SubscriptionReady)
			require.Equal(t, capability.Hst|capability.Prs, extra.Allow)
		})
	}
}
