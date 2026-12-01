// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package client

import (
	"fmt"
	"testing"

	"github.com/centrifugal/centrifuge"
	"github.com/stretchr/testify/require"
	"github.com/xantos008/centrifunahuy-na-go/internal/subsource"
)

func TestServerTagsFilterTokenLifecycle(t *testing.T) {
	cfg := capabilityConfig()
	cfg.Client.SubscribeToUserPersonalChannel.Enabled = true
	h := capabilityTestHandler(t, cfg, &ProxyMap{})
	ch := h.cfgContainer.PersonalChannel("alice")
	const rule = `{"key":"team","cmp":"eq","val":"ops"}`
	conn := signedCapabilityToken(t, fmt.Sprintf(`{"sub":"alice","subs":{%q:{"server_tags_filter":%s}}}`, ch, rule))
	reply, err := h.OnClientConnecting(t.Context(), centrifuge.ConnectEvent{Token: conn}, nil, false)
	require.NoError(t, err)
	require.Equal(t, "ops", reply.Subscriptions[ch].ServerTagsFilter.GetVal())
	c := capabilityClientFromConnect(t, reply)
	subscribe := signedCapabilityToken(t, fmt.Sprintf(`{"sub":"alice","channel":"room","server_tags_filter":%s,"allow":["hst"]}`, rule))
	sub, _, err := h.OnSubscribe(c, centrifuge.SubscribeEvent{Channel: "room", Token: subscribe}, nil, nil)
	require.NoError(t, err)
	require.Equal(t, "team", sub.Options.ServerTagsFilter.GetKey())
	entry := subscriptionEntry(c, "room")
	require.EqualValues(t, subsource.SubscriptionToken, entry.source)
	original := entry.allow
	malformed := signedCapabilityToken(t, `{"sub":"alice","channel":"room","server_tags_filter":{"op":"not"},"allow":["pub"]}`)
	_, _, err = h.OnSubRefresh(c, nil, centrifuge.SubRefreshEvent{Channel: "room", Token: malformed})
	require.Error(t, err)
	require.Equal(t, original, entry.allow)
}
