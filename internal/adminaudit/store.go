// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

// Package adminaudit defines the durable storage contract for admin audit events.
package adminaudit

import (
	"context"
	"time"
)

// Event holds the redacted fields emitted by an audited admin action.
type Event struct {
	Time        time.Time `json:"time"`
	RequestID   string    `json:"request_id"`
	Action      string    `json:"action"`
	Actor       string    `json:"actor"`
	Auth        string    `json:"auth"`
	Role        string    `json:"role"`
	IP          string    `json:"ip"`
	Channel     string    `json:"channel,omitempty"`
	User        string    `json:"user,omitempty"`
	Client      string    `json:"client,omitempty"`
	Channels    []string  `json:"channels,omitempty"`
	Users       []string  `json:"users,omitempty"`
	TargetCount int       `json:"target_count,omitempty"`
	AllUsers    bool      `json:"all_users,omitempty"`
	Result      string    `json:"result"`
}

// Row is a stored event with its pagination cursor.
type Row struct {
	ID int64 `json:"id"`
	Event
}

const (
	DefaultLimit = 100
	MaxLimit     = 500
)

// Filter selects events after a cursor and through an inclusive upper bound.
// Actor and Action optionally narrow the result by exact match.
type Filter struct {
	After   int64
	Through int64
	Limit   int
	Actor   string
	Action  string
}

// Store appends audit events and lists them in ascending cursor order. LastID
// returns the current upper bound for pagination, or zero when there are no events.
type Store interface {
	Append(context.Context, Event) error
	LastID(context.Context) (int64, error)
	List(context.Context, Filter) ([]Row, error)
}
