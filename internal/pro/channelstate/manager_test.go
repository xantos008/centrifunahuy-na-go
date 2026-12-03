// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package channelstate

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/centrifugal/centrifuge"
	"github.com/redis/rueidis"
	"github.com/stretchr/testify/require"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
	"github.com/xantos008/centrifunahuy-na-go/internal/proxyproto"
)

type stubPresence struct{ centrifuge.PresenceManager }

func (stubPresence) PresenceStats(string) (centrifuge.PresenceStats, error) {
	return centrifuge.PresenceStats{NumClients: 8}, nil
}

func redisOptions(t *testing.T) Options {
	t.Helper()
	port := os.Getenv("CEDRAZEKA_TEST_STATE_REDIS_PORT")
	if port == "" {
		t.Skip("requires disposable Redis on a loopback port")
	}
	n, err := strconv.Atoi(port)
	require.NoError(t, err)
	require.Positive(t, n)
	require.LessOrEqual(t, n, 65535)
	redis := configtypes.Redis{Address: []string{"127.0.0.1:" + port}}
	if os.Getenv("CEDRAZEKA_TEST_STATE_REDIS_CLUSTER") == "1" {
		redis.ClusterAddress = redis.Address
		redis.User = os.Getenv("CEDRAZEKA_TEST_STATE_REDIS_USER")
		redis.Password = os.Getenv("CEDRAZEKA_TEST_STATE_REDIS_PASSWORD")
	}
	return Options{
		Redis:      redis,
		Prefix:     fmt.Sprintf("test.%d", time.Now().UnixNano()),
		Partitions: 1,
		TTL:        time.Minute,
		Enabled:    func(ch string) bool { return strings.HasPrefix(ch, "state:") },
		Fallback:   stubPresence{},
		Notify:     func(context.Context, []*proxyproto.ChannelEvent) error { return nil },
	}
}

func testManager(t *testing.T, opts Options) *Manager {
	t.Helper()
	m, err := New(opts)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, m.Close(context.Background())) })
	return m
}

func TestStateRedisPresence(t *testing.T) {
	opts := redisOptions(t)
	var events []*proxyproto.ChannelEvent
	opts.Notify = func(_ context.Context, batch []*proxyproto.ChannelEvent) error {
		events = append(events, batch...)
		return nil
	}
	a, b := testManager(t, opts), testManager(t, opts)
	const channel = "state:test"
	info := &centrifuge.ClientInfo{UserID: "one", ClientID: "a", ChanInfo: []byte{0, 255}}
	require.NoError(t, a.AddPresence(channel, "a", info))
	require.NoError(t, b.AddPresence(channel, "b", &centrifuge.ClientInfo{UserID: "one", ClientID: "b"}))
	require.NoError(t, b.AddPresence(channel, "a", info))
	presence, err := a.Presence(channel)
	require.NoError(t, err)
	require.Len(t, presence, 2)
	require.Equal(t, info, presence["a"])
	stats, err := b.PresenceStats(channel)
	require.NoError(t, err)
	require.Equal(t, centrifuge.PresenceStats{NumClients: 2, NumUsers: 1}, stats)
	stats, err = b.PresenceStats("ordinary")
	require.NoError(t, err)
	require.Equal(t, 8, stats.NumClients)
	require.NoError(t, b.RemovePresence(channel, "a", "one"))
	require.NoError(t, a.RemovePresence(channel, "b", "one"))
	require.NoError(t, b.RemovePresence(channel, "b", "one"))
	count, err := a.process(t.Context(), a.parts[0])
	require.NoError(t, err)
	require.Equal(t, 2, count)
	require.Equal(t, "occupied", events[0].Type)
	require.Equal(t, "vacated", events[1].Type)
	require.Equal(t, channel, events[1].Channel)
	require.GreaterOrEqual(t, events[1].TimeMs, events[0].TimeMs)
}

func TestStateRedisExpiration(t *testing.T) {
	opts := redisOptions(t)
	opts.TTL = 80 * time.Millisecond
	opts.VacatedDelay = 40 * time.Millisecond
	events := make(chan string, 8)
	opts.Notify = func(_ context.Context, batch []*proxyproto.ChannelEvent) error {
		for _, e := range batch {
			events <- e.Type
		}
		return nil
	}
	producer, worker := testManager(t, opts), testManager(t, opts)
	require.NoError(t, producer.AddPresence("state:lost", "a", &centrifuge.ClientInfo{}))
	require.NoError(t, producer.Close(t.Context()))
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- worker.Run(ctx) }()
	defer func() { cancel(); require.NoError(t, <-done) }()
	for _, want := range []string{"occupied", "vacated"} {
		select {
		case got := <-events:
			require.Equal(t, want, got)
		case <-time.After(5 * time.Second):
			t.Fatalf("missing %s event after node exit", want)
		}
	}
	entries, err := worker.Presence("state:lost")
	require.NoError(t, err)
	require.Empty(t, entries)
}

func TestStateRedisLeaseRetry(t *testing.T) {
	opts := redisOptions(t)
	var calls atomic.Int32
	entered, release := make(chan struct{}), make(chan struct{})
	opts.Notify = func(_ context.Context, batch []*proxyproto.ChannelEvent) error {
		if calls.Add(1) == 1 {
			close(entered)
			<-release
			return errors.New("fixture unavailable")
		}
		return nil
	}
	a, b := testManager(t, opts), testManager(t, opts)
	require.NoError(t, a.AddPresence("state:retry", "a", &centrifuge.ClientInfo{}))
	done := make(chan error, 1)
	go func() { _, err := a.process(t.Context(), a.parts[0]); done <- err }()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("delivery did not start")
	}
	n, err := b.process(t.Context(), b.parts[0])
	close(release)
	require.NoError(t, err)
	require.Zero(t, n)
	require.Error(t, <-done)
	require.Eventually(t, func() bool { n, err := b.process(t.Context(), b.parts[0]); return err == nil && n == 1 }, 3*time.Second, 20*time.Millisecond)
	n, err = b.process(t.Context(), b.parts[0])
	require.NoError(t, err)
	require.Zero(t, n)
	require.EqualValues(t, 2, calls.Load())
}

func TestStateRedisQueueBound(t *testing.T) {
	opts := redisOptions(t)
	m := testManager(t, opts)
	p := m.parts[0]
	key := p.key + "events"
	seed := rueidis.NewLuaScriptNoSha("for i=1,tonumber(ARGV[1]) do redis.call('XADD', KEYS[1], '*', 'channel', i, 'type', 'occupied', 'ms', i) end return 1")
	require.NoError(t, p.exec(t.Context(), seed, []string{key}, []string{strconv.Itoa(queueLimit)}).Error())
	require.NoError(t, m.AddPresence("state:extra", "id", &centrifuge.ClientInfo{}))
	length, err := p.shard.RunOp(func(c rueidis.Client) rueidis.RedisResult { return c.Do(t.Context(), c.B().Xlen().Key(key).Build()) }).AsInt64()
	require.NoError(t, err)
	require.EqualValues(t, queueLimit, length)
	oldest, err := p.shard.RunOp(func(c rueidis.Client) rueidis.RedisResult {
		return c.Do(t.Context(), c.B().Xrange().Key(key).Start("-").End("+").Count(1).Build())
	}).AsXRange()
	require.NoError(t, err)
	require.Len(t, oldest, 1)
	require.Equal(t, "2", oldest[0].FieldValues["channel"])
}

func TestStateRedisLagObservation(t *testing.T) {
	opts := redisOptions(t)
	var lag int64
	var available bool
	opts.ObserveQueueLag = func(partition int, milliseconds int64, ok bool) {
		require.Zero(t, partition)
		lag, available = milliseconds, ok
	}
	m := testManager(t, opts)
	p := m.parts[0]
	// Give the stream entry a known age and an unrelated logical event time.
	seed := rueidis.NewLuaScriptNoSha(`
local clock = redis.call('TIME')
local now = tonumber(clock[1]) * 1000 + math.floor(tonumber(clock[2]) / 1000)
return redis.call('XADD', KEYS[1], string.format('%.0f-0', now - 2500),
    'channel', 'state:test', 'type', 'vacated', 'ms', '1')`)
	require.NoError(t, p.exec(t.Context(), seed, []string{p.key + "events"}, nil).Error())
	count, err := m.process(t.Context(), p)
	require.NoError(t, err)
	require.Equal(t, 1, count)
	require.True(t, available)
	require.GreaterOrEqual(t, lag, int64(2500))
	require.Less(t, lag, time.Hour.Milliseconds())
	count, err = m.process(t.Context(), p)
	require.NoError(t, err)
	require.Zero(t, count)
	require.True(t, available)
	require.Zero(t, lag)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = m.process(ctx, p)
	require.Error(t, err)
	require.False(t, available)
}
