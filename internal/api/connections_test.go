// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package api

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/xantos008/centrifunahuy-na-go/internal/apiproto"
	"github.com/xantos008/centrifunahuy-na-go/internal/config"
)

func TestConnectionAndStatusDispatch(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		cfg := config.DefaultConfig()
		cfg.Connections.Enabled = enabled
		cc, err := config.NewContainer(cfg)
		require.NoError(t, err)
		exec := NewExecutor(nil, cc, testSurveyCaller{}, ExecutorConfig{})
		if enabled {
			exec.SetUserStatusStore(&testUserStatusStore{})
		}
		h := NewHandler(nil, exec, Config{})
		_, exists := h.Routes()["/connections"]
		require.Equal(t, enabled, exists)
		batch := exec.Batch(t.Context(), &apiproto.BatchRequest{Commands: []*apiproto.Command{
			{Connections: &apiproto.ConnectionsRequest{User: "alice"}}, {UpdateUserStatus: &apiproto.UpdateUserStatusRequest{Users: []string{"alice"}}},
		}})
		require.Len(t, batch.Replies, 2)
		legacy, err := h.handleAPICommand(t.Context(), &LegacyCommand{Method: Command_UPDATE_USER_STATUS, Params: apiproto.Raw(`{"users":["alice"]}`)})
		require.NoError(t, err)
		if enabled {
			require.NotNil(t, batch.Replies[0].Connections)
			require.NotNil(t, batch.Replies[1].UpdateUserStatus)
			require.Nil(t, legacy.Error)
			require.JSONEq(t, "{}", string(legacy.Result))
		} else {
			for _, r := range batch.Replies {
				require.Same(t, apiproto.ErrorNotFound, r.Error)
			}
			require.Same(t, apiproto.ErrorNotFound, legacy.Error)
		}
	}
}
