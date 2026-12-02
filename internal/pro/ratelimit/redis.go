// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package ratelimit

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"strconv"
	"time"

	"github.com/redis/rueidis"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
	"github.com/xantos008/centrifunahuy-na-go/internal/redisshard"
)

// Redis shares operation budgets among server processes using the same shards.
type Redis struct {
	shards  []*redisshard.RedisShard
	prefix  string
	timeout time.Duration
}

func NewRedis(cfg configtypes.RedisPrefixed) (*Redis, error) {
	cfg.ReplicaClient.Enabled = false
	shards, err := redisshard.BuildRedisShards(cfg.Redis)
	if err != nil {
		return nil, errors.New("initialize Redis operation rate limiter")
	}
	timeout := cfg.IOTimeout.ToDuration()
	if timeout <= 0 {
		timeout = 4 * time.Second
	}
	return &Redis{shards: shards, prefix: cfg.Prefix, timeout: timeout}, nil
}

func (r *Redis) Close() {
	for _, shard := range r.shards {
		shard.Close()
	}
}

// Every bucket for a rule shares one record. Track consumed tokens so a large
// configured burst can still record small debits precisely. Refusals leave
// the record unchanged, and an idle record expires once its buckets are full.
// EVAL avoids a script-cache lookup and fallback round trip on a new primary.
var debitRedis = rueidis.NewLuaScriptNoSha(`
local clock = redis.call('TIME')
local now = tonumber(clock[1]) * 1000000 + tonumber(clock[2])
local record = redis.call('GET', KEYS[1])
local previous = record and cmsgpack.unpack(record) or {now}
local elapsed = math.max(0, now - previous[1])
local debits = {math.max(now, previous[1])}
local longest = 0
for i = 1, #ARGV, 2 do
    local rate = tonumber(ARGV[i])
    local interval = tonumber(ARGV[i + 1])
    local index = (i + 1) / 2 + 1
    local debit = math.max(0, (previous[index] or 0) - elapsed / interval * rate) + 1
    if debit > rate then
        return 0
    end
    debits[index] = debit
    longest = math.max(longest, interval)
end
local ttl = math.ceil((longest + debits[1] - now) / 1000) + 1
redis.call('SET', KEYS[1], cmsgpack.pack(debits), 'PX', ttl)
return 1
`)

// Allow checks every bucket and debits them together if the request fits.
// key identifies the authenticated user and the applicable rule.
func (r *Redis) Allow(ctx context.Context, key string, buckets []configtypes.RateLimitBucket) (bool, error) {
	if len(buckets) == 0 {
		return true, nil
	}
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return false, err
	}

	redisKey, shard, args := r.request(key, buckets)
	result := r.shards[shard].RunOp(func(client rueidis.Client) rueidis.RedisResult {
		return debitRedis.Exec(ctx, client, []string{redisKey}, args)
	})
	allowed, err := result.AsInt64()
	if err != nil {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		return false, errors.New("check Redis operation rate limit")
	}
	return allowed == 1, nil
}

func (r *Redis) request(key string, buckets []configtypes.RateLimitBucket) (string, int, []string) {
	digest := sha256.Sum256([]byte(key))
	shard := redisShardIndex(binary.LittleEndian.Uint64(digest[:8]), len(r.shards))
	// Scope state to the bucket configuration so nodes undergoing a rolling
	// change cannot interpret another policy's saved balances as their own.
	policy := make([]byte, sha256.Size, sha256.Size+16*len(buckets))
	copy(policy, digest[:])
	args := make([]string, 0, 2*len(buckets))
	for _, bucket := range buckets {
		policy = binary.LittleEndian.AppendUint64(policy, uint64(bucket.Rate))
		policy = binary.LittleEndian.AppendUint64(policy, uint64(bucket.Interval))
		interval := float64(bucket.Interval.ToDuration()) / float64(time.Microsecond)
		args = append(args, strconv.Itoa(bucket.Rate), strconv.FormatFloat(interval, 'f', -1, 64))
	}
	record := sha256.Sum256(policy)
	// The tag leads the key so braces in a configured prefix cannot affect
	// Redis Cluster routing.
	return "{" + hex.EncodeToString(record[:]) + "}:" + r.prefix + ".operation_rate_limit.v1", shard, args
}

// Jump consistent hashing keeps most keys on their current shard when
// the shard count changes. Use the same input hash across policy changes.
func redisShardIndex(key uint64, count int) int {
	var current, next int64
	for next < int64(count) {
		current = next
		key = key*2862933555777941757 + 1
		next = int64(float64(current+1) * (float64(1<<31) / float64((key>>33)+1)))
	}
	return int(current)
}
