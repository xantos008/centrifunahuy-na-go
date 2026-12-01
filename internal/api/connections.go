// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package api

import (
	"context"
	"time"

	"github.com/xantos008/centrifunahuy-na-go/internal/apiproto"
	"github.com/xantos008/centrifunahuy-na-go/internal/metrics"
)

func (h *Executor) connectionsEnabled() bool {
	return h.cfgContainer.ConfigRef().Connections.Enabled
}

func (h *Executor) Connections(ctx context.Context, req *apiproto.ConnectionsRequest) *apiproto.ConnectionsResponse {
	defer metrics.ObserveAPICommand(time.Now(), h.config.Protocol, "connections")
	if !h.connectionsEnabled() {
		return &apiproto.ConnectionsResponse{Error: apiproto.ErrorNotFound}
	}
	result, err := h.surveyCaller.Connections(ctx, req)
	if err != nil {
		return &apiproto.ConnectionsResponse{Error: toAPIErr(err)}
	}
	return &apiproto.ConnectionsResponse{Result: &apiproto.ConnectionsResult{Connections: result}}
}
