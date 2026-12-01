// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package userstatus

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"hash/fnv"
	"strconv"
	"time"

	"github.com/redis/rueidis"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
	"github.com/xantos008/centrifunahuy-na-go/internal/redisshard"
)

const (
	MaxUsers      = 1000
	MaxUserBytes  = 1024
	MaxStateBytes = 1024
)

var ErrInvalidUsers = errors.New("invalid user status users")
var errInvalidState = errors.New("invalid user status state")

type Status struct {
	User   string
	Active int64
	Online int64
	State  string
}

// Store keeps one expiring hash per user. Each mutation is atomic for its
// user, while bulk operations can partially apply on infrastructure failures.
type Store struct {
	shards       []*redisshard.RedisShard
	prefix       string
	expireMillis string
	timeout      time.Duration
}

func New(redis configtypes.RedisPrefixed, ttl time.Duration) (*Store, error) {
	if ttl < time.Millisecond {
		return nil, errors.New("user status expiration must be at least one millisecond")
	}
	shards, err := redisshard.BuildRedisShards(redis.Redis)
	if err != nil {
		return nil, err
	}
	if len(shards) == 0 {
		return nil, errors.New("user status requires a Redis address")
	}
	timeout := redis.IOTimeout.ToDuration()
	if timeout <= 0 {
		timeout = 4 * time.Second
	}
	return &Store{
		shards:       shards,
		prefix:       redis.Prefix + ".user_status.",
		expireMillis: strconv.FormatInt(ttl.Milliseconds(), 10),
		timeout:      timeout,
	}, nil
}

func (s *Store) Close(context.Context) error {
	for _, shard := range s.shards {
		shard.Close()
	}
	return nil
}

func ValidUser(user string) bool {
	return len(user) > 0 && len(user) <= MaxUserBytes
}

func ValidateUsers(users []string) error {
	if len(users) == 0 || len(users) > MaxUsers {
		return ErrInvalidUsers
	}
	for _, user := range users {
		if !ValidUser(user) {
			return ErrInvalidUsers
		}
	}
	return nil
}

// Use Redis time so nodes sharing a backend agree on update order. The
// active timestamp changes only on explicit status updates.
var updateScript = rueidis.NewLuaScriptNoSha(`
local now = redis.call('TIME')[1]
if ARGV[1] == '1' then
    redis.call('HSET', KEYS[1], 'active', now, 'online', now)
    if ARGV[3] ~= '' then
        redis.call('HSET', KEYS[1], 'state', ARGV[3])
    end
else
    redis.call('HSET', KEYS[1], 'online', now)
end
return redis.call('PEXPIRE', KEYS[1], ARGV[2])
`)

func (s *Store) Update(ctx context.Context, users []string, state string) error {
	if len(state) > MaxStateBytes {
		return errInvalidState
	}
	return s.update(ctx, users, true, state)
}

func (s *Store) UpdateOnline(ctx context.Context, users []string) error {
	return s.update(ctx, users, false, "")
}

func (s *Store) update(ctx context.Context, users []string, active bool, state string) error {
	if err := ValidateUsers(users); err != nil {
		return err
	}
	mode := "0"
	if active {
		mode = "1"
	}
	return s.run(ctx, users, func(ctx context.Context, client rueidis.Client, keys []string) []rueidis.RedisResult {
		cmds := make([]rueidis.LuaExec, len(keys))
		args := []string{mode, s.expireMillis, state}
		for i, key := range keys {
			cmds[i] = rueidis.LuaExec{Keys: []string{key}, Args: args}
		}
		return updateScript.ExecMulti(ctx, client, cmds...)
	}, nil)
}

func (s *Store) Get(ctx context.Context, users []string) ([]Status, error) {
	if err := ValidateUsers(users); err != nil {
		return nil, err
	}
	statuses := make([]Status, len(users))
	for i, user := range users {
		statuses[i].User = user
	}
	err := s.run(ctx, users, func(ctx context.Context, client rueidis.Client, keys []string) []rueidis.RedisResult {
		cmds := make([]rueidis.Completed, len(keys))
		for i, key := range keys {
			cmds[i] = client.B().Hmget().Key(key).Field("active", "online", "state").Build()
		}
		return client.DoMulti(ctx, cmds...)
	}, func(i int, result rueidis.RedisResult) error {
		fields, err := result.AsStrSlice()
		if err != nil {
			return err
		}
		active, err := parseTimestamp(fields[0])
		if err != nil {
			return err
		}
		online, err := parseTimestamp(fields[1])
		if err != nil {
			return err
		}
		statuses[i].Active = active
		statuses[i].Online = online
		statuses[i].State = fields[2]
		return nil
	})
	if err != nil {
		return nil, err
	}
	return statuses, nil
}

func parseTimestamp(value string) (int64, error) {
	if value == "" {
		return 0, nil
	}
	return strconv.ParseInt(value, 10, 64)
}

func (s *Store) Delete(ctx context.Context, users []string) error {
	if err := ValidateUsers(users); err != nil {
		return err
	}
	return s.run(ctx, users, func(ctx context.Context, client rueidis.Client, keys []string) []rueidis.RedisResult {
		cmds := make([]rueidis.Completed, len(keys))
		for i, key := range keys {
			cmds[i] = client.B().Del().Key(key).Build()
		}
		return client.DoMulti(ctx, cmds...)
	}, nil)
}

func (s *Store) run(ctx context.Context, users []string,
	exec func(context.Context, rueidis.Client, []string) []rueidis.RedisResult,
	read func(int, rueidis.RedisResult) error,
) error {
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	type batch struct {
		keys    []string
		indices []int
	}
	batches := make(map[int]*batch)
	for i, user := range users {
		shard := shardIndex(user, len(s.shards))
		b := batches[shard]
		if b == nil {
			b = &batch{}
			batches[shard] = b
		}
		digest := sha256.Sum256([]byte(user))
		b.keys = append(b.keys, s.prefix+hex.EncodeToString(digest[:]))
		b.indices = append(b.indices, i)
	}
	for shard, b := range batches {
		results := s.shards[shard].RunMulti(func(client rueidis.Client) []rueidis.RedisResult {
			return exec(ctx, client, b.keys)
		})
		for i, result := range results {
			if err := result.Error(); err != nil {
				return err
			}
			if read != nil {
				if err := read(b.indices[i], result); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// Use jump consistent hashing over the configured shard order.
func shardIndex(user string, count int) int {
	if count == 1 {
		return 0
	}
	hash := fnv.New64a()
	_, _ = hash.Write([]byte(user))
	key := hash.Sum64()
	var current, next int64
	for next < int64(count) {
		current = next
		key = key*2862933555777941757 + 1
		next = int64(float64(current+1) * (float64(1<<31) / float64((key>>33)+1)))
	}
	return int(current)
}
