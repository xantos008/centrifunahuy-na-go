// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package ratelimit

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/redis/rueidis"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
)

func TestRedisOperationBudgets(t *testing.T) {
	addresses := os.Getenv("CEDRAZEKA_TEST_RATE_LIMIT_REDIS_ADDRESS")
	if addresses == "" {
		t.Skip("set CEDRAZEKA_TEST_RATE_LIMIT_REDIS_ADDRESS to run the local Redis integration test")
	}
	cfg := configtypes.RedisPrefixed{
		Prefix: fmt.Sprintf("{test}.rate-limit.%d", time.Now().UnixNano()),
		Redis:  configtypes.Redis{Address: strings.Split(addresses, ",")},
	}
	first, err := NewRedis(cfg)
	require.NoError(t, err)
	t.Cleanup(first.Close)
	second, err := NewRedis(cfg)
	require.NoError(t, err)
	t.Cleanup(second.Close)

	t.Run("shared between clients", func(t *testing.T) {
		buckets := []configtypes.RateLimitBucket{
			{Rate: 7, Interval: configtypes.Duration(time.Minute)},
			{Rate: 5, Interval: configtypes.Duration(time.Minute)},
		}
		stores := []*Redis{first, second}
		type decision struct {
			allowed bool
			err     error
		}
		const count = 20
		decisions := make(chan decision, count)
		for i := range count {
			go func() {
				allowed, err := stores[i%len(stores)].Allow(t.Context(), "shared.user.publish", buckets)
				decisions <- decision{allowed: allowed, err: err}
			}()
		}
		var allowedCount int
		for range count {
			d := <-decisions
			require.NoError(t, d.err)
			if d.allowed {
				allowedCount++
			}
		}
		require.Equal(t, 5, allowedCount)
		checkRedisBudget(t, second, "another.user.publish", buckets, true)
		checkRedisBudget(t, second, "shared.user.history", buckets, true)
	})

	t.Run("updates together and scopes policy changes", func(t *testing.T) {
		const key = "user.subscribe"
		buckets := []configtypes.RateLimitBucket{
			{Rate: 10, Interval: configtypes.Duration(time.Minute)},
			{Rate: 1, Interval: configtypes.Duration(time.Minute)},
		}
		redisKey, shard, _ := first.request(key, buckets)
		load := func() string {
			result := first.shards[shard].RunOp(func(client rueidis.Client) rueidis.RedisResult {
				return client.Do(t.Context(), client.B().Get().Key(redisKey).Build())
			})
			record, err := result.ToString()
			require.NoError(t, err)
			return record
		}
		checkRedisBudget(t, first, key, buckets, true)
		committed := load()
		checkRedisBudget(t, second, key, buckets, false)
		require.Equal(t, committed, load())

		updatedBuckets := append([]configtypes.RateLimitBucket(nil), buckets...)
		updatedBuckets[1].Rate = 2
		checkRedisBudget(t, second, key, updatedBuckets, true)
		require.Equal(t, committed, load())
	})

	t.Run("refills then expires when idle", func(t *testing.T) {
		const key = "user.presence"
		buckets := []configtypes.RateLimitBucket{{Rate: 4, Interval: configtypes.Duration(2 * time.Second)}}
		for range 4 {
			checkRedisBudget(t, first, key, buckets, true)
		}
		checkRedisBudget(t, second, key, buckets, false)
		// One token refills in 500 ms. The record remains live for over 2 s.
		require.EventuallyWithT(t, func(collect *assert.CollectT) {
			allowed, err := second.Allow(t.Context(), key, buckets)
			require.NoError(collect, err)
			require.True(collect, allowed)
		}, 1500*time.Millisecond, 20*time.Millisecond)

		redisKey, shard, _ := first.request(key, buckets)
		require.EventuallyWithT(t, func(collect *assert.CollectT) {
			result := first.shards[shard].RunOp(func(client rueidis.Client) rueidis.RedisResult {
				return client.Do(t.Context(), client.B().Exists().Key(redisKey).Build())
			})
			exists, err := result.AsInt64()
			require.NoError(collect, err)
			require.Zero(collect, exists)
		}, 4*time.Second, 50*time.Millisecond)
		checkRedisBudget(t, first, key, buckets, true)
	})

	t.Run("reports cancellation and storage failure", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		buckets := []configtypes.RateLimitBucket{{Rate: 1, Interval: configtypes.Duration(time.Second)}}
		allowed, err := second.Allow(ctx, "user.refresh", buckets)
		require.ErrorIs(t, err, context.Canceled)
		require.False(t, allowed)
		checkRedisBudget(t, first, "user.refresh", buckets, true)

		second.Close()
		allowed, err = second.Allow(t.Context(), "user.refresh", buckets)
		require.Error(t, err)
		require.False(t, allowed)
	})
}

func checkRedisBudget(t *testing.T, store *Redis, key string, buckets []configtypes.RateLimitBucket, want bool) {
	t.Helper()
	got, err := store.Allow(t.Context(), key, buckets)
	require.NoError(t, err)
	require.Equal(t, want, got)
}
