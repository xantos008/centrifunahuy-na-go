// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package client

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/centrifugal/centrifuge"
	"github.com/centrifugal/protocol"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"

	"github.com/xantos008/centrifunahuy-na-go/internal/config"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
	"github.com/xantos008/centrifunahuy-na-go/internal/metrics"
	"github.com/xantos008/centrifunahuy-na-go/internal/pro/capability"
	"github.com/xantos008/centrifunahuy-na-go/internal/proxy"
	"github.com/xantos008/centrifunahuy-na-go/internal/proxyproto"
	"github.com/xantos008/centrifunahuy-na-go/internal/subsource"
	"github.com/xantos008/centrifunahuy-na-go/internal/tools"
)

func capabilityConfig() config.Config {
	cfg := config.DefaultConfig()
	opts := &cfg.Channel.WithoutNamespace
	opts.Presence = true
	opts.JoinLeave = true
	opts.HistorySize = 10
	opts.HistoryTTL = configtypes.Duration(time.Minute)
	return cfg
}

func capabilityTestHandler(t *testing.T, cfg config.Config, proxies *ProxyMap) *Handler {
	t.Helper()
	node := tools.NodeWithMemoryEngineNoHandlers()
	t.Cleanup(func() { _ = node.Shutdown(context.Background()) })
	container, err := config.NewContainer(cfg)
	require.NoError(t, err)
	return NewHandler(node, container, hmacJWTVerifier(t, container), nil, proxies)
}

func signedCapabilityToken(t *testing.T, claims string) string {
	t.Helper()
	token, err := getTokenBuilder(nil, "secret").Build(claims)
	require.NoError(t, err)
	return token.String()
}

func capabilityClientFromConnect(t *testing.T, reply centrifuge.ConnectReply) Client {
	t.Helper()
	require.NotNil(t, reply.Credentials)
	c := newChannelCELTestClient(t, reply.Credentials.UserID, "")
	if reply.Context != nil {
		c.ContextFunc = func() context.Context { return reply.Context }
	}
	_, release := c.AcquireStorage()
	release(reply.Storage)
	return c
}

func assertClientChannelCapabilities(t *testing.T, h *Handler, c Client, ch string, want capability.Mask) {
	t.Helper()
	check := func(op capability.Mask, err error, name string) {
		t.Helper()
		if want&op != 0 {
			require.NoError(t, err, "%s on %q", name, ch)
		} else {
			require.ErrorIs(t, err, centrifuge.ErrorPermissionDenied, "%s on %q", name, ch)
		}
	}

	_, err := h.OnPublish(c, centrifuge.PublishEvent{Channel: ch, Data: []byte(`{}`)}, nil)
	check(capability.Pub, err, "publish")
	_, err = h.OnHistory(c, centrifuge.HistoryEvent{Channel: ch})
	check(capability.Hst, err, "history")
	_, err = h.OnPresence(c, centrifuge.PresenceEvent{Channel: ch})
	check(capability.Prs, err, "presence")
	_, err = h.OnPresenceStats(c, centrifuge.PresenceStatsEvent{Channel: ch})
	check(capability.Prs, err, "presence stats")
}

func TestChannelCapabilitiesConnectJWT(t *testing.T) {
	cfg := capabilityConfig()
	const fallback = "channel == 'fallback'"
	opts := &cfg.Channel.WithoutNamespace
	opts.SubscribeCEL, opts.PublishCEL, opts.HistoryCEL, opts.PresenceCEL = fallback, fallback, fallback, fallback
	h := capabilityTestHandler(t, cfg, &ProxyMap{})

	const claims = `{"sub":"alice","caps":[
		{"channels":["room","$private"],"allow":["sub","pub"]},
		{"channels":["room"],"allow":["hst","prs"]}
	]}`
	token := signedCapabilityToken(t, claims)
	event := centrifuge.ConnectEvent{Token: token, Channels: []string{"room", "$private", "fallback", "denied"}}
	reply, err := h.OnClientConnecting(t.Context(), event, nil, false)
	require.NoError(t, err)
	require.Len(t, reply.Subscriptions, 2)
	require.Contains(t, reply.Subscriptions, "room")
	require.Contains(t, reply.Subscriptions, "fallback")
	c := capabilityClientFromConnect(t, reply)

	assertClientChannelCapabilities(t, h, c, "room", capability.Pub|capability.Hst|capability.Prs)
	assertClientChannelCapabilities(t, h, c, "fallback", capability.Pub|capability.Hst|capability.Prs)
	assertClientChannelCapabilities(t, h, c, "denied", 0)
	_, _, err = h.OnSubscribe(c, centrifuge.SubscribeEvent{Channel: "$private"}, nil, nil)
	require.ErrorIs(t, err, centrifuge.ErrorPermissionDenied)
	_, _, err = h.OnSubscribe(c, centrifuge.SubscribeEvent{Channel: "room", Token: "invalid"}, nil, nil)
	require.ErrorIs(t, err, centrifuge.ErrorPermissionDenied)

	sub, _, err := h.OnSubscribe(c, centrifuge.SubscribeEvent{Channel: "room", Positioned: true, Recoverable: true, JoinLeave: true}, nil, nil)
	require.NoError(t, err)
	require.Equal(t, uint8(subsource.ConnectionCap), sub.Options.Source)
	require.True(t, sub.Options.EnablePositioning)
	require.True(t, sub.Options.EnableRecovery)
	require.True(t, sub.Options.PushJoinLeave)

	const equivalent = `{"sub":"alice","caps":[
		{"channels":["room"],"allow":["prs","hst"]},
		{"channels":["$private","room"],"allow":["pub","sub"]}
	]}`
	_, _, err = h.OnRefresh(c, centrifuge.RefreshEvent{Token: signedCapabilityToken(t, equivalent)}, nil)
	require.NoError(t, err)

	const updated = `{"sub":"alice","caps":[{"channels":["room"],"allow":["pub"]}]}`
	updatedToken := signedCapabilityToken(t, updated)
	_, _, err = h.OnRefresh(c, centrifuge.RefreshEvent{Token: updatedToken}, nil)
	require.ErrorIs(t, err, centrifuge.DisconnectInsufficientState)
	assertClientChannelCapabilities(t, h, c, "room", capability.Pub|capability.Hst|capability.Prs)

	event.Token = updatedToken
	reconnected, err := h.OnClientConnecting(t.Context(), event, nil, false)
	require.NoError(t, err)
	require.NotContains(t, reconnected.Subscriptions, "room")
	require.Contains(t, reconnected.Subscriptions, "fallback")
	assertClientChannelCapabilities(t, h, capabilityClientFromConnect(t, reconnected), "room", capability.Pub)

	cfg.Channel.Proxy.Subscribe.Endpoint = "http://localhost:8080"
	cfg.Channel.Proxy.Publish.Endpoint = "http://localhost:8080"
	opts.SubscribeProxyEnabled, opts.PublishProxyEnabled = true, true
	require.NoError(t, h.cfgContainer.Reload(cfg))
	proxyDenied := errors.New("backend denied")
	subscribeProxy := func(proxy.Client, centrifuge.SubscribeEvent, configtypes.ChannelOptions, proxy.PerCallData) (centrifuge.SubscribeReply, proxy.SubscribeExtra, error) {
		return centrifuge.SubscribeReply{}, proxy.SubscribeExtra{}, proxyDenied
	}
	_, _, err = h.OnSubscribe(c, centrifuge.SubscribeEvent{Channel: "room"}, subscribeProxy, nil)
	require.ErrorIs(t, err, proxyDenied)
	publishProxy := func(proxy.Client, centrifuge.PublishEvent, configtypes.ChannelOptions, proxy.PerCallData) (centrifuge.PublishReply, error) {
		return centrifuge.PublishReply{}, proxyDenied
	}
	_, err = h.OnPublish(c, centrifuge.PublishEvent{Channel: "room", Data: []byte(`{}`)}, publishProxy)
	require.ErrorIs(t, err, proxyDenied)
}

func TestChannelCapabilitiesConnectionProxyRefresh(t *testing.T) {
	h := capabilityTestHandler(t, capabilityConfig(), &ProxyMap{})
	old, err := capability.Compile([]capability.Rule{{Channels: []string{"rooms/*"}, Match: "wildcard", Allow: []string{"sub", "prs"}}})
	require.NoError(t, err)
	connect := func(caps *capability.Set) Client {
		t.Helper()
		backend := func(context.Context, centrifuge.ConnectEvent) (centrifuge.ConnectReply, proxy.ConnectExtra, error) {
			return centrifuge.ConnectReply{Credentials: &centrifuge.Credentials{UserID: "alice"}}, proxy.ConnectExtra{Caps: caps}, nil
		}
		reply, err := h.OnClientConnecting(t.Context(), centrifuge.ConnectEvent{}, backend, true)
		require.NoError(t, err)
		return capabilityClientFromConnect(t, reply)
	}
	const ch = "rooms/one"
	c := connect(old)
	_, _, err = h.OnSubscribe(c, centrifuge.SubscribeEvent{Channel: ch}, nil, nil)
	require.NoError(t, err)
	assertClientChannelCapabilities(t, h, c, ch, capability.Prs)
	assertClientChannelCapabilities(t, h, c, "other", 0)

	for _, tt := range []struct {
		name  string
		extra proxy.RefreshExtra
		want  error
	}{
		{name: "retry preserves grants"},
		{name: "same grants", extra: proxy.RefreshExtra{CheckCaps: true, Caps: old}},
		{name: "successful omission removes grants on reconnect", extra: proxy.RefreshExtra{CheckCaps: true}, want: centrifuge.DisconnectInsufficientState},
	} {
		t.Run(tt.name, func(t *testing.T) {
			backend := func(proxy.Client, centrifuge.RefreshEvent, proxy.PerCallData) (centrifuge.RefreshReply, proxy.RefreshExtra, error) {
				return centrifuge.RefreshReply{}, tt.extra, nil
			}
			_, _, err := h.OnRefresh(c, centrifuge.RefreshEvent{}, backend)
			require.ErrorIs(t, err, tt.want)
			assertClientChannelCapabilities(t, h, c, ch, capability.Prs)
		})
	}
	reconnected := connect(nil)
	_, _, err = h.OnSubscribe(reconnected, centrifuge.SubscribeEvent{Channel: ch}, nil, nil)
	require.ErrorIs(t, err, centrifuge.ErrorPermissionDenied)
	assertClientChannelCapabilities(t, h, reconnected, ch, 0)
}

type capabilitySubscribeProxy struct{}

func (capabilitySubscribeProxy) Protocol() string  { return "test" }
func (capabilitySubscribeProxy) UseBase64() bool   { return false }
func (capabilitySubscribeProxy) IncludeMeta() bool { return false }

func (capabilitySubscribeProxy) ProxySubscribe(_ context.Context, req *proxyproto.SubscribeRequest) (*proxyproto.SubscribeResponse, error) {
	result := &proxyproto.SubscribeResult{}
	if string(req.Data) == `{"grant":true}` {
		result.Allow = []string{"pub", "hst", "prs"}
	}
	return &proxyproto.SubscribeResponse{Result: result}, nil
}

func TestChannelCapabilitiesSubscriptionLifetime(t *testing.T) {
	require.NoError(t, metrics.Init(metrics.Config{Registerer: prometheus.NewRegistry()}))
	for _, source := range []string{"JWT", "proxy"} {
		t.Run(source, func(t *testing.T) {
			cfg := capabilityConfig()
			proxies := &ProxyMap{}
			if source == "proxy" {
				cfg.Channel.Proxy.Subscribe.Endpoint = "http://localhost:8080"
				cfg.Channel.WithoutNamespace.SubscribeProxyEnabled = true
				cfg.Channel.WithoutNamespace.SubscribeProxyName = config.DefaultProxyName
				proxies.SubscribeProxies = map[string]proxy.SubscribeProxy{config.DefaultProxyName: capabilitySubscribeProxy{}}
			}
			h := capabilityTestHandler(t, cfg, proxies)
			require.NoError(t, h.Setup())

			c, closeFn, err := centrifuge.NewClient(t.Context(), h.node, tools.NewTestTransport())
			require.NoError(t, err)
			t.Cleanup(func() { _ = closeFn() })
			const ch = "room"
			require.True(t, c.HandleCommand(&protocol.Command{Id: 1, Connect: &protocol.ConnectRequest{
				Token: getConnTokenHS("alice", 0),
			}}, 0))
			require.Equal(t, "alice", c.UserID())
			assertClientChannelCapabilities(t, h, c, ch, 0)

			grant := &protocol.SubscribeRequest{Channel: ch, Positioned: true, Recoverable: true, JoinLeave: true}
			unprivileged := &protocol.SubscribeRequest{Channel: ch}
			if source == "JWT" {
				grant.Token = signedCapabilityToken(t, `{"sub":"alice","channel":"room","allow":["pub","hst","prs"]}`)
				unprivileged.Token = getSubscribeTokenHS("alice", ch, 0)
			} else {
				grant.Data = []byte(`{"grant":true}`)
			}
			previewClient := newChannelCELTestClient(t, "alice", "")
			var subscribeProxy proxy.SubscribeHandlerFunc
			if source == "proxy" {
				previewClient.TransportFunc = func() centrifuge.TransportInfo { return tools.NewTestTransport() }
				subscribeProxy = proxy.NewSubscribeHandler(proxy.SubscribeHandlerConfig{Proxies: proxies.SubscribeProxies}).Handle()
			}
			reply, _, err := h.OnSubscribe(previewClient, centrifuge.SubscribeEvent{
				Channel: ch, Token: grant.Token, Data: grant.Data,
				Positioned: true, Recoverable: true, JoinLeave: true,
			}, subscribeProxy, nil)
			require.NoError(t, err)
			require.True(t, reply.Options.EnablePositioning)
			require.True(t, reply.Options.EnableRecovery)
			require.True(t, reply.Options.PushJoinLeave)
			assertClientChannelCapabilities(t, h, previewClient, ch, 0)

			require.True(t, c.HandleCommand(&protocol.Command{Id: 2, Subscribe: grant}, 0))
			require.True(t, c.IsSubscribed(ch))
			assertClientChannelCapabilities(t, h, c, ch, capability.Pub|capability.Hst|capability.Prs)
			assertClientChannelCapabilities(t, h, c, "other", 0)

			if source == "JWT" {
				token := signedCapabilityToken(t, `{"sub":"alice","channel":"room","allow":["pub"]}`)
				require.True(t, c.HandleCommand(&protocol.Command{Id: 3, SubRefresh: &protocol.SubRefreshRequest{Channel: ch, Token: token}}, 0))
				require.True(t, c.IsSubscribed(ch))
				assertClientChannelCapabilities(t, h, c, ch, capability.Pub)
			} else {
				// A client-side token refresh may renew the subscription lifetime.
				// The operation grants issued by the subscribe proxy last until unsubscribe.
				token := getSubscribeTokenHS("alice", ch, time.Now().Add(time.Hour).Unix())
				require.True(t, c.HandleCommand(&protocol.Command{Id: 3, SubRefresh: &protocol.SubRefreshRequest{Channel: ch, Token: token}}, 0))
				assertClientChannelCapabilities(t, h, c, ch, capability.Pub|capability.Hst|capability.Prs)
			}

			// Snapshot an in-flight refresh before it verifies the token.
			before := subscriptionEntry(c, ch)
			require.True(t, c.HandleCommand(&protocol.Command{Id: 4, Unsubscribe: &protocol.UnsubscribeRequest{Channel: ch}}, 0))
			require.False(t, c.IsSubscribed(ch))
			assertClientChannelCapabilities(t, h, c, ch, 0)
			require.True(t, c.HandleCommand(&protocol.Command{Id: 5, Subscribe: unprivileged}, 0))
			require.True(t, c.IsSubscribed(ch))
			assertClientChannelCapabilities(t, h, c, ch, 0)

			if source == "JWT" {
				future := time.Now().Add(time.Hour).Unix()
				token := signedCapabilityToken(t, fmt.Sprintf(`{"sub":"alice","channel":"room","allow":["hst"],"exp":%d}`, future))
				require.NotNil(t, before)
				require.NotSame(t, before, subscriptionEntry(c, ch))
				_, _, err = h.onSubRefresh(c, nil, centrifuge.SubRefreshEvent{
					ClientSideRefresh: true, Channel: ch, Token: token,
				}, before)
				require.NoError(t, err)
				assertClientChannelCapabilities(t, h, c, ch, 0)

				// Simulate token expiry while Centrifuge still considers the subscription live.
				trackSubscription(c, ch, &subscriptionGrant{source: subsource.SubscriptionToken, allow: capability.Hst, expireAt: time.Now().Unix() - 1})
				require.True(t, c.IsSubscribed(ch))
				assertClientChannelCapabilities(t, h, c, ch, 0)

				// The same token renews the replacement when a current refresh starts.
				require.True(t, c.HandleCommand(&protocol.Command{Id: 6, SubRefresh: &protocol.SubRefreshRequest{Channel: ch, Token: token}}, 0))
				assertClientChannelCapabilities(t, h, c, ch, capability.Hst)
			}
		})
	}
}
