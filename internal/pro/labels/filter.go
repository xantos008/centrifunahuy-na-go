// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package labels

import (
	"github.com/centrifugal/centrifuge"

	"github.com/xantos008/centrifunahuy-na-go/internal/apiproto"
	"github.com/xantos008/centrifunahuy-na-go/internal/pro/tagfilter"
)

// CompileFilter validates an API filter and prepares it for both cluster control
// messages and local connection listings. An absent filter returns nil for both.
func CompileFilter(node *apiproto.FilterNode) (*centrifuge.FilterNode, func(map[string]string) bool, error) {
	if node == nil {
		return nil, nil, nil
	}
	remaining := tagfilter.MaxNodes
	filter, err := convertFilter(node, 1, &remaining)
	if err != nil {
		return nil, nil, err
	}
	match, err := tagfilter.Compile(filter)
	if err != nil {
		return nil, nil, err
	}
	return filter, match, nil
}

func convertFilter(node *apiproto.FilterNode, depth int, remaining *int) (*centrifuge.FilterNode, error) {
	if node == nil || depth > tagfilter.MaxDepth || *remaining < 1 {
		return nil, tagfilter.ErrInvalid
	}
	*remaining -= 1
	// Membership comparisons are linear in their list length in the cluster
	// matcher. Count them toward the same work budget as filter nodes.
	if len(node.Vals) > *remaining {
		return nil, tagfilter.ErrInvalid
	}
	*remaining -= len(node.Vals)
	if len(node.Nodes) > *remaining {
		return nil, tagfilter.ErrInvalid
	}
	if node.Op != "" && (node.Key != "" || node.Cmp != "" || node.Val != "" || len(node.Vals) != 0) {
		return nil, tagfilter.ErrInvalid
	}
	filter := &centrifuge.FilterNode{
		Op:   node.Op,
		Key:  node.Key,
		Cmp:  node.Cmp,
		Val:  node.Val,
		Vals: node.Vals,
	}
	if len(node.Nodes) > 0 {
		filter.Nodes = make([]*centrifuge.FilterNode, len(node.Nodes))
		for i, child := range node.Nodes {
			converted, err := convertFilter(child, depth+1, remaining)
			if err != nil {
				return nil, err
			}
			filter.Nodes[i] = converted
		}
	}
	return filter, nil
}
