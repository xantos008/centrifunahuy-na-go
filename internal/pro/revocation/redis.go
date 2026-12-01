// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package revocation

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/redis/rueidis"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
	"github.com/xantos008/centrifunahuy-na-go/internal/redisshard"
)

type redisStore struct {
	shard   *redisshard.RedisShard
	kind    Kind
	keys    []string
	timeout time.Duration
}

func NewRedis(cfg configtypes.RedisPrefixed, kind Kind) (Store, error) {
	if len(cfg.Address) > 1 || len(cfg.ClusterAddress) > 1 || len(cfg.SentinelAddress) > 1 {
		return nil, errors.New("access rule storage requires one Redis shard")
	}
	// All reads must see the primary, even when a replica is configured.
	cfg.ReplicaClient.Enabled = false
	shards, err := redisshard.BuildRedisShards(cfg.Redis)
	if err != nil {
		return nil, errors.New("initialize Redis access rule storage")
	}

	// Redis Cluster must keep the hash and its expiry index in one slot.
	// Put the tag first so braces in a user-configured prefix cannot affect it.
	tag := sha256.Sum256([]byte(cfg.Prefix + ".access_rules.default." + string(kind)))
	base := fmt.Sprintf("{%x}:%s.access_rules.default.%s", tag, cfg.Prefix, kind)
	timeout := cfg.IOTimeout.ToDuration()
	if timeout <= 0 {
		timeout = 4 * time.Second
	}
	return &redisStore{
		shard: shards[0], kind: kind, keys: []string{base, base + ".expiry"}, timeout: timeout,
	}, nil
}

const pruneRedis = `
local now = tonumber(redis.call('TIME')[1])
local expired = redis.call('ZRANGEBYSCORE', KEYS[2], '-inf', now)
for _, key in ipairs(expired) do
    redis.call('HDEL', KEYS[1], key)
end
if #expired > 0 then
    redis.call('ZREMRANGEBYSCORE', KEYS[2], '-inf', now)
end
`

var writeRedis = rueidis.NewLuaScriptNoSha(pruneRedis + `
local key, data, expires = ARGV[1], ARGV[2], tonumber(ARGV[3])
if ARGV[4] == '1' then
    redis.call('HDEL', KEYS[1], key)
    redis.call('ZREM', KEYS[2], key)
    return 1
end
if expires ~= 0 and expires <= now then
    return 1
end
local existing = redis.call('HGET', KEYS[1], key)
if existing then
    if ARGV[5] == '1' and string.sub(existing, 1, 16) > string.sub(data, 1, 16) then
        return 1
    end
elseif redis.call('HLEN', KEYS[1]) >= tonumber(ARGV[6]) then
    return 0
end
redis.call('HSET', KEYS[1], key, data)
if expires == 0 then
    redis.call('ZREM', KEYS[2], key)
else
    redis.call('ZADD', KEYS[2], ARGV[3], key)
end
return 1
`)

var loadRedis = rueidis.NewLuaScriptNoSha(pruneRedis + `
if redis.call('HLEN', KEYS[1]) > tonumber(ARGV[1]) then
    return redis.error_reply('access rule storage is over capacity')
end
return redis.call('HVALS', KEYS[1])
`)

func (s *redisStore) Write(ctx context.Context, rule Rule, remove bool) error {
	if rule.Kind != s.kind {
		return errStoreKind
	}
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()

	field := strconv.Itoa(len(rule.Subject)) + ":" + rule.Subject + rule.Channel
	payload, err := json.Marshal(rule)
	if err != nil {
		return errors.New("encode Redis access rule")
	}
	// Lua numbers cannot represent all int64 cutoffs. A fixed-width hex
	// prefix with the sign bit flipped preserves signed ordering exactly.
	data := fmt.Sprintf("%016x%s", uint64(rule.Before)^(1<<63), payload)
	result := s.shard.RunOp(func(client rueidis.Client) rueidis.RedisResult {
		args := []string{
			field, data, strconv.FormatInt(rule.Expires, 10),
			boolDigit(remove), boolDigit(s.kind == Invalidate), strconv.Itoa(maxEntries),
		}
		return writeRedis.Exec(ctx, client, s.keys, args)
	})
	ok, err := result.AsInt64()
	if err != nil {
		return storeError("write Redis access rule", err)
	}
	if ok == 0 {
		return ErrCapacity
	}
	return nil
}

func (s *redisStore) Load(ctx context.Context, kind Kind) (map[Key]Rule, error) {
	if kind != s.kind {
		return nil, errStoreKind
	}
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	result := s.shard.RunOp(func(client rueidis.Client) rueidis.RedisResult {
		return loadRedis.Exec(ctx, client, s.keys, []string{strconv.Itoa(maxEntries)})
	})
	entries, err := result.AsStrSlice()
	if err != nil {
		return nil, storeError("load Redis access rules", err)
	}
	out := make(map[Key]Rule, len(entries))
	for _, entry := range entries {
		var rule Rule
		if len(entry) < 16 || json.Unmarshal([]byte(entry[16:]), &rule) != nil || rule.Kind != kind {
			return nil, errors.New("invalid rule in Redis access rule storage")
		}
		out[Key{Subject: rule.Subject, Channel: rule.Channel}] = rule
	}
	return out, nil
}

func (s *redisStore) Close() {
	s.shard.Close()
}

func boolDigit(value bool) string {
	if value {
		return "1"
	}
	return "0"
}
