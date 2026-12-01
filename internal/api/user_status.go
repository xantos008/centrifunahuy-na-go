// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package api

import (
	"context"
	"time"

	"github.com/rs/zerolog/log"
	"github.com/xantos008/centrifunahuy-na-go/internal/apiproto"
	"github.com/xantos008/centrifunahuy-na-go/internal/metrics"
	"github.com/xantos008/centrifunahuy-na-go/internal/pro/userstatus"
)

type UserStatusStore interface {
	Update(ctx context.Context, users []string, state string) error
	Get(ctx context.Context, users []string) ([]userstatus.Status, error)
	Delete(ctx context.Context, users []string) error
}

// SetUserStatusStore installs the optional user status backend before serving.
func (h *Executor) SetUserStatusStore(store UserStatusStore) {
	h.userStatusStore = store
}

func (h *Executor) checkUserStatusUsers(users []string) *apiproto.Error {
	if h.userStatusStore == nil {
		return apiproto.ErrorNotFound
	}
	if err := userstatus.ValidateUsers(users); err != nil {
		return apiproto.ErrorBadRequest
	}
	return nil
}

func (h *Executor) UpdateUserStatus(ctx context.Context, cmd *apiproto.UpdateUserStatusRequest) *apiproto.UpdateUserStatusResponse {
	defer metrics.ObserveAPICommand(time.Now(), h.config.Protocol, "update_user_status")
	if apiErr := h.checkUserStatusUsers(cmd.GetUsers()); apiErr != nil {
		return &apiproto.UpdateUserStatusResponse{Error: apiErr}
	}
	state := cmd.GetState()
	if len(state) > userstatus.MaxStateBytes || !h.cfgContainer.ConfigRef().AllowsUserStatusState(state) {
		return &apiproto.UpdateUserStatusResponse{Error: apiproto.ErrorBadRequest}
	}
	if err := h.userStatusStore.Update(ctx, cmd.GetUsers(), state); err != nil {
		log.Error().Err(err).Msg("error updating user status")
		return &apiproto.UpdateUserStatusResponse{Error: apiproto.ErrorInternal}
	}
	return &apiproto.UpdateUserStatusResponse{Result: &apiproto.UpdateUserStatusResult{}}
}

func (h *Executor) GetUserStatus(ctx context.Context, cmd *apiproto.GetUserStatusRequest) *apiproto.GetUserStatusResponse {
	defer metrics.ObserveAPICommand(time.Now(), h.config.Protocol, "get_user_status")
	if apiErr := h.checkUserStatusUsers(cmd.GetUsers()); apiErr != nil {
		return &apiproto.GetUserStatusResponse{Error: apiErr}
	}
	statuses, err := h.userStatusStore.Get(ctx, cmd.GetUsers())
	if err != nil {
		log.Error().Err(err).Msg("error getting user status")
		return &apiproto.GetUserStatusResponse{Error: apiproto.ErrorInternal}
	}
	result := &apiproto.GetUserStatusResult{Statuses: make([]*apiproto.UserStatus, len(statuses))}
	for i, status := range statuses {
		result.Statuses[i] = &apiproto.UserStatus{
			User:   status.User,
			Active: status.Active,
			Online: status.Online,
			State:  status.State,
		}
	}
	return &apiproto.GetUserStatusResponse{Result: result}
}

func (h *Executor) DeleteUserStatus(ctx context.Context, cmd *apiproto.DeleteUserStatusRequest) *apiproto.DeleteUserStatusResponse {
	defer metrics.ObserveAPICommand(time.Now(), h.config.Protocol, "delete_user_status")
	if apiErr := h.checkUserStatusUsers(cmd.GetUsers()); apiErr != nil {
		return &apiproto.DeleteUserStatusResponse{Error: apiErr}
	}
	if err := h.userStatusStore.Delete(ctx, cmd.GetUsers()); err != nil {
		log.Error().Err(err).Msg("error deleting user status")
		return &apiproto.DeleteUserStatusResponse{Error: apiproto.ErrorInternal}
	}
	return &apiproto.DeleteUserStatusResponse{Result: &apiproto.DeleteUserStatusResult{}}
}
