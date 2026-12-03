// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package admintrace

import (
	"github.com/centrifugal/centrifuge"
	"github.com/centrifugal/protocol"
)

// Attach installs observability hooks before the node starts. A processed
// connect has a verified user ID; pre-authentication credentials are never read.
func (h *Hub) Attach(node *centrifuge.Node, after centrifuge.CommandProcessedHandler) {
	processed := func(c *centrifuge.Client, evt centrifuge.CommandProcessedEvent) {
		if h.active.Load() == 0 || evt.Command == nil {
			return
		}
		kind, channel := commandType(evt.Command)
		e := Event{Type: kind.String(), Channel: channel, ID: evt.Command.Id, Direction: "in", User: c.UserID(), Client: c.ID(), Node: node.ID()}
		if evt.Reply != nil && evt.Reply.Error != nil {
			e.Code = evt.Reply.Error.Code
		}
		h.Emit(e)
	}
	if after == nil {
		node.OnCommandProcessed(processed)
	} else {
		node.OnCommandProcessed(func(c *centrifuge.Client, e centrifuge.CommandProcessedEvent) {
			processed(c, e)
			after(c, e)
		})
	}
	node.OnTransportWrite(func(c *centrifuge.Client, evt centrifuge.TransportWriteEvent) bool {
		if h.active.Load() != 0 {
			h.Emit(Event{Type: evt.FrameType.String(), Channel: evt.Channel, Direction: "out", User: c.UserID(), Client: c.ID(), Node: node.ID()})
		}
		return true
	})
}

func commandType(c *protocol.Command) (protocol.FrameType, string) {
	switch {
	case c.Connect != nil:
		return protocol.FrameTypeConnect, ""
	case c.Subscribe != nil:
		return protocol.FrameTypeSubscribe, c.Subscribe.Channel
	case c.Unsubscribe != nil:
		return protocol.FrameTypeUnsubscribe, c.Unsubscribe.Channel
	case c.Publish != nil:
		return protocol.FrameTypePublish, c.Publish.Channel
	case c.Presence != nil:
		return protocol.FrameTypePresence, c.Presence.Channel
	case c.PresenceStats != nil:
		return protocol.FrameTypePresenceStats, c.PresenceStats.Channel
	case c.History != nil:
		return protocol.FrameTypeHistory, c.History.Channel
	case c.Refresh != nil:
		return protocol.FrameTypeRefresh, ""
	case c.SubRefresh != nil:
		return protocol.FrameTypeSubRefresh, c.SubRefresh.Channel
	case c.Rpc != nil:
		return protocol.FrameTypeRPC, ""
	case c.Send != nil:
		return protocol.FrameTypeSend, ""
	default:
		return protocol.FrameTypeClientPong, ""
	}
}
