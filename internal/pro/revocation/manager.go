// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

// Package revocation maintains the local admission rules and distributes
// mutations through the same controller that manages the serving nodes.
package revocation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/centrifugal/centrifuge"
	"github.com/rs/zerolog/log"
)

type Kind string

const (
	Block      Kind = "block"
	Token      Kind = "token"
	Invalidate Kind = "invalidate"
	Op              = "cedrazeka.revocation.v1"
	maxEntries      = 65536
)

var kinds = [...]Kind{Block, Token, Invalidate}
var (
	ErrCapacity    = errors.New("revocation capacity exceeded")
	ErrInvalid     = errors.New("invalid revocation rule")
	ErrUnavailable = errors.New("revocation state unavailable")
)

type Key struct{ Subject, Channel string }
type Rule struct {
	Kind    Kind   `json:"kind"`
	Subject string `json:"subject"`
	Channel string `json:"channel,omitempty"`
	Before  int64  `json:"before,omitempty"`
	Expires int64  `json:"expires,omitempty"`
}

func (r Rule) valid(remove bool) bool {
	if r.Subject == "" || len(r.Subject) > 1024 || len(r.Channel) > 1024 || r.Expires < 0 {
		return false
	}
	switch r.Kind {
	case Block, Token:
		return r.Channel == "" && r.Before == 0 && (!remove || r.Kind == Block && r.Expires == 0)
	case Invalidate:
		return !remove && r.Before > 0
	}
	return false
}

type Store interface {
	Write(context.Context, Rule, bool) error
	Load(context.Context, Kind) (map[Key]Rule, error)
	Close()
}
type table struct {
	store Store
	// Serialize durable loads through publication of their results.
	reloadMu sync.Mutex
	mu       sync.RWMutex
	rules    map[Key]Rule
	ready    bool
	memory   *replica
}
type Manager struct {
	node     *centrifuge.Node
	tables   map[Kind]*table // immutable after construction
	onChange func(Rule)
	requests chan struct{}
	incoming chan struct{}
	clockMu  sync.Mutex
	clock    int64
}

func New(node *centrifuge.Node, stores map[Kind]Store, onChange func(Rule)) *Manager {
	m := &Manager{node: node, tables: make(map[Kind]*table), onChange: onChange, requests: make(chan struct{}, 16), incoming: make(chan struct{}, 16)}
	for k, s := range stores {
		t := &table{store: s}
		if s == nil {
			t.ready = true
			t.memory = newReplica()
		}
		m.tables[k] = t
	}
	return m
}
func (m *Manager) Enabled(k Kind) bool { return m != nil && m.tables[k] != nil }
func (m *Manager) lookup(kind Kind, key Key) (Rule, error) {
	if !m.Enabled(kind) {
		return Rule{}, nil
	}
	t := m.tables[kind]
	t.mu.RLock()
	defer t.mu.RUnlock()
	if !t.ready {
		return Rule{}, ErrUnavailable
	}
	r := t.rules[key]
	if t.memory != nil {
		r = t.memory.get(key)
	}
	if r.Expires != 0 && r.Expires <= time.Now().Unix() {
		return Rule{}, nil
	}
	return r, nil
}
func (m *Manager) Blocked(user string) (bool, error) {
	r, err := m.lookup(Block, Key{Subject: user})
	return r.Kind == Block, err
}
func (m *Manager) Revoked(user, channel, uid string, issued int64, hasIssuedAt bool) (bool, error) {
	if uid != "" {
		r, err := m.lookup(Token, Key{Subject: uid})
		if err != nil || r.Kind == Token {
			return r.Kind == Token, err
		}
	}
	if hasIssuedAt {
		r, err := m.lookup(Invalidate, Key{user, channel})
		return r.Kind == Invalidate && issued < r.Before, err
	}
	return false, nil
}
func (m *Manager) load(ctx context.Context, k Kind) error {
	t := m.tables[k]
	t.reloadMu.Lock()
	defer t.reloadMu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	rules, err := t.store.Load(ctx, k)
	if err == nil {
		for key, rule := range rules {
			if rule.Kind != k || !rule.valid(false) || key != (Key{rule.Subject, rule.Channel}) {
				err = ErrInvalid
				break
			}
		}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.ready = err == nil
	if err == nil {
		t.rules = rules
	}
	return err
}
func (m *Manager) Load(ctx context.Context) error {
	for _, k := range kinds {
		if t := m.tables[k]; t != nil && t.store != nil {
			if err := m.load(ctx, k); err != nil {
				return fmt.Errorf("load %s rules: %w", k, err)
			}
		}
	}
	return nil
}

type message struct {
	Action string  `json:"action"`
	Kind   Kind    `json:"kind"`
	Event  *change `json:"event,omitempty"`
	Bucket int     `json:"bucket,omitempty"`
	Offset int     `json:"offset,omitempty"`
}

func (m *Manager) send(ctx context.Context, req message, to string) (map[string]centrifuge.SurveyResult, error) {
	data, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	replies, err := m.node.Survey(ctx, Op, data, to)
	if err != nil {
		return nil, err
	}
	for _, r := range replies {
		switch r.Code {
		case 0:
		case 4:
			return nil, ErrCapacity
		default:
			return nil, ErrUnavailable
		}
	}
	return replies, nil
}
func (m *Manager) Apply(ctx context.Context, r Rule, remove bool) error {
	if !r.valid(remove) || !m.Enabled(r.Kind) || r.Expires != 0 && r.Expires <= time.Now().Unix() {
		return ErrInvalid
	}
	select {
	case m.requests <- struct{}{}:
		defer func() { <-m.requests }()
	default:
		return ErrCapacity
	}
	t := m.tables[r.Kind]
	event := change{Rule: r, Removed: remove}
	if t.store != nil {
		writeCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
		err := t.store.Write(writeCtx, r, remove)
		cancel()
		if err != nil {
			return err
		}
	} else {
		m.clockMu.Lock()
		m.clock = max(m.clock+1, time.Now().UnixNano())
		event.Stamp = m.clock
		m.clockMu.Unlock()
		event.Node = m.node.ID()
		event.KeepUntil = r.Expires
	}
	_, err := m.send(ctx, message{Action: "apply", Kind: r.Kind, Event: &event}, "")
	return err
}

// Handle runs a single request from a trusted cluster node. Its payload is
// bounded independently of the public API request.
func (m *Manager) Handle(data []byte) centrifuge.SurveyReply {
	var req message
	if len(data) > 32<<10 || json.Unmarshal(data, &req) != nil || !m.Enabled(req.Kind) {
		return centrifuge.SurveyReply{Code: 1}
	}
	select {
	case m.incoming <- struct{}{}:
		defer func() { <-m.incoming }()
	default:
		return centrifuge.SurveyReply{Code: 4}
	}
	t := m.tables[req.Kind]
	if req.Action != "apply" {
		return m.snapshotReply(t, req)
	}
	e := req.Event
	if e == nil || e.Kind != req.Kind || !e.valid(e.Removed) {
		return centrifuge.SurveyReply{Code: 1}
	}
	if t.store != nil {
		if e.Stamp != 0 || m.load(context.Background(), req.Kind) != nil {
			return centrifuge.SurveyReply{Code: 1}
		}
	} else {
		if !e.validMemory() {
			return centrifuge.SurveyReply{Code: 1}
		}
		if err := m.merge(t, *e); err != nil {
			return centrifuge.SurveyReply{Code: 4}
		}
	}
	if m.onChange != nil {
		m.onChange(e.Rule)
	}
	return centrifuge.SurveyReply{}
}
func (m *Manager) Run(ctx context.Context) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			for _, k := range kinds {
				t := m.tables[k]
				if t == nil {
					continue
				}
				var err error
				if t.store == nil {
					err = m.syncMemory(ctx, k, t)
				} else {
					err = m.load(ctx, k)
				}
				if err != nil && ctx.Err() == nil {
					log.Error().Str("feature", string(k)).Msg("could not reconcile access revocation state")
				}
			}
		}
	}
}

func (m *Manager) SyncMemory(ctx context.Context) error {
	for _, k := range kinds {
		if t := m.tables[k]; t != nil && t.memory != nil {
			if err := m.syncMemory(ctx, k, t); err != nil {
				return err
			}
		}
	}
	return nil
}
