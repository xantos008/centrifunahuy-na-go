// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package api

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/xantos008/centrifunahuy-na-go/internal/apiproto"
	"github.com/xantos008/centrifunahuy-na-go/internal/config"
	"github.com/xantos008/centrifunahuy-na-go/internal/pro/userstatus"
)

type testUserStatusStore struct {
	UserStatusStore
	states []string
}

func (s *testUserStatusStore) Update(_ context.Context, _ []string, state string) error {
	s.states = append(s.states, state)
	return nil
}

func TestUpdateUserStatusValidatesState(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.UserStatus.Enabled = true
	cfg.UserStatus.StateRegex = "^(working|away)$"
	container, err := config.NewContainer(cfg)
	require.NoError(t, err)
	executor := NewExecutor(nil, container, nil, ExecutorConfig{})
	cmd := &apiproto.UpdateUserStatusRequest{Users: []string{"user"}}
	require.Same(t, apiproto.ErrorNotFound, executor.UpdateUserStatus(t.Context(), cmd).Error)
	store := &testUserStatusStore{}
	executor.SetUserStatusStore(store)
	for _, state := range []string{"invalid", strings.Repeat("x", userstatus.MaxStateBytes+1)} {
		cmd.State = state
		require.Same(t, apiproto.ErrorBadRequest, executor.UpdateUserStatus(t.Context(), cmd).Error)
	}
	for _, state := range []string{"working", ""} {
		cmd.State = state
		require.Nil(t, executor.UpdateUserStatus(t.Context(), cmd).Error)
	}
	require.Equal(t, []string{"working", ""}, store.states)
}
