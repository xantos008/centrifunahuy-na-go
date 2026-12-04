// Copyright (c) 2026 The Cedrazeka Authors. See LICENSE.

package natsbroker

import (
	"testing"

	"github.com/centrifugal/centrifuge"
	"github.com/centrifugal/protocol"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"

	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
)

func TestNatsControlStartupRedactsURL(t *testing.T) {
	broker, err := New(nil, Config{NatsPrefixed: configtypes.NatsPrefixed{
		NatsCommon: configtypes.NatsCommon{URL: "nats://private-user:private-password@["},
	}})
	require.NoError(t, err)
	err = broker.RegisterControlEventHandler(nil)
	require.ErrorContains(t, err, "invalid NATS server URL")
	require.NotContains(t, err.Error(), "private-user")
	require.NotContains(t, err.Error(), "private-password")
	require.EqualError(t, broker.RegisterBrokerEventHandler(nil), err.Error())
}

func TestNatsControlStartupAfterClose(t *testing.T) {
	broker, err := New(nil, Config{})
	require.NoError(t, err)
	require.NoError(t, broker.Close(t.Context()))
	require.ErrorIs(t, broker.RegisterControlEventHandler(nil), nats.ErrConnectionClosed)
}

type receivedChannels struct {
	centrifuge.BrokerEventHandler
	channel  string
	specific string
}

func (r *receivedChannels) HandlePublication(ch string, publication *centrifuge.Publication, _ centrifuge.StreamPosition, _ bool, _ *centrifuge.Publication) error {
	r.channel = ch
	r.specific = publication.Channel
	return nil
}

func TestNatsFramedPublicationMatchesSubject(t *testing.T) {
	const prefix = "test"
	subscription := &nats.Subscription{Subject: prefix + ".client.news.*"}
	broker, err := New(nil, Config{AllowWildcards: true, NatsPrefixed: configtypes.NatsPrefixed{Prefix: prefix}})
	require.NoError(t, err)
	received := &receivedChannels{}
	broker.eventHandler = received
	push := &protocol.Push{Channel: "news.east", Pub: &protocol.Publication{Data: []byte(`{}`)}}
	data, err := push.MarshalCF()
	require.NoError(t, err)

	broker.handleClientMessage(prefix+".client.news.west", data, subscription)
	require.Empty(t, received.channel)
	broker.handleClientMessage(prefix+".client.news.east", data, subscription)
	require.Equal(t, "news.*", received.channel)
	require.Equal(t, "news.east", received.specific)
}
