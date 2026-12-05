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
	"unsafe"

	"github.com/centrifugal/protocol"
	"github.com/redis/rueidis"
	"github.com/stretchr/testify/require"
)

type redisBroadcastRequest struct {
	commands int
	bytes    int
	keys     int
	args     int
	command  string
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
	// Execute the write before dropping its reply, as a lost connection can.
	dropReply := slices.Contains(command.Commands(), c.messagePrefix+"lost-reply")
	reply := c.Client.Do(ctx, command)
	if dropReply && reply.Error() == nil {
		return rueidis.NewErrorResult(errRedisBroadcastReply)
	}
	return reply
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
	request := redisBroadcastRequest{commands: len(commands), command: first[0]}
	switch first[0] {
	case "PUBLISH", "SPUBLISH":
		if !strings.HasPrefix(first[1], c.messagePrefix) {
			return // Exclude the node's control messages.
		}
	case "EVAL", "EVALSHA":
		request.keys, _ = strconv.Atoi(first[2]) // Redis receives a builder-generated integer.
		request.args = len(first) - 3 - request.keys
	default:
		return
	}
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
	return newRedisBroadcastRecorderWithConfig(t, config, RedisBrokerConfig{Prefix: getUniquePrefix()})
}

func newRedisBroadcastRecorderWithConfig(t *testing.T, config RedisShardConfig, brokerConfig RedisBrokerConfig) (*Node, *redisBroadcastRecorder) {
	t.Helper()
	node, err := New(Config{
		GetPublicationGrouping: func(string) (bool, time.Duration) { return false, time.Hour },
	})
	require.NoError(t, err)
	shard, err := NewRedisShard(node, config)
	require.NoError(t, err)
	t.Cleanup(shard.Close)
	recorder := &redisBroadcastRecorder{Client: shard.client, messagePrefix: brokerConfig.Prefix + redisClientChannelPrefix}
	shard.client = recorder
	brokerConfig.Shards = []*RedisShard{shard}
	broker, err := NewRedisBroker(node, brokerConfig)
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

	t.Run("history_group_limit", func(t *testing.T) {
		const groupSize = 128
		const mainChannel = "history-group-limit"
		const markerChannel = "history-group-limit-marker"
		history := PublishOptions{HistorySize: 2, HistoryTTL: time.Minute}
		// Warm the legacy script so the last destination can use EVALSHA.
		_, err := node.getBroker("warm-history-script").Publish("warm-history-script", []byte("warm"), history)
		require.NoError(t, err)
		recorder.take()
		payloads := [3][]byte{[]byte("first group"), []byte("second group"), []byte("singleton")}
		items := make([]BrokerPublication, 2*groupSize+1)
		for i := range items {
			items[i] = BrokerPublication{
				Channel: mainChannel, Data: payloads[i/groupSize], Options: history,
			}
		}
		// Keep both sides of the boundary in the marker channel's short history.
		items[groupSize-1].Channel = markerChannel
		items[groupSize].Channel = markerChannel
		results := node.PublishBroadcast(items)
		requireRedisBroadcastResults(t, results, len(items))
		requests := requireRedisBroadcastRequests(t, recorder, []int{1, 1, 1})
		for i, keys := range []int{3 * groupSize, 3 * groupSize, 3} {
			require.Equal(t, keys, requests[i].keys, "keys in history request %d", i)
			require.LessOrEqual(t, requests[i].bytes, budget, "bytes in history request %d", i)
		}
		require.Equal(t, "EVALSHA", requests[2].command)
		offsets := make(map[string]uint64, 2)
		for i, result := range results {
			channel := items[i].Channel
			offsets[channel]++
			require.Equal(t, offsets[channel], result.Result.Offset, "history publication %d on %s", i, channel)
		}
		stored, err := node.History(mainChannel, WithLimit(-1))
		require.NoError(t, err)
		require.Equal(t, results[len(results)-1].Result.StreamPosition, stored.StreamPosition)
		require.Len(t, stored.Publications, 2)
		require.EqualValues(t, 254, stored.Publications[0].Offset)
		require.EqualValues(t, 255, stored.Publications[1].Offset)
		require.Equal(t, payloads[1], stored.Publications[0].Data)
		require.Equal(t, payloads[2], stored.Publications[1].Data)

		firstMarker, secondMarker := results[groupSize-1].Result, results[groupSize].Result
		require.NotEmpty(t, firstMarker.Epoch)
		require.Equal(t, firstMarker.Epoch, secondMarker.Epoch)
		markers, err := node.History(markerChannel, WithLimit(-1))
		require.NoError(t, err)
		require.Equal(t, secondMarker.StreamPosition, markers.StreamPosition)
		require.Len(t, markers.Publications, 2)
		for i, marker := range markers.Publications {
			require.EqualValues(t, i+1, marker.Offset, "marker publication %d", i)
			require.Equal(t, payloads[i], marker.Data, "marker publication %d", i)
		}
		recorder.take() // Exclude the history reads from the next test's publish requests.
	})

	t.Run("history_publish_many", func(t *testing.T) {
		items := make([]BrokerPublication, 130)
		for i := range items {
			items[i] = BrokerPublication{
				Channel: "history-publish-many", Data: []byte("history"),
				Options: PublishOptions{HistorySize: 2, HistoryTTL: time.Minute},
			}
		}
		results := node.PublishMany(items)
		requireRedisBroadcastResults(t, results, len(items))
		requireRedisBroadcastRequests(t, recorder, []int{64, 64, 2})
		for i, result := range results {
			require.EqualValues(t, i+1, result.Result.Offset, "history publication %d", i)
		}
	})

	t.Run("history_byte_limit", func(t *testing.T) {
		history := PublishOptions{HistorySize: 4, HistoryTTL: time.Minute}
		large := BrokerPublication{Channel: "large-stream", Data: bytes.Repeat([]byte("l"), budget/2-36), Options: history}
		oversized := BrokerPublication{Channel: "oversized-stream", Data: bytes.Repeat([]byte("x"), budget+1), Options: history}
		small := BrokerPublication{Channel: "small-stream", Data: []byte("small"), Options: history}
		items := []BrokerPublication{large, large, oversized, small, small}
		results := node.PublishBroadcast(items)
		requireRedisBroadcastResults(t, results, len(items))
		requests := requireRedisBroadcastRequests(t, recorder, []int{1, 1, 1, 1})
		require.Equal(t, 3, requests[0].keys)
		require.Equal(t, 3, requests[1].keys)
		require.Equal(t, 3, requests[2].keys)
		require.Equal(t, 6, requests[3].keys)
		require.Greater(t, requests[0].bytes+requests[1].bytes, budget)
		require.Greater(t, requests[2].bytes, budget)
		require.LessOrEqual(t, requests[3].bytes, budget)
		for i, offset := range []uint64{1, 2, 1, 1, 2} {
			require.Equal(t, offset, results[i].Result.Offset, "history publication %d", i)
		}
	})

	t.Run("history_results", func(t *testing.T) {
		testRedisStreamBroadcastResults(t, node, recorder)
		recorder.take() // Exclude the history reads from the next test's publish requests.
	})
	t.Run("history_results_resp2", func(t *testing.T) {
		resp2 := config
		resp2.ForceRESP2 = true
		node, recorder := newRedisBroadcastRecorder(t, resp2)
		testRedisStreamBroadcastResults(t, node, recorder)
	})
	t.Run("history_wire_layout", func(t *testing.T) {
		testRedisHistoryBroadcastWireLayout(t, node, recorder)
	})
	t.Run("encoder", testRedisBroadcastEncoder)
	t.Run("history_suppression", func(t *testing.T) {
		testRedisStreamBroadcastSuppression(t, node, recorder)
		recorder.take()
	})
	t.Run("history_lost_reply", func(t *testing.T) {
		testRedisStreamBroadcastLostReply(t, node, recorder)
		recorder.take()
	})
}

func testRedisHistoryBroadcastWireLayout(t *testing.T, node *Node, recorder *redisBroadcastRecorder) {
	t.Helper()
	tests := []struct {
		name        string
		historySize int
		wireArgs    int
	}{
		{name: "packed", historySize: 2, wireArgs: 15},
		{name: "mixed", historySize: 1, wireArgs: 33},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repeated := "history-layout-repeat-" + tt.name
			other := "history-layout-other-" + tt.name
			history := PublishOptions{HistorySize: 2, HistoryTTL: time.Minute}
			last := history
			last.HistorySize = tt.historySize
			data := []byte{0, '\n', 0xff}
			items := []BrokerPublication{
				{Channel: repeated, Data: data, Options: history},
				{Channel: other, Data: data, Options: history},
				{Channel: repeated, Data: data, Options: last},
			}
			broker := node.getBroker(repeated).(*RedisBroker)
			shard := broker.getShard(repeated).shard
			var keys, args []string
			var encoder redisBroadcastEncoder
			const millis int64 = 1700000000000
			for _, item := range items {
				prepared, err := broker.prepareRedisPublication(shard, item.Channel, item.Data, item.Options, nil)
				require.NoError(t, err)
				// Pin the encoded timestamp so ordinary elapsed time cannot select the mixed layout.
				prepared.args[0], err = encoder.marshal(item.Data, item.Options, millis)
				require.NoError(t, err)
				keys = append(keys, prepared.keys...)
				args = append(args, prepared.args...)
			}
			sink := redisBroadcastSubscriber(t, node, repeated, other)
			results := make([]BrokerPublicationResult, len(items))
			sendRedisHistoryBroadcast(recorder, keys, args, results)
			requireRedisBroadcastResults(t, results, len(items))
			request := requireRedisBroadcastRequests(t, recorder, []int{1})[0]
			require.Equal(t, "EVAL", request.command)
			require.Equal(t, 9, request.keys)
			require.Equal(t, tt.wireArgs, request.args)
			require.EqualValues(t, 1, results[0].Result.Offset)
			require.EqualValues(t, 1, results[1].Result.Offset)
			require.EqualValues(t, 2, results[2].Result.Offset)
			require.NotEmpty(t, results[0].Result.Epoch)
			require.NotEmpty(t, results[1].Result.Epoch)
			require.Equal(t, results[0].Result.Epoch, results[2].Result.Epoch)
			require.NotEqual(t, results[0].Result.Epoch, results[1].Result.Epoch)
			requireRedisBroadcastDelivery(t, sink, items, results, []int{0, 1, 2})

			stored, err := node.History(repeated, WithLimit(-1))
			require.NoError(t, err)
			require.Equal(t, results[2].Result.StreamPosition, stored.StreamPosition)
			require.Len(t, stored.Publications, tt.historySize)
			for _, publication := range stored.Publications {
				require.Equal(t, data, publication.Data)
				require.Equal(t, millis, publication.Time)
			}
			recorder.take()
		})
	}
}

func testRedisBroadcastEncoder(t *testing.T) {
	var encoder redisBroadcastEncoder
	const millis int64 = 1700000000000
	payload := []byte("channel-one,channel-two")
	data := payload[:11]
	base, err := encoder.marshal(data, PublishOptions{}, millis)
	require.NoError(t, err)
	same, err := encoder.marshal(data, PublishOptions{}, millis)
	require.NoError(t, err)
	require.Same(t, unsafe.StringData(base), unsafe.StringData(same), "broadcast must reuse the encoded bytes")

	tests := []struct {
		name  string
		data  []byte
		opts  PublishOptions
		time  int64
		delta bool
	}{
		{name: "timestamp", data: data, time: millis + 1},
		{name: "metadata", data: data, time: millis, opts: PublishOptions{
			Tags: map[string]string{"source": "one"}, ClientInfo: &ClientInfo{UserID: "author"}, Version: 2,
		}},
		{name: "plain delta", data: data, time: millis, opts: PublishOptions{UseDelta: true}, delta: true},
		{name: "history delta", data: data, time: millis, opts: PublishOptions{UseDelta: true, HistorySize: 1, HistoryTTL: time.Minute}},
		{name: "shorter view", data: data[:7], time: millis},
		{name: "different view", data: payload[12:], time: millis},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cached := encoder
			message, err := cached.marshal(tt.data, tt.opts, tt.time)
			require.NoError(t, err)
			var publication protocol.Publication
			require.NoError(t, publication.UnmarshalCF([]byte(message)))
			require.Equal(t, protocol.Raw(tt.data), publication.Data)
			require.Equal(t, tt.time, publication.Time)
			require.Equal(t, tt.delta, publication.Delta)
			require.Equal(t, tt.opts.Tags, publication.Tags)
			require.Equal(t, tt.opts.Version, publication.Version)
			if tt.opts.ClientInfo != nil {
				require.NotNil(t, publication.Info)
				require.Equal(t, tt.opts.ClientInfo.UserID, publication.Info.User)
			}
		})
	}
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

	for i := range items {
		items[i].Options = PublishOptions{HistorySize: 4, HistoryTTL: time.Minute}
	}
	results := node.PublishBroadcast(items)
	requireRedisBroadcastResults(t, results, len(items))
	requireRedisBroadcastRequests(t, recorder, []int{64, 64, 2})
	for i, result := range results {
		require.EqualValues(t, i+1, result.Result.Offset, "history publication %d", i)
	}
}

func testRedisListBroadcastFallback(t *testing.T, config RedisShardConfig) {
	t.Helper()
	node, recorder := newRedisBroadcastRecorderWithConfig(t, config, RedisBrokerConfig{
		Prefix:   getUniquePrefix(),
		UseLists: true,
	})
	item := BrokerPublication{Channel: "legacy-list", Data: []byte("list"), Options: PublishOptions{
		HistorySize: 4, HistoryTTL: time.Minute,
	}}
	// Warm the legacy list script so each subsequent execution is recorded once.
	seed, err := node.getBroker(item.Channel).Publish(item.Channel, item.Data, item.Options)
	require.NoError(t, err)
	recorder.take()

	results := node.PublishBroadcast([]BrokerPublication{item, item})
	requireRedisBroadcastResults(t, results, 2)
	requests := requireRedisBroadcastRequests(t, recorder, []int{1, 1})
	for i, request := range requests {
		require.Equal(t, 3, request.keys)
		require.Equal(t, StreamPosition{Offset: uint64(i + 2), Epoch: seed.Epoch}, results[i].Result.StreamPosition)
	}
}

func testRedisStreamBroadcastResults(t *testing.T, node *Node, recorder *redisBroadcastRecorder) {
	t.Helper()
	const first = "first-stream"
	const broken = "broken-stream"
	const last = "last-stream"
	history := PublishOptions{HistorySize: 8, HistoryTTL: time.Minute}
	broker := node.getBroker(first).(*RedisBroker)
	seedOptions := history
	seedOptions.IdempotencyKey = "before-broadcast"
	seedOptions.Version = 2
	seed, err := broker.Publish(first, []byte("before broadcast"), seedOptions)
	require.NoError(t, err)
	brokenSeed, err := broker.Publish(broken, []byte("before corruption"), history)
	require.NoError(t, err)
	shard := broker.getShard(broken).shard
	streamKey := string(broker.historyStreamKey(shard, broken))
	require.NoError(t, recorder.Do(t.Context(), recorder.B().Set().Key(streamKey).Value("wrong type").Build()).Error())
	recorder.take()

	stale := history
	stale.Version = 1
	sink := redisBroadcastSubscriber(t, node, first, broken, last)
	items := []BrokerPublication{
		{Channel: first, Data: []byte("first after seed"), Options: history},
		{Channel: first, Data: []byte("cached"), Options: seedOptions},
		{Channel: broken, Data: []byte("fails after incrementing history position"), Options: history},
		{Channel: first, Data: []byte("stale version"), Options: stale},
		{Channel: last, Data: []byte("other channel"), Options: history},
		{Channel: first, Data: []byte("second after seed"), Options: history},
	}
	results := node.PublishBroadcast(items)
	require.Len(t, results, len(items))
	want := []struct {
		offset     uint64
		epoch      string
		reason     SuppressReason
		redisError string
	}{
		{offset: 2, epoch: seed.Epoch},
		{offset: 1, epoch: seed.Epoch, reason: SuppressReasonIdempotency},
		{redisError: "WRONGTYPE"},
		{offset: 2, epoch: seed.Epoch, reason: SuppressReasonVersion},
		{offset: 1},
		{offset: 3, epoch: seed.Epoch},
	}
	for i, expected := range want {
		outcome := results[i]
		if expected.redisError != "" {
			require.ErrorContains(t, outcome.Err, expected.redisError, "publication %d", i)
			require.Equal(t, PublishResult{}, outcome.Result, "publication %d", i)
			continue
		}
		require.NoError(t, outcome.Err, "publication %d", i)
		require.Equal(t, expected.offset, outcome.Result.Offset, "publication %d", i)
		if expected.epoch != "" {
			require.Equal(t, expected.epoch, outcome.Result.Epoch, "publication %d", i)
		} else {
			require.NotEmpty(t, outcome.Result.Epoch, "publication %d", i)
		}
		require.Equal(t, expected.reason != "", outcome.Result.Suppressed, "publication %d", i)
		require.Equal(t, expected.reason, outcome.Result.SuppressReason, "publication %d", i)
	}
	requireRedisBroadcastRequests(t, recorder, []int{1})
	requireRedisBroadcastDelivery(t, sink, items, results, []int{0, 4, 5})

	// The malformed stream fails XADD after advancing its position. A replay
	// of either the failed item or the whole group would advance it again.
	stored, err := node.History(broken, WithLimit(0))
	require.NoError(t, err)
	require.Equal(t, StreamPosition{Offset: 2, Epoch: brokenSeed.Epoch}, stored.StreamPosition)
	stored, err = node.History(first, WithLimit(-1), WithSince(&seed.StreamPosition))
	require.NoError(t, err)
	require.Equal(t, results[5].Result.StreamPosition, stored.StreamPosition)
	require.Len(t, stored.Publications, 2)
	require.Equal(t, items[0].Data, stored.Publications[0].Data)
	require.Equal(t, items[5].Data, stored.Publications[1].Data)
	stored, err = node.History(last, WithLimit(-1))
	require.NoError(t, err)
	require.Equal(t, results[4].Result.StreamPosition, stored.StreamPosition)
	require.Len(t, stored.Publications, 1)
	require.Equal(t, items[4].Data, stored.Publications[0].Data)
}

func testRedisStreamBroadcastLostReply(t *testing.T, node *Node, recorder *redisBroadcastRecorder) {
	t.Helper()
	history := PublishOptions{HistorySize: 8, HistoryTTL: time.Minute}
	items := []BrokerPublication{
		{Channel: "lost-reply", Data: []byte("already written"), Options: history},
		{Channel: "other-lost-reply", Data: []byte("also written"), Options: history},
	}
	results := node.PublishBroadcast(items)
	require.Len(t, results, len(items))
	for i, result := range results {
		require.ErrorIs(t, result.Err, errRedisBroadcastReply, "publication %d", i)
	}
	requireRedisBroadcastRequests(t, recorder, []int{1})
	for _, item := range items {
		stored, err := node.History(item.Channel, WithLimit(-1))
		require.NoError(t, err)
		require.EqualValues(t, 1, stored.Offset, "history position on %s", item.Channel)
		require.Len(t, stored.Publications, 1, "history length on %s", item.Channel)
		require.Equal(t, item.Data, stored.Publications[0].Data, "history on %s", item.Channel)
	}
}

func testRedisStreamBroadcastRestrictedKeys(t *testing.T, config RedisShardConfig) {
	t.Helper()
	const first = "acl-allowed-first"
	const forbidden = "acl-denied"
	const last = "acl-allowed-last"
	const password = "local-test-password"
	prefix := getUniquePrefix()
	admin, err := rueidis.NewClient(rueidis.ClientOption{InitAddress: []string{config.Address}, DisableCache: true})
	require.NoError(t, err)
	t.Cleanup(admin.Close)
	require.NoError(t, admin.Do(t.Context(), admin.B().AclSetuser().Username(prefix).
		Rule("on", ">"+password, "+@all", "~"+prefix+".*.acl-allowed-*", "~"+prefix+".__.check.stream", "&"+prefix+".*").Build()).Error())
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 5*time.Second)
		defer cancel()
		if err := admin.Do(ctx, admin.B().AclDeluser().Username(prefix).Build()).Error(); err != nil {
			t.Errorf("remove Redis test user %q: %v", prefix, err)
		}
	})
	config.User, config.Password, config.AuthCredentialsFn = prefix, password, nil
	node, recorder := newRedisBroadcastRecorderWithConfig(t, config, RedisBrokerConfig{Prefix: prefix})
	history := PublishOptions{HistorySize: 8, HistoryTTL: time.Minute}
	items := []BrokerPublication{
		{Channel: first, Data: []byte("first allowed"), Options: history},
		{Channel: forbidden, Data: []byte("denied"), Options: history},
		{Channel: last, Data: []byte("second allowed"), Options: history},
	}
	results := node.PublishBroadcast(items)
	require.Len(t, results, len(items))
	require.NoError(t, results[0].Err)
	require.ErrorContains(t, results[1].Err, "permissions")
	require.NoError(t, results[2].Err)
	requests := requireRedisBroadcastRequests(t, recorder, []int{1, 1, 1, 1})
	for i, keys := range []int{9, 3, 3, 3} {
		require.Equal(t, keys, requests[i].keys, "keys in ACL request %d", i)
	}
	for _, index := range []int{0, 2} {
		item := items[index]
		stored, err := node.History(item.Channel, WithLimit(-1))
		require.NoError(t, err)
		require.EqualValues(t, 1, stored.Offset, "history position on %s", item.Channel)
		require.Len(t, stored.Publications, 1, "history length on %s", item.Channel)
		require.Equal(t, item.Data, stored.Publications[0].Data, "history on %s", item.Channel)
	}
}

func testRedisStreamBroadcastSuppression(t *testing.T, node *Node, recorder *redisBroadcastRecorder) {
	t.Helper()
	const channel = "stream-suppression"
	sink := redisBroadcastSubscriber(t, node, channel)
	versioned := PublishOptions{HistorySize: 8, HistoryTTL: time.Minute, UseDelta: true, Version: 2, VersionEpoch: "old"}
	idempotent := versioned
	idempotent.IdempotencyKey = "request"
	nextEpoch := versioned
	nextEpoch.VersionEpoch = "new"
	items := []BrokerPublication{
		{Channel: channel, Data: []byte("versioned"), Options: idempotent},
		{Channel: channel, Data: []byte("idempotent duplicate"), Options: idempotent},
		{Channel: channel, Data: []byte("versioned duplicate"), Options: versioned},
		{Channel: channel, Data: []byte("new version epoch"), Options: nextEpoch},
	}
	results := node.PublishBroadcast(items)
	requireRedisBroadcastResults(t, results, len(items))
	require.EqualValues(t, 1, results[0].Result.Offset)
	require.EqualValues(t, 2, results[3].Result.Offset)
	for i, reason := range []SuppressReason{SuppressReasonIdempotency, SuppressReasonVersion} {
		result := results[i+1].Result
		require.True(t, result.Suppressed)
		require.Equal(t, reason, result.SuppressReason)
		require.Equal(t, results[0].Result.StreamPosition, result.StreamPosition)
	}
	requireRedisBroadcastRequests(t, recorder, []int{1})
	requireRedisBroadcastDelivery(t, sink, items, results, []int{0, 3})
	stored, err := node.History(channel, WithLimit(-1))
	require.NoError(t, err)
	require.Equal(t, results[3].Result.StreamPosition, stored.StreamPosition)
	require.Len(t, stored.Publications, 2)
	require.Equal(t, items[0].Data, stored.Publications[0].Data)
	require.Equal(t, items[3].Data, stored.Publications[1].Data)
}

func redisBroadcastSubscriber(t *testing.T, node *Node, channels ...string) <-chan []byte {
	t.Helper()
	sink := make(chan []byte, 32)
	transport := newTestTransport(func() {})
	transport.setProtocolVersion(ProtocolVersion2)
	transport.setProtocolType(ProtocolTypeProtobuf)
	transport.sink = sink
	client := newTestClientCustomTransport(t, t.Context(), node, transport, "broadcast")
	connectClientV2(t, client)
	for _, channel := range channels {
		require.NoError(t, client.Subscribe(channel))
	}
	return sink
}

func requireRedisBroadcastDelivery(t *testing.T, sink <-chan []byte, items []BrokerPublication, results []BrokerPublicationResult, indexes []int) {
	t.Helper()
	pending := make(map[string][]int)
	for _, index := range indexes {
		channel := items[index].Channel
		pending[channel] = append(pending[channel], index)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for remaining := len(indexes); remaining > 0; {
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
}

func testRedisBroadcastDelivery(t *testing.T, node *Node, includeLargePayload bool) {
	t.Helper()
	const stream = "broadcast-stream"
	const plain = "broadcast-plain"
	sink := redisBroadcastSubscriber(t, node, stream, plain)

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
	requireRedisBroadcastDelivery(t, sink, items, results, []int{0, 1, 2, 3, 4})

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
