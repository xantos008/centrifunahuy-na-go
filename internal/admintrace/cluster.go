// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package admintrace

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/centrifugal/centrifuge"
	"github.com/google/uuid"
	"github.com/xantos008/centrifunahuy-na-go/internal/survey"
)

const tracePoll = "admin.trace.poll.v1"

// Two identifiers of up to 255 bytes can each expand sixfold through JSON
// escaping. The remaining fields are fixed protocol names, UUIDs and numbers.
const maxBatchBytes = queueSize * (2*maxIdentifier*6 + 512)

type pollRequest struct {
	Owner   string
	Session string
	Kind    string
	Entity  string
	Release bool
}

type lease struct {
	owner string
	sub   *Subscription
	until time.Time
}

// A requesting operator holds a short lease on each peer. Only active
// selectors cross the control plane; frames are copied into bounded queues
// locally and peer batches are pulled outside client and broker callbacks.
type clusterRelay struct {
	hub     *Hub
	node    *centrifuge.Node
	ctx     context.Context
	cancel  context.CancelFunc
	mu      sync.Mutex
	peers   map[string]lease
	workers sync.WaitGroup
	slots   chan struct{}
}

func (h *Hub) AttachCluster(node *centrifuge.Node, caller *survey.Caller) {
	ctx, cancel := context.WithCancel(context.Background())
	c := &clusterRelay{hub: h, node: node, ctx: ctx, cancel: cancel, peers: make(map[string]lease), slots: make(chan struct{}, maxStreams)}
	h.cluster = c
	caller.Register(tracePoll, c.respond)
	c.workers.Go(func() {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-ticker.C:
				c.mu.Lock()
				for id, l := range c.peers {
					if !l.until.After(now) {
						l.sub.Close()
						delete(c.peers, id)
					}
				}
				c.mu.Unlock()
			}
		}
	})
}

func (c *clusterRelay) respond(_ *centrifuge.Node, data []byte) centrifuge.SurveyReply {
	var p pollRequest
	if len(data) > 2048 || json.Unmarshal(data, &p) != nil || !validSelector(p.Kind, p.Entity) || uuid.Validate(p.Owner) != nil || uuid.Validate(p.Session) != nil {
		return centrifuge.SurveyReply{Code: survey.InvalidRequest}
	}
	if p.Owner == c.node.ID() {
		return centrifuge.SurveyReply{}
	}
	c.mu.Lock()
	l, ok := c.peers[p.Session]
	if ok && (l.owner != p.Owner || l.sub.kind != p.Kind || l.sub.entity != p.Entity) {
		c.mu.Unlock()
		return centrifuge.SurveyReply{Code: survey.InvalidRequest}
	}
	if p.Release {
		if ok {
			l.sub.Close()
			delete(c.peers, p.Session)
		}
		c.mu.Unlock()
		return centrifuge.SurveyReply{}
	}
	if !ok {
		sub, err := c.hub.add(p.Kind, p.Entity, nil)
		if err != nil {
			c.mu.Unlock()
			return centrifuge.SurveyReply{Code: survey.InternalError}
		}
		l.sub = sub
		l.owner = p.Owner
	}
	l.until = time.Now().Add(4 * time.Second)
	c.peers[p.Session] = l
	c.mu.Unlock()

	n := len(l.sub.queue)
	if n == 0 {
		return centrifuge.SurveyReply{}
	}
	batch := make([]Event, 0, n)
	for range n {
		select {
		case e, open := <-l.sub.Events:
			if open {
				batch = append(batch, e)
			}
		default:
		}
	}
	b, err := json.Marshal(batch)
	if err != nil {
		return centrifuge.SurveyReply{Code: survey.InternalError}
	}
	return centrifuge.SurveyReply{Data: b}
}

func (c *clusterRelay) start(s *Subscription) error {
	c.mu.Lock()
	if c.ctx.Err() != nil {
		c.mu.Unlock()
		return ErrClosed
	}
	select {
	case c.slots <- struct{}{}:
	default:
		c.mu.Unlock()
		return ErrCapacity
	}
	c.workers.Add(1)
	c.mu.Unlock()
	p := pollRequest{Owner: c.node.ID(), Session: uuid.NewString(), Kind: s.kind, Entity: s.entity}
	data, _ := json.Marshal(p)
	poll := func() {
		ctx, cancel := context.WithTimeout(c.ctx, time.Second)
		defer cancel()
		results, err := c.node.Survey(ctx, tracePoll, data, "")
		// Keep replies from available peers when another node times out.
		incomplete := err != nil
		for node, r := range results {
			if r.Code != 0 || len(r.Data) > maxBatchBytes {
				incomplete = true
				continue
			}
			if node == p.Owner || len(r.Data) == 0 {
				continue
			}
			var events []Event
			if json.Unmarshal(r.Data, &events) != nil || len(events) > queueSize {
				incomplete = true
				continue
			}
			c.hub.mu.RLock()
			if _, open := c.hub.subs[s]; open {
				for _, e := range events {
					if e.Node == node && s.accepts(e) {
						s.offer(e)
					}
				}
			}
			c.hub.mu.RUnlock()
		}
		if incomplete {
			c.hub.incomplete.Add(1)
		}
	}
	// Register interest before the HTTP handler sends the response headers.
	poll()
	go func() {
		defer c.workers.Done()
		defer func() { <-c.slots }()
		ticker := time.NewTicker(250 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-s.done:
				if c.ctx.Err() == nil {
					p.Release = true
					release, _ := json.Marshal(p)
					ctx, cancel := context.WithTimeout(c.ctx, time.Second)
					_, _ = c.node.Survey(ctx, tracePoll, release, "") // peers also expire if unreachable
					cancel()
				}
				return
			case <-c.ctx.Done():
				return
			case <-ticker.C:
				poll()
			}
		}
	}()
	return nil
}

func (c *clusterRelay) close() {
	c.mu.Lock()
	c.cancel()
	c.mu.Unlock()
	c.workers.Wait()
}
