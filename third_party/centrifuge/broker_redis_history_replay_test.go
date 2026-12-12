//go:build redis_history_replay

// Copyright (c) 2026 The Cedrazeka Authors. See LICENSE.

package centrifuge

import (
	"encoding/csv"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/redis/rueidis"
	"github.com/stretchr/testify/require"
)

const replayChannels = 128

type historyReplayGroup struct {
	keys, expanded, shared []string
	message                string
}

func newHistoryReplayGroup(t *testing.T, shard *RedisShard) historyReplayGroup {
	t.Helper()
	node, err := New(Config{})
	require.NoError(t, err)
	broker, err := NewRedisBroker(node, RedisBrokerConfig{Shards: []*RedisShard{shard}})
	require.NoError(t, err)

	data := []byte(strconv.Quote(strings.Repeat("x", 254)))
	options := PublishOptions{HistorySize: 20, HistoryTTL: time.Minute}
	var encoder redisBroadcastEncoder
	message, err := encoder.marshal(data, options, 1700000000000)
	require.NoError(t, err)
	group := historyReplayGroup{message: message}
	for i := range replayChannels {
		channel := fmt.Sprintf("bench-000001-%04d", i)
		pub, err := broker.prepareRedisPublication(shard, channel, data, options, nil)
		require.NoError(t, err)
		pub.args[0] = message
		pub.args[5] = fmt.Sprintf("replay%c%c", 'A'+i/26, 'A'+i%26)
		group.keys = append(group.keys, pub.keys...)
		group.expanded = append(group.expanded, pub.args...)
	}
	group.shared = redisHistoryWireArgs(group.expanded)
	require.Len(t, group.keys, 384)
	require.Len(t, group.shared, 265)
	require.Len(t, group.expanded, 1408)
	return group
}

func (group historyReplayGroup) check(t *testing.T, client rueidis.Client, reply rueidis.RedisResult) {
	t.Helper()
	positions, err := reply.ToArray()
	require.NoError(t, err)
	require.Len(t, positions, 2*replayChannels)
	reads := make([]rueidis.Completed, 0, 2*replayChannels)
	for i := range replayChannels {
		key := i * historyKeysPerItem
		reads = append(reads,
			client.B().Xrange().Key(group.keys[key]).Start("-").End("+").Build(),
			client.B().Hgetall().Key(group.keys[key+1]).Build())
	}
	stored := client.DoMulti(t.Context(), reads...)
	require.Len(t, stored, len(reads))
	for i := range replayChannels {
		epoch := group.expanded[i*historyArgsPerItem+5]
		pos, err := parseRedisHistoryReply(positions[2*i : 2*i+2])
		if err != nil || pos.Offset != 1 || pos.Epoch != epoch {
			t.Fatalf("channel %d: unexpected reply %+v (%v)", i, pos, err)
		}
		entries, err := stored[2*i].AsXRange()
		if err != nil || len(entries) != 1 || entries[0].ID != "1-0" ||
			len(entries[0].FieldValues) != 1 || entries[0].FieldValues["d"] != group.message {
			t.Fatalf("channel %d: unexpected stream entries %+v (%v)", i, entries, err)
		}
		meta, err := stored[2*i+1].AsStrMap()
		if err != nil || len(meta) != 2 || meta["e"] != epoch || meta["s"] != "1" {
			t.Fatalf("channel %d: unexpected stream metadata %v (%v)", i, meta, err)
		}
	}
}

func replayEvalStats(t *testing.T, client rueidis.Client) (calls, usec int64) {
	t.Helper()
	info, err := client.Do(t.Context(), client.B().Info().Section("commandstats").Build()).ToString()
	require.NoError(t, err)
	for line := range strings.SplitSeq(info, "\r\n") {
		if strings.HasPrefix(line, "cmdstat_eval:") {
			_, err = fmt.Sscanf(line, "cmdstat_eval:calls=%d,usec=%d,", &calls, &usec)
			require.NoError(t, err)
			return calls, usec
		}
	}
	return 0, 0 // A new server has not seen its first EVAL.
}

type replayCommand struct {
	format               string
	cmd                  rueidis.Completed
	argvCount, wireBytes int
}

func (group historyReplayGroup) command(client rueidis.Client, format string, argv []string) replayCommand {
	cmd := client.B().Eval().Script(historyBroadcastSource).Numkeys(int64(len(group.keys))).Key(group.keys...).Arg(argv...).Build().Pin()
	wireBytes := len(fmt.Sprintf("*%d\r\n", len(cmd.Commands())))
	for _, arg := range cmd.Commands() {
		wireBytes += redisBulkBytes(len(arg))
	}
	return replayCommand{format: format, cmd: cmd, argvCount: len(argv), wireBytes: wireBytes}
}

func runHistoryReplayBlock(t *testing.T, out *csv.Writer, block int) {
	t.Helper()
	shard := startHistoryReplayRedis(t)
	client := shard.client
	group := newHistoryReplayGroup(t, shard)
	shared := group.command(client, "shared", group.shared)
	expanded := group.command(client, "expanded", group.expanded)
	previousCalls, previousUsec := replayEvalStats(t, client)
	require.Zero(t, previousCalls)

	const warmPairs, timedPairs = 10, 150
	for pair := 1 - warmPairs; pair <= timedPairs; pair++ {
		for position := 1; position <= 2; position++ {
			// Reverse the order in adjacent pairs and the opening order in adjacent blocks.
			replay := shared
			if (pair+block+position)%2 == 0 {
				replay = expanded
			}
			require.NoError(t, client.Do(t.Context(), client.B().Flushdb().Sync().Build()).Error())
			size, err := client.Do(t.Context(), client.B().Dbsize().Build()).AsInt64()
			require.NoError(t, err)
			require.Zero(t, size)
			start := time.Now()
			reply := client.Do(t.Context(), replay.cmd)
			elapsed := time.Since(start)
			calls, usec := replayEvalStats(t, client)
			evalUS := usec - previousUsec
			require.Equal(t, previousCalls+1, calls)
			require.Positive(t, evalUS)
			require.LessOrEqual(t, evalUS, elapsed.Microseconds()+1)
			previousCalls, previousUsec = calls, usec
			group.check(t, client, reply)
			if pair > 0 {
				require.NoError(t, out.Write([]string{
					strconv.Itoa(block), strconv.Itoa(pair), strconv.Itoa(position), replay.format,
					strconv.Itoa(replay.argvCount), strconv.Itoa(replay.wireBytes), strconv.FormatInt(evalUS, 10),
					strconv.FormatInt(elapsed.Nanoseconds(), 10),
				}))
			}
		}
	}
}

func TestRedisHistoryArgumentReplay(t *testing.T) {
	file, err := os.OpenFile(os.Getenv("CEDRAZEKA_REPLAY_CSV"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	require.NoError(t, err, "set CEDRAZEKA_REPLAY_CSV to a new output file")
	t.Cleanup(func() { require.NoError(t, file.Close()) })
	out := csv.NewWriter(file)
	require.NoError(t, out.Write([]string{"block", "pair", "position", "format", "argv_count", "command_bytes", "eval_us", "client_rtt_ns"}))
	for block := 1; block <= 8; block++ {
		if !t.Run(fmt.Sprintf("block-%02d", block), func(t *testing.T) {
			runHistoryReplayBlock(t, out, block)
			out.Flush()
			require.NoError(t, out.Error())
		}) {
			t.FailNow()
		}
	}
}
