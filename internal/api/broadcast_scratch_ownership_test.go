// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package api

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/centrifugal/centrifuge"
	"github.com/stretchr/testify/require"
	. "github.com/xantos008/centrifunahuy-na-go/internal/apiproto"
	"github.com/xantos008/centrifunahuy-na-go/internal/config"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
	"google.golang.org/protobuf/proto"
)

func TestBroadcastScratchConcurrentOwnership(t *testing.T) {
	const workers = 4
	const destinations = 1000

	node, err := centrifuge.New(centrifuge.Config{})
	require.NoError(t, err)
	broker, err := centrifuge.NewMemoryBroker(node, centrifuge.MemoryBrokerConfig{})
	require.NoError(t, err)
	node.SetBroker(&broadcastTestBroker{MemoryBroker: broker})
	require.NoError(t, node.Run())
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 5*time.Second)
		defer cancel()
		require.NoError(t, node.Shutdown(ctx))
	})

	cfg := config.DefaultConfig()
	cfg.Channel.WithoutNamespace.HistorySize = 10
	cfg.Channel.WithoutNamespace.HistoryTTL = configtypes.Duration(time.Minute)
	container, err := config.NewContainer(cfg)
	require.NoError(t, err)
	executor := NewExecutor(node, container, &testSurveyCaller{}, ExecutorConfig{Protocol: "test"})

	var requests [workers]*BroadcastRequest
	for worker := range requests {
		channels := make([]string, destinations)
		for i := range channels {
			channels[i] = fmt.Sprintf("worker-%d-channel-%d", worker, i)
		}
		channels[1] = "unknown:channel"
		channels[2] = ""
		channels[3] = "broken"
		channels[destinations-1] = channels[0]
		requests[worker] = &BroadcastRequest{Channels: channels, Data: []byte("{}")}
	}

	launch := func(responses *[workers]*BroadcastResponse) func() {
		var wg sync.WaitGroup
		start := make(chan struct{})
		for worker, req := range requests {
			wg.Go(func() {
				<-start
				responses[worker] = executor.Broadcast(t.Context(), req)
			})
		}
		close(start)
		return wg.Wait
	}

	assertResponses := func(responses [workers]*BroadcastResponse, round uint64) {
		t.Helper()
		seenResponses := make(map[*PublishResponse]bool)
		seenResults := make(map[*PublishResult]bool)
		for worker, response := range responses {
			require.Nil(t, response.GetError(), "worker %d", worker)
			entries := response.GetResult().GetResponses()
			require.Len(t, entries, destinations, "worker %d", worker)
			for i, entry := range entries {
				require.NotNil(t, entry, "worker %d entry %d", worker, i)
				require.False(t, seenResponses[entry], "worker %d entry %d", worker, i)
				seenResponses[entry] = true
				switch i {
				case 1:
					require.Equal(t, ErrorUnknownChannel, entry.GetError())
				case 2:
					require.Equal(t, ErrorBadRequest.Code, entry.GetError().GetCode())
				case 3:
					require.Equal(t, ErrorNotAvailable, entry.GetError())
				default:
					require.Nil(t, entry.GetError(), "worker %d entry %d", worker, i)
					result := entry.GetResult()
					require.NotNil(t, result, "worker %d entry %d", worker, i)
					require.False(t, seenResults[result], "worker %d entry %d", worker, i)
					seenResults[result] = true
					wantOffset := round
					switch i {
					case 0:
						wantOffset = 2*round - 1
					case destinations - 1:
						wantOffset = 2 * round
						require.Equal(t, entries[0].GetResult().GetEpoch(), result.GetEpoch())
					}
					require.Equal(t, wantOffset, result.GetOffset(), "worker %d entry %d", worker, i)
					require.NotEmpty(t, result.GetEpoch(), "worker %d entry %d", worker, i)
					continue
				}
				require.Nil(t, entry.GetResult(), "worker %d entry %d", worker, i)
			}
		}
	}

	var first, second [workers]*BroadcastResponse
	launch(&first)()
	assertResponses(first, 1)
	var snapshots [workers]*BroadcastResponse
	for i, response := range first {
		snapshots[i] = proto.CloneOf(response)
	}

	wait := launch(&second)
	for i, response := range first {
		if !proto.Equal(response, snapshots[i]) {
			t.Errorf("worker %d first response changed during a later broadcast", i)
		}
	}
	wait()
	assertResponses(second, 2)
	for worker, response := range first {
		require.True(t, proto.Equal(response, snapshots[worker]), "worker %d first response changed after later broadcasts", worker)
		for i, entry := range response.GetResult().GetResponses() {
			result := entry.GetResult()
			next := second[worker].GetResult().GetResponses()[i]
			require.NotSame(t, entry, next, "worker %d entry %d", worker, i)
			if result != nil {
				require.NotSame(t, result, next.GetResult(), "worker %d entry %d", worker, i)
				require.Equal(t, result.GetEpoch(), next.GetResult().GetEpoch(), "worker %d entry %d", worker, i)
			}
		}
	}
}
