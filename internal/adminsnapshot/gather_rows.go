// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package adminsnapshot

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"github.com/centrifugal/centrifuge"

	"github.com/xantos008/centrifunahuy-na-go/internal/client"
)

const (
	maxInspectionClients       = 100_000
	maxInspectionSubscriptions = 500_000
	maxSnapshotRowsPerNode     = 10_000
	maxSnapshotRowsBytes       = 4 << 20
	maxInspectionRowBytes      = 16 << 10
)

func (g *Gatherer) collectLocal(ctx context.Context, cmd gatherCommand, match func(map[string]string) bool) ([]Row, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if cmd.Live == nil && g.writer == nil {
		return nil, errors.New("snapshot row storage is unavailable")
	}
	nodeID := g.node.ID()
	if cmd.Live != nil && nodeID < cmd.Live.AfterNode {
		return nil, nil
	}
	hub := g.node.Hub()
	if hub.NumClients() > maxInspectionClients || hub.NumSubscriptions() > maxInspectionSubscriptions {
		return nil, centrifuge.ErrorTooManyRequests
	}
	var clients map[string]*centrifuge.Client
	switch {
	case cmd.User != nil:
		clients = hub.UserConnections(*cmd.User)
	case cmd.Live != nil && cmd.Live.User != "":
		clients = hub.UserConnections(cmd.Live.User)
	default:
		clients = hub.Connections()
	}
	if len(clients) > maxInspectionClients {
		return nil, centrifuge.ErrorTooManyRequests
	}
	var rows []Row
	var err error
	if cmd.Kind == Channels {
		rows, err = inspectChannelRows(ctx, nodeID, clients, match)
	} else {
		rows, err = inspectConnectionRows(ctx, nodeID, clients, cmd.Live, match)
	}
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if cmd.Live == nil {
		meta := Meta{ID: cmd.SnapshotID, Kind: cmd.Kind, CreatedAt: cmd.CreatedAt, ExpiresAt: cmd.ExpiresAt}
		if err := g.writer.WriteRows(ctx, meta, nodeID, rows); err != nil {
			return nil, err
		}
		return nil, nil
	}
	return rows, nil
}

func inspectConnectionRows(ctx context.Context, node string, clients map[string]*centrifuge.Client, page *Page, match func(map[string]string) bool) ([]Row, error) {
	// Select keys first. The live path only copies subscriptions and app
	// details for rows that can appear in the requested page.
	keys := make([]string, 0)
	for id, conn := range clients {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if page != nil && (!afterInspectionCursor(node, id, *page) ||
			page.Channel != "" && !conn.IsSubscribed(page.Channel)) {
			continue
		}
		if match != nil && !match(conn.Labels()) {
			continue
		}
		if page == nil && len(keys) >= maxSnapshotRowsPerNode {
			return nil, centrifuge.ErrorTooManyRequests
		}
		keys = append(keys, id)
	}
	slices.Sort(keys)
	if page != nil && len(keys) > page.Limit {
		keys = keys[:page.Limit]
	}
	rows := make([]Row, 0, len(keys))
	maxSize := maxSnapshotRowsBytes
	if page != nil {
		maxSize = maxLiveWireReply
	}
	wireSize := 2
	for _, id := range keys {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		conn := clients[id]
		appName, appVersion := client.ConnectionApp(conn)
		channels := conn.Channels()
		if len(channels) > maxInspectionRowBytes/3 {
			return nil, centrifuge.ErrorTooManyRequests
		}
		slices.Sort(channels)
		row := Row{
			Node: node, Key: id, User: conn.UserID(), Labels: conn.Labels(),
			Channels: channels, Transport: conn.Transport().Name(), AppName: appName, AppVersion: appVersion,
		}
		size, err := inspectionRowSize(row)
		if err != nil || wireSize+size+1 > maxSize {
			return nil, centrifuge.ErrorTooManyRequests
		}
		wireSize += size + 1
		rows = append(rows, row)
	}
	return rows, nil
}

func inspectChannelRows(ctx context.Context, node string, clients map[string]*centrifuge.Client, match func(map[string]string) bool) ([]Row, error) {
	counts := make(map[string]int)
	var scanned int
	for _, conn := range clients {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if match != nil && !match(conn.Labels()) {
			continue
		}
		channels := conn.Channels()
		scanned += len(channels)
		if scanned > maxInspectionSubscriptions {
			return nil, centrifuge.ErrorTooManyRequests
		}
		for _, channel := range channels {
			counts[channel]++
			if len(counts) > maxSnapshotRowsPerNode || len(channel) > maxInspectionRowBytes {
				return nil, centrifuge.ErrorTooManyRequests
			}
		}
	}
	rows := make([]Row, 0, len(counts))
	wireSize := 2
	for channel, n := range counts {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		row := Row{Node: node, Key: channel, NumClients: n}
		size, err := inspectionRowSize(row)
		if err != nil || wireSize+size+1 > maxSnapshotRowsBytes {
			return nil, centrifuge.ErrorTooManyRequests
		}
		wireSize += size + 1
		rows = append(rows, row)
	}
	slices.SortFunc(rows, compareInspectionRow)
	return rows, nil
}

func inspectionRowSize(row Row) (int, error) {
	// Bound variable-size data before asking the encoder to allocate.
	rawSize := len(row.Node) + len(row.Key) + len(row.User) + len(row.Transport) + len(row.AppName) + len(row.AppVersion)
	for key, val := range row.Labels {
		rawSize += len(key) + len(val) + 1
		if rawSize > maxInspectionRowBytes {
			return 0, centrifuge.ErrorTooManyRequests
		}
	}
	for _, channel := range row.Channels {
		rawSize += len(channel) + 1
		if rawSize > maxInspectionRowBytes {
			return 0, centrifuge.ErrorTooManyRequests
		}
	}
	if rawSize > maxInspectionRowBytes {
		return 0, centrifuge.ErrorTooManyRequests
	}
	encoded, err := json.Marshal(row)
	if err != nil || len(encoded) > maxInspectionRowBytes {
		return 0, centrifuge.ErrorTooManyRequests
	}
	return len(encoded), nil
}
