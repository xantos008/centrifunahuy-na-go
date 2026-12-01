// Modified by the Cedrazeka authors, 2026. See NOTICE.

package proxy

import (
	"context"
	"testing"
	"time"

	"github.com/xantos008/centrifunahuy-na-go/internal/config"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
	"github.com/xantos008/centrifunahuy-na-go/internal/proxyproto"
	"github.com/xantos008/centrifunahuy-na-go/internal/subsource"
	"github.com/xantos008/centrifunahuy-na-go/internal/tools"

	"github.com/centrifugal/centrifuge"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
)

// subscribeSitesChannelOptions sets every option the subscribe option sites
// read.
func subscribeSitesChannelOptions() configtypes.ChannelOptions {
	return configtypes.ChannelOptions{
		Presence:                     true,
		JoinLeave:                    true,
		ForcePushJoinLeave:           true,
		HistorySize:                  10,
		HistoryTTL:                   configtypes.Duration(time.Minute),
		HistoryMetaTTL:               configtypes.Duration(time.Hour),
		ForceRecovery:                true,
		ForcePositioning:             true,
		ForceRecoveryMode:            "cache",
		AutoCacheRecover:             true,
		RecoveryMaxPublicationLimit:  7,
		AllowedDeltaTypes:            []centrifuge.DeltaType{centrifuge.DeltaTypeFossil},
		AllowTagsFilter:              true,
		SubscribeProxyEnabled:        true,
		SubscribeProxyName:           "test",
		SubscribeStreamProxyEnabled:  true,
		SubscribeStreamProxyName:     "test",
		SubscribeStreamBidirectional: false,
	}
}

type subscribeSitesProxyServer struct {
	proxyproto.UnimplementedCentrifugoProxyServer
	streamRequests chan *proxyproto.SubscribeRequest
}

func (subscribeSitesProxyServer) Connect(_ context.Context, _ *proxyproto.ConnectRequest) (*proxyproto.ConnectResponse, error) {
	return &proxyproto.ConnectResponse{
		Result: &proxyproto.ConnectResult{
			User:     "42",
			Channels: []string{"ns:a"},
			Subs: map[string]*proxyproto.SubscribeOptions{
				"ns:b": {
					B64Info:      "e30=",
					Data:         proxyproto.Raw(`{"d":1}`),
					CacheRecover: true,
					Override: &proxyproto.SubscribeOptionOverride{
						Presence:         &proxyproto.BoolValue{Value: false},
						ForcePositioning: &proxyproto.BoolValue{Value: false},
					},
				},
			},
		},
	}, nil
}

func (subscribeSitesProxyServer) Subscribe(_ context.Context, _ *proxyproto.SubscribeRequest) (*proxyproto.SubscribeResponse, error) {
	return &proxyproto.SubscribeResponse{
		Result: &proxyproto.SubscribeResult{
			ExpireAt: 100,
			B64Info:  "e30=",
			Data:     proxyproto.Raw(`{"d":2}`),
			Override: &proxyproto.SubscribeOptionOverride{
				JoinLeave: &proxyproto.BoolValue{Value: false},
			},
		},
	}, nil
}

func (s subscribeSitesProxyServer) SubscribeUnidirectional(req *proxyproto.SubscribeRequest, stream grpc.ServerStreamingServer[proxyproto.StreamSubscribeResponse]) error {
	return s.acceptStreamRequest(req, stream)
}

func (s subscribeSitesProxyServer) SubscribeBidirectional(stream grpc.BidiStreamingServer[proxyproto.StreamSubscribeRequest, proxyproto.StreamSubscribeResponse]) error {
	req, err := stream.Recv()
	if err != nil {
		return err
	}
	return s.acceptStreamRequest(req.GetSubscribeRequest(), stream)
}

func (s subscribeSitesProxyServer) acceptStreamRequest(req *proxyproto.SubscribeRequest, stream grpc.ServerStreamingServer[proxyproto.StreamSubscribeResponse]) error {
	s.streamRequests <- req
	err := stream.Send(&proxyproto.StreamSubscribeResponse{
		SubscribeResponse: &proxyproto.SubscribeResponse{
			Result: &proxyproto.SubscribeResult{
				ExpireAt: 200,
				Info:     proxyproto.Raw(`{"i":1}`),
				Data:     proxyproto.Raw(`{"d":3}`),
				Override: &proxyproto.SubscribeOptionOverride{
					Presence: &proxyproto.BoolValue{Value: false},
				},
			},
		},
	})
	if err != nil {
		return err
	}
	<-stream.Context().Done()
	return nil
}

// TestSubscribeOptionSites pins the subscribe options built from channel
// options at the proxy sites.
func TestSubscribeOptionSites(t *testing.T) {
	streamRequests := make(chan *proxyproto.SubscribeRequest, 1)
	commonProxyTestCase := tools.NewCommonGRPCProxyTestCase(context.Background(), subscribeSitesProxyServer{streamRequests: streamRequests})
	defer commonProxyTestCase.Teardown()

	t.Run("connect_proxy", func(t *testing.T) {
		chOpts := subscribeSitesChannelOptions()
		chOpts.SubscribeProxyEnabled = false
		chOpts.SubscribeStreamProxyEnabled = false
		chOpts.SubscribeProxyName = ""
		chOpts.SubscribeStreamProxyName = ""
		cfg := config.DefaultConfig()
		cfg.Channel.Namespaces = []configtypes.ChannelNamespace{{
			Name:           "ns",
			ChannelOptions: chOpts,
		}}
		cfgContainer, err := config.NewContainer(cfg)
		require.NoError(t, err)
		connectProxy, err := NewGRPCConnectProxy("default", getTestGrpcProxy(commonProxyTestCase))
		require.NoError(t, err)
		h := NewConnectHandler(ConnectHandlerConfig{Proxy: connectProxy}, cfgContainer)

		reply, _, err := h.Handle()(context.Background(), centrifuge.ConnectEvent{
			Transport: tools.NewTestTransport(),
		})
		require.NoError(t, err)
		require.Equal(t, map[string]centrifuge.SubscribeOptions{
			// Connect result channels.
			"ns:a": {
				EmitPresence:                true,
				EmitJoinLeave:               true,
				PushJoinLeave:               true,
				EnableRecovery:              true,
				EnablePositioning:           true,
				RecoveryMode:                centrifuge.RecoveryModeCache,
				Source:                      subsource.ConnectProxy,
				HistoryMetaTTL:              time.Hour,
				RecoveryMaxPublicationLimit: 7,
				AllowedDeltaTypes:           []centrifuge.DeltaType{centrifuge.DeltaTypeFossil},
				AllowTagsFilter:             true,
			},
			// Connect result subs.
			"ns:b": {
				ChannelInfo:                 []byte("{}"),
				EmitPresence:                false,
				EmitJoinLeave:               true,
				PushJoinLeave:               true,
				EnableRecovery:              true,
				EnablePositioning:           false,
				RecoveryMode:                centrifuge.RecoveryModeCache,
				AutoCacheRecover:            true,
				Data:                        []byte(`{"d":1}`),
				Source:                      subsource.ConnectProxy,
				HistoryMetaTTL:              time.Hour,
				RecoveryMaxPublicationLimit: 7,
				AllowedDeltaTypes:           []centrifuge.DeltaType{centrifuge.DeltaTypeFossil},
				AllowTagsFilter:             true,
			},
		}, reply.Subscriptions)
	})

	t.Run("subscribe_proxy", func(t *testing.T) {
		subscribeProxy, err := NewGRPCSubscribeProxy("test", getTestGrpcProxy(commonProxyTestCase))
		require.NoError(t, err)
		h := NewSubscribeHandler(SubscribeHandlerConfig{
			Proxies: map[string]SubscribeProxy{"test": subscribeProxy},
		})
		reply, _, err := h.Handle()(commonProxyTestCase.Client, centrifuge.SubscribeEvent{Channel: "ns:c"}, subscribeSitesChannelOptions(), PerCallData{})
		require.NoError(t, err)
		require.Equal(t, centrifuge.SubscribeReply{
			Options: centrifuge.SubscribeOptions{
				ExpireAt:                    100,
				ChannelInfo:                 []byte("{}"),
				EmitPresence:                true,
				EmitJoinLeave:               false,
				PushJoinLeave:               true,
				EnableRecovery:              true,
				EnablePositioning:           true,
				RecoveryMode:                centrifuge.RecoveryModeCache,
				AutoCacheRecover:            true,
				AllowedDeltaTypes:           []centrifuge.DeltaType{centrifuge.DeltaTypeFossil},
				AllowTagsFilter:             true,
				Data:                        []byte(`{"d":2}`),
				Source:                      subsource.SubscribeProxy,
				HistoryMetaTTL:              time.Hour,
				RecoveryMaxPublicationLimit: 7,
			},
			ClientSideRefresh: true,
		}, reply)
	})

	streamProxyTest := func(t *testing.T, bidi bool) {
		t.Helper()
		streamProxy, err := NewSubscribeStreamProxy("test", getTestGrpcProxy(commonProxyTestCase))
		require.NoError(t, err)
		h := NewSubscribeStreamHandler(SubscribeStreamHandlerConfig{
			Proxies: map[string]*SubscribeStreamProxy{"test": streamProxy},
		})
		client := proxyRequestTestClient{Client: commonProxyTestCase.Client, labels: map[string]string{"region": "eu"}}
		reply, publish, cancel, err := h.Handle()(client, bidi, centrifuge.SubscribeEvent{Channel: "ns:d"}, subscribeSitesChannelOptions(), PerCallData{Meta: []byte(`{"m":1}`)})
		require.NoError(t, err)
		require.NotNil(t, cancel)
		defer cancel()
		require.Equal(t, bidi, publish != nil)
		req := <-streamRequests
		require.NotNil(t, req)
		require.Equal(t, map[string]string{"region": "eu"}, req.GetLabels())
		require.Empty(t, req.GetMeta())
		require.NotNil(t, reply.SubscriptionReady)
		reply.SubscriptionReady = nil
		require.Equal(t, centrifuge.SubscribeReply{
			Options: centrifuge.SubscribeOptions{
				ExpireAt:      200,
				ChannelInfo:   []byte(`{"i":1}`),
				EmitPresence:  false,
				EmitJoinLeave: true,
				PushJoinLeave: true,
				Data:          []byte(`{"d":3}`),
				Source:        subsource.StreamProxy,
			},
			ClientSideRefresh: true,
		}, reply)
	}
	t.Run("subscribe_stream_proxy_unidirectional", func(t *testing.T) {
		streamProxyTest(t, false)
	})
	t.Run("subscribe_stream_proxy_bidirectional", func(t *testing.T) {
		streamProxyTest(t, true)
	})
}
