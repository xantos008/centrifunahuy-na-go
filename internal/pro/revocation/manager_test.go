// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package revocation

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/centrifugal/centrifuge"
	"github.com/stretchr/testify/require"
)

func TestRevocationAdmission(t *testing.T) {
	node, err := centrifuge.New(centrifuge.Config{})
	require.NoError(t, err)
	m := New(node, map[Kind]Store{Token: nil, Invalidate: nil}, nil)
	node.OnSurvey(func(e centrifuge.SurveyEvent, cb centrifuge.SurveyCallback) { cb(m.Handle(e.Data)) })
	require.NoError(t, node.Run())
	t.Cleanup(func() { require.NoError(t, node.Shutdown(context.Background())) })
	change := func(r Rule) error { return m.Apply(t.Context(), r, false) }
	require.ErrorIs(t, change(Rule{Kind: Invalidate, Before: 42}), ErrInvalid)
	require.ErrorIs(t, change(Rule{Kind: Block, Subject: "a"}), ErrInvalid)
	require.NoError(t, change(Rule{Kind: Invalidate, Subject: "a", Before: 42}))
	require.NoError(t, change(Rule{Kind: Token, Subject: "revoked"}))
	for _, tc := range []struct {
		user, channel, uid string
		issued             int64
		present, reject    bool
	}{
		{"a", "", "", 0, false, false}, {"a", "", "", 0, true, true}, {"a", "", "", 41, true, true}, {"a", "", "", 42, true, false},
		{"a", "channel", "", 41, true, false}, {"b", "", "", 41, true, false}, {"b", "channel", "revoked", 0, false, true},
	} {
		got, err := m.Revoked(tc.user, tc.channel, tc.uid, tc.issued, tc.present)
		require.NoError(t, err)
		require.Equal(t, tc.reject, got, tc)
	}
}

type snapshotStore struct {
	Store
	rules map[Key]Rule
	err   error
}

func (s *snapshotStore) Load(context.Context, Kind) (map[Key]Rule, error) { return s.rules, s.err }

func TestDurableRecovery(t *testing.T) {
	key := Key{Subject: "a"}
	s := &snapshotStore{rules: map[Key]Rule{key: {Kind: Block, Subject: "a"}}}
	m := New(nil, map[Kind]Store{Block: s}, nil)
	_, err := m.Blocked("a")
	require.ErrorIs(t, err, ErrUnavailable)
	require.NoError(t, m.Load(t.Context()))
	blocked, err := m.Blocked("a")
	require.NoError(t, err)
	require.True(t, blocked)
	s.err = context.DeadlineExceeded
	require.ErrorIs(t, m.Load(t.Context()), context.DeadlineExceeded)
	_, err = m.Blocked("other")
	require.ErrorIs(t, err, ErrUnavailable)
	s.err = nil
	s.rules[key] = Rule{Kind: Token, Subject: "a"}
	require.ErrorIs(t, m.Load(t.Context()), ErrInvalid)
	_, err = m.Blocked("other")
	require.ErrorIs(t, err, ErrUnavailable)
	delete(s.rules, key)
	require.NoError(t, m.Load(t.Context()))
	blocked, err = m.Blocked("a")
	require.NoError(t, err)
	require.False(t, blocked)
}

func TestMemoryMergeAfterExpiry(t *testing.T) {
	makeChange := func(stamp, before, expires int64) change {
		return change{Rule: Rule{Kind: Invalidate, Subject: "a", Before: before, Expires: expires}, Node: "node", Stamp: stamp * int64(time.Second), KeepUntil: expires}
	}
	older := makeChange(1, 10, 0)
	newer := makeChange(2, 20, 5)
	// A disconnected peer can return with the permanent rule after the replacement expired.
	for _, order := range [][]change{{older, newer}, {newer, older}} {
		r := newReplica()
		for _, e := range order {
			require.NoError(t, r.put(e, 3))
		}
		r.prune(6)
		require.NoError(t, r.put(older, 6))
		require.Equal(t, newer.Rule, r.get(Key{Subject: "a"}))
		fresh := makeChange(7, 8, 12)
		require.NoError(t, r.put(fresh, 7))
		require.Equal(t, fresh.Rule, r.get(Key{Subject: "a"}))
	}
	r := newReplica()
	require.NoError(t, r.put(newer, 3))
	r.prune(6)
	require.Zero(t, r.count)
}

func TestMemorySnapshotsPaginate(t *testing.T) {
	m := New(nil, map[Kind]Store{Block: nil}, nil)
	tab := m.tables[Block]
	const bucket = 0
	var subjects []string
	for i := 0; len(subjects) < pageSize+2; i++ {
		key := Key{Subject: fmt.Sprint(i)}
		if bucketFor(key) != bucket {
			continue
		}
		subjects = append(subjects, key.Subject)
		require.NoError(t, tab.memory.put(change{Rule: Rule{Kind: Block, Subject: key.Subject}, Stamp: 1, Node: "n"}, 0))
	}
	var got []string
	for offset := 0; offset < len(subjects); offset += pageSize {
		reply := m.snapshotReply(tab, message{Action: "bucket", Kind: Block, Bucket: bucket, Offset: offset})
		require.Zero(t, reply.Code)
		var page []change
		require.NoError(t, json.Unmarshal(reply.Data, &page))
		require.LessOrEqual(t, len(page), pageSize)
		for _, e := range page {
			got = append(got, e.Subject)
		}
	}
	require.ElementsMatch(t, subjects, got)
}

func FuzzMemorySurvey(f *testing.F) {
	f.Add([]byte(`{"action":"apply","kind":"invalidate","event":{"kind":"invalidate","subject":"a","before":1,"node":"n","stamp":1}}`))
	f.Add([]byte(`{"action":"bucket","kind":"invalidate","bucket":-1}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		m := New(nil, map[Kind]Store{Invalidate: nil}, nil)
		reply := m.Handle(data)
		if reply.Code != 0 {
			require.Zero(t, m.tables[Invalidate].memory.count)
		}
	})
}
