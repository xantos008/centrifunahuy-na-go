// Modified by the Cedrazeka authors, 2026. See NOTICE.

package proxyproto

import (
	"slices"

	"github.com/centrifugal/centrifuge"
)

func DisconnectFromProto(s *Disconnect) *centrifuge.Disconnect {
	return &centrifuge.Disconnect{
		Code:   s.Code,
		Reason: s.Reason,
	}
}

func ErrorFromProto(s *Error) *centrifuge.Error {
	return &centrifuge.Error{
		Code:      s.Code,
		Message:   s.Message,
		Temporary: s.Temporary,
	}
}

// FilterNodeFromProto converts the proxy expression for validation and matching
// by Centrifuge. Nil children are retained so validation can reject them.
func FilterNodeFromProto(node *FilterNode) *centrifuge.FilterNode {
	if node == nil {
		return nil
	}
	filter := &centrifuge.FilterNode{
		Op:   node.Op,
		Key:  node.Key,
		Cmp:  node.Cmp,
		Val:  node.Val,
		Vals: slices.Clone(node.Vals),
	}
	if len(node.Nodes) > 0 {
		filter.Nodes = make([]*centrifuge.FilterNode, len(node.Nodes))
		for i, child := range node.Nodes {
			filter.Nodes[i] = FilterNodeFromProto(child)
		}
	}
	return filter
}
