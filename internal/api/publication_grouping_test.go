// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package api

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/centrifugal/centrifuge"
	"github.com/stretchr/testify/require"
	. "github.com/xantos008/centrifunahuy-na-go/internal/apiproto"
	"github.com/xantos008/centrifunahuy-na-go/internal/config"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
	"google.golang.org/protobuf/proto"
)

func TestGroupedPublishBarriers(t *testing.T) {
	for _, parallel := range []bool{false, true} {
		t.Run(fmt.Sprint("parallel=", parallel), func(t *testing.T) {
			n, err := centrifuge.New(centrifuge.Config{GetPublicationGrouping: func(ch string) (bool, time.Duration) { return ch == "solo", time.Hour }})
			require.NoError(t, err)
			require.NoError(t, n.Run())
			t.Cleanup(func() { _ = n.Shutdown(context.Background()) })
			cfg := config.DefaultConfig()
			cfg.Channel.WithoutNamespace.HistorySize = 10
			cfg.Channel.WithoutNamespace.HistoryTTL = configtypes.Duration(time.Minute)
			container, err := config.NewContainer(cfg)
			require.NoError(t, err)
			executor := NewExecutor(n, container, &testSurveyCaller{}, ExecutorConfig{Protocol: "test"})
			pub := func(ch, data string) *Command {
				return &Command{Publish: &PublishRequest{Channel: ch, Data: []byte(data)}}
			}
			commands := []*Command{pub("hot", "one"), pub("solo", "first"), pub("hot", "two"), pub("unknown:room", "invalid"),
				{History: &HistoryRequest{Channel: "hot", Limit: -1}}, pub("hot", "three")}
			reply := executor.Batch(t.Context(), &BatchRequest{Parallel: parallel, Commands: commands}).Replies
			require.Len(t, reply, len(commands))
			for _, i := range []int{0, 1, 2, 4, 5} {
				require.Nil(t, reply[i].Error)
			}
			require.Equal(t, ErrorUnknownChannel, reply[3].Error)
			require.EqualValues(t, 1, reply[0].Publish.Offset)
			require.EqualValues(t, 2, reply[2].Publish.Offset)
			require.EqualValues(t, 3, reply[5].Publish.Offset)
			history := reply[4].History
			if parallel {
				require.GreaterOrEqual(t, len(history.Publications), 2)
			} else {
				require.Len(t, history.Publications, 2)
			}
			require.Equal(t, []byte("one"), []byte(history.Publications[0].Data))
			require.Equal(t, []byte("two"), []byte(history.Publications[1].Data))
			broadcast := executor.Broadcast(t.Context(), &BroadcastRequest{Channels: []string{"solo", "hot", "missing:room", "hot"}, Data: []byte("four")})
			require.Nil(t, broadcast.Error)
			responses := broadcast.Result.Responses
			require.Equal(t, ErrorUnknownChannel, responses[2].Error)
			for i, offset := range map[int]uint64{0: 2, 1: 4, 3: 5} {
				require.Nil(t, responses[i].Error)
				require.Equal(t, offset, responses[i].Result.Offset)
			}
		})
	}
}

type broadcastTestBroker struct {
	*centrifuge.MemoryBroker
}

func (b *broadcastTestBroker) Publish(ch string, data []byte, opts centrifuge.PublishOptions) (centrifuge.PublishResult, error) {
	if ch == "broken" {
		return centrifuge.PublishResult{}, centrifuge.ErrorNotAvailable
	}
	return b.MemoryBroker.Publish(ch, data, opts)
}

func TestBroadcastResponseOwnership(t *testing.T) {
	node, err := centrifuge.New(centrifuge.Config{})
	require.NoError(t, err)
	broker, err := centrifuge.NewMemoryBroker(node, centrifuge.MemoryBrokerConfig{})
	require.NoError(t, err)
	node.SetBroker(&broadcastTestBroker{MemoryBroker: broker})
	require.NoError(t, node.Run())
	t.Cleanup(func() { _ = node.Shutdown(context.WithoutCancel(t.Context())) })

	cfg := config.DefaultConfig()
	cfg.Channel.WithoutNamespace.HistorySize = 10
	cfg.Channel.WithoutNamespace.HistoryTTL = configtypes.Duration(time.Minute)
	container, err := config.NewContainer(cfg)
	require.NoError(t, err)
	executor := NewExecutor(node, container, &testSurveyCaller{}, ExecutorConfig{Protocol: "test"})
	request := &BroadcastRequest{
		Channels: []string{"hot", "missing:first", "hot", "broken", "hot"},
		Data:     []byte("{}"),
	}
	response := executor.Broadcast(t.Context(), request)
	require.Nil(t, response.Error)
	entries := response.GetResult().GetResponses()
	require.Len(t, entries, len(request.Channels))
	require.Equal(t, ErrorUnknownChannel, entries[1].Error)
	require.Equal(t, ErrorNotAvailable, entries[3].Error)
	require.Nil(t, entries[1].Result)
	require.Nil(t, entries[3].Result)

	seenResponses := make(map[*PublishResponse]bool)
	for i, entry := range entries {
		require.False(t, seenResponses[entry], "duplicate response at index %d", i)
		seenResponses[entry] = true
	}
	seenResults := make(map[*PublishResult]bool)
	for i, index := range []int{0, 2, 4} {
		entry := entries[index]
		require.Nil(t, entry.Error)
		require.NotNil(t, entry.Result)
		require.False(t, seenResults[entry.Result], "duplicate result at index %d", index)
		seenResults[entry.Result] = true
		require.EqualValues(t, i+1, entry.Result.Offset)
		require.NotEmpty(t, entry.Result.Epoch)
		require.Equal(t, entries[0].Result.Epoch, entry.Result.Epoch)
	}

	encoded, err := proto.Marshal(response)
	require.NoError(t, err)
	var decoded BroadcastResponse
	require.NoError(t, proto.Unmarshal(encoded, &decoded))
	require.True(t, proto.Equal(response, &decoded), "protobuf round-trip changed the response")

	next := executor.Broadcast(t.Context(), request)
	require.Nil(t, next.Error)
	require.EqualValues(t, 4, next.GetResult().GetResponses()[0].GetResult().GetOffset())
	require.True(t, proto.Equal(response, &decoded), "a later broadcast modified the first response")
}

func TestParallelBatchPublishWhileRPCWaits(t *testing.T) {
	n := nodeWithMemoryEngine()
	t.Cleanup(func() { _ = n.Shutdown(context.Background()) })
	sent := make(chan struct{})
	n.OnLocalPublication(func(centrifuge.LocalPublicationEvent) { close(sent) })
	container, err := config.NewContainer(config.DefaultConfig())
	require.NoError(t, err)
	e := NewExecutor(n, container, &testSurveyCaller{}, ExecutorConfig{Protocol: "test"})
	e.SetRPCExtension("wait_publish", func(ctx context.Context, _ Raw) (Raw, error) {
		select {
		case <-sent:
			return Raw("true"), nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	r := e.Batch(ctx, &BatchRequest{Parallel: true, Commands: []*Command{{Rpc: &RPCRequest{Method: "wait_publish"}}, {Publish: &PublishRequest{Channel: "test", Data: Raw("1")}}}})
	require.Nil(t, r.Replies[0].Error)
	require.Nil(t, r.Replies[1].Error)
}

// An extension can wrap the built-in broker and override its publication path.
type customPublicationBroker struct {
	*centrifuge.MemoryBroker
	seen atomic.Int64
}

func (b *customPublicationBroker) Publish(ch string, data []byte, opts centrifuge.PublishOptions) (centrifuge.PublishResult, error) {
	b.seen.Add(1)
	return b.MemoryBroker.Publish(ch, data, opts)
}

func TestPublicationGroupingCustomBroker(t *testing.T) {
	n, err := centrifuge.New(centrifuge.Config{GetPublicationGrouping: func(string) (bool, time.Duration) { return false, time.Hour }})
	require.NoError(t, err)
	memory, err := centrifuge.NewMemoryBroker(n, centrifuge.MemoryBrokerConfig{})
	require.NoError(t, err)
	b := &customPublicationBroker{MemoryBroker: memory}
	n.SetBroker(b)
	require.NoError(t, n.Run())
	t.Cleanup(func() { _ = n.Shutdown(context.Background()) })
	opts := centrifuge.PublishOptions{HistorySize: 10, HistoryTTL: time.Minute}
	single := centrifuge.BrokerPublication{Channel: "hot", Data: []byte("x"), Options: opts}
	result, err := n.PublishPrepared(single)
	require.NoError(t, err)
	require.EqualValues(t, 1, result.Offset)
	other := single
	other.Channel = "other"
	for i, outcome := range n.PublishMany([]centrifuge.BrokerPublication{single, other, single}) {
		require.NoError(t, outcome.Err)
		require.Equal(t, []uint64{2, 1, 3}[i], outcome.Result.Offset)
	}
	require.EqualValues(t, 4, b.seen.Load())
}
