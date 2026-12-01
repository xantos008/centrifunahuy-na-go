// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package client

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/centrifugal/centrifuge"
	"github.com/stretchr/testify/require"
	"github.com/xantos008/centrifunahuy-na-go/internal/config"
	"github.com/xantos008/centrifunahuy-na-go/internal/tools"
)

type statusUpdate struct {
	users  []string
	active bool
}

type statusUpdater chan statusUpdate

func (s statusUpdater) Update(_ context.Context, users []string, _ string) error {
	s <- statusUpdate{users: slices.Clone(users), active: true}
	return nil
}

func (s statusUpdater) UpdateOnline(_ context.Context, users []string) error {
	s <- statusUpdate{users: slices.Clone(users)}
	return nil
}

func TestClientUserStatusRPC(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.UserStatus.Enabled = true
	container, err := config.NewContainer(cfg)
	require.NoError(t, err)
	handler := NewHandler(nil, container, nil, nil, nil)
	updates := make(statusUpdater, 2)
	handler.SetupUserStatus(updates)

	c := &tools.TestClientMock{UserIDFunc: func() string { return "caller" }, ContextFunc: t.Context}
	rpc := func(data string) (centrifuge.RPCReply, error) {
		return handler.OnRPC(c, centrifuge.RPCEvent{Method: userStatusMethod, Data: []byte(data)}, nil)
	}
	for _, data := range []string{"", "null", "[]", "{\"user\":\"someone-else\"}", "{}{}", "{\v}"} {
		_, err := rpc(data)
		require.ErrorIs(t, err, centrifuge.ErrorBadRequest, "payload %q", data)
	}
	require.Empty(t, updates)

	reply, err := rpc(" { \n } ")
	require.NoError(t, err)
	require.JSONEq(t, "{}", string(reply.Data))
	require.Equal(t, statusUpdate{users: []string{"caller"}, active: true}, <-updates)

	c.UserIDFunc = func() string { return "" }
	_, err = rpc("{}")
	require.NoError(t, err)
	require.Empty(t, updates)

	cfg.UserStatus.DisableForClient = true
	require.NoError(t, container.Reload(cfg))
	_, err = rpc("{}")
	require.ErrorIs(t, err, centrifuge.ErrorNotAvailable)
	require.Empty(t, updates)
}

func TestOnlineStatusWorker(t *testing.T) {
	handler := NewHandler(nil, nil, nil, nil, nil)
	updates := make(statusUpdater, 1)
	run := handler.SetupUserStatus(updates)
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	handler.onlineStatus.enqueue(ctx, "one")
	handler.onlineStatus.enqueue(ctx, "one")
	handler.onlineStatus.enqueue(ctx, "two")
	done := make(chan struct{})
	go func() {
		defer close(done)
		run(ctx)
	}()
	select {
	case update := <-updates:
		require.Equal(t, statusUpdate{users: []string{"one", "two"}}, update)
	case <-time.After(time.Second):
		t.Fatal("online worker did not update queued users")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("online worker did not return after cancellation")
	}
}
