// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package ratelimit

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/centrifugal/centrifuge"
	"github.com/centrifugal/protocol"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
	"github.com/xantos008/centrifunahuy-na-go/internal/tools"
)

func budget(rate int) configtypes.RateLimitPolicy {
	return configtypes.RateLimitPolicy{Enabled: true, Buckets: []configtypes.RateLimitBucket{{Rate: rate, Interval: configtypes.Duration(time.Hour)}}}
}

type testRedis struct {
	calls int
	err   error
}

func (s *testRedis) Allow(context.Context, string, []configtypes.RateLimitBucket) (bool, error) {
	s.calls++
	return false, s.err
}
func testManager(t testing.TB, cfg configtypes.ClientRateLimit, store RedisStore) *Manager {
	t.Helper()
	m, err := New(cfg, store, "test", prometheus.NewRegistry(), func(ch string) (string, bool) {
		ns, _, ok := strings.Cut(ch, ":")
		if !ok {
			return "", false
		}
		if ns == "chat" || ns == "poll" {
			return ns, ns == "poll"
		}
		return "?", false
	}, true)
	require.NoError(t, err)
	return m
}
func TestLayerOrderAndAccounting(t *testing.T) {
	var cfg configtypes.ClientRateLimit
	c := &cfg.ClientCommand
	c.Enabled = true
	c.Total = budget(3)
	c.Publish.RateLimitPolicy = budget(1)
	u := &cfg.UserCommand
	u.Enabled = true
	u.Publish.RateLimitPolicy = budget(2)
	d := &cfg.RedisUserCommand
	d.Enabled = true
	d.Publish.RateLimitPolicy = budget(1)
	store := &testRedis{}
	m := testManager(t, cfg, store)
	connected := func() *session {
		ctx, err := m.Connect(t.Context(), "user")
		require.NoError(t, err)
		return ctx.Value(sessionKey{}).(*session)
	}
	a, b, c2 := connected(), connected(), connected()
	send := func(s *session, cmd string) error {
		return m.check(t.Context(), s, operation{name: cmd, channel: "chat:room"}, 10)
	}
	require.ErrorIs(t, send(a, "publish"), centrifuge.ErrorTooManyRequests)
	require.ErrorIs(t, send(a, "publish"), centrifuge.ErrorTooManyRequests)
	require.NoError(t, send(a, "history"))
	require.NoError(t, send(a, "history"))
	require.ErrorIs(t, send(a, "history"), centrifuge.ErrorTooManyRequests)
	require.ErrorIs(t, send(b, "publish"), centrifuge.ErrorTooManyRequests)
	require.ErrorIs(t, send(c2, "publish"), centrifuge.ErrorTooManyRequests)
	require.Equal(t, 2, store.calls)
}
func TestOperationOverridesAndCleanup(t *testing.T) {
	var cfg configtypes.ClientRateLimit
	l := &cfg.ClientCommand
	l.Enabled = true
	l.Default = budget(1)
	l.Publish.RateLimitPolicy = budget(3)
	l.Publish.NamespaceOverrides = []configtypes.RateLimitNamespaceOverride{{NamespaceName: "chat", RateLimitPolicy: configtypes.RateLimitPolicy{Enabled: true}}}
	l.RPC.MethodOverrides = []configtypes.RateLimitRPCOverride{{Method: "Ping", RateLimitPolicy: budget(2)}}
	cfg.ClientError.Enabled = true
	cfg.ClientError.Total = budget(1)
	m := testManager(t, cfg, nil)
	ctx, err := m.Connect(t.Context(), "")
	require.NoError(t, err)
	s := ctx.Value(sessionKey{}).(*session)
	run := func(name, ch, method string, n int) error {
		return m.check(ctx, s, operation{name, ch, method}, uint32(n))
	}
	require.NoError(t, run("publish", "chat:a", "", 1))
	require.ErrorIs(t, run("publish", "chat:b", "", 2), centrifuge.ErrorTooManyRequests)
	for range 3 {
		require.NoError(t, run("publish", "other", "", 3))
	}
	require.NoError(t, run("rpc", "", "arbitrary", 4))
	require.ErrorIs(t, run("rpc", "", "different", 5), centrifuge.ErrorTooManyRequests)
	for range 2 {
		require.NoError(t, run("rpc", "", "Ping", 6))
	}
	require.ErrorIs(t, run("rpc", "", "Ping", 7), centrifuge.ErrorTooManyRequests)
	for i := 1; i <= 3; i++ {
		require.NoError(t, run("untrack", "poll:state", "", i))
	}
	require.Equal(t, uint32(3), s.disconnectAfter.Load())
	require.NoError(t, run("untrack", "stream", "", 8))
	require.ErrorIs(t, run("sub_refresh", "stream", "", 9), centrifuge.ErrorTooManyRequests)
}
func TestDistributedFailureAndAnonymous(t *testing.T) {
	for _, dry := range []bool{false, true} {
		var cfg configtypes.ClientRateLimit
		l := &cfg.RedisUserCommand
		l.Enabled = true
		l.DryRun = dry
		l.Default = budget(1)
		store := &testRedis{err: errors.New("unavailable")}
		m := testManager(t, cfg, store)
		_, err := m.Connect(t.Context(), "")
		require.NoError(t, err)
		require.Zero(t, store.calls)
		_, err = m.Connect(t.Context(), "u")
		if dry {
			require.NoError(t, err)
		} else {
			require.ErrorIs(t, err, centrifuge.ErrorInternal)
		}
		require.Equal(t, 1, store.calls)
		require.NoError(t, m.check(t.Context(), &session{authenticated: true}, operation{name: "unsubscribe", channel: "room"}, 1))
		require.Equal(t, 1, store.calls)
	}
}

func FuzzOperationBucket(f *testing.F) {
	f.Add(uint16(2), uint16(4), uint32(31))
	f.Fuzz(func(t *testing.T, first, second uint16, elapsedMS uint32) {
		rate1, rate2 := int(first%16)+1, int(second%16)+1
		p := budget(rate1)
		p.Buckets[0].Interval = configtypes.Duration(time.Second)
		p.Buckets = append(p.Buckets, configtypes.RateLimitBucket{Rate: rate2, Interval: configtypes.Duration(time.Hour)})
		r := newRule("test", p)
		b := balance{}
		now := time.Unix(1, 0)
		for range min(rate1, rate2) {
			require.True(t, b.allow(now, r))
		}
		require.False(t, b.allow(now, r))
		used := append([]float64(nil), b.used...)
		require.False(t, b.allow(now, r))
		require.Equal(t, used, b.used)
		_ = b.allow(now.Add(time.Duration(elapsedMS)*time.Millisecond), r)
		require.True(t, b.allow(now.Add(time.Duration(elapsedMS)*time.Millisecond+time.Hour), r))
	})
}

// Time the same successful synchronous RPC through the protocol dispatcher.
// Each enabled bucket can serve the entire run without entering the denial path.
func BenchmarkOperationRPC(b *testing.B) {
	for _, mode := range []string{"off", "connection", "connection_and_user"} {
		b.Run(mode, func(b *testing.B) {
			var cfg configtypes.ClientRateLimit
			cfg.ClientCommand.Enabled = mode != "off"
			cfg.UserCommand.Enabled = mode == "connection_and_user"
			cfg.ClientCommand.RPC.RateLimitPolicy = budget(1_000_000_000)
			cfg.UserCommand.RPC.RateLimitPolicy = budget(1_000_000_000)
			m := testManager(b, cfg, nil)
			n, err := centrifuge.New(centrifuge.Config{})
			require.NoError(b, err)
			if m != nil {
				n.OnCommandRead(m.Read)
			}
			n.OnConnecting(func(ctx context.Context, _ centrifuge.ConnectEvent) (centrifuge.ConnectReply, error) {
				reply := centrifuge.ConnectReply{Credentials: &centrifuge.Credentials{UserID: "bench"}, ReplyWithoutQueue: true}
				if m != nil {
					reply.Context, err = m.Connect(ctx, "bench")
				}
				return reply, err
			})
			n.OnConnect(func(c *centrifuge.Client) {
				c.OnRPC(func(_ centrifuge.RPCEvent, cb centrifuge.RPCCallback) { cb(centrifuge.RPCReply{}, nil) })
			})
			require.NoError(b, n.Run())
			defer func() { _ = n.Shutdown(context.Background()) }()
			client, closeClient, err := centrifuge.NewClient(context.Background(), n, tools.NewTestTransport())
			require.NoError(b, err)
			defer func() { _ = closeClient() }()
			require.True(b, client.HandleCommand(&protocol.Command{Id: 1, Connect: &protocol.ConnectRequest{}}, 16))
			cmd := &protocol.Command{Id: 2, Rpc: &protocol.RPCRequest{Method: "ping"}}
			b.ReportAllocs()
			for b.Loop() {
				if !client.HandleCommand(cmd, 16) {
					b.Fatal("client disconnected")
				}
			}
		})
	}
}
