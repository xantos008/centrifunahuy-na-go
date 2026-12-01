// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package client

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/centrifugal/centrifuge"
	"github.com/stretchr/testify/require"

	"github.com/xantos008/centrifunahuy-na-go/internal/config"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
	"github.com/xantos008/centrifunahuy-na-go/internal/proxy"
	"github.com/xantos008/centrifunahuy-na-go/internal/tools"
)

type channelCELTestClient struct {
	tools.TestClientMock
	labels map[string]string
}

func (c *channelCELTestClient) Labels() map[string]string { return c.labels }

func newChannelCELTestClient(t *testing.T, user string, subscribedChannel string) *channelCELTestClient {
	t.Helper()
	return &channelCELTestClient{TestClientMock: tools.TestClientMock{
		IDFunc:           func() string { return "test-client" },
		UserIDFunc:       func() string { return user },
		IsSubscribedFunc: func(ch string) bool { return ch == subscribedChannel },
		ContextFunc:      t.Context,
	}}
}

func assertChannelCELCommands(t *testing.T, h *Handler, c Client, ch string, subscribeErr, publishErr, historyErr, presenceErr error) {
	t.Helper()
	_, _, err := h.OnSubscribe(c, centrifuge.SubscribeEvent{Channel: ch}, nil, nil)
	require.ErrorIs(t, err, subscribeErr, "subscribe")

	_, err = h.OnPublish(c, centrifuge.PublishEvent{Channel: ch, Data: []byte(`{}`)}, nil)
	require.ErrorIs(t, err, publishErr, "publish")

	history, err := h.OnHistory(c, centrifuge.HistoryEvent{Channel: ch})
	require.ErrorIs(t, err, historyErr, "history")
	if historyErr == nil {
		require.Equal(t, 3, history.MaxPublicationLimit)
	}

	_, err = h.OnPresence(c, centrifuge.PresenceEvent{Channel: ch})
	require.ErrorIs(t, err, presenceErr, "presence")

	_, err = h.OnPresenceStats(c, centrifuge.PresenceStatsEvent{Channel: ch})
	require.ErrorIs(t, err, presenceErr, "presence stats")
}

func TestChannelCELPatternContext(t *testing.T) {
	node := tools.NodeWithMemoryEngineNoHandlers()
	t.Cleanup(func() { _ = node.Shutdown(context.Background()) })

	const policy = "vars.account == user && vars.tenant == meta.tenant && labels.tier == 'pro' && channel.startsWith('/tenant/')"
	cfg := config.DefaultConfig()
	cfg.Channel.Patterns = true
	cfg.Channel.Namespaces = configtypes.ChannelNamespaces{{
		Name: "accounts",
		ChannelOptions: configtypes.ChannelOptions{
			Pattern:                    "/tenant/:tenant/users/:account",
			SubscribeCEL:               "!subscribed && " + policy,
			PublishCEL:                 "subscribed && " + policy,
			HistoryCEL:                 policy + " && meta.history",
			PresenceCEL:                policy + " && meta.presence",
			HistorySize:                10,
			HistoryTTL:                 configtypes.Duration(time.Minute),
			HistoryMaxPublicationLimit: 3,
			Presence:                   true,
		},
	}}
	container, err := config.NewContainer(cfg)
	require.NoError(t, err)
	h := NewHandler(node, container, nil, nil, &ProxyMap{})

	const ch = "/tenant/acme/users/alice"
	const meta = `{"tenant":"acme","history":true,"presence":true}`
	denied := centrifuge.ErrorPermissionDenied
	tests := []struct {
		name               string
		user               string
		tier               string
		meta               string
		subscribed         bool
		subscribe, publish error
		history, presence  error
	}{
		{name: "all policies grant independently", user: "alice", tier: "pro", meta: meta, subscribed: true},
		{name: "not yet subscribed", user: "alice", tier: "pro", meta: meta, publish: denied},
		{name: "history policy only denies history", user: "alice", tier: "pro", meta: `{"tenant":"acme","history":false,"presence":true}`,
			subscribed: true, history: denied},
		{name: "presence policy denies both presence calls", user: "alice", tier: "pro", meta: `{"tenant":"acme","history":true,"presence":false}`,
			subscribed: true, presence: denied},
		{name: "wrong user", user: "bob", tier: "pro", meta: meta, subscribed: true,
			subscribe: denied, publish: denied, history: denied, presence: denied},
		{name: "missing labels", user: "alice", meta: meta, subscribed: true,
			subscribe: denied, publish: denied, history: denied, presence: denied},
		{name: "wrong tenant", user: "alice", tier: "pro", meta: `{"tenant":"other","history":true,"presence":true}`, subscribed: true,
			subscribe: denied, publish: denied, history: denied, presence: denied},
		{name: "malformed metadata", user: "alice", tier: "pro", meta: `{"tenant":"acme"`, subscribed: true,
			subscribe: denied, publish: denied, history: denied, presence: denied},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var subscription string
			if tt.subscribed {
				subscription = ch
			}
			c := newChannelCELTestClient(t, tt.user, subscription)
			if tt.tier != "" {
				c.labels = map[string]string{"tier": tt.tier}
			}
			setStorageMeta(c, []byte(tt.meta))
			assertChannelCELCommands(t, h, c, ch, tt.subscribe, tt.publish, tt.history, tt.presence)
		})
	}
}

func TestChannelCELAdditionalGrants(t *testing.T) {
	node := tools.NodeWithMemoryEngineNoHandlers()
	t.Cleanup(func() { _ = node.Shutdown(context.Background()) })
	cfg := config.DefaultConfig()
	cfg.Channel.WithoutNamespace.HistorySize = 10
	cfg.Channel.WithoutNamespace.HistoryTTL = configtypes.Duration(time.Minute)
	cfg.Channel.WithoutNamespace.HistoryMaxPublicationLimit = 3
	cfg.Channel.WithoutNamespace.Presence = true
	container, err := config.NewContainer(cfg)
	require.NoError(t, err)
	h := NewHandler(node, container, nil, nil, &ProxyMap{})
	c := newChannelCELTestClient(t, "alice", "different-room")
	denied := centrifuge.ErrorPermissionDenied

	assertChannelCELCommands(t, h, c, "room", denied, denied, denied, denied)

	opts := &cfg.Channel.WithoutNamespace
	opts.SubscribeForClient, opts.PublishForClient = true, true
	opts.HistoryForClient, opts.PresenceForClient = true, true
	require.NoError(t, container.Reload(cfg))
	assertChannelCELCommands(t, h, c, "room", nil, nil, nil, nil)

	opts.SubscribeCEL, opts.PublishCEL = "false", "false"
	opts.HistoryCEL, opts.PresenceCEL = "false", "false"
	require.NoError(t, container.Reload(cfg))
	assertChannelCELCommands(t, h, c, "room", nil, nil, nil, nil)

	opts.SubscribeForClient, opts.PublishForClient = false, false
	opts.HistoryForClient, opts.PresenceForClient = false, false
	cfg.Client.Insecure = true
	require.NoError(t, container.Reload(cfg))
	assertChannelCELCommands(t, h, c, "room", nil, nil, nil, nil)

	cfg.Client.Insecure = false
	opts.SubscribeCEL, opts.PublishCEL = "size(vars) == 0", "size(vars) == 0"
	opts.HistoryCEL, opts.PresenceCEL = "size(vars) == 0", "size(vars) == 0"
	require.NoError(t, container.Reload(cfg))
	assertChannelCELCommands(t, h, c, "room", nil, nil, nil, nil)

	opts.SubscribeCEL, opts.PublishCEL = "false", "operation == 'publish'"
	require.Error(t, container.Reload(cfg))
	assertChannelCELCommands(t, h, c, "room", nil, nil, nil, nil)
}

func TestChannelCELSubscribeOptions(t *testing.T) {
	node := tools.NodeWithMemoryEngineNoHandlers()
	t.Cleanup(func() { _ = node.Shutdown(context.Background()) })
	cfg := config.DefaultConfig()
	opts := &cfg.Channel.WithoutNamespace
	opts.HistorySize = 10
	opts.HistoryTTL = configtypes.Duration(time.Minute)
	opts.Presence = true
	opts.JoinLeave = true
	opts.SubscribeCEL, opts.HistoryCEL, opts.PresenceCEL = "true", "true", "true"
	container, err := config.NewContainer(cfg)
	require.NoError(t, err)
	h := NewHandler(node, container, nil, nil, &ProxyMap{})
	c := newChannelCELTestClient(t, "alice", "")

	_, err = h.OnHistory(c, centrifuge.HistoryEvent{Channel: "room"})
	require.NoError(t, err)
	_, err = h.OnPresence(c, centrifuge.PresenceEvent{Channel: "room"})
	require.NoError(t, err)

	event := centrifuge.SubscribeEvent{Channel: "room", Positioned: true, Recoverable: true, JoinLeave: true}
	reply, _, err := h.OnSubscribe(c, event, nil, nil)
	require.NoError(t, err)
	require.True(t, reply.Options.EmitJoinLeave)
	require.False(t, reply.Options.EnablePositioning)
	require.False(t, reply.Options.EnableRecovery)
	require.False(t, reply.Options.PushJoinLeave)

	opts.HistoryForSubscriber, opts.PresenceForSubscriber = true, true
	require.NoError(t, container.Reload(cfg))
	reply, _, err = h.OnSubscribe(c, event, nil, nil)
	require.NoError(t, err)
	require.True(t, reply.Options.EnablePositioning)
	require.True(t, reply.Options.EnableRecovery)
	require.True(t, reply.Options.PushJoinLeave)
}

func TestChannelCELClientRequestedConnectSubscriptions(t *testing.T) {
	node := tools.NodeWithMemoryEngineNoHandlers()
	t.Cleanup(func() { _ = node.Shutdown(context.Background()) })
	cfg := config.DefaultConfig()
	cfg.Channel.Patterns = true
	cfg.Channel.WithoutNamespace.SubscribeCEL = "true"
	cfg.Channel.Namespaces = configtypes.ChannelNamespaces{
		{Name: "accounts", ChannelOptions: configtypes.ChannelOptions{
			Pattern:      "/tenant/:tenant/users/:account",
			SubscribeCEL: "!subscribed && vars.account == user && vars.tenant == meta.tenant && labels.tier == 'pro'",
		}},
		{Name: "public", ChannelOptions: configtypes.ChannelOptions{SubscribeForClient: true, SubscribeCEL: "false"}},
	}
	container, err := config.NewContainer(cfg)
	require.NoError(t, err)
	h := NewHandler(node, container, hmacJWTVerifier(t, container), nil, &ProxyMap{})
	token, err := getTokenBuilder(nil, "secret").Build(`{"sub":"alice","meta":{"tenant":"acme"},"labels":{"tier":"pro"}}`)
	require.NoError(t, err)
	reply, err := h.OnClientConnecting(t.Context(), centrifuge.ConnectEvent{
		Token: token.String(),
		Channels: []string{
			"/tenant/acme/users/alice",
			"/tenant/other/users/alice",
			"/tenant/acme/users/bob",
			"public:room",
			"$room",
		},
	}, nil, false)
	require.NoError(t, err)
	require.Len(t, reply.Subscriptions, 2)
	require.Contains(t, reply.Subscriptions, "/tenant/acme/users/alice")
	require.Contains(t, reply.Subscriptions, "public:room")
}

func TestChannelCELPermissionGuards(t *testing.T) {
	node := tools.NodeWithMemoryEngineNoHandlers()
	t.Cleanup(func() { _ = node.Shutdown(context.Background()) })
	cfg := config.DefaultConfig()
	opts := &cfg.Channel.WithoutNamespace
	opts.SubscribeCEL, opts.PublishCEL, opts.HistoryCEL, opts.PresenceCEL = "true", "true", "true", "true"
	opts.PublicationDataFormat = configtypes.PublicationDataFormatJSONObject
	container, err := config.NewContainer(cfg)
	require.NoError(t, err)
	h := NewHandler(node, container, hmacJWTVerifier(t, container), nil, &ProxyMap{})
	c := newChannelCELTestClient(t, "alice", "")

	_, _, err = h.OnSubscribe(c, centrifuge.SubscribeEvent{Channel: "$room"}, nil, nil)
	require.ErrorIs(t, err, centrifuge.ErrorPermissionDenied)
	_, _, err = h.OnSubscribe(c, centrifuge.SubscribeEvent{Channel: "room", Token: "invalid"}, nil, nil)
	require.ErrorIs(t, err, centrifuge.ErrorPermissionDenied)
	_, _, err = h.OnSubscribe(c, centrifuge.SubscribeEvent{
		Channel: "room",
		Token:   getSubscribeTokenHS("alice", "other-room", 0),
	}, nil, nil)
	require.ErrorIs(t, err, centrifuge.DisconnectInvalidToken)
	_, _, err = h.OnSubscribe(c, centrifuge.SubscribeEvent{Channel: "room", Type: centrifuge.SubscriptionTypeMap}, nil, nil)
	require.ErrorIs(t, err, centrifuge.ErrorPermissionDenied)

	_, err = h.OnPublish(c, centrifuge.PublishEvent{Channel: "room", Data: []byte(`[]`)}, nil)
	require.ErrorIs(t, err, centrifuge.ErrorBadRequest)
	_, err = h.OnHistory(c, centrifuge.HistoryEvent{Channel: "room"})
	require.ErrorIs(t, err, centrifuge.ErrorNotAvailable)
	_, err = h.OnPresence(c, centrifuge.PresenceEvent{Channel: "room"})
	require.ErrorIs(t, err, centrifuge.ErrorNotAvailable)
	_, err = h.OnPresenceStats(c, centrifuge.PresenceStatsEvent{Channel: "room"})
	require.ErrorIs(t, err, centrifuge.ErrorNotAvailable)

	cfg.Channel.Proxy.Subscribe.Endpoint = "http://localhost:8080"
	cfg.Channel.Proxy.Publish.Endpoint = "http://localhost:8080"
	opts.SubscribeProxyEnabled, opts.PublishProxyEnabled = true, true
	require.NoError(t, container.Reload(cfg))

	proxyDenied := errors.New("proxy denied operation")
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

	opts.SubscribeCEL = "false"
	require.NoError(t, container.Reload(cfg))
	_, _, err = h.OnSubscribe(c, centrifuge.SubscribeEvent{
		Channel: "$room",
		Token:   getSubscribeTokenHS("alice", "$room", 0),
	}, subscribeProxy, nil)
	require.NoError(t, err)

	cfg.Channel.Proxy.SubscribeStream.Endpoint = "grpc://localhost:12000"
	opts.SubscribeCEL = "true"
	opts.SubscribeProxyEnabled, opts.PublishProxyEnabled = false, false
	opts.SubscribeStreamProxyEnabled = true
	require.NoError(t, container.Reload(cfg))
	streamProxy := func(proxy.Client, bool, centrifuge.SubscribeEvent, configtypes.ChannelOptions, proxy.PerCallData) (centrifuge.SubscribeReply, proxy.StreamPublishFunc, func(), error) {
		return centrifuge.SubscribeReply{}, nil, nil, proxyDenied
	}
	_, _, err = h.OnSubscribe(c, centrifuge.SubscribeEvent{Channel: "room"}, nil, streamProxy)
	require.ErrorIs(t, err, proxyDenied)
	_, err = h.OnPublish(c, centrifuge.PublishEvent{Channel: "room", Data: []byte(`{}`)}, nil)
	require.ErrorIs(t, err, centrifuge.ErrorNotAvailable)
}
