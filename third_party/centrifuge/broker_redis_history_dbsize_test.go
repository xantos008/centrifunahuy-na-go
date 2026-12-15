//go:build redis_history_replay

// Copyright (c) 2026 The Cedrazeka Authors. See LICENSE.

package centrifuge

import (
	"encoding/csv"
	"fmt"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/redis/rueidis"
	"github.com/stretchr/testify/require"
)

func seedHistoryReplayDB(t *testing.T, shard *RedisShard, pairs int, message string) {
	t.Helper()
	node, err := New(Config{})
	require.NoError(t, err)
	broker, err := NewRedisBroker(node, RedisBrokerConfig{Shards: []*RedisShard{shard}})
	require.NoError(t, err)
	client := shard.client
	const batchPairs, ttlSeconds = 512, 3600
	commands := make([]rueidis.Completed, 0, 4*batchPairs)
	for first := 0; first < pairs; first += batchPairs {
		for i := first; i < min(first+batchPairs, pairs); i++ {
			channel := fmt.Sprintf("seed-%06d", i)
			stream := string(broker.historyStreamKey(shard, channel))
			meta := string(broker.historyMetaKey(shard, channel))
			commands = append(commands,
				client.B().Xadd().Key(stream).Id("1-0").FieldValue().FieldValue("d", message).Build(),
				client.B().Hset().Key(meta).FieldValue().FieldValue("e", fmt.Sprintf("%08x", i)).FieldValue("s", "1").Build(),
				client.B().Expire().Key(stream).Seconds(ttlSeconds).Build(),
				client.B().Expire().Key(meta).Seconds(ttlSeconds).Build())
		}
		replies := client.DoMulti(t.Context(), commands...)
		require.Len(t, replies, len(commands))
		for i := 0; i < len(replies); i += 4 {
			id, err := replies[i].ToString()
			require.NoError(t, err)
			require.Equal(t, "1-0", id)
			for j, expected := range [3]int64{2, 1, 1} {
				value, err := replies[i+j+1].AsInt64()
				require.NoError(t, err)
				require.Equal(t, expected, value)
			}
		}
		commands = commands[:0]
	}
}

func requireHistoryReplayDBSize(t *testing.T, client rueidis.Client, want int64) int64 {
	t.Helper()
	size, err := client.Do(t.Context(), client.B().Dbsize().Build()).AsInt64()
	require.NoError(t, err)
	require.Equal(t, want, size)
	return size
}

func runHistoryReplayDBSize(t *testing.T, out *csv.Writer, block, position, pairs int) {
	t.Helper()
	shard := startHistoryReplayRedis(t)
	client := shard.client
	group := newHistoryReplayGroup(t, shard)
	replay := group.command(client, "shared", group.shared)
	removeTargets := client.B().Del().Key(group.keys...).Build().Pin()
	requireHistoryReplayDBSize(t, client, 0)
	seedHistoryReplayDB(t, shard, pairs, group.message)

	previousCalls, previousUsec := replayEvalStats(t, client)
	require.Zero(t, previousCalls)
	backgroundKeys := int64(2 * pairs)
	const warmup, targetKeys = 10, int64(2 * replayChannels)
	timed := 500
	if testing.Short() {
		timed = 100
	}
	for sample := 1 - warmup; sample <= timed; sample++ {
		before := requireHistoryReplayDBSize(t, client, backgroundKeys)
		start := time.Now()
		reply := client.Do(t.Context(), replay.cmd)
		elapsed := time.Since(start)
		calls, usec := replayEvalStats(t, client)
		evalUS := usec - previousUsec
		require.Equal(t, previousCalls+1, calls)
		require.Positive(t, evalUS)
		require.LessOrEqual(t, evalUS, elapsed.Microseconds()+1)
		previousCalls, previousUsec = calls, usec
		after := requireHistoryReplayDBSize(t, client, backgroundKeys+targetKeys)
		group.check(t, client, reply)
		removed, err := client.Do(t.Context(), removeTargets).AsInt64()
		require.NoError(t, err)
		require.Equal(t, targetKeys, removed)

		if sample > 0 {
			require.NoError(t, out.Write([]string{
				strconv.Itoa(block), strconv.Itoa(sample), strconv.Itoa(position), strconv.Itoa(pairs),
				replay.format, strconv.Itoa(replay.argvCount), strconv.Itoa(replay.wireBytes),
				strconv.FormatInt(evalUS, 10), strconv.FormatInt(elapsed.Nanoseconds(), 10),
				strconv.FormatInt(before, 10), strconv.FormatInt(after, 10),
			}))
		}
	}
	requireHistoryReplayDBSize(t, client, backgroundKeys)
}

func TestRedisHistoryReplayDBSize(t *testing.T) {
	path := os.Getenv("CEDRAZEKA_REPLAY_DBSIZE_CSV")
	if path == "" {
		t.Skip("set CEDRAZEKA_REPLAY_DBSIZE_CSV for the database-size experiment")
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	require.NoError(t, err, "set CEDRAZEKA_REPLAY_DBSIZE_CSV to a new output file")
	t.Cleanup(func() { require.NoError(t, file.Close()) })
	out := csv.NewWriter(file)
	require.NoError(t, out.Write([]string{
		"block", "sample", "position", "background_pairs", "format", "argv_count", "command_bytes",
		"eval_us", "client_rtt_ns", "dbsize_before", "dbsize_after",
	}))
	const small, medium, large = 0, 50_000, 150_000
	// Each size appears twice in each position and follows each other size equally often.
	orders := [6][3]int{
		{small, medium, large}, {large, medium, small}, {medium, large, small},
		{small, large, medium}, {large, small, medium}, {medium, small, large},
	}
	for block, order := range orders {
		for position, pairs := range order {
			if !t.Run(fmt.Sprintf("block-%02d/position-%d/pairs-%06d", block+1, position+1, pairs), func(t *testing.T) {
				runHistoryReplayDBSize(t, out, block+1, position+1, pairs)
				out.Flush()
				require.NoError(t, out.Error())
			}) {
				t.FailNow()
			}
		}
	}
}
