// Modified by the Cedrazeka authors, 2026. See NOTICE.

package api

import (
	"context"
	"encoding/base64"
	"errors"
	"sync"
	"time"

	. "github.com/xantos008/centrifunahuy-na-go/internal/apiproto"
	"github.com/xantos008/centrifunahuy-na-go/internal/brand"
	"github.com/xantos008/centrifunahuy-na-go/internal/config"
	"github.com/xantos008/centrifunahuy-na-go/internal/metrics"
	"github.com/xantos008/centrifunahuy-na-go/internal/pro/labels"
	"github.com/xantos008/centrifunahuy-na-go/internal/pro/processstats"
	"github.com/xantos008/centrifunahuy-na-go/internal/subsource"

	"github.com/centrifugal/centrifuge"
	"github.com/rs/zerolog/log"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

// RPCHandler allows to handle custom RPC.
type RPCHandler func(ctx context.Context, params Raw) (Raw, error)

// Executor can run API methods.
type Executor struct {
	node            *centrifuge.Node
	cfgContainer    *config.Container
	config          ExecutorConfig
	rpcExtension    map[string]RPCHandler
	surveyCaller    SurveyCaller
	userStatusStore UserStatusStore
	revocation      revocationManager
}

// SurveyCaller can do surveys.
type SurveyCaller interface {
	Connections(context.Context, *ConnectionsRequest) (map[string]*ConnectionInfo, error)
	Channels(ctx context.Context, cmd *ChannelsRequest) (map[string]*ChannelInfo, error)
}

type ExecutorConfig struct {
	Protocol         string
	UseOpenTelemetry bool
}

// NewExecutor ...
func NewExecutor(n *centrifuge.Node, cfgContainer *config.Container, surveyCaller SurveyCaller, config ExecutorConfig) *Executor {
	e := &Executor{
		node:         n,
		cfgContainer: cfgContainer,
		config:       config,
		surveyCaller: surveyCaller,
		rpcExtension: make(map[string]RPCHandler),
	}
	return e
}

// SetRPCExtension ...
func (h *Executor) SetRPCExtension(method string, handler RPCHandler) {
	h.rpcExtension[method] = handler
}

func (h *Executor) processCmd(ctx context.Context, cmd *Command, i int, replies []*Reply) {
	if cmd == nil {
		// A batch can carry a nil command (e.g. a JSON `null` array element). In
		// parallel mode processCmd runs in its own goroutine, so a nil-deref here
		// would escape net/http's per-request recover and crash the whole process;
		// reject it as a bad request instead.
		replies[i].Error = ErrorBadRequest
		return
	}
	var method string
	if cmd.Publish != nil {
		method = "publish"
		res := h.Publish(ctx, cmd.Publish)
		replies[i].Publish, replies[i].Error = res.Result, res.Error
	} else if cmd.Broadcast != nil {
		method = "broadcast"
		res := h.Broadcast(ctx, cmd.Broadcast)
		replies[i].Broadcast, replies[i].Error = res.Result, res.Error
	} else if cmd.Subscribe != nil {
		method = "subscribe"
		res := h.Subscribe(ctx, cmd.Subscribe)
		replies[i].Subscribe, replies[i].Error = res.Result, res.Error
	} else if cmd.Unsubscribe != nil {
		method = "unsubscribe"
		res := h.Unsubscribe(ctx, cmd.Unsubscribe)
		replies[i].Unsubscribe, replies[i].Error = res.Result, res.Error
	} else if cmd.Disconnect != nil {
		method = "disconnect"
		res := h.Disconnect(ctx, cmd.Disconnect)
		replies[i].Disconnect, replies[i].Error = res.Result, res.Error
	} else if cmd.History != nil {
		method = "history"
		res := h.History(ctx, cmd.History)
		replies[i].History, replies[i].Error = res.Result, res.Error
	} else if cmd.HistoryRemove != nil {
		method = "history_remove"
		res := h.HistoryRemove(ctx, cmd.HistoryRemove)
		replies[i].HistoryRemove, replies[i].Error = res.Result, res.Error
	} else if cmd.Presence != nil {
		method = "presence"
		res := h.Presence(ctx, cmd.Presence)
		replies[i].Presence, replies[i].Error = res.Result, res.Error
	} else if cmd.PresenceStats != nil {
		method = "presence_stats"
		res := h.PresenceStats(ctx, cmd.PresenceStats)
		replies[i].PresenceStats, replies[i].Error = res.Result, res.Error
	} else if cmd.Info != nil {
		method = "info"
		res := h.Info(ctx, cmd.Info)
		replies[i].Info, replies[i].Error = res.Result, res.Error
	} else if cmd.Rpc != nil {
		method = "rpc"
		res := h.RPC(ctx, cmd.Rpc)
		replies[i].Rpc, replies[i].Error = res.Result, res.Error
	} else if cmd.Refresh != nil {
		method = "refresh"
		res := h.Refresh(ctx, cmd.Refresh)
		replies[i].Refresh, replies[i].Error = res.Result, res.Error
	} else if cmd.Channels != nil {
		method = "channels"
		res := h.Channels(ctx, cmd.Channels)
		replies[i].Channels, replies[i].Error = res.Result, res.Error
	} else if cmd.Connections != nil && h.connectionsEnabled() {
		method = "connections"
		res := h.Connections(ctx, cmd.Connections)
		replies[i].Connections, replies[i].Error = res.Result, res.Error
	} else if cmd.UpdateUserStatus != nil && h.userStatusStore != nil {
		method = "update_user_status"
		res := h.UpdateUserStatus(ctx, cmd.UpdateUserStatus)
		replies[i].UpdateUserStatus, replies[i].Error = res.Result, res.Error
	} else if cmd.GetUserStatus != nil && h.userStatusStore != nil {
		method = "get_user_status"
		res := h.GetUserStatus(ctx, cmd.GetUserStatus)
		replies[i].GetUserStatus, replies[i].Error = res.Result, res.Error
	} else if cmd.DeleteUserStatus != nil && h.userStatusStore != nil {
		method = "delete_user_status"
		res := h.DeleteUserStatus(ctx, cmd.DeleteUserStatus)
		replies[i].DeleteUserStatus, replies[i].Error = res.Result, res.Error
	} else if cmd.BlockUser != nil && h.blockUserEnabled() {
		method = "block_user"
		res := h.BlockUser(ctx, cmd.BlockUser)
		replies[i].BlockUser, replies[i].Error = res.Result, res.Error
	} else if cmd.UnblockUser != nil && h.blockUserEnabled() {
		method = "unblock_user"
		res := h.UnblockUser(ctx, cmd.UnblockUser)
		replies[i].UnblockUser, replies[i].Error = res.Result, res.Error
	} else if cmd.RevokeToken != nil && h.revokeTokenEnabled() {
		method = "revoke_token"
		res := h.RevokeToken(ctx, cmd.RevokeToken)
		replies[i].RevokeToken, replies[i].Error = res.Result, res.Error
	} else if cmd.InvalidateUserTokens != nil && h.invalidateUserTokensEnabled() {
		method = "invalidate_user_tokens"
		res := h.InvalidateUserTokens(ctx, cmd.InvalidateUserTokens)
		replies[i].InvalidateUserTokens, replies[i].Error = res.Result, res.Error
	} else if cmd.MapPublish != nil {
		method = "map_publish"
		res := h.MapPublish(ctx, cmd.MapPublish)
		replies[i].MapPublish, replies[i].Error = res.Result, res.Error
	} else if cmd.MapRemove != nil {
		method = "map_remove"
		res := h.MapRemove(ctx, cmd.MapRemove)
		replies[i].MapRemove, replies[i].Error = res.Result, res.Error
	} else if cmd.MapReadState != nil {
		method = "map_read_state"
		res := h.MapReadState(ctx, cmd.MapReadState)
		replies[i].MapReadState, replies[i].Error = res.Result, res.Error
	} else if cmd.MapReadStream != nil {
		method = "map_read_stream"
		res := h.MapReadStream(ctx, cmd.MapReadStream)
		replies[i].MapReadStream, replies[i].Error = res.Result, res.Error
	} else if cmd.MapStats != nil {
		method = "map_stats"
		res := h.MapStats(ctx, cmd.MapStats)
		replies[i].MapStats, replies[i].Error = res.Result, res.Error
	} else if cmd.MapClear != nil {
		method = "map_clear"
		res := h.MapClear(ctx, cmd.MapClear)
		replies[i].MapClear, replies[i].Error = res.Result, res.Error
	} else if cmd.SharedPollPublish != nil {
		method = "shared_poll_publish"
		res := h.SharedPollPublish(ctx, cmd.SharedPollPublish)
		replies[i].SharedPollPublish, replies[i].Error = res.Result, res.Error
	} else {
		method = "unknown"
		replies[i].Error = ErrorNotFound
	}
	if replies[i].Error != nil {
		metrics.IncAPIError(h.config.Protocol, method, replies[i].Error.Code)
	}
}

// batchRequestMaxConcurrency is applied for the parallel batch request.
const batchRequestMaxConcurrency = 1024

func (h *Executor) Batch(ctx context.Context, req *BatchRequest) *BatchResponse {
	replies := make([]*Reply, len(req.Commands))

	var sem chan struct{}
	if req.Parallel {
		sem = make(chan struct{}, batchRequestMaxConcurrency)
	}

	var wg sync.WaitGroup
	for i := 0; i < len(req.Commands); {
		cmd := req.Commands[i]
		replies[i] = new(Reply)
		if cmd != nil && cmd.Publish != nil {
			// Complete this run before launching later commands. In parallel mode
			// an earlier independent command may still be running.
			end := i + 1
			for end < len(req.Commands) && req.Commands[end] != nil && req.Commands[end].Publish != nil {
				replies[end] = new(Reply)
				end++
			}
			h.publishCommands(ctx, req.Commands[i:end], replies[i:end])
			i = end
			continue
		}
		if !req.Parallel {
			h.processCmd(ctx, cmd, i, replies)
		} else {
			sem <- struct{}{}
			wg.Add(1)
			go func(index int) {
				defer wg.Done()
				defer func() { <-sem }()
				h.processCmd(ctx, cmd, index, replies)
			}(i)
		}
		i++
	}
	wg.Wait()
	return &BatchResponse{Replies: replies}
}

func (h *Executor) publishCommands(ctx context.Context, cmds []*Command, replies []*Reply) {
	started := time.Now()
	items := make([]centrifuge.BrokerPublication, 0, len(cmds))
	indexes := make([]int, 0, len(cmds))
	for i, cmd := range cmds {
		item, apiErr := h.preparePublish(ctx, cmd.Publish, nil)
		if apiErr != nil {
			replies[i].Error = apiErr
			continue
		}
		items, indexes = append(items, item), append(indexes, i)
	}
	for i, outcome := range h.node.PublishMany(items) {
		reply := replies[indexes[i]]
		reply.Publish, reply.Error = publicationResult(items[i].Channel, outcome.Result, outcome.Err)
	}
	for _, reply := range replies {
		metrics.ObserveAPICommand(started, h.config.Protocol, "publish")
		if reply.Error != nil {
			metrics.IncAPIError(h.config.Protocol, "publish", reply.Error.Code)
		}
	}
}

func decodePublicationData(data []byte, b64 string) ([]byte, error) {
	if b64 != "" {
		return base64.StdEncoding.DecodeString(b64)
	}
	return data, nil
}

func (h *Executor) preparePublish(ctx context.Context, cmd *PublishRequest, broadcast *broadcastDataValidation) (centrifuge.BrokerPublication, *Error) {
	var item centrifuge.BrokerPublication
	ch := cmd.Channel
	if broadcast == nil && h.config.UseOpenTelemetry {
		trace.SpanFromContext(ctx).SetAttributes(attribute.String(brand.Ident()+".channel", ch))
	}
	if ch == "" {
		log.Error().Msg("channel required for publication")
		return item, ErrorBadRequest
	}
	data := cmd.Data
	if broadcast == nil {
		var err error
		data, err = decodePublicationData(data, cmd.B64Data)
		if err != nil {
			return item, ErrorBadRequest
		}
	}
	opts, found, err := h.cfgContainer.ChannelOptionsRef(ch)
	if err != nil {
		return item, ErrorInternal
	}
	if !found {
		return item, ErrorUnknownChannel
	}
	if broadcast != nil {
		err = broadcast.validate(opts.PublicationDataFormat)
	} else {
		if opts.SubscriptionType != "" && opts.SubscriptionType != "stream" {
			log.Warn().Str("channel", ch).Str("subscription_type", opts.SubscriptionType).Msg("publish called on non-stream namespace")
			return item, ErrorBadRequest
		}
		err = config.ValidatePublicationData(data, opts.PublicationDataFormat)
	}
	if err != nil {
		log.Error().Err(err).Str("channel", ch).Msg("invalid publication data")
		return item, ErrorBadRequest
	}
	item = centrifuge.BrokerPublication{Channel: ch, Data: data, Options: centrifuge.PublishOptions{
		HistoryMetaTTL: opts.HistoryMetaTTL.ToDuration(), Tags: cmd.Tags,
		IdempotencyKey: cmd.IdempotencyKey, UseDelta: cmd.Delta || opts.DeltaPublish,
		Version: cmd.Version, VersionEpoch: cmd.VersionEpoch,
	}}
	if !cmd.SkipHistory {
		item.Options.HistorySize, item.Options.HistoryTTL = opts.HistorySize, opts.HistoryTTL.ToDuration()
	}
	return item, nil
}

func publicationResult(channel string, result centrifuge.PublishResult, err error) (*PublishResult, *Error) {
	if err != nil {
		return nil, publicationError(channel, err)
	}
	return &PublishResult{Offset: result.Offset, Epoch: result.Epoch}, nil
}

func publicationError(channel string, err error) *Error {
	log.Error().Err(err).Str("channel", channel).Msg("error publishing data to channel")
	return toAPIErr(err)
}

// Publish publishes data into channel.
func (h *Executor) Publish(ctx context.Context, cmd *PublishRequest) *PublishResponse {
	defer metrics.ObserveAPICommand(time.Now(), h.config.Protocol, "publish")
	item, apiErr := h.preparePublish(ctx, cmd, nil)
	if apiErr != nil {
		return &PublishResponse{Error: apiErr}
	}
	result, err := h.node.PublishPrepared(item)
	value, apiErr := publicationResult(item.Channel, result, err)
	return &PublishResponse{Result: value, Error: apiErr}
}

// A slot owns one cleared buffer across synchronous broadcasts. Smaller or
// oversized requests allocate their exact size without retaining the backing array.
var largeBroadcastItems = make(chan []centrifuge.BrokerPublication, 1)

// Broadcast publishes the same data into many channels.
func (h *Executor) Broadcast(ctx context.Context, cmd *BroadcastRequest) *BroadcastResponse {
	defer metrics.ObserveAPICommand(time.Now(), h.config.Protocol, "broadcast")
	if h.config.UseOpenTelemetry {
		trace.SpanFromContext(ctx).SetAttributes(attribute.Int(brand.Ident()+".num_channels", len(cmd.Channels)))
	}
	if len(cmd.Channels) == 0 {
		return &BroadcastResponse{Error: ErrorBadRequest}
	}
	data, err := decodePublicationData(cmd.Data, cmd.B64Data)
	if err != nil {
		return &BroadcastResponse{Error: ErrorBadRequest}
	}
	validation := &broadcastDataValidation{data: data}
	responses := make([]*PublishResponse, len(cmd.Channels))
	responseValues := make([]PublishResponse, len(cmd.Channels))
	var items []centrifuge.BrokerPublication
	if len(cmd.Channels) >= 512 && len(cmd.Channels) <= 1024 {
		select {
		case items = <-largeBroadcastItems:
		default:
			items = make([]centrifuge.BrokerPublication, 0, 1024)
		}
		defer func() {
			clear(items)
			select {
			case largeBroadcastItems <- items[:0]:
			default:
			}
		}()
	} else {
		items = make([]centrifuge.BrokerPublication, 0, len(cmd.Channels))
	}
	indexes := make([]int, 0, len(cmd.Channels))
	request := &PublishRequest{Data: data, SkipHistory: cmd.SkipHistory, Tags: cmd.Tags, IdempotencyKey: cmd.IdempotencyKey,
		Delta: cmd.Delta, Version: cmd.Version, VersionEpoch: cmd.VersionEpoch}
	for i, ch := range cmd.Channels {
		request.Channel = ch
		item, apiErr := h.preparePublish(ctx, request, validation)
		responseValues[i].Error = apiErr
		responses[i] = &responseValues[i]
		if apiErr == nil {
			items, indexes = append(items, item), append(indexes, i)
		}
	}
	if len(cmd.Channels) == 1 && len(items) == 1 {
		result, err := h.node.PublishPrepared(items[0])
		responses[0].Result, responses[0].Error = publicationResult(items[0].Channel, result, err)
	} else {
		outcomes := h.node.PublishBroadcast(items)
		var successCount int
		for i := range outcomes {
			if outcomes[i].Err == nil {
				successCount++
			}
		}
		resultValues := make([]PublishResult, successCount)
		var nextResult int
		for i, outcome := range outcomes {
			resp := responses[indexes[i]]
			if outcome.Err != nil {
				resp.Error = publicationError(items[i].Channel, outcome.Err)
				continue
			}
			result := &resultValues[nextResult]
			result.Offset = outcome.Result.Offset
			result.Epoch = outcome.Result.Epoch
			resp.Result = result
			nextResult++
		}
	}
	for _, resp := range responses {
		if resp.Error != nil {
			metrics.IncAPIError(h.config.Protocol, "broadcast_publish", resp.Error.Code)
		}
	}
	return &BroadcastResponse{Result: &BroadcastResult{Responses: responses}}
}

// Subscribe subscribes user to a channel and sends subscribe
// control message to other nodes, so they could also subscribe user.
func (h *Executor) Subscribe(_ context.Context, cmd *SubscribeRequest) *SubscribeResponse {
	defer metrics.ObserveAPICommand(time.Now(), h.config.Protocol, "subscribe")

	resp := &SubscribeResponse{}
	if cmd.AllUsers {
		defer func() {
			h.auditAllUsers("subscribe", cmd.User == "", cmd.LabelFilter != nil, cmd.Client != "", cmd.Session != "", resp.Error)
		}()
	}

	user := cmd.User
	channel := cmd.Channel

	if channel == "" {
		log.Error().Err(errors.New("channel required for subscribe")).Msg("bad subscribe request")
		resp.Error = ErrorBadRequest
		return resp
	}

	_, _, chOpts, found, err := h.cfgContainer.ChannelOptions(channel)
	if err != nil {
		resp.Error = ErrorInternal
		return resp
	}
	if !found {
		resp.Error = ErrorUnknownChannel
		return resp
	}

	presence := chOpts.Presence
	if cmd.Override != nil && cmd.Override.Presence != nil {
		presence = cmd.Override.Presence.Value
	}
	joinLeave := chOpts.JoinLeave
	if cmd.Override != nil && cmd.Override.JoinLeave != nil {
		joinLeave = cmd.Override.JoinLeave.Value
	}
	pushJoinLeave := chOpts.ForcePushJoinLeave
	if cmd.Override != nil && cmd.Override.ForcePushJoinLeave != nil {
		pushJoinLeave = cmd.Override.ForcePushJoinLeave.Value
	}
	useRecover := chOpts.ForceRecovery
	if cmd.Override != nil && cmd.Override.ForceRecovery != nil {
		useRecover = cmd.Override.ForceRecovery.Value
	}
	position := chOpts.ForcePositioning
	if cmd.Override != nil && cmd.Override.ForcePositioning != nil {
		position = cmd.Override.ForcePositioning.Value
	}

	var recoverSince *centrifuge.StreamPosition
	if cmd.RecoverSince != nil {
		recoverSince = &centrifuge.StreamPosition{
			Offset: cmd.RecoverSince.Offset,
			Epoch:  cmd.RecoverSince.Epoch,
		}
	}

	// Prefer the base64 fields when set (they exist for binary payloads that
	// can't be carried in a JSON bytes field), matching publish/broadcast. Without
	// this, b64data/b64info were silently dropped and the subscription got empty
	// data/info.
	data := cmd.Data
	if cmd.B64Data != "" {
		decoded, err := base64.StdEncoding.DecodeString(cmd.B64Data)
		if err != nil {
			resp.Error = ErrorBadRequest
			return resp
		}
		data = decoded
	}
	info := cmd.Info
	if cmd.B64Info != "" {
		decoded, err := base64.StdEncoding.DecodeString(cmd.B64Info)
		if err != nil {
			resp.Error = ErrorBadRequest
			return resp
		}
		info = decoded
	}

	labelFilter, _, err := labels.CompileFilter(cmd.LabelFilter)
	if err != nil {
		resp.Error = ErrorBadRequest
		return resp
	}

	err = h.node.Subscribe(user, channel,
		centrifuge.WithSubscribeData(data),
		centrifuge.WithSubscribeClient(cmd.Client),
		centrifuge.WithSubscribeSession(cmd.Session),
		centrifuge.WithSubscribeLabelFilter(labelFilter),
		centrifuge.WithSubscribeAllUsers(cmd.AllUsers),
		centrifuge.WithChannelInfo(info),
		centrifuge.WithExpireAt(cmd.ExpireAt),
		centrifuge.WithEmitJoinLeave(joinLeave),
		centrifuge.WithPushJoinLeave(pushJoinLeave),
		centrifuge.WithRecovery(useRecover),
		centrifuge.WithPositioning(position),
		centrifuge.WithEmitPresence(presence),
		centrifuge.WithRecoverSince(recoverSince),
		centrifuge.WithSubscribeSource(subsource.ServerAPI),
		centrifuge.WithSubscribeHistoryMetaTTL(chOpts.HistoryMetaTTL.ToDuration()),
		centrifuge.WithSubscribeRecoveryMaxPublicationLimit(chOpts.RecoveryMaxPublicationLimit),
	)
	if err != nil {
		log.Error().Err(err).Str("channel", channel).Str("user", user).Msg("error subscribing user to channel")
		resp.Error = toAPIErr(err)
		return resp
	}
	resp.Result = &SubscribeResult{}
	return resp
}

// Unsubscribe unsubscribes user from channel and sends unsubscribe
// control message to other nodes, so they could also unsubscribe user.
func (h *Executor) Unsubscribe(_ context.Context, cmd *UnsubscribeRequest) *UnsubscribeResponse {
	defer metrics.ObserveAPICommand(time.Now(), h.config.Protocol, "unsubscribe")

	resp := &UnsubscribeResponse{}
	if cmd.AllUsers {
		defer func() {
			h.auditAllUsers("unsubscribe", cmd.User == "", cmd.LabelFilter != nil, cmd.Client != "", cmd.Session != "", resp.Error)
		}()
	}

	user := cmd.User
	channel := cmd.Channel

	// Without a channel there is nothing to unsubscribe from: every targeted
	// connection would only be sent an unsubscribe push for an empty channel.
	if channel == "" {
		resp.Error = ErrorBadRequest
		return resp
	}
	_, _, _, found, err := h.cfgContainer.ChannelOptions(channel)
	if err != nil {
		resp.Error = ErrorInternal
		return resp
	}
	if !found {
		resp.Error = ErrorUnknownChannel
		return resp
	}

	labelFilter, _, err := labels.CompileFilter(cmd.LabelFilter)
	if err != nil {
		resp.Error = ErrorBadRequest
		return resp
	}

	err = h.node.Unsubscribe(user, channel,
		centrifuge.WithUnsubscribeClient(cmd.Client),
		centrifuge.WithUnsubscribeSession(cmd.Session),
		centrifuge.WithUnsubscribeLabelFilter(labelFilter),
		centrifuge.WithUnsubscribeAllUsers(cmd.AllUsers),
	)
	if err != nil {
		log.Error().Err(err).Str("channel", channel).Str("user", user).Msg("error unsubscribing user from channel")
		resp.Error = toAPIErr(err)
		return resp
	}
	resp.Result = &UnsubscribeResult{}
	return resp
}

// Disconnect disconnects user by its ID and sends disconnect
// control message to other nodes, so they could also disconnect user.
func (h *Executor) Disconnect(_ context.Context, cmd *DisconnectRequest) *DisconnectResponse {
	defer metrics.ObserveAPICommand(time.Now(), h.config.Protocol, "disconnect")

	resp := &DisconnectResponse{}
	if cmd.AllUsers {
		defer func() {
			h.auditAllUsers("disconnect", cmd.User == "", cmd.LabelFilter != nil, cmd.Client != "", cmd.Session != "", resp.Error)
		}()
	}

	user := cmd.User

	disconnect := centrifuge.DisconnectForceNoReconnect
	if cmd.Disconnect != nil {
		disconnect = centrifuge.Disconnect{
			Code:   cmd.Disconnect.Code,
			Reason: cmd.Disconnect.Reason,
		}
	}

	labelFilter, _, err := labels.CompileFilter(cmd.LabelFilter)
	if err != nil {
		resp.Error = ErrorBadRequest
		return resp
	}

	err = h.node.Disconnect(
		user,
		centrifuge.WithCustomDisconnect(disconnect),
		centrifuge.WithDisconnectClient(cmd.Client),
		centrifuge.WithDisconnectSession(cmd.Session),
		centrifuge.WithDisconnectLabelFilter(labelFilter),
		centrifuge.WithDisconnectAllUsers(cmd.AllUsers),
		centrifuge.WithDisconnectClientWhitelist(cmd.Whitelist))
	if err != nil {
		log.Error().Err(err).Str("user", user).Msg("error disconnecting user")
		resp.Error = toAPIErr(err)
		return resp
	}
	resp.Result = &DisconnectResult{}
	return resp
}

// Refresh user connection by its ID.
func (h *Executor) Refresh(_ context.Context, cmd *RefreshRequest) *RefreshResponse {
	defer metrics.ObserveAPICommand(time.Now(), h.config.Protocol, "refresh")

	resp := &RefreshResponse{}
	if cmd.AllUsers {
		defer func() {
			h.auditAllUsers("refresh", cmd.User == "", cmd.LabelFilter != nil, cmd.Client != "", cmd.Session != "", resp.Error)
		}()
	}
	user := cmd.User

	labelFilter, _, err := labels.CompileFilter(cmd.LabelFilter)
	if err != nil {
		resp.Error = ErrorBadRequest
		return resp
	}

	err = h.node.Refresh(
		user,
		centrifuge.WithRefreshClient(cmd.Client),
		centrifuge.WithRefreshSession(cmd.Session),
		centrifuge.WithRefreshLabelFilter(labelFilter),
		centrifuge.WithRefreshAllUsers(cmd.AllUsers),
		centrifuge.WithRefreshExpired(cmd.Expired),
		centrifuge.WithRefreshExpireAt(cmd.ExpireAt),
		centrifuge.WithRefreshInfo(cmd.Info),
	)
	if err != nil {
		log.Error().Err(err).Str("user", user).Msg("error refreshing user")
		resp.Error = toAPIErr(err)
		return resp
	}
	resp.Result = &RefreshResult{}
	return resp
}

func (h *Executor) auditAllUsers(method string, fleetWide, hasLabelFilter, hasClient, hasSession bool, apiError *Error) {
	log.Info().
		Str("component", "server_api_audit").
		Str("method", method).
		Str("protocol", h.config.Protocol).
		Bool("all_users", true).
		Bool("fleet_wide", fleetWide).
		Bool("has_label_filter", hasLabelFilter).
		Bool("has_client", hasClient).
		Bool("has_session", hasSession).
		Uint32("error_code", apiError.GetCode()).
		Msg("server API all_users request")
}

// Presence returns response with presence information for channel.
func (h *Executor) Presence(_ context.Context, cmd *PresenceRequest) *PresenceResponse {
	defer metrics.ObserveAPICommand(time.Now(), h.config.Protocol, "presence")

	resp := &PresenceResponse{}

	ch := cmd.Channel

	if ch == "" {
		resp.Error = ErrorBadRequest
		return resp
	}

	_, _, chOpts, found, err := h.cfgContainer.ChannelOptions(ch)
	if err != nil {
		resp.Error = ErrorInternal
		return resp
	}
	if !found {
		resp.Error = ErrorUnknownChannel
		return resp
	}

	if !chOpts.Presence {
		log.Warn().Str("channel", ch).Msg("presence is not enabled for channel in Centrifugo configuration")
		resp.Error = ErrorNotAvailable
		return resp
	}

	presence, err := h.node.Presence(ch)
	if err != nil {
		log.Error().Err(err).Str("channel", ch).Msg("error getting presence for channel")
		resp.Error = toAPIErr(err)
		return resp
	}

	apiPresence := make(map[string]*ClientInfo, len(presence.Presence))
	for k, v := range presence.Presence {
		apiPresence[k] = &ClientInfo{
			User:     v.UserID,
			Client:   v.ClientID,
			ConnInfo: v.ConnInfo,
			ChanInfo: v.ChanInfo,
		}
	}

	resp.Result = &PresenceResult{
		Presence: apiPresence,
	}
	return resp
}

// PresenceStats returns response with presence stats information for channel.
func (h *Executor) PresenceStats(_ context.Context, cmd *PresenceStatsRequest) *PresenceStatsResponse {
	defer metrics.ObserveAPICommand(time.Now(), h.config.Protocol, "presence_stats")

	resp := &PresenceStatsResponse{}

	ch := cmd.Channel

	if ch == "" {
		resp.Error = ErrorBadRequest
		return resp
	}

	_, _, chOpts, found, err := h.cfgContainer.ChannelOptions(ch)
	if err != nil {
		resp.Error = ErrorInternal
		return resp
	}
	if !found {
		resp.Error = ErrorUnknownChannel
		return resp
	}

	if !chOpts.Presence {
		log.Warn().Str("channel", ch).Msg("presence is not enabled for channel in Centrifugo configuration")
		resp.Error = ErrorNotAvailable
		return resp
	}

	stats, err := h.node.PresenceStats(cmd.Channel)
	if err != nil {
		log.Error().Err(err).Str("channel", ch).Msg("error getting presence stats for channel")
		resp.Error = toAPIErr(err)
		return resp
	}

	resp.Result = &PresenceStatsResult{
		NumClients: uint32(stats.NumClients),
		NumUsers:   uint32(stats.NumUsers),
	}

	return resp
}

// History returns response with history information for channel.
func (h *Executor) History(_ context.Context, cmd *HistoryRequest) *HistoryResponse {
	defer metrics.ObserveAPICommand(time.Now(), h.config.Protocol, "history")

	resp := &HistoryResponse{}

	ch := cmd.Channel

	if ch == "" {
		resp.Error = ErrorBadRequest
		return resp
	}

	_, _, chOpts, found, err := h.cfgContainer.ChannelOptions(ch)
	if err != nil {
		resp.Error = ErrorInternal
		return resp
	}
	if !found {
		resp.Error = ErrorUnknownChannel
		return resp
	}

	if chOpts.HistorySize <= 0 || chOpts.HistoryTTL <= 0 {
		log.Warn().Str("channel", ch).Msg("history is not enabled for channel in Centrifugo configuration (history_size and history_ttl must both be > 0)")
		resp.Error = ErrorNotAvailable
		return resp
	}

	var sp *centrifuge.StreamPosition
	if cmd.Since != nil {
		sp = &centrifuge.StreamPosition{
			Epoch:  cmd.Since.Epoch,
			Offset: cmd.Since.Offset,
		}
	}

	historyMetaTTL := chOpts.HistoryMetaTTL

	history, err := h.node.History(
		ch,
		centrifuge.WithHistoryMetaTTL(historyMetaTTL.ToDuration()),
		centrifuge.WithLimit(int(cmd.Limit)),
		centrifuge.WithSince(sp),
		centrifuge.WithReverse(cmd.Reverse),
	)
	if err != nil {
		log.Error().Err(err).Str("channel", ch).Msg("error getting history for channel")
		if errors.Is(err, centrifuge.ErrorUnrecoverablePosition) {
			resp.Error = ErrorUnrecoverablePosition
			return resp
		}
		resp.Error = toAPIErr(err)
		return resp
	}

	apiPubs := make([]*Publication, len(history.Publications))

	for i, pub := range history.Publications {
		apiPub := &Publication{
			Data:   Raw(pub.Data),
			Offset: pub.Offset,
			Tags:   pub.Tags,
		}
		if pub.Info != nil {
			apiPub.Info = &ClientInfo{
				User:     pub.Info.UserID,
				Client:   pub.Info.ClientID,
				ConnInfo: pub.Info.ConnInfo,
				ChanInfo: pub.Info.ChanInfo,
			}
		}
		apiPubs[i] = apiPub
	}

	resp.Result = &HistoryResult{
		Publications: apiPubs,
		Offset:       history.Offset,
		Epoch:        history.Epoch,
	}
	return resp
}

// HistoryRemove removes all history information for channel.
func (h *Executor) HistoryRemove(_ context.Context, cmd *HistoryRemoveRequest) *HistoryRemoveResponse {
	defer metrics.ObserveAPICommand(time.Now(), h.config.Protocol, "history_remove")

	resp := &HistoryRemoveResponse{}

	ch := cmd.Channel

	if ch == "" {
		resp.Error = ErrorBadRequest
		return resp
	}

	_, _, chOpts, found, err := h.cfgContainer.ChannelOptions(ch)
	if err != nil {
		resp.Error = ErrorInternal
		return resp
	}
	if !found {
		resp.Error = ErrorUnknownChannel
		return resp
	}

	if chOpts.HistorySize <= 0 || chOpts.HistoryTTL <= 0 {
		log.Warn().Str("channel", ch).Msg("history is not enabled for channel in Centrifugo configuration (history_size and history_ttl must both be > 0)")
		resp.Error = ErrorNotAvailable
		return resp
	}

	err = h.node.RemoveHistory(ch)
	if err != nil {
		log.Error().Err(err).Str("channel", ch).Msg("error removing history for channel")
		resp.Error = toAPIErr(err)
		return resp
	}
	resp.Result = &HistoryRemoveResult{}
	return resp
}

// Info returns information about running nodes.
func (h *Executor) Info(_ context.Context, _ *InfoRequest) *InfoResponse {
	defer metrics.ObserveAPICommand(time.Now(), h.config.Protocol, "info")

	resp := &InfoResponse{}

	info, err := h.node.Info()
	if err != nil {
		log.Error().Err(err).Msg("error calling info")
		resp.Error = toAPIErr(err)
		return resp
	}

	nodes := make([]*NodeResult, len(info.Nodes))
	for i, node := range info.Nodes {
		res := &NodeResult{
			Uid:         node.UID,
			Version:     node.Version,
			Name:        node.Name,
			NumClients:  node.NumClients,
			NumUsers:    node.NumUsers,
			NumSubs:     node.NumSubs,
			NumChannels: node.NumChannels,
			Uptime:      node.Uptime,
		}
		if cpu, rss, ok := processstats.Decode(node.Data); ok {
			res.Process = &Process{Cpu: cpu, Rss: rss}
		}
		if node.Metrics != nil {
			res.Metrics = &Metrics{
				Interval: node.Metrics.Interval,
				Items:    node.Metrics.Items,
			}
		}
		nodes[i] = res
	}
	resp.Result = &InfoResult{
		Nodes: nodes,
	}
	return resp
}

// RPC can call arbitrary methods.
func (h *Executor) RPC(ctx context.Context, cmd *RPCRequest) *RPCResponse {
	started := time.Now()
	defer metrics.ObserveAPICommand(started, h.config.Protocol, "rpc")

	resp := &RPCResponse{}

	if cmd.Method == "" {
		log.Error().Err(errors.New("rpc method required")).Msg("bad rpc request")
		resp.Error = ErrorBadRequest
		return resp
	}

	handler, ok := h.rpcExtension[cmd.Method]
	if !ok {
		resp.Error = ErrorNotFound
		return resp
	}

	defer metrics.ObserveRPC(started, h.config.Protocol, cmd.Method)

	data, err := handler(ctx, cmd.Params)
	if err != nil {
		log.Error().Err(err).Str("method", cmd.Method).Msg("error calling rpc method")
		resp.Error = toAPIErr(err)
		return resp
	}

	resp.Result = &RPCResult{
		Data: data,
	}

	return resp
}

// Channels in the system.
func (h *Executor) Channels(ctx context.Context, cmd *ChannelsRequest) *ChannelsResponse {
	started := time.Now()
	defer metrics.ObserveAPICommand(started, h.config.Protocol, "channels")

	resp := &ChannelsResponse{}

	channels, err := h.surveyCaller.Channels(ctx, cmd)
	if err != nil {
		log.Error().Err(err).Msg("error calling channels")
		resp.Error = toAPIErr(err)
		return resp
	}

	resp.Result = &ChannelsResult{
		Channels: channels,
	}

	return resp
}

// MapPublish publishes data to a map channel key.
func (h *Executor) MapPublish(ctx context.Context, cmd *MapPublishRequest) *MapPublishResponse {
	defer metrics.ObserveAPICommand(time.Now(), h.config.Protocol, "map_publish")

	ch := cmd.Channel
	if h.config.UseOpenTelemetry {
		span := trace.SpanFromContext(ctx)
		span.SetAttributes(attribute.String(brand.Ident()+".channel", ch))
	}

	resp := &MapPublishResponse{}
	if ch == "" || cmd.Key == "" {
		resp.Error = ErrorBadRequest
		return resp
	}

	_, _, chOpts, found, err := h.cfgContainer.ChannelOptions(ch)
	if err != nil {
		resp.Error = ErrorInternal
		return resp
	}
	if !found {
		resp.Error = ErrorUnknownChannel
		return resp
	}
	if chOpts.SubscriptionType != "map" && chOpts.SubscriptionType != "map_clients" && chOpts.SubscriptionType != "map_users" {
		log.Warn().Str("channel", ch).Str("subscription_type", chOpts.SubscriptionType).Msg("map_publish called on non-map namespace")
		resp.Error = ErrorBadRequest
		return resp
	}

	var data []byte
	if cmd.B64Data != "" {
		byteInfo, err := base64.StdEncoding.DecodeString(cmd.B64Data)
		if err != nil {
			resp.Error = ErrorBadRequest
			return resp
		}
		data = byteInfo
	} else {
		data = cmd.Data
	}

	if err := config.ValidatePublicationData(data, chOpts.PublicationDataFormat); err != nil {
		log.Error().Err(err).Str("channel", ch).Msg("bad map publish request")
		resp.Error = ErrorBadRequest
		return resp
	}

	delta := cmd.Delta
	if chOpts.DeltaPublish {
		delta = true
	}

	opts := centrifuge.MapPublishOptions{
		Data:           data,
		Tags:           cmd.GetTags(),
		IdempotencyKey: cmd.GetIdempotencyKey(),
		UseDelta:       delta,
	}
	opts.Version = cmd.Version
	opts.VersionEpoch = cmd.VersionEpoch
	if cmd.KeyMode != "" {
		switch cmd.KeyMode {
		case "if_new", "if_exists":
			opts.KeyMode = centrifuge.KeyMode(cmd.KeyMode)
		default:
			log.Warn().Str("channel", ch).Str("key_mode", cmd.KeyMode).Msg("map_publish: invalid key_mode")
			resp.Error = ErrorBadRequest
			return resp
		}
	}

	result, err := h.node.MapPublish(ctx, ch, cmd.Key, opts)
	if err != nil {
		log.Error().Err(err).Str("channel", ch).Msg("error in map publish")
		resp.Error = toAPIErr(err)
		return resp
	}
	resp.Result = &MapPublishResult{
		Offset:         result.Position.Offset,
		Epoch:          result.Position.Epoch,
		Suppressed:     result.Suppressed,
		SuppressReason: string(result.SuppressReason),
	}
	return resp
}

// MapRemove removes a key from a map channel.
func (h *Executor) MapRemove(ctx context.Context, cmd *MapRemoveRequest) *MapRemoveResponse {
	defer metrics.ObserveAPICommand(time.Now(), h.config.Protocol, "map_remove")

	ch := cmd.Channel
	if h.config.UseOpenTelemetry {
		span := trace.SpanFromContext(ctx)
		span.SetAttributes(attribute.String(brand.Ident()+".channel", ch))
	}

	resp := &MapRemoveResponse{}
	if ch == "" || cmd.Key == "" {
		resp.Error = ErrorBadRequest
		return resp
	}

	_, _, chOpts, found, err := h.cfgContainer.ChannelOptions(ch)
	if err != nil {
		resp.Error = ErrorInternal
		return resp
	}
	if !found {
		resp.Error = ErrorUnknownChannel
		return resp
	}
	if chOpts.SubscriptionType != "map" && chOpts.SubscriptionType != "map_clients" && chOpts.SubscriptionType != "map_users" {
		log.Warn().Str("channel", ch).Str("subscription_type", chOpts.SubscriptionType).Msg("map_remove called on non-map namespace")
		resp.Error = ErrorBadRequest
		return resp
	}

	opts := centrifuge.MapRemoveOptions{
		IdempotencyKey: cmd.GetIdempotencyKey(),
	}

	result, err := h.node.MapRemove(ctx, ch, cmd.Key, opts)
	if err != nil {
		log.Error().Err(err).Str("channel", ch).Msg("error in map remove")
		resp.Error = toAPIErr(err)
		return resp
	}
	resp.Result = &MapRemoveResult{
		Offset:         result.Position.Offset,
		Epoch:          result.Position.Epoch,
		Suppressed:     result.Suppressed,
		SuppressReason: string(result.SuppressReason),
	}
	return resp
}

// MapReadState reads the current state of a map channel.
func (h *Executor) MapReadState(ctx context.Context, cmd *MapReadStateRequest) *MapReadStateResponse {
	defer metrics.ObserveAPICommand(time.Now(), h.config.Protocol, "map_read_state")

	ch := cmd.Channel
	if h.config.UseOpenTelemetry {
		span := trace.SpanFromContext(ctx)
		span.SetAttributes(attribute.String(brand.Ident()+".channel", ch))
	}

	resp := &MapReadStateResponse{}
	if ch == "" {
		resp.Error = ErrorBadRequest
		return resp
	}

	_, _, chOpts, found, err := h.cfgContainer.ChannelOptions(ch)
	if err != nil {
		resp.Error = ErrorInternal
		return resp
	}
	if !found {
		resp.Error = ErrorUnknownChannel
		return resp
	}
	if chOpts.SubscriptionType != "map" && chOpts.SubscriptionType != "map_clients" && chOpts.SubscriptionType != "map_users" {
		log.Warn().Str("channel", ch).Str("subscription_type", chOpts.SubscriptionType).Msg("map_read_state called on non-map namespace")
		resp.Error = ErrorBadRequest
		return resp
	}

	opts := centrifuge.MapReadStateOptions{
		Cursor: cmd.Cursor,
		Limit:  int(cmd.Limit),
		Key:    cmd.Key,
		Asc:    cmd.Asc,
	}
	if cmd.RevisionOffset > 0 || cmd.RevisionEpoch != "" {
		opts.Revision = &centrifuge.StreamPosition{Offset: cmd.RevisionOffset, Epoch: cmd.RevisionEpoch}
	}

	result, err := h.node.MapStateRead(ctx, ch, opts)
	if err != nil {
		if errors.Is(err, centrifuge.ErrorUnrecoverablePosition) {
			resp.Error = ErrorUnrecoverablePosition
			return resp
		}
		log.Error().Err(err).Str("channel", ch).Msg("error in map read state")
		resp.Error = toAPIErr(err)
		return resp
	}

	entries := make([]*MapEntry, 0, len(result.Publications))
	for _, pub := range result.Publications {
		entries = append(entries, &MapEntry{
			Key:     pub.Key,
			Data:    pub.Data,
			Tags:    pub.Tags,
			Offset:  pub.Offset,
			Score:   pub.Score,
			Removed: pub.Removed,
			Time:    pub.Time,
		})
	}

	resp.Result = &MapReadStateResult{
		Entries: entries,
		Offset:  result.Position.Offset,
		Epoch:   result.Position.Epoch,
		Cursor:  result.Cursor,
	}
	return resp
}

// MapReadStream reads the stream of a map channel.
func (h *Executor) MapReadStream(ctx context.Context, cmd *MapReadStreamRequest) *MapReadStreamResponse {
	defer metrics.ObserveAPICommand(time.Now(), h.config.Protocol, "map_read_stream")

	ch := cmd.Channel
	if h.config.UseOpenTelemetry {
		span := trace.SpanFromContext(ctx)
		span.SetAttributes(attribute.String(brand.Ident()+".channel", ch))
	}

	resp := &MapReadStreamResponse{}
	if ch == "" {
		resp.Error = ErrorBadRequest
		return resp
	}

	_, _, chOpts, found, err := h.cfgContainer.ChannelOptions(ch)
	if err != nil {
		resp.Error = ErrorInternal
		return resp
	}
	if !found {
		resp.Error = ErrorUnknownChannel
		return resp
	}
	if chOpts.SubscriptionType != "map" && chOpts.SubscriptionType != "map_clients" && chOpts.SubscriptionType != "map_users" {
		log.Warn().Str("channel", ch).Str("subscription_type", chOpts.SubscriptionType).Msg("map_read_stream called on non-map namespace")
		resp.Error = ErrorBadRequest
		return resp
	}

	opts := centrifuge.MapReadStreamOptions{
		Filter: centrifuge.StreamFilter{
			Limit:   int(cmd.Limit),
			Reverse: cmd.Reverse,
		},
	}
	if cmd.SinceOffset > 0 || cmd.SinceEpoch != "" {
		opts.Filter.Since = &centrifuge.StreamPosition{Offset: cmd.SinceOffset, Epoch: cmd.SinceEpoch}
	}

	result, err := h.node.MapStreamRead(ctx, ch, opts)
	if err != nil {
		if errors.Is(err, centrifuge.ErrorUnrecoverablePosition) {
			resp.Error = ErrorUnrecoverablePosition
			return resp
		}
		log.Error().Err(err).Str("channel", ch).Msg("error in map read stream")
		resp.Error = toAPIErr(err)
		return resp
	}

	entries := make([]*MapEntry, 0, len(result.Publications))
	for _, pub := range result.Publications {
		entries = append(entries, &MapEntry{
			Key:     pub.Key,
			Data:    pub.Data,
			Tags:    pub.Tags,
			Offset:  pub.Offset,
			Score:   pub.Score,
			Removed: pub.Removed,
			Time:    pub.Time,
		})
	}

	resp.Result = &MapReadStreamResult{
		Entries: entries,
		Offset:  result.Position.Offset,
		Epoch:   result.Position.Epoch,
	}
	return resp
}

// MapStats returns stats for a map channel.
func (h *Executor) MapStats(ctx context.Context, cmd *MapStatsRequest) *MapStatsResponse {
	defer metrics.ObserveAPICommand(time.Now(), h.config.Protocol, "map_stats")

	ch := cmd.Channel
	if h.config.UseOpenTelemetry {
		span := trace.SpanFromContext(ctx)
		span.SetAttributes(attribute.String(brand.Ident()+".channel", ch))
	}

	resp := &MapStatsResponse{}
	if ch == "" {
		resp.Error = ErrorBadRequest
		return resp
	}

	_, _, chOpts, found, err := h.cfgContainer.ChannelOptions(ch)
	if err != nil {
		resp.Error = ErrorInternal
		return resp
	}
	if !found {
		resp.Error = ErrorUnknownChannel
		return resp
	}
	if chOpts.SubscriptionType != "map" && chOpts.SubscriptionType != "map_clients" && chOpts.SubscriptionType != "map_users" {
		log.Warn().Str("channel", ch).Str("subscription_type", chOpts.SubscriptionType).Msg("map_stats called on non-map namespace")
		resp.Error = ErrorBadRequest
		return resp
	}

	result, err := h.node.MapStats(ctx, ch)
	if err != nil {
		log.Error().Err(err).Str("channel", ch).Msg("error in map stats")
		resp.Error = toAPIErr(err)
		return resp
	}
	resp.Result = &MapStatsResult{
		NumKeys: int32(result.NumKeys),
	}
	return resp
}

// MapClear removes all data from a map channel.
func (h *Executor) MapClear(ctx context.Context, cmd *MapClearRequest) *MapClearResponse {
	defer metrics.ObserveAPICommand(time.Now(), h.config.Protocol, "map_clear")

	ch := cmd.Channel
	if h.config.UseOpenTelemetry {
		span := trace.SpanFromContext(ctx)
		span.SetAttributes(attribute.String(brand.Ident()+".channel", ch))
	}

	resp := &MapClearResponse{}
	if ch == "" {
		resp.Error = ErrorBadRequest
		return resp
	}

	_, _, chOpts, found, err := h.cfgContainer.ChannelOptions(ch)
	if err != nil {
		resp.Error = ErrorInternal
		return resp
	}
	if !found {
		resp.Error = ErrorUnknownChannel
		return resp
	}
	if chOpts.SubscriptionType != "map" && chOpts.SubscriptionType != "map_clients" && chOpts.SubscriptionType != "map_users" {
		log.Warn().Str("channel", ch).Str("subscription_type", chOpts.SubscriptionType).Msg("map_clear called on non-map namespace")
		resp.Error = ErrorBadRequest
		return resp
	}

	err = h.node.MapClear(ctx, ch, centrifuge.MapClearOptions{})
	if err != nil {
		log.Error().Err(err).Str("channel", ch).Msg("error in map clear")
		resp.Error = toAPIErr(err)
		return resp
	}
	resp.Result = &MapClearResult{}
	return resp
}

func (h *Executor) SharedPollPublish(ctx context.Context, cmd *SharedPollPublishRequest) *SharedPollPublishResponse {
	defer metrics.ObserveAPICommand(time.Now(), h.config.Protocol, "shared_poll_publish")

	ch := cmd.Channel
	if h.config.UseOpenTelemetry {
		span := trace.SpanFromContext(ctx)
		span.SetAttributes(attribute.String(brand.Ident()+".channel", ch))
	}

	resp := &SharedPollPublishResponse{}
	if ch == "" || cmd.Key == "" || cmd.Version == 0 {
		resp.Error = ErrorBadRequest
		return resp
	}

	_, _, chOpts, found, err := h.cfgContainer.ChannelOptions(ch)
	if err != nil {
		resp.Error = ErrorInternal
		return resp
	}
	if !found {
		resp.Error = ErrorUnknownChannel
		return resp
	}
	if chOpts.SubscriptionType != "shared_poll" {
		resp.Error = ErrorBadRequest
		return resp
	}
	if !chOpts.SharedPoll.PublishEnabled {
		log.Warn().Str("channel", ch).Msg("shared_poll publish_enabled is not enabled for channel in Centrifugo configuration")
		resp.Error = ErrorNotAvailable
		return resp
	}

	var data []byte
	if cmd.B64Data != "" {
		byteInfo, err := base64.StdEncoding.DecodeString(cmd.B64Data)
		if err != nil {
			resp.Error = ErrorBadRequest
			return resp
		}
		data = byteInfo
	} else {
		data = cmd.Data
	}

	if err := config.ValidatePublicationData(data, chOpts.PublicationDataFormat); err != nil {
		log.Error().Err(err).Str("channel", ch).Msg("bad shared poll publish request")
		resp.Error = ErrorBadRequest
		return resp
	}

	err = h.node.SharedPollPublish(ctx, ch, cmd.Key, cmd.Version, cmd.Epoch, data)
	if err != nil {
		log.Error().Err(err).Str("channel", ch).Msg("error in shared poll publish")
		resp.Error = toAPIErr(err)
		return resp
	}
	resp.Result = &SharedPollPublishResult{}
	return resp
}

// toAPIErr converts an error to an API error. An error of the client protocol,
// which the Node returns for a request it refused, becomes the API error with
// the same meaning. Codes are not shared as a whole: 113 is a conflict in the
// API but concurrent pagination in the client protocol. Without an API
// equivalent, it keeps being temporary or not. Any other error - a broker
// failing, say - is an internal error.
func toAPIErr(err error) *Error {
	var apiErr *Error
	if errors.As(err, &apiErr) {
		return apiErr
	}
	var protocolErr *centrifuge.Error
	if !errors.As(err, &protocolErr) {
		return ErrorInternal
	}
	switch protocolErr.Code {
	case centrifuge.ErrorUnknownChannel.Code:
		return ErrorUnknownChannel
	case centrifuge.ErrorBadRequest.Code:
		return ErrorBadRequest
	case centrifuge.ErrorNotAvailable.Code:
		return ErrorNotAvailable
	case centrifuge.ErrorTooManyRequests.Code:
		return ErrorTooManyRequests
	case centrifuge.ErrorUnrecoverablePosition.Code:
		return ErrorUnrecoverablePosition
	}
	if protocolErr.Temporary {
		return ErrorInternal
	}
	// Retrying cannot help: the request was refused.
	return ErrorBadRequest
}
