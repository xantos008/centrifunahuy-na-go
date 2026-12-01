// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package streamfilter

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/centrifugal/centrifuge"
	"github.com/stretchr/testify/require"
)

func delivered(s *State, tags map[string]string) bool {
	received := false
	s.Deliver(tags, func() { received = true })
	return received
}

func TestDirectFilterComparisons(t *testing.T) {
	for _, tc := range []struct {
		cmp, value string
		vals       []string
		yes, no    map[string]string
	}{
		{"eq", "v", nil, map[string]string{"k": "v"}, nil},
		{"neq", "v", nil, nil, map[string]string{"k": "v"}},
		{"in", "", []string{"", "v"}, nil, map[string]string{"k": "vv"}},
		{"nin", "", []string{"v"}, nil, map[string]string{"k": "v"}},
		{"ex", "", nil, map[string]string{"k": ""}, nil},
		{"nex", "", nil, nil, map[string]string{"k": ""}},
		{"sw", "pre", nil, map[string]string{"k": "prefix"}, nil},
		{"ew", "fix", nil, map[string]string{"k": "prefix"}, nil},
		{"ct", "efi", nil, map[string]string{"k": "prefix"}, nil},
		{"gt", "9007199254740992", nil, map[string]string{"k": "9007199254740993"}, map[string]string{"k": "err"}},
		{"gte", "0.20", nil, map[string]string{"k": "0.2"}, nil},
		{"lt", "1.01", nil, map[string]string{"k": "1.001"}, map[string]string{"k": "one"}},
		{"lte", "1.01", nil, map[string]string{"k": "1.01"}, map[string]string{"k": "2"}},
	} {
		t.Run(tc.cmp, func(t *testing.T) {
			s, err := New(&centrifuge.FilterNode{Key: "k", Cmp: tc.cmp, Val: tc.value, Vals: tc.vals})
			require.NoError(t, err)
			require.True(t, delivered(s, tc.yes))
			require.False(t, delivered(s, tc.no))
		})
	}
}

func TestRefreshRetainsDirectFilter(t *testing.T) {
	s, err := New(nil)
	require.NoError(t, err)
	a := &centrifuge.FilterNode{Key: "k", Cmp: "eq", Val: "a"}
	b := &centrifuge.FilterNode{Key: "k", Cmp: "eq", Val: "b"}
	require.NoError(t, s.Update(&centrifuge.FilterNode{Op: "and", Nodes: []*centrifuge.FilterNode{
		{Op: "or", Nodes: []*centrifuge.FilterNode{a, b}}, {Op: "not", Nodes: []*centrifuge.FilterNode{b}},
	}}))
	for _, bad := range []*centrifuge.FilterNode{{Op: "not"}, {Op: "or", Nodes: []*centrifuge.FilterNode{nil}}, {Cmp: "in", Key: "k"}, {Cmp: "undefined"}, {Cmp: "eq", Key: "k"}} {
		require.Error(t, s.Update(bad))
	}
	require.NoError(t, s.Update(nil))
	require.True(t, delivered(s, map[string]string{"k": "a"}))
	require.False(t, delivered(s, map[string]string{"k": "b"}))
	require.NoError(t, s.Update(b))
	require.False(t, delivered(s, map[string]string{"k": "a"}))
	require.True(t, delivered(s, map[string]string{"k": "b"}))
}

func FuzzDirectStreamFilter(f *testing.F) {
	for _, seed := range []string{`{"op":"not","nodes":[null]}`, `{"key":"k","cmp":"ex"}`, `{"key":"k","cmp":"gt","val":"0.001"}`} {
		f.Add(seed, "1")
	}
	f.Fuzz(func(t *testing.T, raw, tag string) {
		var rule centrifuge.FilterNode
		if json.Unmarshal([]byte(raw), &rule) != nil {
			return
		}
		s, err := New(&rule)
		if err != nil {
			return
		}
		values := map[string]string{"k": tag}
		first := delivered(s, values)
		if err := s.Update(nil); err != nil || delivered(s, values) != first {
			t.Fatal("empty refresh changed filter")
		}
	})
}

func BenchmarkDirectStreamFilter(b *testing.B) {
	for _, active := range []bool{false, true} {
		b.Run(fmt.Sprintf("filtered=%t", active), func(b *testing.B) {
			var rule *centrifuge.FilterNode
			if active {
				rule = &centrifuge.FilterNode{Key: "team", Cmp: "eq", Val: "ops"}
			}
			s, _ := New(rule)
			tags := map[string]string{"team": "ops"}
			for b.Loop() {
				s.Deliver(tags, func() {})
			}
		})
	}
}
