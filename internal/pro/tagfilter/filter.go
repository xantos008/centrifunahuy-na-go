// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

// Package tagfilter compiles FilterNode predicates over string maps.
package tagfilter

import (
	"errors"
	"slices"
	"strings"

	"github.com/centrifugal/centrifuge"
	"github.com/quagmt/udecimal"
)

const (
	// MaxDepth includes the root at depth one.
	MaxDepth = 64
	// MaxNodes caps the size of the expression tree.
	MaxNodes = 1024
)

// Predicate reports whether the supplied string map matches a compiled filter.
type Predicate func(map[string]string) bool

// ErrInvalid indicates an invalid or oversized filter.
var ErrInvalid = errors.New("invalid filter")

// Compile validates the expression and prepares it for repeated matching.
func Compile(node *centrifuge.FilterNode) (Predicate, error) {
	count := 0
	return compile(node, 1, &count)
}

func compile(n *centrifuge.FilterNode, depth int, count *int) (Predicate, error) {
	if n == nil || depth > MaxDepth || *count >= MaxNodes {
		return nil, ErrInvalid
	}
	*count = *count + 1
	if n.Op == "" {
		if len(n.Nodes) > 0 {
			return nil, ErrInvalid
		}
		return leaf(n)
	}
	if len(n.Nodes) == 0 || len(n.Nodes) > MaxNodes-*count {
		return nil, ErrInvalid
	}
	switch n.Op {
	case "not":
		if len(n.Nodes) != 1 {
			return nil, ErrInvalid
		}
		child, err := compile(n.Nodes[0], depth+1, count)
		if err != nil {
			return nil, err
		}
		return func(tags map[string]string) bool { return !child(tags) }, nil
	case "and", "or":
		all := n.Op == "and"
		children := make([]Predicate, 0, len(n.Nodes))
		for _, node := range n.Nodes {
			child, err := compile(node, depth+1, count)
			if err != nil {
				return nil, err
			}
			children = append(children, child)
		}
		return func(tags map[string]string) bool {
			for _, child := range children {
				if child(tags) != all {
					return !all
				}
			}
			return all
		}, nil
	default:
		return nil, ErrInvalid
	}
}

func leaf(n *centrifuge.FilterNode) (Predicate, error) {
	key, value, op := n.Key, n.Val, n.Cmp
	switch op {
	case "ex", "nex":
		if value != "" || len(n.Vals) > 0 {
			return nil, ErrInvalid
		}
		return func(tags map[string]string) bool {
			_, exists := tags[key]
			return exists == (op == "ex")
		}, nil
	case "in", "nin":
		if key == "" || value != "" || len(n.Vals) == 0 {
			return nil, ErrInvalid
		}
		values := slices.Clone(n.Vals)
		return func(tags map[string]string) bool { return slices.Contains(values, tags[key]) == (op == "in") }, nil
	}
	if key == "" || value == "" || len(n.Vals) > 0 {
		return nil, ErrInvalid
	}
	switch op {
	case "eq", "neq":
		return func(tags map[string]string) bool {
			actual, exists := tags[key]
			return (exists && actual == value) == (op == "eq")
		}, nil
	case "ct", "sw", "ew":
		compare := strings.Contains
		if op == "sw" {
			compare = strings.HasPrefix
		} else if op == "ew" {
			compare = strings.HasSuffix
		}
		return func(tags map[string]string) bool { return compare(tags[key], value) }, nil
	case "lt", "lte", "gt", "gte":
		bound, err := udecimal.Parse(value)
		if err != nil {
			return func(map[string]string) bool { return false }, nil
		}
		return func(tags map[string]string) bool {
			actual, err := udecimal.Parse(tags[key])
			if err != nil {
				return false
			}
			cmp := actual.Cmp(bound)
			switch op {
			case "lt":
				return cmp < 0
			case "lte":
				return cmp <= 0
			case "gt":
				return cmp > 0
			default:
				return cmp >= 0
			}
		}, nil
	default:
		return nil, ErrInvalid
	}
}
