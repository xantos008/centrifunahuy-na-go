// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package survey

import (
	"context"
	"strings"
	"testing"

	"github.com/centrifugal/centrifuge"
	"github.com/stretchr/testify/require"
	"github.com/xantos008/centrifunahuy-na-go/internal/apiproto"
)

func TestConnectionsSurveyValidation(t *testing.T) {
	node, err := centrifuge.New(centrifuge.Config{})
	require.NoError(t, err)
	c := NewCaller(node, true)
	require.NoError(t, node.Run())
	t.Cleanup(func() { require.NoError(t, node.Shutdown(context.Background())) })
	for _, req := range []*apiproto.ConnectionsRequest{
		nil, {}, {Expression: "channel == 'room'"}, {Expression: "user"}, {User: strings.Repeat("x", maxSurveyRequest)},
		{LabelFilter: &apiproto.FilterNode{Op: "and"}},
	} {
		got, err := c.Connections(t.Context(), req)
		require.ErrorIs(t, err, centrifuge.ErrorBadRequest)
		require.Nil(t, got)
	}
	req := &apiproto.ConnectionsRequest{Expression: "true"}
	got, err := c.Connections(t.Context(), req)
	require.NoError(t, err)
	require.NotNil(t, got)
	require.Empty(t, got)
	for i := 0; i < cap(c.incoming); i++ {
		c.incoming <- struct{}{}
	}
	got, err = c.Connections(t.Context(), req)
	require.ErrorIs(t, err, centrifuge.ErrorTooManyRequests)
	require.Nil(t, got)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = c.Connections(ctx, req)
	require.ErrorIs(t, err, context.Canceled)
}
