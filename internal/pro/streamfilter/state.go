// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

// Package streamfilter applies subscription filters to direct proxy writes,
// which bypass the Centrifuge broker's filtered delivery path.
package streamfilter

import (
	"errors"
	"slices"
	"strings"
	"sync"

	"github.com/centrifugal/centrifuge"
	"github.com/quagmt/udecimal"
)

type predicate func(map[string]string) bool

// Check validates a filter before other fields from the same refresh are committed.
func Check(server *centrifuge.FilterNode) error {
	count := 0
	_, err := compile(server, 1, &count)
	return err
}

// State belongs to a single direct stream, including when it starts unfiltered.
type State struct {
	mu      sync.RWMutex
	matches predicate
}

func New(server *centrifuge.FilterNode) (*State, error) {
	s := new(State)
	if err := s.Update(server); err != nil {
		return nil, err
	}
	return s, nil
}

// Update installs a complete validated rule. A refresh with no rule keeps the
// existing one, including during simultaneous deliveries.
func (s *State) Update(server *centrifuge.FilterNode) error {
	if server == nil {
		return nil
	}
	count := 0
	next, err := compile(server, 1, &count)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.matches = next
	s.mu.Unlock()
	return nil
}

// Deliver keeps the rule stable until the write has been queued. After Update
// returns, no subsequent write can be admitted by the previous rule.
func (s *State) Deliver(tags map[string]string, write func()) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.matches == nil || s.matches(tags) {
		write()
	}
}

var errInvalid = errors.New("invalid direct stream tags filter")

func compile(n *centrifuge.FilterNode, depth int, count *int) (predicate, error) {
	if n == nil || depth > 64 || *count >= 1024 {
		return nil, errInvalid
	}
	*count = *count + 1
	if n.Op == "" {
		if len(n.Nodes) > 0 {
			return nil, errInvalid
		}
		return leaf(n)
	}
	if len(n.Nodes) == 0 || len(n.Nodes) > 1024-*count {
		return nil, errInvalid
	}
	switch n.Op {
	case "not":
		if len(n.Nodes) != 1 {
			return nil, errInvalid
		}
		child, err := compile(n.Nodes[0], depth+1, count)
		if err != nil {
			return nil, err
		}
		return func(tags map[string]string) bool { return !child(tags) }, nil
	case "and", "or":
		all := n.Op == "and"
		children := make([]predicate, 0, len(n.Nodes))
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
		return nil, errInvalid
	}
}

func leaf(n *centrifuge.FilterNode) (predicate, error) {
	key, value, op := n.Key, n.Val, n.Cmp
	switch op {
	case "ex", "nex":
		if value != "" || len(n.Vals) > 0 {
			return nil, errInvalid
		}
		return func(tags map[string]string) bool {
			_, exists := tags[key]
			return exists == (op == "ex")
		}, nil
	case "in", "nin":
		if key == "" || value != "" || len(n.Vals) == 0 {
			return nil, errInvalid
		}
		values := slices.Clone(n.Vals)
		return func(tags map[string]string) bool { return slices.Contains(values, tags[key]) == (op == "in") }, nil
	}
	if key == "" || value == "" || len(n.Vals) > 0 {
		return nil, errInvalid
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
		return nil, errInvalid
	}
}
