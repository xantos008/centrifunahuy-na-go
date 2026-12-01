// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package client

import (
	"bytes"
	"context"
	"encoding/json"
	"time"

	"github.com/centrifugal/centrifuge"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"github.com/xantos008/centrifunahuy-na-go/internal/pro/userstatus"
)

const (
	userStatusMethod = "update_user_status"
	onlineQueueSize  = 4096
	onlineBatchSize  = 256
)

type userStatusUpdater interface {
	Update(ctx context.Context, users []string, state string) error
	UpdateOnline(ctx context.Context, users []string) error
}

type onlineStatus struct {
	store  userStatusUpdater
	queue  chan string
	logger zerolog.Logger
}

// SetupUserStatus registers the client RPC and returns the bounded worker for
// connect and periodic online updates. Call before setting up the node handlers.
func (h *Handler) SetupUserStatus(store userStatusUpdater) func(context.Context) {
	h.onlineStatus = &onlineStatus{
		store:  store,
		queue:  make(chan string, onlineQueueSize),
		logger: log.Logger.Sample(&zerolog.BurstSampler{Burst: 1, Period: time.Second}),
	}
	h.SetRPCExtension(userStatusMethod, h.updateUserStatus)
	return h.onlineStatus.run
}

func (h *Handler) updateUserStatus(c Client, event centrifuge.RPCEvent) (centrifuge.RPCReply, error) {
	if h.cfgContainer.ConfigRef().UserStatus.DisableForClient {
		return centrifuge.RPCReply{}, centrifuge.ErrorNotAvailable
	}
	data := bytes.TrimSpace(event.Data)
	if len(data) < 2 || data[0] != '{' || data[len(data)-1] != '}' ||
		len(bytes.TrimSpace(data[1:len(data)-1])) != 0 || !json.Valid(event.Data) {
		return centrifuge.RPCReply{}, centrifuge.ErrorBadRequest
	}
	user := c.UserID()
	if user == "" {
		return centrifuge.RPCReply{Data: []byte("{}")}, nil
	}
	if !userstatus.ValidUser(user) {
		return centrifuge.RPCReply{}, centrifuge.ErrorBadRequest
	}
	if err := h.onlineStatus.store.Update(c.Context(), []string{user}, ""); err != nil {
		h.onlineStatus.logger.Error().Err(err).Msg("error updating client user status")
		return centrifuge.RPCReply{}, centrifuge.ErrorInternal
	}
	return centrifuge.RPCReply{Data: []byte("{}")}, nil
}

func (s *onlineStatus) watch(client *centrifuge.Client) {
	user := client.UserID()
	if !userstatus.ValidUser(user) {
		return
	}
	queue := func() { s.enqueue(client.Context(), user) }
	client.OnAlive(queue)
	queue()
}

func (s *onlineStatus) enqueue(ctx context.Context, user string) {
	if ctx.Err() != nil {
		return
	}
	select {
	case s.queue <- user:
	default:
		s.logger.Warn().Msg("user status online update queue is full")
	}
}

func (s *onlineStatus) run(ctx context.Context) {
	batch := make([]string, 0, onlineBatchSize)
	seen := make(map[string]struct{}, onlineBatchSize)
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
			return
		case user := <-s.queue:
			batch = append(batch, user)
			seen[user] = struct{}{}
		}
	drain:
		for i := 1; i < onlineBatchSize; i++ {
			select {
			case user := <-s.queue:
				if _, ok := seen[user]; !ok {
					batch = append(batch, user)
					seen[user] = struct{}{}
				}
			default:
				break drain
			}
		}
		if err := s.store.UpdateOnline(ctx, batch); err != nil && ctx.Err() == nil {
			s.logger.Error().Err(err).Msg("error renewing user status online time")
		}
		clear(batch)
		batch = batch[:0]
		clear(seen)
	}
}
