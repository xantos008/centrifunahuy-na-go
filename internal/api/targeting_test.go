// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package api

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/xantos008/centrifunahuy-na-go/internal/apiproto"
)

func TestTargetedCommandsRejectInvalidLabelFilter(t *testing.T) {
	executor := newMixedFormatExecutor(t)
	filter := &apiproto.FilterNode{Op: "not", Nodes: []*apiproto.FilterNode{nil}}
	ctx := t.Context()

	subscribe := executor.Subscribe(ctx, &apiproto.SubscribeRequest{
		Channel: "test", AllUsers: true, LabelFilter: filter,
	})
	require.Equal(t, apiproto.ErrorBadRequest, subscribe.Error)
	require.Nil(t, subscribe.Result)

	unsubscribe := executor.Unsubscribe(ctx, &apiproto.UnsubscribeRequest{
		Channel: "test", AllUsers: true, LabelFilter: filter,
	})
	require.Equal(t, apiproto.ErrorBadRequest, unsubscribe.Error)
	require.Nil(t, unsubscribe.Result)

	disconnect := executor.Disconnect(ctx, &apiproto.DisconnectRequest{
		AllUsers: true, LabelFilter: filter,
	})
	require.Equal(t, apiproto.ErrorBadRequest, disconnect.Error)
	require.Nil(t, disconnect.Result)

	refresh := executor.Refresh(ctx, &apiproto.RefreshRequest{
		AllUsers: true, LabelFilter: filter,
	})
	require.Equal(t, apiproto.ErrorBadRequest, refresh.Error)
	require.Nil(t, refresh.Result)
}
