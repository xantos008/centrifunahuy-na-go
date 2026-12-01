// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package api

import (
	"context"
	"errors"
	"time"

	"github.com/xantos008/centrifunahuy-na-go/internal/apiproto"
	"github.com/xantos008/centrifunahuy-na-go/internal/metrics"
	"github.com/xantos008/centrifunahuy-na-go/internal/pro/revocation"

	"github.com/rs/zerolog/log"
)

type revocationManager interface {
	Apply(context.Context, revocation.Rule, bool) error
}

// SetRevocation installs the access revocation manager before serving.
func (h *Executor) SetRevocation(manager revocationManager) {
	h.revocation = manager
}

func (h *Executor) blockUserEnabled() bool {
	return h.revocation != nil && h.cfgContainer.ConfigRef().UserBlock.Active()
}

func (h *Executor) revokeTokenEnabled() bool {
	return h.revocation != nil && h.cfgContainer.ConfigRef().TokenRevoke.Active()
}

func (h *Executor) invalidateUserTokensEnabled() bool {
	return h.revocation != nil && h.cfgContainer.ConfigRef().UserTokensInvalidate.Active()
}

func (h *Executor) BlockUser(ctx context.Context, req *apiproto.BlockUserRequest) *apiproto.BlockUserResponse {
	if !h.blockUserEnabled() {
		return &apiproto.BlockUserResponse{Error: apiproto.ErrorNotFound}
	}
	rule := revocation.Rule{Kind: revocation.Block, Subject: req.GetUser(), Expires: req.GetExpireAt()}
	if err := h.applyRevocation(ctx, "block_user", rule, false); err != nil {
		return &apiproto.BlockUserResponse{Error: err}
	}
	return &apiproto.BlockUserResponse{Result: &apiproto.BlockUserResult{}}
}

func (h *Executor) UnblockUser(ctx context.Context, req *apiproto.UnblockUserRequest) *apiproto.UnblockUserResponse {
	if !h.blockUserEnabled() {
		return &apiproto.UnblockUserResponse{Error: apiproto.ErrorNotFound}
	}
	rule := revocation.Rule{Kind: revocation.Block, Subject: req.GetUser()}
	if err := h.applyRevocation(ctx, "unblock_user", rule, true); err != nil {
		return &apiproto.UnblockUserResponse{Error: err}
	}
	return &apiproto.UnblockUserResponse{Result: &apiproto.UnblockUserResult{}}
}

func (h *Executor) RevokeToken(ctx context.Context, req *apiproto.RevokeTokenRequest) *apiproto.RevokeTokenResponse {
	if !h.revokeTokenEnabled() {
		return &apiproto.RevokeTokenResponse{Error: apiproto.ErrorNotFound}
	}
	rule := revocation.Rule{Kind: revocation.Token, Subject: req.GetUid(), Expires: req.GetExpireAt()}
	if err := h.applyRevocation(ctx, "revoke_token", rule, false); err != nil {
		return &apiproto.RevokeTokenResponse{Error: err}
	}
	return &apiproto.RevokeTokenResponse{Result: &apiproto.RevokeTokenResult{}}
}

func (h *Executor) InvalidateUserTokens(ctx context.Context, req *apiproto.InvalidateUserTokensRequest) *apiproto.InvalidateUserTokensResponse {
	if !h.invalidateUserTokensEnabled() {
		return &apiproto.InvalidateUserTokensResponse{Error: apiproto.ErrorNotFound}
	}
	before := req.GetIssuedBefore()
	if before == 0 {
		before = time.Now().Unix()
	}
	rule := revocation.Rule{
		Kind: revocation.Invalidate, Subject: req.GetUser(), Channel: req.GetChannel(),
		Before: before, Expires: req.GetExpireAt(),
	}
	if err := h.applyRevocation(ctx, "invalidate_user_tokens", rule, false); err != nil {
		return &apiproto.InvalidateUserTokensResponse{Error: err}
	}
	return &apiproto.InvalidateUserTokensResponse{Result: &apiproto.InvalidateUserTokensResult{}}
}

func (h *Executor) applyRevocation(ctx context.Context, method string, rule revocation.Rule, remove bool) *apiproto.Error {
	defer metrics.ObserveAPICommand(time.Now(), h.config.Protocol, method)

	var apiErr *apiproto.Error
	err := h.revocation.Apply(ctx, rule, remove)
	switch {
	case err == nil:
	case errors.Is(err, revocation.ErrInvalid):
		apiErr = apiproto.ErrorBadRequest
	case errors.Is(err, revocation.ErrCapacity):
		apiErr = apiproto.ErrorTooManyRequests
	default:
		apiErr = apiproto.ErrorInternal
	}
	log.Info().
		Str("component", "server_api_audit").
		Str("method", method).
		Str("protocol", h.config.Protocol).
		Uint32("error_code", apiErr.GetCode()).
		Msg("server API access revocation request")
	return apiErr
}
