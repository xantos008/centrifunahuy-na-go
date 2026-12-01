// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

// Package streamfilter applies subscription filters to direct proxy writes,
// which bypass the Centrifuge broker's filtered delivery path.
package streamfilter

import (
	"sync"

	"github.com/centrifugal/centrifuge"

	"github.com/xantos008/centrifunahuy-na-go/internal/pro/tagfilter"
)

// Check validates a filter before other fields from the same refresh are committed.
func Check(server *centrifuge.FilterNode) error {
	_, err := tagfilter.Compile(server)
	return err
}

// State belongs to a single direct stream, including when it starts unfiltered.
type State struct {
	mu      sync.RWMutex
	matches tagfilter.Predicate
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
	next, err := tagfilter.Compile(server)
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
