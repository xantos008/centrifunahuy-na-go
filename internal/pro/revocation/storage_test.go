// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package revocation

import (
	"context"
	"fmt"
	"math"
	"net"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/redis/rueidis"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
)

func TestRedisRejectsSharding(t *testing.T) {
	for _, cfg := range []configtypes.Redis{
		{Address: []string{"unused-a", "unused-b"}},
		{ClusterAddress: []string{"unused-a", "unused-b"}},
		{SentinelAddress: []string{"unused-a", "unused-b"}},
	} {
		_, err := NewRedis(configtypes.RedisPrefixed{Redis: cfg}, Invalidate)
		require.ErrorContains(t, err, "one Redis shard")
	}
}

func TestRevocationRedisStorage(t *testing.T) {
	addr := storageTestAddress(t, "CEDRAZEKA_TEST_REVOCATION_REDIS_PORT")
	cfg := configtypes.RedisPrefixed{
		Prefix: fmt.Sprintf("revocation-test-{%d}", time.Now().UnixNano()),
		Redis:  configtypes.Redis{Address: []string{addr}},
	}
	open := func(t *testing.T, kind Kind) Store {
		t.Helper()
		s, err := NewRedis(cfg, kind)
		require.NoError(t, err)
		t.Cleanup(s.Close)
		return s
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		for _, kind := range []Kind{Invalidate, Block} {
			s, err := NewRedis(cfg, kind)
			if !assert.NoError(t, err) {
				continue
			}
			redis := s.(*redisStore)
			for _, key := range redis.keys {
				err := redis.shard.RunOp(func(client rueidis.Client) rueidis.RedisResult {
					return client.Do(ctx, client.B().Del().Key(key).Build())
				}).Error()
				assert.NoError(t, err)
			}
			redis.Close()
		}
	})
	exerciseDurableStore(t, open)
	exerciseStorageCapacity(t, open, func(t *testing.T, s Store) {
		t.Helper()
		redis := s.(*redisStore)
		seed := rueidis.NewLuaScriptNoSha(`
for i = 1, tonumber(ARGV[1]) do
    redis.call('HSET', KEYS[1], tostring(i), '')
end
return 1
`)
		err := redis.shard.RunOp(func(client rueidis.Client) rueidis.RedisResult {
			return seed.Exec(t.Context(), client, redis.keys[:1], []string{strconv.Itoa(maxEntries - 1)})
		}).Error()
		require.NoError(t, err)
	})
}

func TestRevocationPostgresStorage(t *testing.T) {
	addr := storageTestAddress(t, "CEDRAZEKA_TEST_REVOCATION_POSTGRES_PORT")
	dsn := "postgres://postgres:revocation-test@" + addr + "/postgres?sslmode=disable"
	db, err := pgx.Connect(t.Context(), dsn)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, db.Close(context.Background())) })
	schema := fmt.Sprintf("revocation_test_%d", time.Now().UnixNano())
	name := pgx.Identifier{schema}.Sanitize()
	_, err = db.Exec(t.Context(), "CREATE SCHEMA "+name)
	require.NoError(t, err)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, err := db.Exec(ctx, "DROP SCHEMA "+name+" CASCADE")
		assert.NoError(t, err)
	})
	open := func(t *testing.T, kind Kind) Store {
		t.Helper()
		s, err := NewPostgres(t.Context(), dsn+"&search_path="+schema, kind)
		require.NoError(t, err)
		t.Cleanup(s.Close)
		return s
	}
	exerciseDurableStore(t, open)
	exerciseStorageCapacity(t, open, func(t *testing.T, s Store) {
		t.Helper()
		_, err := s.(*postgresStore).pool.Exec(t.Context(), `
INSERT INTO cedrazeka_access_rules (kind, subject, channel, issued_before, expires)
SELECT 'block', convert_to(i::text, 'UTF8'), ''::bytea, 0, 0 FROM generate_series(1, $1::integer) AS i
`, maxEntries-1)
		require.NoError(t, err)
	})
}

func storageTestAddress(t *testing.T, name string) string {
	t.Helper()
	port := os.Getenv(name)
	if port == "" {
		t.Skip("requires a disposable local backend")
	}
	n, err := strconv.Atoi(port)
	require.NoError(t, err)
	require.Positive(t, n)
	require.LessOrEqual(t, n, 65535)
	return net.JoinHostPort("127.0.0.1", port)
}

func exerciseDurableStore(t *testing.T, open func(*testing.T, Kind) Store) {
	t.Helper()
	writer := open(t, Invalidate)
	reader := open(t, Invalidate)
	cutoff := Rule{Kind: Invalidate, Subject: "user\x00", Channel: "private:a", Before: math.MaxInt64}
	session := Rule{Kind: Invalidate, Subject: cutoff.Subject, Before: 42, Expires: time.Now().Add(2 * time.Second).Unix()}
	require.NoError(t, writer.Write(t.Context(), cutoff, false))
	require.NoError(t, writer.Write(t.Context(), session, false))
	writer.Close()
	writer = open(t, Invalidate)

	// A stale write from a different instance must preserve both cutoff and TTL.
	stale := cutoff
	stale.Before--
	stale.Expires = time.Now().Add(time.Hour).Unix()
	require.NoError(t, reader.Write(t.Context(), stale, false))
	snapshot, err := writer.Load(t.Context(), Invalidate)
	require.NoError(t, err)
	cutoffKey := Key{Subject: cutoff.Subject, Channel: cutoff.Channel}
	require.Equal(t, cutoff, snapshot[cutoffKey])
	require.Equal(t, session, snapshot[Key{Subject: session.Subject}])

	require.EventuallyWithT(t, func(c *assert.CollectT) {
		snapshot, err := reader.Load(t.Context(), Invalidate)
		require.NoError(c, err)
		require.Equal(c, map[Key]Rule{cutoffKey: cutoff}, snapshot)
	}, 4*time.Second, 20*time.Millisecond)

	require.NoError(t, writer.Write(t.Context(), cutoff, true))
	snapshot, err = reader.Load(t.Context(), Invalidate)
	require.NoError(t, err)
	require.Empty(t, snapshot)
}

func exerciseStorageCapacity(t *testing.T, open func(*testing.T, Kind) Store, seed func(*testing.T, Store)) {
	t.Helper()
	writer := open(t, Block)
	reader := open(t, Block)
	seed(t, writer)
	type result struct {
		rule Rule
		err  error
	}
	results := make(chan result, 2)
	ready := make(chan struct{})
	for i, store := range []Store{writer, reader} {
		rule := Rule{Kind: Block, Subject: fmt.Sprintf("contender-%d", i)}
		go func() {
			<-ready
			results <- result{rule: rule, err: store.Write(t.Context(), rule, false)}
		}()
	}
	close(ready)
	first, second := <-results, <-results
	if first.err != nil {
		first, second = second, first
	}
	require.NoError(t, first.err)
	require.ErrorIs(t, second.err, ErrCapacity)
	require.NoError(t, reader.Write(t.Context(), first.rule, false))
	require.NoError(t, writer.Write(t.Context(), first.rule, true))
	require.NoError(t, reader.Write(t.Context(), second.rule, false))
}
