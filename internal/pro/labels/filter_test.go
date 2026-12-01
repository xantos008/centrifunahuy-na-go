// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package labels

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/xantos008/centrifunahuy-na-go/internal/apiproto"
	"github.com/xantos008/centrifunahuy-na-go/internal/pro/tagfilter"
)

func TestCompileFilter(t *testing.T) {
	filter, match, err := CompileFilter(nil)
	require.NoError(t, err)
	require.Nil(t, filter)
	require.Nil(t, match)

	filter, match, err = CompileFilter(&apiproto.FilterNode{Op: "and", Nodes: []*apiproto.FilterNode{
		{Key: "region", Cmp: "in", Vals: []string{"eu", "apac"}},
		{Key: "build", Cmp: "gte", Val: "10.5"},
		{Op: "not", Nodes: []*apiproto.FilterNode{{Key: "disabled", Cmp: "ex"}}},
	}})
	require.NoError(t, err)
	require.Equal(t, "and", filter.Op)
	require.True(t, match(map[string]string{"region": "eu", "build": "10.50"}))
	require.False(t, match(map[string]string{"region": "eu", "build": "2.0"}))
	require.False(t, match(map[string]string{"region": "apac", "build": "3.0.0"}))
	require.False(t, match(map[string]string{"region": "apac", "build": "12", "disabled": ""}))
	require.False(t, match(nil))
}

func TestCompileFilterValidation(t *testing.T) {
	for name, filter := range map[string]*apiproto.FilterNode{
		"empty":        {},
		"no children":  {Op: "and"},
		"nil child":    {Op: "not", Nodes: []*apiproto.FilterNode{nil}},
		"unknown op":   {Op: "unknown", Nodes: []*apiproto.FilterNode{{Key: "region", Cmp: "ex"}}},
		"logical leaf": {Op: "not", Key: "region", Nodes: []*apiproto.FilterNode{{Key: "region", Cmp: "ex"}}},
		"leaf nodes":   {Key: "region", Cmp: "ex", Nodes: []*apiproto.FilterNode{{Key: "region", Cmp: "ex"}}},
		"missing key":  {Cmp: "eq", Val: "eu"},
		"missing val":  {Key: "region", Cmp: "eq"},
		"missing vals": {Key: "region", Cmp: "in"},
	} {
		t.Run(name, func(t *testing.T) {
			node, match, err := CompileFilter(filter)
			require.Error(t, err)
			require.Nil(t, node)
			require.Nil(t, match)
		})
	}
}

func TestCompileFilterBounds(t *testing.T) {
	deep := &apiproto.FilterNode{Key: "region", Cmp: "eq", Val: "eu"}
	for i := 1; i < tagfilter.MaxDepth; i++ {
		deep = &apiproto.FilterNode{Op: "not", Nodes: []*apiproto.FilterNode{deep}}
	}
	_, _, err := CompileFilter(deep)
	require.NoError(t, err)
	_, _, err = CompileFilter(&apiproto.FilterNode{Op: "not", Nodes: []*apiproto.FilterNode{deep}})
	require.Error(t, err)

	membership := &apiproto.FilterNode{Key: "region", Cmp: "in", Vals: make([]string, tagfilter.MaxNodes-1)}
	_, _, err = CompileFilter(membership)
	require.NoError(t, err)
	membership.Vals = append(membership.Vals, "extra")
	_, _, err = CompileFilter(membership)
	require.Error(t, err)
}

func FuzzCompileFilter(f *testing.F) {
	f.Add(`{"op":"not","nodes":[null]}`)
	f.Add(`{"key":"build","cmp":"gte","val":"10.5"}`)
	f.Add(`{"op":"and","nodes":[{"key":"region","cmp":"in","vals":["eu","apac"]},{"key":"disabled","cmp":"nex"}]}`)
	f.Fuzz(func(t *testing.T, data string) {
		var filter apiproto.FilterNode
		if err := json.Unmarshal([]byte(data), &filter); err != nil {
			return
		}
		node, match, err := CompileFilter(&filter)
		if err != nil {
			require.Nil(t, node)
			require.Nil(t, match)
			return
		}
		require.NotNil(t, node)
		require.NotNil(t, match)
		match(map[string]string{"region": "eu", "build": "12"})
	})
}
