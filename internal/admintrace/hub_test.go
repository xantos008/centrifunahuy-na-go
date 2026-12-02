// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package admintrace

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/centrifugal/centrifuge"
	"github.com/centrifugal/protocol"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestBoundedTraceSubscriptions(t *testing.T) {
	h := New()
	defer h.Close()
	sub, err := h.Subscribe("channel", "chat", "event.direction == 'out' && event.code == 0")
	require.NoError(t, err)
	user, err := h.Subscribe("user", "alice", "")
	require.NoError(t, err)
	e := Event{User: "alice", Channel: "chat", Type: "push_publication", Direction: "out"}
	for range queueSize + 1 {
		h.Emit(e)
	}
	require.EqualValues(t, 2, h.Dropped())
	got := <-sub.Events
	require.False(t, got.Time.IsZero())
	require.True(t, sub.Match(got))
	require.False(t, sub.Match(Event{Direction: "in"}))
	require.True(t, user.Match(<-user.Events))
	user.Close()
	user.Close()
	for range maxStreams - 1 {
		_, err = h.Subscribe("user", "other", "")
		require.NoError(t, err)
	}
	_, err = h.Subscribe("user", "more", "")
	require.ErrorIs(t, err, ErrCapacity)
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for range 100 {
				h.Emit(e)
			}
		})
	}
	h.Close()
	wg.Wait()
	_, err = h.Subscribe("user", "other", "")
	require.ErrorIs(t, err, ErrClosed)
	select {
	case <-sub.Done():
	default:
		t.Fatal("shutdown left stream open")
	}
}

func TestTraceProjection(t *testing.T) {
	cmd := &protocol.Command{Id: 1, Subscribe: &protocol.SubscribeRequest{Channel: "chat", Token: "fixture-secret", Data: []byte("opaque-data")}}
	kind, channel := commandType(cmd)
	e := Event{Type: kind.String(), Channel: channel, ID: cmd.Id}
	raw, err := json.Marshal(e)
	require.NoError(t, err)
	require.Contains(t, string(raw), "subscribe")
	require.NotContains(t, string(raw), "secret")
	require.NotContains(t, string(raw), "opaque")
	h := New()
	defer h.Close()
	s, err := h.Subscribe("channel", "chat", "")
	require.NoError(t, err)
	h.Emit(Event{Channel: "other"})
	h.Emit(Event{Channel: "chat", User: strings.Repeat("x", maxIdentifier+1)})
	require.Empty(t, s.Events)
}

func TestRemoteTraceLease(t *testing.T) {
	node, err := centrifuge.New(centrifuge.Config{})
	require.NoError(t, err)
	h := New()
	defer h.Close()
	c := &clusterRelay{node: node, hub: h, peers: make(map[string]lease)}
	p := pollRequest{Owner: uuid.NewString(), Session: uuid.NewString(), Kind: "user", Entity: "one"}
	poll := func() centrifuge.SurveyReply {
		b, err := json.Marshal(p)
		require.NoError(t, err)
		return c.respond(node, b)
	}
	first := poll()
	require.Zero(t, first.Code)
	require.Empty(t, first.Data)
	h.Emit(Event{User: "two"})
	h.Emit(Event{User: "one", Direction: "out", Node: node.ID()})
	reply := poll()
	require.Zero(t, reply.Code)
	var events []Event
	require.NoError(t, json.Unmarshal(reply.Data, &events))
	require.Len(t, events, 1)
	require.Equal(t, "one", events[0].User)
	require.Empty(t, poll().Data)
	p.Entity = "two"
	require.NotZero(t, poll().Code)
	p.Entity = "one"
	p.Release = true
	originalOwner := p.Owner
	p.Owner = uuid.NewString()
	require.NotZero(t, poll().Code)
	p.Owner = originalOwner
	require.Zero(t, poll().Code)
	require.Empty(t, c.peers)
	require.Zero(t, h.active.Load())
	p.Owner = node.ID()
	require.Empty(t, poll().Data)
}

func FuzzTraceSelector(f *testing.F) {
	f.Add("channel", "chat", "event.direction == 'out'")
	f.Add("user", "", "")
	f.Add("user", "one", "event.missing != 4")
	f.Fuzz(func(t *testing.T, kind, entity, filter string) {
		h := New()
		defer h.Close()
		s, err := h.Subscribe(kind, entity, filter)
		if err != nil {
			return
		}
		e := Event{User: entity, Channel: entity, Direction: "out", Time: time.Now()}
		h.Emit(e)
		s.Match(e)
	})
}

func BenchmarkTraceEmit(b *testing.B) {
	for _, tc := range []struct {
		name   string
		active bool
	}{{"idle", false}, {"matching", true}} {
		b.Run(tc.name, func(b *testing.B) {
			h := New()
			defer h.Close()
			if tc.active {
				s, err := h.Subscribe("channel", "room", "")
				require.NoError(b, err)
				go func() {
					for range s.Events {
					}
				}()
			}
			e := Event{Channel: "room", User: "test", Type: "push_publication", Direction: "out"}
			b.ReportAllocs()
			for b.Loop() {
				h.Emit(e)
			}
		})
	}
}
