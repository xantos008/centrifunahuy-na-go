// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package ratelimit

import (
	"context"
	"crypto/sha256"
	"errors"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/centrifugal/centrifuge"
	"github.com/centrifugal/protocol"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
)

type RedisStore interface {
	Allow(context.Context, string, []configtypes.RateLimitBucket) (bool, error)
}

type Manager struct {
	connection, user, distributed *layer
	errorLimit                    *rule
	errorDry                      bool
	users                         users
	store                         RedisStore
	hits                          *prometheus.CounterVec
	storeErrors                   prometheus.Counter
	resolveNamespace              func(string) (string, bool)
	labelNamespace                bool
}

func New(cfg configtypes.ClientRateLimit, store RedisStore, namespace string, registry prometheus.Registerer, resolve func(string) (string, bool), labelNamespace bool) (*Manager, error) {
	c, u, d, e := &cfg.ClientCommand, &cfg.UserCommand, &cfg.RedisUserCommand, &cfg.ClientError
	if !c.Enabled && !u.Enabled && !d.Enabled && !e.Enabled {
		return nil, nil
	}
	if d.Enabled && store == nil {
		return nil, errors.New("distributed operation rate limits require a Redis store")
	}
	m := &Manager{
		connection:  newLayer("client_command", c.Enabled, c.DryRun, c.Total, c.Default, c.Command, c.RPC),
		user:        newLayer("user_command", u.Enabled, u.DryRun, u.Total, u.Default, u.Command, u.RPC),
		distributed: newLayer("redis_user_command", d.Enabled, d.DryRun, configtypes.RateLimitPolicy{}, d.Default, d.Command, d.RPC),
		store:       store, resolveNamespace: resolve, labelNamespace: labelNamespace, errorDry: e.DryRun,
	}
	if e.Enabled {
		m.errorLimit = newRule("error", e.Total)
	}
	m.hits = prometheus.NewCounterVec(prometheus.CounterOpts{Namespace: namespace, Name: "rate_limit_client_over_limit_count", Help: "Client operations exceeding a configured rate limit."}, []string{"layer", "command", "namespace", "dry_run"})
	if err := registry.Register(m.hits); err != nil {
		return nil, err
	}
	if d.Enabled {
		m.storeErrors = prometheus.NewCounter(prometheus.CounterOpts{Namespace: namespace, Name: "rate_limit_redis_errors_total", Help: "Failed distributed client rate limit checks."})
		if err := registry.Register(m.storeErrors); err != nil {
			return nil, err
		}
	}
	return m, nil
}

// Per-connection buckets live exactly as long as the authenticated client context.
// Never allocate maps keyed by a client-supplied method, channel or command id.
type sessionKey struct{}

type session struct {
	user            [32]byte
	authenticated   bool
	mu              sync.Mutex
	balances        map[*rule]*balance
	disconnectAfter atomic.Uint32
	disconnectSent  atomic.Bool
}

func (s *session) allow(r *rule) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	b := s.balances[r]
	if b == nil {
		if s.balances == nil {
			s.balances = make(map[*rule]*balance)
		}
		b = &balance{}
		s.balances[r] = b
	}
	return b.allow(time.Now(), r)
}

func (m *Manager) Connect(ctx context.Context, user string) (context.Context, error) {
	s := &session{authenticated: user != ""}
	if s.authenticated && (m.user != nil || m.distributed != nil) {
		s.user = sha256.Sum256([]byte(user))
	}
	if err := m.check(ctx, s, operation{name: "connect"}, 0); err != nil {
		return nil, err
	}
	return context.WithValue(ctx, sessionKey{}, s), nil
}

type operation struct{ name, channel, method string }

func command(cmd *protocol.Command) operation {
	switch {
	case cmd == nil:
		return operation{}
	case cmd.Connect != nil:
		return operation{name: "connect"}
	case cmd.Ping != nil:
		return operation{}
	case cmd.Subscribe != nil:
		return operation{name: "subscribe", channel: cmd.Subscribe.Channel}
	case cmd.Unsubscribe != nil:
		return operation{name: "unsubscribe", channel: cmd.Unsubscribe.Channel}
	case cmd.Publish != nil:
		p := cmd.Publish
		name := "publish"
		if p.Type == 1 {
			if p.Removed {
				name = "map_remove"
			} else {
				name = "map_publish"
			}
		}
		return operation{name: name, channel: p.Channel}
	case cmd.Presence != nil:
		return operation{name: "presence", channel: cmd.Presence.Channel}
	case cmd.PresenceStats != nil:
		return operation{name: "presence_stats", channel: cmd.PresenceStats.Channel}
	case cmd.History != nil:
		return operation{name: "history", channel: cmd.History.Channel}
	case cmd.Rpc != nil:
		return operation{name: "rpc", method: cmd.Rpc.Method}
	case cmd.Send != nil:
		return operation{}
	case cmd.Refresh != nil:
		return operation{name: "refresh"}
	case cmd.SubRefresh != nil:
		sub := cmd.SubRefresh
		name := "sub_refresh"
		switch sub.Type {
		case 1:
			name = "track"
		case 2:
			name = "untrack"
		}
		return operation{name: name, channel: sub.Channel}
	default:
		return operation{}
	}
}

func (m *Manager) Read(c *centrifuge.Client, e centrifuge.CommandReadEvent) error {
	op := command(e.Command)
	if op.name == "" || op.name == "connect" {
		return nil
	}
	ctx := c.Context()
	s, _ := ctx.Value(sessionKey{}).(*session)
	if s == nil {
		return nil
	}
	return m.check(ctx, s, op, e.Command.Id)
}

func (m *Manager) check(ctx context.Context, s *session, op operation, id uint32) error {
	scope := op.method
	namespace := ""
	if op.channel != "" {
		ns, keyed := m.resolveNamespace(op.channel)
		scope = ns
		if m.labelNamespace {
			namespace = ns
		}
		// On stream subscriptions centrifuge dispatches typed sub_refresh
		// frames as ordinary refreshes. Only shared poll uses track/untrack.
		if !keyed && (op.name == "untrack" || op.name == "track") {
			op.name = "sub_refresh"
		}
	}
	cleanup := op.name == "unsubscribe" || op.name == "untrack"
	if m.connection != nil && op.name != "connect" {
		r, label := m.connection.resolve(op.name, scope)
		allowed := r == nil || s.allow(r)
		if !allowed && cleanup && !m.connection.dry && m.errorExceeded(s, namespace) {
			s.disconnectAfter.CompareAndSwap(0, id)
		}
		if (allowed || cleanup) && m.connection.total != nil && !s.allow(m.connection.total) {
			allowed = false
		}
		if !allowed && m.hit(m.connection, label, namespace) && !cleanup {
			return centrifuge.ErrorTooManyRequests
		}
	}
	if !s.authenticated {
		return nil
	}
	if m.user != nil {
		r, label := m.user.resolve(op.name, scope)
		allowed := r == nil || m.users.allow(s.user, r)
		if (allowed || cleanup) && m.user.total != nil && !m.users.allow(s.user, m.user.total) {
			allowed = false
		}
		if !allowed && m.hit(m.user, label, namespace) && !cleanup {
			return centrifuge.ErrorTooManyRequests
		}
	}
	if m.distributed != nil && !cleanup {
		r, label := m.distributed.resolve(op.name, scope)
		if r != nil {
			ok, err := m.store.Allow(ctx, string(s.user[:])+r.key, r.buckets)
			if err != nil {
				m.storeErrors.Inc()
				if !m.distributed.dry {
					return centrifuge.ErrorInternal
				}
			} else if !ok && m.hit(m.distributed, label, namespace) {
				return centrifuge.ErrorTooManyRequests
			}
		}
	}
	return nil
}

func (m *Manager) hit(l *layer, label, namespace string) bool {
	m.hits.WithLabelValues(l.name, label, namespace, strconv.FormatBool(l.dry)).Inc()
	return !l.dry
}

func (m *Manager) errorExceeded(s *session, namespace string) bool {
	if m.errorLimit == nil || s.allow(m.errorLimit) {
		return false
	}
	m.hits.WithLabelValues("client_error", "error", namespace, strconv.FormatBool(m.errorDry)).Inc()
	return !m.errorDry
}

func (m *Manager) Processed(c *centrifuge.Client, e centrifuge.CommandProcessedEvent) {
	if m.errorLimit == nil || e.Command == nil {
		return
	}
	s, _ := c.Context().Value(sessionKey{}).(*session)
	if s == nil || s.disconnectSent.Load() {
		return
	}
	// Only the completed cleanup can release a pending disconnect. An
	// asynchronous RPC can finish with the same client-supplied command ID.
	cleanup := e.Command.Unsubscribe != nil || (e.Command.SubRefresh != nil && e.Command.SubRefresh.Type == 2)
	disconnect := cleanup && e.Command.Id != 0 && s.disconnectAfter.Load() == e.Command.Id
	if !disconnect && e.Reply != nil && e.Reply.Error != nil && e.Reply.Error.Code != centrifuge.ErrorInternal.Code {
		ns := ""
		if ch := command(e.Command).channel; m.labelNamespace && ch != "" {
			ns, _ = m.resolveNamespace(ch)
		}
		disconnect = m.errorExceeded(s, ns)
	}
	if disconnect && s.disconnectSent.CompareAndSwap(false, true) {
		c.Disconnect(centrifuge.DisconnectTooManyErrors)
	}
}

func (m *Manager) PruneUsers(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			for i := range m.users {
				s := &m.users[i]
				s.mu.Lock()
				s.prune(now, usersPerShard)
				s.mu.Unlock()
			}
		}
	}
}
