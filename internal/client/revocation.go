// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package client

import (
	"context"
	"time"

	"github.com/centrifugal/centrifuge"
	"github.com/xantos008/centrifunahuy-na-go/internal/jwtverify"
	"github.com/xantos008/centrifunahuy-na-go/internal/pro/revocation"
	"github.com/xantos008/centrifunahuy-na-go/internal/pro/userstatus"
	"github.com/xantos008/centrifunahuy-na-go/internal/subsource"
)

func (h *Handler) SetRevocation(m *revocation.Manager) {
	h.revocation = m
	h.reviewClients = make(chan *centrifuge.Client, 1024)
}
func (h *Handler) recordsIdentity() bool {
	return h.cfgContainer.ConfigRef().Connections.Enabled || h.revocation.Enabled(revocation.Token) || h.revocation.Enabled(revocation.Invalidate)
}
func (h *Handler) checkBlock(user string) error {
	blocked, err := h.revocation.Blocked(user)
	if err != nil {
		return centrifuge.DisconnectServerError
	}
	if blocked {
		return centrifuge.DisconnectPermissionDenied
	}
	return nil
}
func (h *Handler) checkToken(user, channel string, id jwtverify.TokenIdentity, expired error) error {
	denied, err := h.revocation.Revoked(user, channel, id.UID, id.IssuedAt, id.HasIssuedAt)
	if err != nil {
		return centrifuge.DisconnectServerError
	}
	if denied {
		return expired
	}
	return nil
}

// Block changes target the affected user immediately on every serving node.
func (h *Handler) ApplyAccessChange(rule revocation.Rule) {
	if rule.Kind == revocation.Block && h.checkBlock(rule.Subject) == centrifuge.DisconnectPermissionDenied {
		for _, c := range h.node.Hub().UserConnections(rule.Subject) {
			c.Disconnect(centrifuge.DisconnectPermissionDenied)
		}
	}
}
func (h *Handler) watchAccess(c *centrifuge.Client) {
	renewStatus := h.onlineStatus != nil && userstatus.ValidUser(c.UserID())
	if !renewStatus && h.revocation == nil {
		return
	}
	tick := func() {
		if renewStatus {
			h.onlineStatus.enqueue(c.Context(), c.UserID())
		}
		if h.revocation != nil {
			select {
			case h.reviewClients <- c:
			default:
				h.reviewOverflow.Store(true)
			}
		}
	}
	c.OnAlive(tick)
	tick()
}
func (h *Handler) ReviewAccess(ctx context.Context) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if h.reviewOverflow.Swap(false) {
				for _, c := range h.node.Hub().Connections() {
					if ctx.Err() != nil {
						return
					}
					if c.Context().Err() == nil {
						h.inspectAccess(c)
					}
				}
			}
		case c := <-h.reviewClients:
			if c.Context().Err() == nil {
				h.inspectAccess(c)
			}
		}
	}
}
func (h *Handler) inspectAccess(c *centrifuge.Client) {
	if err := h.checkBlock(c.UserID()); err != nil {
		if err == centrifuge.DisconnectPermissionDenied {
			c.Disconnect(centrifuge.DisconnectPermissionDenied)
		} else {
			c.Disconnect(centrifuge.DisconnectServerError)
		}
		return
	}
	storage, release := c.AcquireStorage()
	id, _ := storage[identityStorageKey].(jwtverify.TokenIdentity)
	err := h.checkToken(c.UserID(), "", id, centrifuge.DisconnectExpired)
	if err != nil {
		release(storage)
		if err == centrifuge.DisconnectExpired {
			c.Disconnect(centrifuge.DisconnectExpired)
		} else {
			c.Disconnect(centrifuge.DisconnectServerError)
		}
		return
	}
	type staleSub struct {
		channel string
		entry   *subscriptionGrant
	}
	var expired []staleSub
	grants, _ := storage[subscriptionCapsKey].(map[string]*subscriptionGrant)
	for ch, g := range grants {
		if g.source != subsource.SubscriptionToken || g.token == nil {
			continue
		}
		revoked, err := h.revocation.Revoked(c.UserID(), ch, g.token.UID, g.token.IssuedAt, g.token.HasIssuedAt)
		if err != nil {
			release(storage)
			c.Disconnect(centrifuge.DisconnectServerError)
			return
		}
		if revoked {
			expired = append(expired, staleSub{ch, g})
		}
	}
	release(storage)
	for _, s := range expired {
		s.entry.refreshMu.Lock()
		if subscriptionEntry(c, s.channel) == s.entry && c.IsSubscribed(s.channel) {
			storage, release := c.AcquireStorage()
			token := s.entry.token
			release(storage)
			rejected, err := h.revocation.Revoked(c.UserID(), s.channel, token.UID, token.IssuedAt, token.HasIssuedAt)
			if err != nil {
				c.Disconnect(centrifuge.DisconnectServerError)
			} else if rejected {
				c.Unsubscribe(s.channel, centrifuge.Unsubscribe{Code: centrifuge.UnsubscribeCodeExpired, Reason: "subscription expired"})
			}
		}
		s.entry.refreshMu.Unlock()
	}
}
