// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package client

import (
	"encoding/json"

	"github.com/centrifugal/centrifuge"
	"github.com/xantos008/centrifunahuy-na-go/internal/apiproto"
	"github.com/xantos008/centrifunahuy-na-go/internal/clientstorage"
	"github.com/xantos008/centrifunahuy-na-go/internal/jwtverify"
	"github.com/xantos008/centrifunahuy-na-go/internal/subsource"
)

const identityStorageKey = "cedrazeka.jwtIdentity"
const connectionAppKey = "cedrazeka.clientApp"

type clientApp struct{ name, version string }

func (h *Handler) inspectedSubscriptionToken(id jwtverify.TokenIdentity) *apiproto.SubscriptionTokenInfo {
	if !h.cfgContainer.ConfigRef().Connections.Enabled {
		return nil
	}
	return &apiproto.SubscriptionTokenInfo{Uid: id.UID, IssuedAt: id.IssuedAt}
}

// InspectConnection returns the server-visible state of one client. Labels
// and metadata are immutable values; refresh replaces the metadata slice.
func InspectConnection(c *centrifuge.Client) *apiproto.ConnectionInfo {
	latencyMS := int64(-1)
	if latency, known := c.LatestPingPongLatency(); known {
		latencyMS = latency.Milliseconds()
	}
	storage, release := c.AcquireStorage()
	defer release(storage)
	app, _ := storage[connectionAppKey].(clientApp)
	meta, _ := storage[clientstorage.KeyMeta].(json.RawMessage)
	state := &apiproto.ConnectionState{Meta: apiproto.Raw(meta)}
	if token, ok := storage[identityStorageKey].(jwtverify.TokenIdentity); ok {
		state.ConnectionToken = &apiproto.ConnectionTokenInfo{Uid: token.UID, IssuedAt: token.IssuedAt}
	}
	grants, _ := storage[subscriptionCapsKey].(map[string]*subscriptionGrant)
	channels := c.ChannelsWithContext()
	if len(channels) > 0 {
		state.Channels = make(map[string]*apiproto.ChannelContext, len(channels))
	}
	for channel, ch := range channels {
		state.Channels[channel] = &apiproto.ChannelContext{Source: uint32(ch.Source)}
		if entry := grants[channel]; entry != nil && entry.token != nil && ch.Source == subsource.SubscriptionToken && entry.source == ch.Source {
			if state.SubscriptionTokens == nil {
				state.SubscriptionTokens = make(map[string]*apiproto.SubscriptionTokenInfo)
			}
			state.SubscriptionTokens[channel] = entry.token
		}
	}
	return &apiproto.ConnectionInfo{
		User:              c.UserID(),
		AppName:           app.name,
		AppVersion:        app.version,
		Transport:         c.Transport().Name(),
		Protocol:          string(c.Transport().Protocol()),
		State:             state,
		ConnectedAtMs:     c.ConnectedAtMS(),
		PingPongLatencyMs: latencyMS,
		Labels:            c.Labels(),
	}
}
