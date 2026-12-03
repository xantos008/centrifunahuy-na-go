// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

// Package channelstate manages Redis presence for namespaces with preview
// channel state notifications. All changes to one channel share a Redis slot.
package channelstate

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"strconv"
	"sync"
	"time"

	"github.com/centrifugal/centrifuge"
	"github.com/redis/rueidis"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
	"github.com/xantos008/centrifunahuy-na-go/internal/proxyproto"
	"github.com/xantos008/centrifunahuy-na-go/internal/redisshard"
)

type Options struct {
	// ObserveQueueLag receives Redis observations from the partition consumer.
	ObserveQueueLag   func(partition int, milliseconds int64, available bool)
	Redis             configtypes.Redis
	Prefix            string
	TTL, VacatedDelay time.Duration
	Partitions        int
	Enabled           func(string) bool
	Fallback          centrifuge.PresenceManager
	Notify            func(context.Context, []*proxyproto.ChannelEvent) error
}

//go:embed presence.lua
var presenceSource string

const queueLimit = 4096
const batchSize = 64

type partition struct {
	index int
	shard *redisshard.RedisShard
	key   string
}

func (p partition) exec(ctx context.Context, script *rueidis.Lua, keys, args []string) rueidis.RedisResult {
	return p.shard.RunOp(func(c rueidis.Client) rueidis.RedisResult { return script.Exec(ctx, c, keys, args) })
}

type Manager struct {
	opts      Options
	parts     []partition
	shards    []*redisshard.RedisShard
	ctx       context.Context
	cancel    context.CancelFunc
	closeOnce sync.Once
	presence  *rueidis.Lua
}

func New(opts Options) (*Manager, error) {
	if opts.TTL == 0 {
		opts.TTL = time.Minute
	}
	if opts.Partitions <= 0 || opts.Partitions > 1024 ||
		opts.TTL < time.Millisecond || opts.VacatedDelay < 0 ||
		opts.Enabled == nil || opts.Notify == nil || opts.Fallback == nil {
		return nil, errors.New("invalid channel state options")
	}
	shards, err := redisshard.BuildRedisShards(opts.Redis)
	if err != nil {
		return nil, err
	}
	if len(shards) == 0 {
		return nil, errors.New("channel state requires a Redis shard")
	}
	ctx, cancel := context.WithCancel(context.Background())
	m := &Manager{opts: opts, shards: shards, ctx: ctx, cancel: cancel, presence: rueidis.NewLuaScriptNoSha(presenceSource)}
	for i := range opts.Partitions {
		m.parts = append(m.parts, partition{index: i, shard: shards[i%len(shards)], key: fmt.Sprintf("%s.channel_state.{cs%d}.", opts.Prefix, i)})
	}
	return m, nil
}

func (m *Manager) Close(context.Context) error {
	m.closeOnce.Do(func() {
		m.cancel()
		for _, shard := range m.shards {
			shard.Close()
		}
	})
	return nil
}

func (m *Manager) membership(ch, op, id string, info []byte) rueidis.RedisResult {
	idx := crc32.ChecksumIEEE([]byte(ch)) % uint32(len(m.parts))
	p := m.parts[idx]
	keys := []string{p.key + "info." + ch, p.key + "members." + ch, p.key + "due", p.key + "events"}
	args := []string{
		op, ch, id,
		strconv.FormatInt(m.opts.TTL.Milliseconds(), 10),
		strconv.FormatInt(m.opts.VacatedDelay.Milliseconds(), 10),
		string(info), strconv.Itoa(queueLimit),
	}
	return p.exec(m.ctx, m.presence, keys, args)
}

func (m *Manager) AddPresence(ch, id string, info *centrifuge.ClientInfo) error {
	if !m.opts.Enabled(ch) {
		return m.opts.Fallback.AddPresence(ch, id, info)
	}
	raw, err := json.Marshal(info)
	if err != nil {
		return err
	}
	return m.membership(ch, "add", id, raw).Error()
}

func (m *Manager) RemovePresence(ch, id, user string) error {
	if !m.opts.Enabled(ch) {
		return m.opts.Fallback.RemovePresence(ch, id, user)
	}
	return m.membership(ch, "remove", id, nil).Error()
}

func (m *Manager) Presence(ch string) (map[string]*centrifuge.ClientInfo, error) {
	if !m.opts.Enabled(ch) {
		return m.opts.Fallback.Presence(ch)
	}
	rows, err := m.membership(ch, "read", "", nil).AsStrMap()
	if err != nil {
		return nil, err
	}
	out := make(map[string]*centrifuge.ClientInfo, len(rows))
	for id, raw := range rows {
		info := new(centrifuge.ClientInfo)
		if err := json.Unmarshal([]byte(raw), info); err != nil {
			return nil, errors.New("invalid channel state presence entry")
		}
		out[id] = info
	}
	return out, nil
}

func (m *Manager) PresenceStats(ch string) (centrifuge.PresenceStats, error) {
	if !m.opts.Enabled(ch) {
		return m.opts.Fallback.PresenceStats(ch)
	}
	entries, err := m.Presence(ch)
	if err != nil {
		return centrifuge.PresenceStats{}, err
	}
	users := make(map[string]struct{})
	for _, entry := range entries {
		users[entry.UserID] = struct{}{}
	}
	return centrifuge.PresenceStats{NumClients: len(entries), NumUsers: len(users)}, nil
}
