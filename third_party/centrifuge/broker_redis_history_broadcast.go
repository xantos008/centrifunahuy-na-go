// Copyright (c) 2026 The Cedrazeka Authors. See LICENSE.

package centrifuge

import (
	"context"
	_ "embed"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/centrifugal/centrifuge/internal/epoch"
	"github.com/redis/rueidis"
)

//go:embed internal/redis_lua/broker_history_broadcast.lua
var historyBroadcastCaller string

var historyBroadcastSource = addHistoryStreamFnSource + "\n" + historyBroadcastCaller

const (
	redisHistoryBroadcastLimit = 128
	historyKeysPerItem         = 3
	historyArgsPerItem         = 11
)

// Keep legacy singleton and mixed groups intact. In particular a singleton
// uses the broker's cached-script path, while a group uses EVAL.
func redisHistoryBroadcastLen(items []BrokerPublication) int {
	count := 0
	for len(items) > 1 {
		group := items[:min(maxPublicationGroup, len(items))]
		for i := range group {
			if group[i].Options.HistorySize <= 0 || group[i].Options.HistoryTTL <= 0 {
				return count
			}
		}
		count += len(group)
		items = items[len(group):]
	}
	return count
}

// The RESP array length, EVAL, script and numkeys precede the item data.
// Reserve the maximum framing once, even for the final partial group.
var historyBroadcastHeaderBytes = len("*\r\n") + len(strconv.Itoa(3+redisHistoryBroadcastLimit*(historyKeysPerItem+historyArgsPerItem))) +
	redisBulkBytes(len("EVAL")) + redisBulkBytes(len(historyBroadcastSource)) +
	redisBulkBytes(len(strconv.Itoa(redisHistoryBroadcastLimit*historyKeysPerItem)))

// publishHistoryBroadcast receives at most redisHistoryBroadcastLimit consecutive
// stream destinations on one standalone shard. Flush before a byte boundary or
// a preparation error so each reply maps to a contiguous slice of results.
func (b *RedisBroker) publishHistoryBroadcast(items []BrokerPublication, results []BrokerPublicationResult) {
	shard := b.shards[0].shard
	keys := make([]string, 0, len(items)*historyKeysPerItem)
	args := make([]string, 0, len(items)*historyArgsPerItem)
	scratch := redisHistoryScratch{epochs: epoch.GenerateBatch(len(items))}
	var start, size int
	flush := func() {
		n := len(keys) / historyKeysPerItem
		if n > 0 {
			sendRedisHistoryBroadcast(shard.client, keys, args, results[start:start+n])
			clear(keys)
			clear(args)
			keys, args = keys[:0], args[:0]
			size = 0
		}
	}
	for i := range items {
		item := &items[i]
		pub, err := b.prepareRedisPublication(shard, item.Channel, item.Data, item.Options, &scratch)
		if err != nil {
			flush()
			results[i].Err = err
			continue
		}
		bytes := 0
		for _, k := range pub.keys {
			bytes += redisBulkBytes(len(k))
		}
		for _, arg := range pub.args {
			bytes += redisBulkBytes(len(arg))
		}
		if historyBroadcastHeaderBytes+size+bytes > redisBroadcastByteLimit {
			flush()
		}
		if len(keys) == 0 {
			start = i
		}
		size += bytes
		keys, args = append(keys, pub.keys...), append(args, pub.args...)
	}
	flush()
}

// A homogeneous group shares nine arguments. Channel and new-epoch candidate
// stay per destination. Compare the encoded payload too: it includes the
// publication timestamp and metadata. Keep the expanded arguments for ACL
// fallback and for bounding the work done by each atomic script.
func redisHistoryWireArgs(args []string) []string {
	first := args[:historyArgsPerItem]
	for i := historyArgsPerItem; i < len(args); i += historyArgsPerItem {
		item := args[i : i+historyArgsPerItem]
		if !slices.Equal(first[:3], item[:3]) || first[4] != item[4] || !slices.Equal(first[6:], item[6:]) {
			return args
		}
	}
	shared := make([]string, 0, 9+2*(len(args)/historyArgsPerItem))
	shared = append(shared, first[:3]...)
	shared = append(shared, first[4])
	shared = append(shared, first[6:]...)
	for i := 0; i < len(args); i += historyArgsPerItem {
		shared = append(shared, args[i+3], args[i+5])
	}
	return shared
}

func sendRedisHistoryBroadcast(client rueidis.Client, keys, args []string, results []BrokerPublicationResult) {
	ctx := context.Background()
	if len(results) > 1 {
		cmd := client.B().Eval().Script(historyBroadcastSource).Numkeys(int64(len(keys))).Key(keys...).Arg(redisHistoryWireArgs(args)...).Build()
		replies, err := client.Do(ctx, cmd).ToArray()
		if err == nil && len(replies) != 2*len(results) {
			err = errors.New("wrong Redis history broadcast reply count")
		}
		if err == nil {
			for i := range results {
				fields := replies[i*2 : i*2+2]
				if fields[0].IsArray() {
					fields, err = fields[0].ToArray()
				} else {
					err = fields[0].Error()
				}
				if err != nil {
					results[i].Err = err
					continue
				}
				results[i].Result, results[i].Err = parseRedisHistoryReply(fields)
			}
			return
		}
		// Redis can reject the union of declared keys before EVAL starts.
		// All errors raised by add_history are nested in the script's array.
		// Retry only after this pre-execution permission rejection.
		redisErr, ok := rueidis.IsRedisErr(err)
		if !ok || !strings.HasPrefix(redisErr.Error(), "NOPERM ") {
			for i := range results {
				results[i].Err = err
			}
			return
		}
	}
	for i := range results {
		cmd := client.B().Eval().Script(addHistoryStreamSource).Numkeys(historyKeysPerItem).
			Key(keys[:historyKeysPerItem]...).Arg(args[:historyArgsPerItem]...).Build()
		results[i].Result, results[i].Err = parseRedisPublicationReply(redisPublishStream, client.Do(ctx, cmd))
		keys, args = keys[historyKeysPerItem:], args[historyArgsPerItem:]
	}
}
