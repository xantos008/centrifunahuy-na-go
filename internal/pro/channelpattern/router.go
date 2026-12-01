// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package channelpattern

import (
	"fmt"
	"slices"
	"strings"
)

// Router is built during config validation and read concurrently after publication.
type Router struct{ root node }

type node struct {
	static   map[string]*node
	variable []edge // longest literal prefix first
	route    *Pattern
}

type edge struct {
	prefix string
	child  *node
}

type capture struct {
	index  int
	prefix string
	name   string
}

type Pattern struct {
	Namespace string
	captures  []capture
}

// Vars extracts named values from a channel already matched to this pattern.
// The returned map belongs to the caller.
func (p *Pattern) Vars(channel string) map[string]string {
	if p == nil || len(p.captures) == 0 {
		return nil
	}
	vars := make(map[string]string, len(p.captures))
	next := 0
	index := 0
	for segment := range strings.SplitSeq(strings.TrimPrefix(channel, "/"), "/") {
		c := p.captures[next]
		if c.index == index {
			value, ok := strings.CutPrefix(segment, c.prefix)
			if !ok || value == "" {
				return nil
			}
			vars[c.name] = value
			next++
			if next == len(p.captures) {
				return vars
			}
		}
		index++
	}
	return nil
}

// Add registers a route and rejects ambiguous routes of the same shape.
func (r *Router) Add(namespace, path string) (*Pattern, error) {
	if !strings.HasPrefix(path, "/") || strings.Contains(path, "//") || strings.Contains(path, "*") {
		return nil, fmt.Errorf("pattern %q must start with / and cannot contain // or *", path)
	}
	for i := range len(path) {
		if path[i] > 127 {
			return nil, fmt.Errorf("pattern %q must be ASCII", path)
		}
	}
	p := &Pattern{Namespace: namespace}
	n := &r.root
	index := 0
	for segment := range strings.SplitSeq(path[1:], "/") {
		prefix, name, variable := strings.Cut(segment, ":")
		if variable {
			if name == "" {
				return nil, fmt.Errorf("pattern %q has an unnamed variable", path)
			}
			for _, c := range p.captures {
				if c.name == name {
					return nil, fmt.Errorf("pattern %q repeats variable %q", path, name)
				}
			}
			p.captures = append(p.captures, capture{index: index, prefix: prefix, name: name})
			n = n.variableChild(prefix)
		} else {
			if n.static == nil {
				n.static = make(map[string]*node)
			}
			if n.static[segment] == nil {
				n.static[segment] = new(node)
			}
			n = n.static[segment]
		}
		index++
	}
	if n.route != nil {
		return nil, fmt.Errorf("pattern %q conflicts with namespace %q", path, n.route.Namespace)
	}
	n.route = p
	return p, nil
}

func (n *node) variableChild(prefix string) *node {
	for i, candidate := range n.variable {
		if candidate.prefix == prefix {
			return candidate.child
		}
		if len(candidate.prefix) < len(prefix) {
			child := new(node)
			n.variable = slices.Insert(n.variable, i, edge{prefix, child})
			return child
		}
	}
	child := new(node)
	n.variable = append(n.variable, edge{prefix, child})
	return child
}

func (r *Router) Match(channel string) *Pattern {
	path, ok := strings.CutPrefix(channel, "/")
	if !ok {
		return nil
	}
	return r.root.match(path)
}

func (n *node) match(path string) *Pattern {
	segment, rest, more := strings.Cut(path, "/")
	descend := func(child *node) *Pattern {
		if more {
			return child.match(rest)
		}
		return child.route
	}
	if child := n.static[segment]; child != nil {
		if route := descend(child); route != nil {
			return route
		}
	}
	for _, edge := range n.variable {
		if len(segment) > len(edge.prefix) && strings.HasPrefix(segment, edge.prefix) {
			if route := descend(edge.child); route != nil {
				return route
			}
		}
	}
	return nil
}
