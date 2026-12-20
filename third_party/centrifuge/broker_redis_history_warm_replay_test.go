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

const warmReplayHistorySize = 20

var warmReplayCommands = []struct {
	name  string
	calls int64
}{
	{"eval", 1},
	{"xadd", replayChannels},
	{"hget", replayChannels},
	{"hincrby", replayChannels},
	{"expire", 2 * replayChannels},
	{"publish", replayChannels},
}

type warmReplayCommandStat struct {
	calls, usec, rejected, failed int64
}

func readWarmReplayStats(t *testing.T, client rueidis.Client) map[string]warmReplayCommandStat {
	t.Helper()
	info, err := client.Do(t.Context(), client.B().Info().Section("commandstats").Build()).ToString()
	require.NoError(t, err)
	stats := make(map[string]warmReplayCommandStat, len(warmReplayCommands))
	for line := range strings.SplitSeq(info, "\r\n") {
		name, fields, ok := strings.Cut(line, ":")
		if !ok || !strings.HasPrefix(name, "cmdstat_") {
			continue
		}
		name = strings.TrimPrefix(name, "cmdstat_")
		var stat warmReplayCommandStat
		var average float64
		_, err := fmt.Sscanf(fields, "calls=%d,usec=%d,usec_per_call=%f,rejected_calls=%d,failed_calls=%d",
			&stat.calls, &stat.usec, &average, &stat.rejected, &stat.failed)
		require.NoErrorf(t, err, "parse Redis commandstats for %s", name)
		stats[name] = stat
	}
	return stats
}

func checkWarmReplayReply(t *testing.T, group historyReplayGroup, reply rueidis.RedisResult, offset uint64) {
	t.Helper()
	positions, err := reply.ToArray()
	require.NoErrorf(t, err, "EVAL at offset %d", offset)
	require.Len(t, positions, 2*replayChannels)
	for i := range replayChannels {
		fields := positions[2*i : 2*i+2]
		if fields[0].IsArray() {
			fields, err = fields[0].ToArray()
			require.NoError(t, err)
		}
		pos, err := parseRedisHistoryReply(fields)
		wantEpoch := group.expanded[i*historyArgsPerItem+5]
		if err != nil || pos.Offset != offset || pos.Epoch != wantEpoch || pos.Suppressed {
			t.Fatalf("EVAL channel %d: got %+v (%v), want unsuppressed offset %d and epoch %q", i, pos, err, offset, wantEpoch)
		}
	}
}

func checkWarmReplayHistory(t *testing.T, client rueidis.Client, group historyReplayGroup, offset int, writeStarted time.Time) {
	t.Helper()
	reads := make([]rueidis.Completed, 0, 4*replayChannels)
	for i := range replayChannels {
		streamKey, metaKey := group.keys[i*historyKeysPerItem], group.keys[i*historyKeysPerItem+1]
		reads = append(reads,
			client.B().Xrange().Key(streamKey).Start("-").End("+").Build(),
			client.B().Hgetall().Key(metaKey).Build(),
			client.B().Pttl().Key(streamKey).Build(),
			client.B().Pttl().Key(metaKey).Build())
	}
	stored := client.DoMulti(t.Context(), reads...)
	maxAge := time.Since(writeStarted).Milliseconds() + 2 // Include Redis millisecond rounding.
	require.Len(t, stored, len(reads))
	for i := range replayChannels {
		entries, err := stored[4*i].AsXRange()
		require.NoErrorf(t, err, "read stream for channel %d", i)
		require.Len(t, entries, warmReplayHistorySize, "channel %d", i)
		for j, entry := range entries {
			wantID := strconv.Itoa(offset-warmReplayHistorySize+1+j) + "-0"
			if entry.ID != wantID || len(entry.FieldValues) != 1 || entry.FieldValues["d"] != group.message {
				t.Fatalf("channel %d entry %d: got %+v, want ID %s and the fixture publication", i, j, entry, wantID)
			}
		}
		meta, err := stored[4*i+1].AsStrMap()
		require.NoErrorf(t, err, "read metadata for channel %d", i)
		args := group.expanded[i*historyArgsPerItem:]
		require.Equal(t, map[string]string{"e": args[5], "s": strconv.Itoa(offset)}, meta, "channel %d", i)
		for j, ttlArg := range []int{2, 4} {
			seconds, err := strconv.ParseInt(args[ttlArg], 10, 64)
			require.NoError(t, err)
			want := seconds * 1000
			ttl, err := stored[4*i+2+j].AsInt64()
			require.NoErrorf(t, err, "read PTTL for channel %d key %d", i, j)
			require.Positive(t, ttl, "channel %d key %d PTTL", i, j)
			require.GreaterOrEqual(t, ttl, want-maxAge, "channel %d key %d PTTL", i, j)
			require.LessOrEqual(t, ttl, want, "channel %d key %d PTTL", i, j)
		}
	}
}

func runWarmReplayArm(t *testing.T, out *csv.Writer, block, position int, name, baseline, source string) {
	t.Helper()
	shard := startHistoryReplayRedis(t)
	client := shard.client
	group := newHistoryReplayGroup(t, shard)
	buildEval := func(script string) rueidis.Completed {
		return client.B().Eval().Script(script).Numkeys(int64(len(group.keys))).Key(group.keys...).Arg(group.shared...).Build().Pin()
	}
	seed := buildEval(baseline)
	write := buildEval(source)
	const prefill, warmup, samples = 32, 16, 500
	for offset := 1; offset <= prefill; offset++ {
		checkWarmReplayReply(t, group, client.Do(t.Context(), seed), uint64(offset))
	}
	var writeStarted time.Time
	for offset := prefill + 1; offset <= prefill+warmup; offset++ {
		writeStarted = time.Now()
		checkWarmReplayReply(t, group, client.Do(t.Context(), write), uint64(offset))
	}
	checkWarmReplayHistory(t, client, group, prefill+warmup, writeStarted)
	previous := readWarmReplayStats(t, client)
	for sample := 1; sample <= samples; sample++ {
		start := time.Now()
		reply := client.Do(t.Context(), write)
		elapsed := time.Since(start)
		current := readWarmReplayStats(t, client)
		checkWarmReplayReply(t, group, reply, uint64(prefill+warmup+sample))

		row := []string{strconv.Itoa(block), strconv.Itoa(position), name, strconv.Itoa(sample), strconv.FormatInt(elapsed.Nanoseconds(), 10)}
		var residual int64
		for _, command := range warmReplayCommands {
			before, after := previous[command.name], current[command.name]
			usec := after.usec - before.usec
			require.Equal(t, command.calls, after.calls-before.calls, "sample %d %s calls", sample, command.name)
			require.Equal(t, before.failed, after.failed, "sample %d %s failed calls", sample, command.name)
			require.Equal(t, before.rejected, after.rejected, "sample %d %s rejected calls", sample, command.name)
			if command.name == "eval" {
				require.Positive(t, usec)
				require.LessOrEqual(t, usec, elapsed.Microseconds()+1)
				residual = usec
			} else {
				residual -= usec
			}
			row = append(row, strconv.FormatInt(after.calls-before.calls, 10), strconv.FormatInt(usec, 10))
		}
		require.GreaterOrEqual(t, residual, int64(0), "sample %d residual EVAL time", sample)
		require.NoError(t, out.Write(append(row, strconv.FormatInt(residual, 10))))
		previous = current
		writeStarted = start
	}
	checkWarmReplayHistory(t, client, group, prefill+warmup+samples, writeStarted)

	// Give both key types a shorter TTL to make failure to renew visible in one EVAL.
	expires := make([]rueidis.Completed, 0, 2*replayChannels)
	for i := range replayChannels {
		for _, key := range group.keys[i*historyKeysPerItem : i*historyKeysPerItem+2] {
			expires = append(expires, client.B().Pexpire().Key(key).Milliseconds(10_000).Build())
		}
	}
	for _, reply := range client.DoMulti(t.Context(), expires...) {
		set, err := reply.AsInt64()
		require.NoError(t, err)
		require.EqualValues(t, 1, set)
	}
	last := prefill + warmup + samples + 1
	writeStarted = time.Now()
	checkWarmReplayReply(t, group, client.Do(t.Context(), write), uint64(last))
	checkWarmReplayHistory(t, client, group, last, writeStarted)
}

// Replay complete Lua sources so both arms use the same test binary and Redis executable.
func TestRedisHistoryWarmReplay(t *testing.T) {
	candidatePath := os.Getenv("CEDRAZEKA_REPLAY_CANDIDATE_LUA")
	if candidatePath == "" {
		t.Skip("set CEDRAZEKA_REPLAY_CANDIDATE_LUA to the complete candidate EVAL source")
	}
	alternate, err := os.ReadFile(candidatePath)
	require.NoError(t, err)
	candidate := string(alternate)
	baseline := historyBroadcastSource
	if baselinePath := os.Getenv("CEDRAZEKA_REPLAY_BASE_LUA"); baselinePath != "" {
		source, err := os.ReadFile(baselinePath)
		require.NoError(t, err)
		baseline = string(source)
	}
	file, err := os.OpenFile(os.Getenv("CEDRAZEKA_REPLAY_CSV"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	require.NoError(t, err, "set CEDRAZEKA_REPLAY_CSV to a new output file")
	t.Cleanup(func() { require.NoError(t, file.Close()) })
	out := csv.NewWriter(file)
	header := []string{"block", "position", "arm", "sample", "client_rtt_ns"}
	for _, command := range warmReplayCommands {
		header = append(header, command.name+"_calls", command.name+"_us")
	}
	require.NoError(t, out.Write(append(header, "eval_residual_us")))
	for block := 1; block <= 6; block++ {
		for position := 1; position <= 2; position++ {
			name, source := "baseline", baseline
			if (block+position)%2 == 1 {
				name, source = "candidate", candidate
			}
			if !t.Run(fmt.Sprintf("block-%02d/%s", block, name), func(t *testing.T) {
				runWarmReplayArm(t, out, block, position, name, baseline, source)
				out.Flush()
				require.NoError(t, out.Error())
			}) {
				return
			}
		}
	}
}
