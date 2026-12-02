// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package admintrace

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/common/types"
)

const (
	maxStreams    = 32
	queueSize     = 64
	maxIdentifier = 255
)

var (
	ErrCapacity = errors.New("trace capacity reached")
	ErrInvalid  = errors.New("invalid trace selector or filter")
	ErrClosed   = errors.New("trace hub closed")
	traceEnv    = sync.OnceValues(func() (*cel.Env, error) {
		return cel.NewEnv(cel.Variable("event", cel.MapType(cel.StringType, cel.DynType)), cel.CrossTypeNumericComparisons(true))
	})
)

// Event is an allowlist shared by the wire hooks, cluster and HTTP stream.
// Opaque data, tokens, headers, error messages and application labels cannot enter it.
type Event struct {
	Time      time.Time `json:"time"`
	Type      string    `json:"type"`
	Direction string    `json:"direction"`
	User      string    `json:"user,omitempty"`
	Channel   string    `json:"channel,omitempty"`
	Client    string    `json:"client,omitempty"`
	Node      string    `json:"node,omitempty"`
	ID        uint32    `json:"id,omitempty"`
	Code      uint32    `json:"code,omitempty"`
}

type Hub struct {
	compiling  chan struct{}
	mu         sync.RWMutex
	subs       map[*Subscription]struct{}
	active     atomic.Int32
	drops      atomic.Uint64
	incomplete atomic.Uint64
	closed     bool
	cluster    *clusterRelay // attached before serving
}

type Subscription struct {
	Events       <-chan Event
	queue        chan Event
	done         chan struct{}
	hub          *Hub
	kind, entity string
	filter       cel.Program
}

func New() *Hub {
	return &Hub{subs: make(map[*Subscription]struct{}), compiling: make(chan struct{}, 4)}
}

func validSelector(kind, entity string) bool {
	return (kind == "user" || kind == "channel") && entity != "" && len(entity) <= maxIdentifier && utf8.ValidString(entity) && strings.IndexFunc(entity, unicode.IsControl) < 0
}

func (h *Hub) Subscribe(kind, entity, filter string) (*Subscription, error) {
	if !validSelector(kind, entity) || len(filter) > 4096 {
		return nil, ErrInvalid
	}
	program, err := h.compileFilter(filter)
	if err != nil {
		return nil, err
	}
	s, err := h.add(kind, entity, program)
	if err == nil && h.cluster != nil {
		if err := h.cluster.start(s); err != nil {
			s.Close()
			return nil, err
		}
	}
	return s, err
}

// Compilation is bounded independently of the stream cap, which also
// protects servers receiving many invalid filters at once.
func (h *Hub) compileFilter(filter string) (cel.Program, error) {
	if filter == "" {
		return nil, nil
	}
	select {
	case h.compiling <- struct{}{}:
		defer func() { <-h.compiling }()
	default:
		return nil, ErrCapacity
	}
	env, err := traceEnv()
	if err != nil {
		return nil, err
	}
	ast, issues := env.Compile(filter)
	if issues.Err() != nil || !ast.OutputType().IsExactType(cel.BoolType) {
		return nil, ErrInvalid
	}
	program, err := env.Program(ast, cel.CostLimit(1000), cel.InterruptCheckFrequency(1))
	if err != nil {
		return nil, ErrInvalid
	}
	return program, nil
}

func (h *Hub) add(kind, entity string, program cel.Program) (*Subscription, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return nil, ErrClosed
	}
	if len(h.subs) >= maxStreams {
		return nil, ErrCapacity
	}
	q := make(chan Event, queueSize)
	s := &Subscription{Events: q, queue: q, done: make(chan struct{}), hub: h, kind: kind, entity: entity, filter: program}
	h.subs[s] = struct{}{}
	h.active.Add(1)
	return s, nil
}

// Match runs on the stream reader, outside the realtime delivery path.
func (s *Subscription) Match(e Event) bool {
	if s.filter == nil {
		return true
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	v, _, err := s.filter.ContextEval(ctx, map[string]any{"event": map[string]any{
		"type": e.Type, "direction": e.Direction, "user": e.User, "channel": e.Channel, "client": e.Client,
		"id": int64(e.ID), "code": int64(e.Code), "node": e.Node, "time": e.Time,
	}})
	return err == nil && ctx.Err() == nil && v == types.True
}

func (s *Subscription) Done() <-chan struct{} { return s.done }

func (s *Subscription) Close() {
	s.hub.mu.Lock()
	defer s.hub.mu.Unlock()
	s.hub.remove(s)
}

func (h *Hub) remove(s *Subscription) {
	if _, ok := h.subs[s]; !ok {
		return
	}
	delete(h.subs, s)
	h.active.Add(-1)
	close(s.done)
	close(s.queue)
}

func (s *Subscription) offer(e Event) {
	select {
	case s.queue <- e:
	default:
		s.hub.drops.Add(1)
	}
}

func (s *Subscription) accepts(e Event) bool {
	return s.kind == "user" && s.entity == e.User || s.kind == "channel" && s.entity == e.Channel
}

func (h *Hub) Emit(e Event) {
	if h.active.Load() == 0 {
		return
	}
	// IDs come from operators or verified clients. Do not retain oversized
	// identifiers supplied by configurable channel/token policies.
	if len(e.User) > maxIdentifier || len(e.Channel) > maxIdentifier || len(e.Client) > maxIdentifier {
		return
	}
	if e.Time.IsZero() {
		e.Time = time.Now().UTC()
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	for s := range h.subs {
		if s.accepts(e) {
			s.offer(e)
		}
	}
}

func (h *Hub) IncompletePolls() uint64 { return h.incomplete.Load() }

func (h *Hub) Dropped() uint64 { return h.drops.Load() }

func (h *Hub) Close() {
	h.mu.Lock()
	h.closed = true
	for s := range h.subs {
		h.remove(s)
	}
	h.mu.Unlock()
	if h.cluster != nil {
		h.cluster.close()
	}
}
