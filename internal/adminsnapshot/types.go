// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package adminsnapshot

import (
	"errors"
	"time"

	"github.com/xantos008/centrifunahuy-na-go/internal/apiproto"
)

const (
	Connections = "connections"
	Channels    = "channels"
)

var ErrNotFound = errors.New("snapshot unavailable or expired")

type Request struct {
	User        *string              `json:"user,omitempty"` // An explicitly empty user selects anonymous clients.
	Kind        string               `json:"kind"`
	LabelFilter *apiproto.FilterNode `json:"label_filter,omitempty"`
}

type Meta struct {
	ID             string    `json:"id"`
	Kind           string    `json:"kind"`
	CreatedAt      time.Time `json:"created_at"`
	ExpiresAt      time.Time `json:"expires_at"`
	NodesKnown     []string  `json:"nodes_known"`
	NodesResponded []string  `json:"nodes_responded"`
	Partial        bool      `json:"partial"`
}

// Row is a deliberately narrow projection. Key is the client ID for a
// connection and the channel name for a per-node channel count.
type Row struct {
	Node       string            `json:"node"`
	Key        string            `json:"key"`
	User       string            `json:"user,omitempty"`
	Labels     map[string]string `json:"labels,omitempty"`
	Channels   []string          `json:"channels,omitempty"`
	Transport  string            `json:"transport,omitempty"`
	AppName    string            `json:"app_name,omitempty"`
	AppVersion string            `json:"app_version,omitempty"`
	NumClients int               `json:"num_clients,omitempty"`
}

type Page struct {
	AfterNode string
	AfterKey  string
	Limit     int
	User      string
	Channel   string
}
