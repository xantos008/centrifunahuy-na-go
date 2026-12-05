//go:build integration

// Copyright (c) 2026 The Cedrazeka Authors. See LICENSE.

package centrifuge

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/centrifugal/protocol"
	"github.com/redis/rueidis"
	"github.com/stretchr/testify/require"
)

type redisBroadcastRequest struct {
	commands int
	bytes    int
}

var errRedisBroadcastReply = errors.New("injected Redis publication reply failure")

// redisBroadcastRecorder forwards commands to the real Redis server and records
// publication requests before rueidis reclaims their argument buffers.
type redisBroadcastRecorder struct {
	rueidis.Client
	messagePrefix string
	mu            sync.Mutex
	requests      []redisBroadcastRequest
}

func (c *redisBroadcastRecorder) Do(ctx context.Context, command rueidis.Completed) rueidis.RedisResult {
	c.record([]rueidis.Completed{command})
	return c.Client.Do(ctx, command)
}

func (c *redisBroadcastRecorder) DoMulti(ctx context.Context, commands ...rueidis.Completed) []rueidis.RedisResult {
	c.record(commands)
	rejectedChannel := c.messagePrefix + "rejected-reply"
	rejected := slices.IndexFunc(commands, func(command rueidis.Completed) bool {
		args := command.Commands()
		return args[0] == "PUBLISH" && args[1] == rejectedChannel
	})
	replies := c.Client.DoMulti(ctx, commands...)
	if rejected >= 0 {
		replies[rejected] = rueidis.NewErrorResult(errRedisBroadcastReply)
	}
	return replies
}

func (c *redisBroadcastRecorder) record(commands []rueidis.Completed) {
	first := commands[0].Commands()
	switch first[0] {
	case "PUBLISH", "SPUBLISH":
		if !strings.HasPrefix(first[1], c.messagePrefix) {
			return // Exclude the node's control messages.
		}
	case "EVAL", "EVALSHA":
	default:
		return
	}
	request := redisBroadcastRequest{commands: len(commands)}
	for _, command := range commands {
		args := command.Commands()
		request.bytes += len(fmt.Sprintf("*%d\r\n", len(args)))
		for _, arg := range args {
			request.bytes += len(arg) + len(fmt.Sprintf("$%d\r\n\r\n", len(arg)))
		}
	}
	c.mu.Lock()
	c.requests = append(c.requests, request)
	c.mu.Unlock()
}

func (c *redisBroadcastRecorder) take() []redisBroadcastRequest {
	c.mu.Lock()
	defer c.mu.Unlock()
	requests := c.requests
	c.requests = nil
	return requests
}

func requireRedisBroadcastRequests(t *testing.T, recorder *redisBroadcastRecorder, want []int) []redisBroadcastRequest {
	t.Helper()
	requests := recorder.take()
	counts := make([]int, len(requests))
	for i, request := range requests {
		counts[i] = request.commands
	}
	require.Equal(t, want, counts, "Redis commands per request")
	return requests
}

func requireRedisBroadcastResults(t *testing.T, results []BrokerPublicationResult, count int) {
	t.Helper()
	require.Len(t, results, count)
	for i, result := range results {
		require.NoError(t, result.Err, "publication %d", i)
	}
}

func newRedisBroadcastRecorder(t *testing.T, config RedisShardConfig) (*Node, *redisBroadcastRecorder) {
	t.Helper()
	node, err := New(Config{
		GetPublicationGrouping: func(string) (bool, time.Duration) { return false, time.Hour },
	})
	require.NoError(t, err)
	shard, err := NewRedisShard(node, config)
	require.NoError(t, err)
	t.Cleanup(shard.Close)
	prefix := getUniquePrefix()
	recorder := &redisBroadcastRecorder{Client: shard.client, messagePrefix: prefix + redisClientChannelPrefix}
	shard.client = recorder
	broker, err := NewRedisBroker(node, RedisBrokerConfig{Prefix: prefix, Shards: []*RedisShard{shard}})
	require.NoError(t, err)
	node.SetBroker(broker)
	t.Cleanup(func() { _ = node.Shutdown(context.WithoutCancel(t.Context())) })
	require.NoError(t, node.Run())
	return node, recorder
}

func testRedisBroadcastRequests(t *testing.T, tt historyRedisTest) {
	t.Helper()
	const budget = 1 << 20
	config := testSingleRedisConf(tt.Port)
	if tt.UseCluster {
		config.Address = ""
		config.ClusterAddresses = []string{net.JoinHostPort("127.0.0.1", strconv.Itoa(tt.Port))}
		testRedisBroadcastFallback(t, config)
		return
	}
	node, recorder := newRedisBroadcastRecorder(t, config)
	plain := make([]BrokerPublication, 130)
	for i := range plain {
		plain[i] = BrokerPublication{Channel: "plain", Data: []byte("plain")}
	}

	t.Run("command_limit", func(t *testing.T) {
		small := make([]BrokerPublication, 2_050)
		data := bytes.Repeat([]byte("s"), 256)
		for i := range small {
			small[i] = BrokerPublication{Channel: fmt.Sprintf("small-%04d", i), Data: data}
		}
		requireRedisBroadcastResults(t, node.PublishBroadcast(small[:1_000]), 1_000)
		requireRedisBroadcastRequests(t, recorder, []int{1_000})
		requireRedisBroadcastResults(t, node.PublishBroadcast(small), len(small))
		requests := requireRedisBroadcastRequests(t, recorder, []int{1_024, 1_024, 2})
		for _, request := range requests {
			require.LessOrEqual(t, request.bytes, budget)
		}
	})

	t.Run("byte_limit", func(t *testing.T) {
		// Two raw payloads are within the byte limit, but the encoded
		// publications, Redis channel names and RESP framing are over it.
		large := BrokerPublication{Channel: strings.Repeat("c", 30), Data: bytes.Repeat([]byte("l"), budget/2-36)}
		oversized := BrokerPublication{Channel: "oversized", Data: bytes.Repeat([]byte("x"), budget+1)}
		items := []BrokerPublication{large, large, oversized, plain[0], plain[1]}
		requireRedisBroadcastResults(t, node.PublishBroadcast(items), len(items))
		requests := requireRedisBroadcastRequests(t, recorder, []int{1, 1, 1, 2})
		require.Greater(t, requests[0].bytes+requests[1].bytes, budget)
		require.Greater(t, requests[2].bytes, budget)
		require.LessOrEqual(t, requests[3].bytes, budget)

		medium := BrokerPublication{Channel: "medium", Data: bytes.Repeat([]byte("m"), 340*1024)}
		items = []BrokerPublication{medium, medium, medium, medium, medium}
		requireRedisBroadcastResults(t, node.PublishBroadcast(items), len(items))
		requests = requireRedisBroadcastRequests(t, recorder, []int{3, 2})
		for _, request := range requests {
			require.LessOrEqual(t, request.bytes, budget)
		}
	})

	t.Run("publish_many", func(t *testing.T) {
		requireRedisBroadcastResults(t, node.PublishMany(plain), len(plain))
		requireRedisBroadcastRequests(t, recorder, []int{64, 64, 2})
	})

	t.Run("reply_order", func(t *testing.T) {
		items := []BrokerPublication{
			{Channel: "oversized", Data: bytes.Repeat([]byte("x"), budget+1)},
			{Channel: "before", Data: []byte("before")},
			{Channel: "rejected-reply", Data: []byte("reject")},
			{Channel: "after", Data: []byte("after")},
		}
		results := node.PublishBroadcast(items)
		require.Len(t, results, len(items))
		require.NoError(t, results[0].Err)
		require.NoError(t, results[1].Err)
		require.ErrorIs(t, results[2].Err, errRedisBroadcastReply)
		require.NoError(t, results[3].Err)
		requireRedisBroadcastRequests(t, recorder, []int{1, 3})
	})

	t.Run("queued_singles", func(t *testing.T) {
		results := make(chan error, 64)
		for range cap(results) {
			go func() {
				_, err := node.PublishPrepared(plain[0])
				results <- err
			}()
		}
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		for range cap(results) {
			select {
			case err := <-results:
				require.NoError(t, err)
			case <-ctx.Done():
				t.Fatal("64 queued singles did not flush")
			}
		}
		requireRedisBroadcastRequests(t, recorder, []int{64})
	})

	t.Run("history", func(t *testing.T) {
		items := make([]BrokerPublication, 130)
		for i := range items {
			items[i] = BrokerPublication{
				Channel: "history", Data: []byte("history"),
				Options: PublishOptions{HistorySize: 130, HistoryTTL: time.Minute},
			}
		}
		results := node.PublishBroadcast(items)
		requireRedisBroadcastResults(t, results, len(items))
		requireRedisBroadcastRequests(t, recorder, []int{64, 64, 2})
		for i, result := range results {
			require.EqualValues(t, i+1, result.Result.Offset, "history publication %d", i)
		}
	})
}

func testRedisBroadcastFallback(t *testing.T, config RedisShardConfig) {
	t.Helper()
	node, recorder := newRedisBroadcastRecorder(t, config)
	items := make([]BrokerPublication, 130)
	for i := range items {
		items[i] = BrokerPublication{Channel: "same-channel", Data: []byte("payload")}
	}
	requireRedisBroadcastResults(t, node.PublishBroadcast(items), len(items))
	requireRedisBroadcastRequests(t, recorder, []int{64, 64, 2})
}

func testRedisBroadcastDelivery(t *testing.T, node *Node, includeLargePayload bool) {
	t.Helper()
	const stream = "broadcast-stream"
	const plain = "broadcast-plain"
	sink := make(chan []byte, 32)
	transport := newTestTransport(func() {})
	transport.setProtocolVersion(ProtocolVersion2)
	transport.setProtocolType(ProtocolTypeProtobuf)
	transport.sink = sink
	client := newTestClientCustomTransport(t, t.Context(), node, transport, "broadcast")
	connectClientV2(t, client)
	require.NoError(t, client.Subscribe(stream))
	require.NoError(t, client.Subscribe(plain))

	history := PublishOptions{HistorySize: 8, HistoryTTL: time.Minute}
	second := []byte("other channel")
	if includeLargePayload {
		second = bytes.Repeat([]byte("x"), 128*1024)
	}
	items := []BrokerPublication{
		{Channel: stream, Data: []byte("first history"), Options: history},
		{Channel: plain, Data: []byte("first plain")},
		{Channel: stream, Data: []byte("between history")},
		{Channel: plain, Data: second},
		{Channel: stream, Data: []byte("second history"), Options: history},
	}
	results := node.PublishBroadcast(items)
	requireRedisBroadcastResults(t, results, len(items))
	require.EqualValues(t, 1, results[0].Result.Offset)
	require.EqualValues(t, 2, results[4].Result.Offset)
	require.NotEmpty(t, results[0].Result.Epoch)
	require.Equal(t, results[0].Result.Epoch, results[4].Result.Epoch)
	for _, i := range []int{1, 2, 3} {
		require.Equal(t, StreamPosition{}, results[i].Result.StreamPosition)
	}

	pending := map[string][]int{stream: {0, 2, 4}, plain: {1, 3}}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for remaining := len(items); remaining > 0; {
		select {
		case frame := <-sink:
			var reply protocol.Reply
			require.NoError(t, reply.UnmarshalCF(frame))
			if reply.Push == nil || reply.Push.Pub == nil {
				continue
			}
			channel := reply.Push.Channel
			require.NotEmpty(t, pending[channel], "unexpected publication on %q", channel)
			index := pending[channel][0]
			pending[channel] = pending[channel][1:]
			require.True(t, bytes.Equal(items[index].Data, reply.Push.Pub.Data), "publication %d on %q differs", index, channel)
			require.Equal(t, results[index].Result.Offset, reply.Push.Pub.Offset)
			remaining--
		case <-ctx.Done():
			t.Fatalf("missing broadcast publications %v", pending)
		}
	}

	stored, err := node.History(stream, WithLimit(-1))
	require.NoError(t, err)
	require.Equal(t, results[4].Result.StreamPosition, stored.StreamPosition)
	require.Len(t, stored.Publications, 2)
	for i, index := range []int{0, 4} {
		require.Equal(t, items[index].Data, stored.Publications[i].Data)
		require.Equal(t, results[index].Result.Offset, stored.Publications[i].Offset)
	}
	stored, err = node.History(plain, WithLimit(-1))
	require.NoError(t, err)
	require.Empty(t, stored.Publications)
}
