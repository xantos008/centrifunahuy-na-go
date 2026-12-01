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
	streamRequests     chan *proxyproto.SubscribeRequest
	streamPublications chan *proxyproto.Publication
	streamDone         chan string
}

type recordingStreamClient struct {
	Client
	publications chan *centrifuge.Publication
}

func (c recordingStreamClient) WritePublication(_ string, pub *centrifuge.Publication, _ centrifuge.StreamPosition) error {
	c.publications <- pub
	return nil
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
					ServerTagsFilter: &proxyproto.FilterNode{
						Key: "team", Cmp: "eq", Val: "engineering",
					},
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
			ServerTagsFilter: &proxyproto.FilterNode{
				Op: "and",
				Nodes: []*proxyproto.FilterNode{
					{Key: "team", Cmp: "eq", Val: "engineering"},
					{Key: "role", Cmp: "in", Vals: []string{"admin", "editor"}},
				},
			},
			Override: &proxyproto.SubscribeOptionOverride{
				JoinLeave: &proxyproto.BoolValue{Value: false},
			},
		},
	}, nil
}

func (subscribeSitesProxyServer) SubRefresh(_ context.Context, req *proxyproto.SubRefreshRequest) (*proxyproto.SubRefreshResponse, error) {
	result := &proxyproto.SubRefreshResult{ExpireAt: 300, Info: proxyproto.Raw(`{"i":2}`)}
	if req.Channel == "ns:replace" {
		result.ServerTagsFilter = &proxyproto.FilterNode{Key: "team", Cmp: "eq", Val: "support"}
	}
	return &proxyproto.SubRefreshResponse{Result: result}, nil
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
	result := &proxyproto.SubscribeResult{
		ExpireAt: 200,
		Info:     proxyproto.Raw(`{"i":1}`),
		Data:     proxyproto.Raw(`{"d":3}`),
		Override: &proxyproto.SubscribeOptionOverride{
			Presence: &proxyproto.BoolValue{Value: false},
		},
	}
	switch req.Channel {
	case "ns:filtered":
		result.ServerTagsFilter = &proxyproto.FilterNode{Key: "team", Cmp: "eq", Val: "engineering"}
	case "ns:invalid":
		result.ServerTagsFilter = &proxyproto.FilterNode{Op: "and", Nodes: []*proxyproto.FilterNode{nil}}
	}
	if req.Channel != "ns:d" {
		defer func() { s.streamDone <- req.Channel }()
	}
	err := stream.Send(&proxyproto.StreamSubscribeResponse{
		SubscribeResponse: &proxyproto.SubscribeResponse{Result: result},
	})
	if err != nil {
		return err
	}
	if req.Channel == "ns:d" {
		<-stream.Context().Done()
		return nil
	}
	for {
		select {
		case <-stream.Context().Done():
			return nil
		case publication := <-s.streamPublications:
			if err := stream.Send(&proxyproto.StreamSubscribeResponse{Publication: publication}); err != nil {
				return err
			}
		}
	}
}

// TestSubscribeOptionSites pins the subscribe options built from channel
// options at the proxy sites.
func TestSubscribeOptionSites(t *testing.T) {
	streamRequests := make(chan *proxyproto.SubscribeRequest, 1)
	streamPublications := make(chan *proxyproto.Publication, 8)
	streamDone := make(chan string, 8)
	commonProxyTestCase := tools.NewCommonGRPCProxyTestCase(context.Background(), subscribeSitesProxyServer{
		streamRequests:     streamRequests,
		streamPublications: streamPublications,
		streamDone:         streamDone,
	})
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
				ServerTagsFilter: &centrifuge.FilterNode{
					Key: "team", Cmp: "eq", Val: "engineering",
				},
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
				ServerTagsFilter: &centrifuge.FilterNode{
					Op: "and",
					Nodes: []*centrifuge.FilterNode{
						{Key: "team", Cmp: "eq", Val: "engineering"},
						{Key: "role", Cmp: "in", Vals: []string{"admin", "editor"}},
					},
				},
			},
			ClientSideRefresh: true,
		}, reply)
	})

	t.Run("sub_refresh_proxy", func(t *testing.T) {
		refreshProxy, err := NewGRPCSubRefreshProxy("test", getTestGrpcProxy(commonProxyTestCase))
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, refreshProxy.Close()) })
		h := NewSubRefreshHandler(SubRefreshHandlerConfig{
			Proxies: map[string]SubRefreshProxy{"test": refreshProxy},
		})
		opts := configtypes.ChannelOptions{SubRefreshProxyEnabled: true, SubRefreshProxyName: "test"}
		reply, _, err := h.Handle()(commonProxyTestCase.Client, centrifuge.SubRefreshEvent{Channel: "ns:replace"}, opts, PerCallData{})
		require.NoError(t, err)
		require.Equal(t, centrifuge.SubRefreshReply{
			ExpireAt:         300,
			Info:             []byte(`{"i":2}`),
			ServerTagsFilter: &centrifuge.FilterNode{Key: "team", Cmp: "eq", Val: "support"},
		}, reply)
		reply, _, err = h.Handle()(commonProxyTestCase.Client, centrifuge.SubRefreshEvent{Channel: "ns:keep"}, opts, PerCallData{})
		require.NoError(t, err)
		require.Equal(t, centrifuge.SubRefreshReply{ExpireAt: 300, Info: []byte(`{"i":2}`)}, reply)
	})

	streamProxyTest := func(t *testing.T, bidi bool) {
		t.Helper()
		streamProxy, err := NewSubscribeStreamProxy("test", getTestGrpcProxy(commonProxyTestCase))
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, streamProxy.Close()) })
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

		waitForStreamEnd := func(t *testing.T, channel string) {
			t.Helper()
			select {
			case ended := <-streamDone:
				require.Equal(t, channel, ended)
			case <-time.After(5 * time.Second):
				t.Fatalf("stream for %s is still open", channel)
			}
		}
		for _, filtered := range []bool{false, true} {
			channel := "ns:unfiltered"
			var initial *centrifuge.FilterNode
			if filtered {
				channel = "ns:filtered"
				initial = &centrifuge.FilterNode{Key: "team", Cmp: "eq", Val: "engineering"}
			}
			t.Run(channel, func(t *testing.T) {
				client := recordingStreamClient{Client: client, publications: make(chan *centrifuge.Publication, 8)}
				var extra SubscribeExtra
				reply, _, cancel, err := h.Handle()(client, bidi, centrifuge.SubscribeEvent{Channel: channel}, subscribeSitesChannelOptions(), PerCallData{SubscribeExtra: &extra})
				require.NoError(t, err)
				require.NotNil(t, cancel)
				defer cancel()
				require.Equal(t, channel, (<-streamRequests).Channel)
				require.Equal(t, initial, reply.Options.ServerTagsFilter)
				require.False(t, reply.Options.AllowTagsFilter)
				require.NotNil(t, extra.StreamFilter)
				close(reply.SubscriptionReady)

				send := func(team string) {
					streamPublications <- &proxyproto.Publication{Data: proxyproto.Raw(`{}`), Tags: map[string]string{"team": team}}
				}
				receive := func(team string) {
					t.Helper()
					select {
					case pub := <-client.publications:
						require.Equal(t, team, pub.Tags["team"])
					case <-time.After(5 * time.Second):
						t.Fatalf("no publication for team %s", team)
					}
				}
				send("support")
				send("engineering")
				if !filtered {
					receive("support")
				}
				receive("engineering")

				require.NoError(t, extra.StreamFilter.Update(&centrifuge.FilterNode{Key: "team", Cmp: "eq", Val: "support"}))
				send("engineering")
				send("support")
				receive("support")

				cancel()
				waitForStreamEnd(t, channel)
			})
		}

		var invalidExtra SubscribeExtra
		_, publish, cancelInvalid, err := h.Handle()(client, bidi, centrifuge.SubscribeEvent{Channel: "ns:invalid"}, subscribeSitesChannelOptions(), PerCallData{SubscribeExtra: &invalidExtra})
		require.ErrorIs(t, err, centrifuge.ErrorInternal)
		require.Nil(t, publish)
		require.Nil(t, cancelInvalid)
		require.Nil(t, invalidExtra.StreamFilter)
		require.Equal(t, "ns:invalid", (<-streamRequests).Channel)
		waitForStreamEnd(t, "ns:invalid")
	}
	t.Run("subscribe_stream_proxy_unidirectional", func(t *testing.T) {
		streamProxyTest(t, false)
	})
	t.Run("subscribe_stream_proxy_bidirectional", func(t *testing.T) {
		streamProxyTest(t, true)
	})
}
