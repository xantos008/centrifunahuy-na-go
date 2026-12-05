// Copyright (c) 2026 The Cedrazeka Authors. See LICENSE.

package centrifuge

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/centrifugal/centrifuge/internal/convert"
	"github.com/centrifugal/centrifuge/internal/epoch"
	"github.com/centrifugal/protocol"
	"github.com/redis/rueidis"
)

type redisPublicationKind uint8

const (
	redisPublishNoop redisPublicationKind = iota
	redisPublishPlain
	redisPublishIdempotent
	redisPublishStream
	redisPublishList
)

type redisPublication struct {
	kind    redisPublicationKind
	channel string
	message string
	sharded bool
	keys    []string
	args    []string
}

const (
	redisPublicationBatchLimit = 64
	redisBroadcastCommandLimit = 1024
	redisBroadcastByteLimit    = 1 << 20
)

func plainBroadcastOptions(opts PublishOptions) bool {
	return opts.IdempotencyKey == "" && (opts.HistorySize <= 0 || opts.HistoryTTL <= 0)
}

// redisBulkBytes includes the RESP bulk length and both CRLFs. Saturation
// suffices because an argument above the budget always travels on its own.
func redisBulkBytes(length int) int {
	length = min(length, redisBroadcastByteLimit)
	size := length + len("$0\r\n\r\n")
	for n := length; n >= 10; n /= 10 {
		size++
	}
	return size
}

// publishPlainBroadcast takes a contiguous run of at most redisBroadcastCommandLimit
// destinations on one standalone Redis shard. Replies retain their input indexes.
func (b *RedisBroker) publishPlainBroadcast(items []BrokerPublication, results []BrokerPublicationResult) {
	shard := b.shards[0].shard
	client := shard.client
	ctx := context.Background()
	commands := make([]rueidis.Completed, 0, len(items))
	var encoder redisBroadcastEncoder
	var start, size int
	flush := func() {
		if len(commands) == 0 {
			return
		}
		for i, reply := range client.DoMulti(ctx, commands...) {
			results[start+i].Result, results[start+i].Err = parseRedisPublicationReply(redisPublishPlain, reply)
		}
		clear(commands)
		commands = commands[:0]
		size = 0
	}
	for i := range items {
		item := &items[i]
		message, err := encoder.marshal(item.Data, item.Options, time.Now().UnixMilli())
		if err != nil {
			flush()
			results[i].Err = err
			continue
		}
		channel := string(b.messageChannelID(shard, item.Channel))
		commandBytes := len("*3\r\n$7\r\nPUBLISH\r\n") + redisBulkBytes(len(channel)) + redisBulkBytes(len(message))
		if size+commandBytes > redisBroadcastByteLimit {
			flush()
		}
		if len(commands) == 0 {
			start = i
		}
		commands = append(commands, client.B().Publish().Channel(channel).Message(message).Build())
		size += commandBytes
	}
	flush()
}

type redisPublicationRoute struct {
	shard     *RedisShard
	partition int
	channel   string
}

type redisIndexedPublication struct {
	index int
	pub   redisPublication
}

type redisPublicationGroup struct {
	shard *RedisShard
	items []redisIndexedPublication
}

func (b *RedisBroker) publishMany(items []BrokerPublication, results []BrokerPublicationResult) {
	ctx := context.Background()
	groups := make([]redisPublicationGroup, 0)
	routes := make(map[redisPublicationRoute]int)
	for i, item := range items {
		shard := b.getShard(item.Channel).shard
		pub, err := b.prepareRedisPublication(shard, item.Channel, item.Data, item.Options, nil)
		if err != nil || pub.kind == redisPublishNoop {
			results[i] = BrokerPublicationResult{Err: err}
			continue
		}

		route := redisPublicationRoute{shard: shard}
		if b.useShardedPubSub(shard) {
			route.partition = consistentIndex(item.Channel, b.config.NumShardedPubSubPartitions)
		} else if shard.isCluster {
			route.channel = item.Channel
		}

		index, exists := routes[route]
		if !exists {
			index = len(groups)
			routes[route] = index
			groups = append(groups, redisPublicationGroup{shard: shard})
		}
		group := &groups[index]
		if pub.kind == redisPublishList {
			// Preserve the legacy list publish path and its order relative to
			// other commands queued for this route.
			b.flushRedisPublications(ctx, group, results)
			result, err := b.executeRedisPublication(ctx, shard, pub)
			results[i] = BrokerPublicationResult{Result: result, Err: err}
			continue
		}
		group.items = append(group.items, redisIndexedPublication{index: i, pub: pub})
		if len(group.items) == redisPublicationBatchLimit {
			b.flushRedisPublications(ctx, group, results)
		}
	}
	for i := range groups {
		b.flushRedisPublications(ctx, &groups[i], results)
	}
}

func (b *RedisBroker) flushRedisPublications(ctx context.Context, group *redisPublicationGroup, results []BrokerPublicationResult) {
	defer func() {
		clear(group.items)
		group.items = group.items[:0]
	}()
	switch len(group.items) {
	case 0:
		return
	case 1:
		item := group.items[0]
		result, err := b.executeRedisPublication(ctx, group.shard, item.pub)
		results[item.index] = BrokerPublicationResult{Result: result, Err: err}
		return
	}
	client := group.shard.client
	commands := make([]rueidis.Completed, 0, len(group.items))
	for _, item := range group.items {
		commands = append(commands, item.pub.pipelineCommand(client.B(), group.shard.isCluster))
	}
	replies := client.DoMulti(ctx, commands...)
	for i, item := range group.items {
		result, err := parseRedisPublicationReply(item.pub.kind, replies[i])
		results[item.index] = BrokerPublicationResult{Result: result, Err: err}
	}
}

func (p redisPublication) pipelineCommand(builder rueidis.Builder, cluster bool) rueidis.Completed {
	if p.kind == redisPublishPlain {
		cmd := p.plainCommand(builder)
		if cluster && !p.sharded {
			// PUBLISH otherwise has no routing key. Keep it on the same connection
			// as Lua calls for this channel.
			cmd = cmd.SetSlot(p.channel)
		}
		return cmd
	}
	// Send the script itself rather than replaying failed EVALSHA commands
	// after adjacent commands have already taken effect.
	source := addHistoryStreamSource
	if p.kind == redisPublishIdempotent {
		source = publishIdempotentSource
	}
	return builder.Eval().Script(source).Numkeys(int64(len(p.keys))).Key(p.keys...).Arg(p.args...).Build()
}

// redisBroadcastEncoder reuses the wire bytes of a basic publication while
// consecutive destinations receive the same data and millisecond timestamp.
// It lives inside one synchronous broadcast run.
type redisBroadcastEncoder struct {
	data    []byte
	millis  int64
	delta   bool
	message string
}

func (e *redisBroadcastEncoder) marshal(data []byte, opts PublishOptions, millis int64) (string, error) {
	delta := opts.UseDelta && (opts.HistorySize <= 0 || opts.HistoryTTL <= 0)
	cacheable := e != nil && opts.ClientInfo == nil && len(opts.Tags) == 0 &&
		opts.Key == "" && !opts.Removed && opts.score == 0 && opts.Offset == 0 &&
		opts.Epoch == "" && len(opts.PrevData) == 0 && opts.Version == 0
	if cacheable && e.message != "" && e.millis == millis && e.delta == delta &&
		len(e.data) == len(data) && (len(data) == 0 || &e.data[0] == &data[0]) {
		return e.message, nil
	}
	protoPub := &protocol.Publication{
		Data:     data,
		Info:     infoToProto(opts.ClientInfo),
		Tags:     opts.Tags,
		Time:     millis,
		Key:      opts.Key,
		Removed:  opts.Removed,
		Score:    opts.score,
		Offset:   opts.Offset,
		Epoch:    opts.Epoch,
		PrevData: opts.PrevData,
		Version:  opts.Version,
	}
	if opts.HistorySize <= 0 || opts.HistoryTTL <= 0 {
		// In no history case we communicate delta flag over Publication field. This field is then
		// cleaned up before passing to the Node layer when handling Redis message.
		protoPub.Delta = opts.UseDelta
	}

	byteMessage, err := protoPub.MarshalCF()
	if err != nil {
		return "", err
	}
	message := convert.BytesToString(byteMessage)
	if cacheable {
		*e = redisBroadcastEncoder{data: data, millis: millis, delta: delta, message: message}
	}
	return message, nil
}

type redisHistoryScratch struct {
	epochs  string
	keys    [historyKeysPerItem]string
	args    [historyArgsPerItem]string
	encoder redisBroadcastEncoder
}

func (s *redisHistoryScratch) nextEpoch() string {
	if s == nil || len(s.epochs) == 0 {
		return epoch.Generate()
	}
	value := s.epochs[:epoch.Size]
	s.epochs = s.epochs[epoch.Size:]
	return value
}

func (b *RedisBroker) prepareRedisPublication(shard *RedisShard, ch string, data []byte, opts PublishOptions, scratch *redisHistoryScratch) (redisPublication, error) {
	if shard.isCluster && !b.useShardedPubSub(shard) {
		if err := checkRedisChannelTag(ch); err != nil {
			return redisPublication{}, err
		}
	}
	var encoder *redisBroadcastEncoder
	var historyKeys, historyArgs []string
	if scratch != nil {
		encoder = &scratch.encoder
		historyKeys, historyArgs = scratch.keys[:0], scratch.args[:0]
	}
	message, err := encoder.marshal(data, opts, time.Now().UnixMilli())
	if err != nil {
		return redisPublication{}, err
	}

	publishChannel := string(b.messageChannelID(shard, ch))
	useShardedPublish := b.useShardedPubSub(shard)
	var publishCommand = "publish"
	if useShardedPublish {
		publishCommand = "spublish"
	}

	idempotencyKey := opts.IdempotencyKey
	resultKey := b.resultCacheKey(shard, ch, idempotencyKey)
	var resultExpire string
	if idempotencyKey != "" {
		if opts.IdempotentResultTTL != 0 {
			resultExpire = strconv.Itoa(int(opts.IdempotentResultTTL.Seconds()))
		} else {
			resultExpire = strconv.Itoa(defaultIdempotentResultExpireSeconds)
		}
	}

	publishChannelStr := publishChannel
	if b.config.SkipPubSub {
		publishChannelStr = ""
	}

	if opts.HistorySize <= 0 || opts.HistoryTTL <= 0 {
		if resultExpire == "" {
			if publishChannelStr == "" {
				return redisPublication{}, nil
			}
			return redisPublication{
				kind: redisPublishPlain, channel: publishChannel, message: message, sharded: useShardedPublish,
			}, nil
		}

		keys := []string{string(resultKey)}
		if useShardedPublish {
			// The second key only routes the call - see idempotentRouteKey.
			keys = append(keys, idempotentRouteKey(resultKey))
		}
		return redisPublication{
			kind: redisPublishIdempotent,
			keys: keys,
			args: []string{message, publishChannelStr, publishCommand, resultExpire},
		}, nil
	}

	historyMetaKey := b.historyMetaKey(shard, ch)

	historyMetaTTL := opts.HistoryMetaTTL
	if historyMetaTTL == 0 {
		historyMetaTTL = b.node.config.HistoryMetaTTL
	}

	historyMetaTTLSeconds := int(historyMetaTTL.Seconds())

	var streamKey channelID
	var size int
	kind := redisPublishStream
	if b.config.UseLists {
		streamKey = b.historyListKey(shard, ch)
		size = opts.HistorySize - 1
		kind = redisPublishList
	} else {
		streamKey = b.historyStreamKey(shard, ch)
		size = opts.HistorySize
	}

	var useDelta string
	if opts.UseDelta {
		useDelta = "1"
	}

	version := "0"
	if opts.Version > 0 {
		version = strconv.Itoa(int(opts.Version))
	}
	versionEpoch := opts.VersionEpoch

	return redisPublication{
		kind: kind,
		keys: append(historyKeys, string(streamKey), string(historyMetaKey), string(resultKey)),
		args: append(historyArgs,
			message,
			strconv.Itoa(size),
			strconv.Itoa(int(opts.HistoryTTL.Seconds())),
			publishChannelStr,
			strconv.Itoa(historyMetaTTLSeconds),
			scratch.nextEpoch(),
			publishCommand,
			resultExpire,
			useDelta,
			version,
			versionEpoch,
		),
	}, nil
}

func (p redisPublication) plainCommand(builder rueidis.Builder) rueidis.Completed {
	if p.sharded {
		return builder.Spublish().Channel(p.channel).Message(p.message).Build()
	}
	return builder.Publish().Channel(p.channel).Message(p.message).Build()
}

func (b *RedisBroker) executeRedisPublication(ctx context.Context, shard *RedisShard, pub redisPublication) (PublishResult, error) {
	client := shard.client
	var reply rueidis.RedisResult
	switch pub.kind {
	case redisPublishNoop:
		return PublishResult{}, nil
	case redisPublishPlain:
		reply = client.Do(ctx, pub.plainCommand(client.B()))
	case redisPublishIdempotent:
		reply = b.publishIdempotentScript.Exec(ctx, client, pub.keys, pub.args)
	case redisPublishStream:
		reply = b.addHistoryStreamScript.Exec(ctx, client, pub.keys, pub.args)
	case redisPublishList:
		reply = b.addHistoryListScript.Exec(ctx, client, pub.keys, pub.args)
	}
	return parseRedisPublicationReply(pub.kind, reply)
}

func parseRedisPublicationReply(kind redisPublicationKind, reply rueidis.RedisResult) (PublishResult, error) {
	if kind == redisPublishPlain || kind == redisPublishIdempotent {
		// With SkipPubSub the idempotent script remembers its result without publishing.
		if err := reply.Error(); err != nil && !rueidis.IsRedisNil(err) {
			return PublishResult{}, err
		}
		return PublishResult{}, nil
	}

	replies, err := reply.ToArray()
	if err != nil {
		return PublishResult{}, err
	}
	return parseRedisHistoryReply(replies)
}

func parseRedisHistoryReply(replies []rueidis.RedisMessage) (PublishResult, error) {
	if len(replies) != 2 && len(replies) != 3 && len(replies) != 4 {
		return PublishResult{}, errors.New("wrong Redis reply")
	}
	offset, err := replies[0].AsInt64()
	if err != nil {
		return PublishResult{}, errors.New("wrong Redis reply offset")
	}
	epoch, err := replies[1].ToString()
	if err != nil {
		return PublishResult{}, errors.New("wrong Redis reply epoch")
	}
	result := PublishResult{StreamPosition: StreamPosition{Offset: uint64(offset), Epoch: epoch}}
	if len(replies) >= 3 {
		fromCacheStr, err := replies[2].ToString()
		if err != nil {
			return PublishResult{}, errors.New("wrong Redis reply from cache flag")
		}
		if fromCacheStr == "1" {
			result.Suppressed = true
			result.SuppressReason = SuppressReasonIdempotency
		}
	}
	if len(replies) >= 4 {
		skippedStr, err := replies[3].ToString()
		if err != nil {
			return PublishResult{}, errors.New("wrong Redis reply skipped flag")
		}
		if skippedStr == "1" {
			result.Suppressed = true
			result.SuppressReason = SuppressReasonVersion
		}
	}

	return result, nil
}
