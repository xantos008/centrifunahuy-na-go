// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package app

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/centrifugal/centrifuge"
	"github.com/centrifugal/protocol"
	"github.com/google/uuid"
	"google.golang.org/grpc/metadata"

	"github.com/xantos008/centrifunahuy-na-go/internal/analytics"
	"github.com/xantos008/centrifunahuy-na-go/internal/client"
)

const analyticsSampleInterval = 10 * time.Second

type analyticsHeadersKey struct{}

func (a *App) captureAnalyticsHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if headers := a.analyticsProjector.CaptureHTTPHeaders(r.Header); len(headers) != 0 {
			r = r.WithContext(context.WithValue(r.Context(), analyticsHeadersKey{}, headers))
		}
		next.ServeHTTP(w, r)
	})
}

// setupAnalyticsProducers installs producers during handler setup and composes
// command processing with any observers the app already installed.
func (a *App) setupAnalyticsProducers(processed centrifuge.CommandProcessedHandler) centrifuge.CommandProcessedHandler {
	if a.analyticsExporter == nil {
		return processed
	}
	cfg := a.cfg.ClickHouseAnalytics.Export
	if cfg.Connections.Enabled || cfg.Subscriptions.Enabled {
		a.lifecycle.Go("analytics samples", func(ctx context.Context) {
			ticker := time.NewTicker(analyticsSampleInterval)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					a.sampleAnalytics(ctx, time.Now())
				}
			}
		})
	}
	if cfg.Publications.Enabled {
		a.node.OnLocalPublication(func(e centrifuge.LocalPublicationEvent) {
			source := "api"
			if e.ClientID != "" {
				source = "client"
			}
			a.exportAnalyticsPublication(source, e)
		})
		a.clientHandler.SetStreamPublicationObserver(func(e centrifuge.LocalPublicationEvent) {
			a.exportAnalyticsPublication("subscribe_stream", e)
		})
	}
	if !cfg.Operations.Enabled {
		return processed
	}
	a.clientHandler.SetConnectionObserver(func(e client.ConnectionOperation) {
		at := time.Now()
		op := analytics.OperationEvent{
			Op: e.Op, Client: e.Client, User: e.User, Labels: e.Labels, Node: a.node.ID(),
			Time: at, Disconnect: e.Disconnect,
		}
		if !e.Started.IsZero() {
			op.Duration = uint64(at.Sub(e.Started).Nanoseconds())
		}
		if e.Err != nil {
			op.Error, op.Disconnect = analyticsOperationResult(e.Err, nil)
		}
		a.exportAnalyticsOperation(op)
	})
	observe := func(c *centrifuge.Client, e centrifuge.CommandProcessedEvent) {
		op, ok := analyticsOperation(e, time.Now())
		if !ok {
			return
		}
		op.Client, op.User, op.Labels, op.Node = c.ID(), c.UserID(), c.Labels(), a.node.ID()
		a.exportAnalyticsOperation(op)
	}
	a.node.OnCommandProcessedFallback(observe)
	if processed == nil {
		return observe
	}
	return func(c *centrifuge.Client, e centrifuge.CommandProcessedEvent) {
		processed(c, e)
		observe(c, e)
	}
}

func (a *App) exportAnalyticsOperation(event analytics.OperationEvent) {
	if row, ok := a.analyticsProjector.ProjectOperation(event); ok {
		a.analyticsExporter.Enqueue(row)
	}
}

func (a *App) sampleAnalytics(ctx context.Context, at time.Time) {
	p := a.analyticsProjector
	node := a.node.ID()
	a.node.Hub().VisitConnections(ctx, func(c *centrifuge.Client) bool {
		clientID, user := c.ID(), c.UserID()
		if p.SamplesConnection(user) {
			name, version := client.ConnectionApp(c)
			latency, _ := c.LatestPingPongLatency()
			transport := c.Transport()
			event := analytics.ConnectionEvent{
				Client: clientID, User: user, Name: name, Version: version,
				Labels: c.Labels(), Transport: transport.Name(), Protocol: string(transport.Protocol()),
				Latency: latency.Nanoseconds(), Node: node,
				ConnectedAt: time.UnixMilli(c.ConnectedAtMS()), Time: at,
			}
			if event.Transport == "uni_grpc" {
				event.Metadata = p.CaptureGRPCMetadata(func(key string) []string {
					return metadata.ValueFromIncomingContext(c.Context(), key)
				})
			} else {
				event.Headers, _ = c.Context().Value(analyticsHeadersKey{}).(http.Header)
			}
			if row, ok := p.ProjectConnection(event); ok {
				a.analyticsExporter.Enqueue(row)
			}
		}
		if p.SamplesSubscriptions(user) {
			for _, channel := range c.Channels() {
				if ctx.Err() != nil {
					return false
				}
				if row, ok := p.ProjectSubscription(analytics.SubscriptionEvent{
					Client: clientID, User: user, Channel: channel, Node: node, Time: at,
				}); ok {
					a.analyticsExporter.Enqueue(row)
				}
			}
		}
		return true
	})
}

func (a *App) exportAnalyticsPublication(source string, e centrifuge.LocalPublicationEvent) {
	event := analytics.PublicationEvent{
		UID: uuid.NewString(), Source: source, Channel: e.Channel, Client: e.ClientID, User: e.UserID,
		Size: uint64(e.Size), Node: a.node.ID(), Time: time.Now(),
	}
	if row, ok := a.analyticsProjector.ProjectPublication(event); ok {
		a.analyticsExporter.Enqueue(row)
	}
}

func analyticsOperation(event centrifuge.CommandProcessedEvent, at time.Time) (analytics.OperationEvent, bool) {
	var out analytics.OperationEvent
	cmd := event.Command
	if cmd == nil {
		return out, false
	}
	switch {
	case cmd.Connect != nil:
		out.Op = protocol.FrameTypeConnect.String()
	case cmd.Subscribe != nil:
		out.Op, out.Channel = protocol.FrameTypeSubscribe.String(), cmd.Subscribe.Channel
	case cmd.Unsubscribe != nil:
		out.Op, out.Channel = protocol.FrameTypeUnsubscribe.String(), cmd.Unsubscribe.Channel
	case cmd.Publish != nil:
		out.Op, out.Channel = protocol.FrameTypePublish.String(), cmd.Publish.Channel
		if cmd.Publish.Type == 1 {
			out.Op = "map_publish"
			if cmd.Publish.Removed {
				out.Op = "map_remove"
			}
		}
	case cmd.Presence != nil:
		out.Op, out.Channel = protocol.FrameTypePresence.String(), cmd.Presence.Channel
	case cmd.PresenceStats != nil:
		out.Op, out.Channel = protocol.FrameTypePresenceStats.String(), cmd.PresenceStats.Channel
	case cmd.History != nil:
		out.Op, out.Channel = protocol.FrameTypeHistory.String(), cmd.History.Channel
	case cmd.Rpc != nil:
		out.Op, out.Method = protocol.FrameTypeRPC.String(), cmd.Rpc.Method
	case cmd.Send != nil:
		out.Op = protocol.FrameTypeSend.String()
	case cmd.Refresh != nil:
		out.Op = protocol.FrameTypeRefresh.String()
	case cmd.SubRefresh != nil:
		out.Op, out.Channel = protocol.FrameTypeSubRefresh.String(), cmd.SubRefresh.Channel
		switch cmd.SubRefresh.Type {
		case 1:
			out.Op = "track"
		case 2:
			out.Op = "untrack"
		}
	default:
		return out, false
	}
	out.Time = at
	if !event.Started.IsZero() {
		out.Duration = uint64(max(0, at.Sub(event.Started).Nanoseconds()))
	}
	out.Error, out.Disconnect = analyticsOperationResult(event.Error, event.Reply)
	return out, true
}

func analyticsOperationResult(err error, reply *protocol.Reply) (uint32, uint32) {
	if reply != nil && reply.Error != nil {
		return reply.Error.Code, 0
	}
	if err != nil {
		var disconnect *centrifuge.Disconnect
		var disconnectValue centrifuge.Disconnect
		var clientError *centrifuge.Error
		switch {
		case errors.As(err, &disconnect):
			return 0, disconnect.Code
		case errors.As(err, &disconnectValue):
			return 0, disconnectValue.Code
		case errors.As(err, &clientError):
			return clientError.Code, 0
		default:
			return centrifuge.ErrorInternal.Code, 0
		}
	}
	return 0, 0
}
