// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package natsbroker

import (
	"strings"
	"testing"

	"github.com/centrifugal/protocol"
	"github.com/stretchr/testify/require"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
)

func TestPostgresFanoutLiteralChannelsAndMapFields(t *testing.T) {
	b, err := NewPostgresFanout(nil, configtypes.NatsPrefixed{Prefix: "test"})
	require.NoError(t, err)
	h := &testEventHandler{}
	b.eventHandler = h
	channel := "stocks:us.*.> market"
	subject := string(b.clientChannel(channel))
	require.True(t, b.IsSupportedSubscribeChannel(channel))
	require.True(t, b.IsSupportedPublishChannel(channel))
	require.False(t, strings.ContainsAny(strings.TrimPrefix(subject, "test.client."), " *.>"))
	push := protocol.Push{Channel: channel, Pub: &protocol.Publication{
		Offset: 5, Epoch: "db", Key: "ABC", Removed: true, Tags: map[string]string{epochTagsKey: "application tag"},
	}}
	raw, err := push.MarshalCF()
	require.NoError(t, err)
	b.handleClientMessage(string(b.clientChannel("other")), raw, nil)
	require.Empty(t, h.publications)
	b.handleClientMessage(subject, raw, nil)
	require.Len(t, h.publications, 1)
	pub := h.publications[0]
	require.EqualValues(t, 5, pub.Offset)
	require.Equal(t, "db", pub.Epoch)
	require.Equal(t, "ABC", pub.Key)
	require.True(t, pub.Removed)
	require.Equal(t, "application tag", pub.Tags[epochTagsKey])
}
