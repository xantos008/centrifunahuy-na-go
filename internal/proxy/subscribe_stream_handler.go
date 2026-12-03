// Modified by the Cedrazeka authors, 2026. See NOTICE.

package proxy

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"sync"
	"time"

	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
	"github.com/xantos008/centrifunahuy-na-go/internal/metrics"
	"github.com/xantos008/centrifunahuy-na-go/internal/pro/capability"
	"github.com/xantos008/centrifunahuy-na-go/internal/pro/streamfilter"
	"github.com/xantos008/centrifunahuy-na-go/internal/proxyproto"
	"github.com/xantos008/centrifunahuy-na-go/internal/subsource"

	"github.com/centrifugal/centrifuge"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/rs/zerolog/log"
)

// SubscribeStreamHandlerConfig ...
type SubscribeStreamHandlerConfig struct {
	Proxies            map[string]*SubscribeStreamProxy
	ObservePublication func(centrifuge.LocalPublicationEvent)
}

// SubscribeStreamHandler ...
type SubscribeStreamHandler struct {
	config SubscribeStreamHandlerConfig

	summary   map[string]prometheus.Observer
	histogram map[string]prometheus.Observer
	errors    map[string]prometheus.Counter
	inflight  map[string]prometheus.Gauge
}

// NewSubscribeStreamHandler ...
func NewSubscribeStreamHandler(c SubscribeStreamHandlerConfig) *SubscribeStreamHandler {
	h := &SubscribeStreamHandler{
		config: c,
	}

	summary := map[string]prometheus.Observer{}
	histogram := map[string]prometheus.Observer{}
	errCounters := map[string]prometheus.Counter{}
	inflight := map[string]prometheus.Gauge{}
	for name := range c.Proxies {
		summary[name] = metrics.ProxyCallDurationSummary.WithLabelValues("grpc", "subscribe_stream", name)
		histogram[name] = metrics.ProxyCallDurationHistogram.WithLabelValues("grpc", "subscribe_stream", name)
		errCounters[name] = metrics.ProxyCallErrorCount.WithLabelValues("grpc", "subscribe_stream", name)
		inflight[name] = metrics.ProxyCallInflightRequests.WithLabelValues("grpc", "subscribe_stream", name)
	}
	h.summary = summary
	h.histogram = histogram
	h.errors = errCounters
	h.inflight = inflight
	return h
}

// StreamPublishFunc ...
type StreamPublishFunc func(data []byte) error

// SubscribeStreamHandlerFunc ...
type SubscribeStreamHandlerFunc func(
	Client, bool, centrifuge.SubscribeEvent, configtypes.ChannelOptions, PerCallData,
) (centrifuge.SubscribeReply, StreamPublishFunc, func(), error)

// Handle ...
func (h *SubscribeStreamHandler) Handle() SubscribeStreamHandlerFunc {
	return func(
		client Client, bidi bool, e centrifuge.SubscribeEvent,
		chOpts configtypes.ChannelOptions, pcd PerCallData,
	) (centrifuge.SubscribeReply, StreamPublishFunc, func(), error) {
		started := time.Now()

		var p *SubscribeStreamProxy
		var summary prometheus.Observer
		var histogram prometheus.Observer
		var errCounter prometheus.Counter

		proxyEnabled := chOpts.SubscribeStreamProxyEnabled
		proxyName := chOpts.SubscribeStreamProxyName
		if !proxyEnabled {
			log.Info().Str("channel", e.Channel).Msg("subscribe stream proxy not enabled for a channel")
			return centrifuge.SubscribeReply{}, nil, nil, centrifuge.ErrorNotAvailable
		}
		p, ok := h.config.Proxies[proxyName]
		if !ok {
			log.Error().Str("proxy_name", proxyName).Str("channel", e.Channel).Msg("subscribe stream proxy not found")
			return centrifuge.SubscribeReply{}, nil, nil, centrifuge.ErrorNotAvailable
		}
		summary = h.summary[proxyName]
		histogram = h.histogram[proxyName]
		errCounter = h.errors[proxyName]
		inflight := h.inflight[proxyName]
		inflight.Inc()
		defer inflight.Dec()

		req := &proxyproto.SubscribeRequest{
			Client:    client.ID(),
			Protocol:  string(client.Transport().Protocol()),
			Transport: client.Transport().Name(),
			Encoding:  getEncoding(p.config.BinaryEncoding),

			User:    client.UserID(),
			Labels:  client.Labels(),
			Channel: e.Channel,
			Token:   e.Token,
		}
		if !p.config.BinaryEncoding {
			req.Data = e.Data
		} else {
			req.B64Data = base64.StdEncoding.EncodeToString(e.Data)
		}
		if p.config.IncludeConnectionMeta && pcd.Meta != nil {
			req.Meta = proxyproto.Raw(pcd.Meta)
		}

		subscriptionReady := make(chan struct{})
		var subscriptionReadyOnce sync.Once
		streamCanceled := make(chan struct{})

		// streamMu and streamClosed keep a closed stream away from the client: once
		// the cancel func returned below was called (by OnUnsubscribe), the
		// callback writes no publication and doesn't unsubscribe. Both are done by
		// channel name, so they would act on a newer subscription to the channel,
		// which Centrifuge starts only after the previous one's OnUnsubscribe.
		var streamMu sync.Mutex
		streamClosed := false
		var publicationFilter *streamfilter.State

		subscribeRep, publishFunc, cancelFunc, err := p.SubscribeStream(
			client.Context(),
			bidi,
			req,
			func(pub *proxyproto.Publication, err error) {
				subscriptionReadyOnce.Do(func() {
					select {
					case <-subscriptionReady:
					case <-streamCanceled:
					case <-client.Context().Done():
					}
				})
				select {
				case <-client.Context().Done():
					return
				default:
				}
				streamMu.Lock()
				if streamClosed {
					streamMu.Unlock()
					return
				}
				if err != nil {
					// The stream ended: nothing more comes from it. Unsubscribe
					// outside the lock, Unsubscribe calls OnUnsubscribe, which cancels.
					streamClosed = true
					streamMu.Unlock()
					if errors.Is(err, io.EOF) {
						client.Unsubscribe(e.Channel, centrifuge.Unsubscribe{
							Code:   centrifuge.UnsubscribeCodeServer,
							Reason: "server unsubscribe",
						})
						return
					}
					client.Unsubscribe(e.Channel, centrifuge.Unsubscribe{
						Code:   centrifuge.UnsubscribeCodeInsufficient,
						Reason: "insufficient state",
					})
					return
				}
				var published bool
				publicationFilter.Deliver(pub.Tags, func() {
					err := client.WritePublication(e.Channel, &centrifuge.Publication{
						Data: pub.Data,
						Tags: pub.Tags,
					}, centrifuge.StreamPosition{})
					published = err == nil
				})
				streamMu.Unlock()
				if published && h.config.ObservePublication != nil {
					h.config.ObservePublication(centrifuge.LocalPublicationEvent{
						Channel: e.Channel, ClientID: client.ID(), UserID: client.UserID(), Size: len(pub.Data),
					})
				}
			},
		)

		duration := time.Since(started).Seconds()

		if err != nil {
			select {
			case <-client.Context().Done():
				// Client connection already closed.
				return centrifuge.SubscribeReply{}, nil, nil, centrifuge.DisconnectConnectionClosed
			default:
			}
			summary.Observe(duration)
			histogram.Observe(duration)
			errCounter.Inc()
			log.Error().Err(err).Str("client", client.ID()).Str("channel", e.Channel).Msg("error from subscribe stream proxy")
			//proxyCallErrorCount.WithLabelValues(proxyName, "subscribe", "internal").Inc()
			return centrifuge.SubscribeReply{}, nil, nil, err
		}

		summary.Observe(duration)
		histogram.Observe(duration)

		cancelStream := sync.OnceFunc(func() {
			streamMu.Lock()
			streamClosed = true
			close(streamCanceled)
			streamMu.Unlock()
			cancelFunc()
		})
		if subscribeRep.Disconnect != nil {
			//proxyCallErrorCount.WithLabelValues(proxyName, "subscribe", "disconnect_"+strconv.FormatUint(uint64(subscribeRep.Disconnect.Code), 10)).Inc()
			// SubscribeStream returned successfully here, so it has opened the stream
			// and spawned its reader goroutine. Every rejection/error return below
			// must cancel it or the stream context and goroutine leak until the
			// client disconnects.
			cancelStream()
			return centrifuge.SubscribeReply{}, nil, nil, &centrifuge.Disconnect{
				Code:   subscribeRep.Disconnect.Code,
				Reason: subscribeRep.Disconnect.Reason,
			}
		}
		if subscribeRep.Error != nil {
			//proxyCallErrorCount.WithLabelValues(proxyName, "subscribe", "error_"+strconv.FormatUint(uint64(subscribeRep.Error.Code), 10)).Inc()
			cancelStream()
			return centrifuge.SubscribeReply{}, nil, nil, &centrifuge.Error{
				Code:    subscribeRep.Error.Code,
				Message: subscribeRep.Error.Message,
			}
		}

		presence := chOpts.Presence
		joinLeave := chOpts.JoinLeave
		pushJoinLeave := chOpts.ForcePushJoinLeave

		var info []byte
		var data []byte
		var expireAt int64
		var allow capability.Mask

		if subscribeRep.Result != nil {
			if subscribeRep.Result.B64Info != "" {
				decodedInfo, err := base64.StdEncoding.DecodeString(subscribeRep.Result.B64Info)
				if err != nil {
					log.Error().Err(err).Str("client", client.ID()).Msg("error decoding base64 info")
					cancelStream()
					return centrifuge.SubscribeReply{}, nil, nil, centrifuge.ErrorInternal
				}
				info = decodedInfo
			} else {
				info = subscribeRep.Result.Info
			}
			if subscribeRep.Result.B64Data != "" {
				decodedData, err := base64.StdEncoding.DecodeString(subscribeRep.Result.B64Data)
				if err != nil {
					log.Error().Err(err).Str("client", client.ID()).Msg("error decoding base64 data")
					cancelStream()
					return centrifuge.SubscribeReply{}, nil, nil, centrifuge.ErrorInternal
				}
				data = decodedData
			} else {
				data = subscribeRep.Result.Data
			}

			result := subscribeRep.Result
			allow = capability.Grants(result.Allow)

			if result.Override != nil && result.Override.Presence != nil {
				presence = result.Override.Presence.Value
			}
			if result.Override != nil && result.Override.JoinLeave != nil {
				joinLeave = result.Override.JoinLeave.Value
			}
			if result.Override != nil && result.Override.ForcePushJoinLeave != nil {
				pushJoinLeave = result.Override.ForcePushJoinLeave.Value
			}

			expireAt = result.ExpireAt
		}

		serverFilter := proxyproto.FilterNodeFromProto(subscribeRep.GetResult().GetServerTagsFilter())
		// Direct streaming writes bypass the library's publication filters.
		filters, err := streamfilter.New(serverFilter)
		if err != nil {
			log.Error().Err(err).Str("client", client.ID()).Str("channel", e.Channel).Msg("invalid server tags filter from stream proxy")
			cancelStream()
			return centrifuge.SubscribeReply{}, nil, nil, centrifuge.ErrorInternal
		}
		// The reader waits for SubscriptionReady before reading publicationFilter.
		publicationFilter = filters
		if pcd.SubscribeExtra != nil {
			pcd.SubscribeExtra.Allow = allow
			pcd.SubscribeExtra.StreamFilter = filters
		}
		return centrifuge.SubscribeReply{
			Options: centrifuge.SubscribeOptions{
				ExpireAt:          expireAt,
				ChannelInfo:       info,
				EmitPresence:      presence,
				EmitJoinLeave:     joinLeave,
				PushJoinLeave:     pushJoinLeave,
				EnableRecovery:    false, // Not used for subscribe stream proxy.
				EnablePositioning: false, // Not used for subscribe stream proxy.
				Data:              data,
				Source:            subsource.StreamProxy,
				HistoryMetaTTL:    0, // Not used for subscribe stream proxy.
				ServerTagsFilter:  serverFilter,
			},
			ClientSideRefresh: true,
			SubscriptionReady: subscriptionReady,
		}, publishFunc, cancelStream, nil
	}
}

type OnPublication func(pub *proxyproto.Publication, err error)

type ChannelStreamReader interface {
	Recv() (*proxyproto.StreamSubscribeResponse, error)
}

// readStream passes the publications of a stream to pubFunc until the stream
// ends, then reports why it ended. A stream closed by its own context is not
// reported: it was closed on purpose — on unsubscribe, for a subscription
// refused after the stream was opened, or with the client — and nobody waits
// for the error then. Reporting it would block on a subscription which never
// became ready, or unsubscribe a newer subscription to the same channel.
func readStream(ctx context.Context, cancel context.CancelFunc, stream ChannelStreamReader, pubFunc OnPublication) {
	for {
		pubResp, err := stream.Recv()
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			cancel()
			pubFunc(nil, err)
			return
		}
		pub := pubResp.GetPublication()
		if pub != nil {
			// TODO: better handling of unexpected nil publication.
			pubFunc(pub, nil)
		}
	}
}

// SubscribeStream ...
func (p *SubscribeStreamProxy) SubscribeStream(
	ctx context.Context,
	bidi bool,
	sr *proxyproto.SubscribeRequest,
	pubFunc OnPublication,
) (*proxyproto.SubscribeResponse, StreamPublishFunc, func(), error) {
	ctx, cancel := context.WithCancel(ctx)

	var stream ChannelStreamReader

	var publishFunc StreamPublishFunc

	if bidi {
		bidiStream, err := p.SubscribeBidirectional(ctx)
		if err != nil {
			cancel()
			return nil, nil, nil, err
		}
		err = bidiStream.Send(&proxyproto.StreamSubscribeRequest{
			SubscribeRequest: sr,
		})
		if err != nil {
			cancel()
			return nil, nil, nil, err
		}
		stream = bidiStream
		publishFunc = func(data []byte) error {
			return bidiStream.Send(&proxyproto.StreamSubscribeRequest{
				Publication: &proxyproto.Publication{
					Data: data,
				},
			})
		}
	} else {
		var err error
		stream, err = p.SubscribeUnidirectional(ctx, sr)
		if err != nil {
			cancel()
			return nil, nil, nil, err
		}
	}

	// Only this timer cancels the stream before its first message. Once it
	// has fired, the stream is refused even if a message raced in: its reader
	// would find it cancelled and, as for any stream its owner closed, not
	// report it — leaving the subscription with a dead stream.
	timer := time.AfterFunc(p.config.Timeout.ToDuration(), cancel)

	resp, err := stream.Recv()
	if !timer.Stop() {
		cancel()
		return nil, nil, nil, errors.New("timeout waiting for first message from stream proxy")
	}
	if err != nil {
		cancel()
		return nil, nil, nil, err
	}

	subscribe := resp.GetSubscribeResponse()
	if subscribe == nil {
		cancel()
		return nil, nil, nil, errors.New("no subscribe response in first message from stream proxy")
	}
	go readStream(ctx, cancel, stream, pubFunc)
	return subscribe, publishFunc, cancel, nil
}
