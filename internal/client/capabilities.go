// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package client

import (
	"sync"
	"time"

	"github.com/xantos008/centrifunahuy-na-go/internal/apiproto"
	"github.com/xantos008/centrifunahuy-na-go/internal/jwtverify"
	"github.com/xantos008/centrifunahuy-na-go/internal/pro/capability"
	"github.com/xantos008/centrifunahuy-na-go/internal/pro/streamfilter"
	"github.com/xantos008/centrifunahuy-na-go/internal/subsource"
)

type connectionCapsKey struct{}

const subscriptionCapsKey = "cedrazeka.subscriptionCaps"

type subscriptionGrant struct {
	// The direct reader and its refresh handler share this state only within one subscription generation.
	stream    *streamfilter.State
	refreshMu sync.Mutex
	source    uint8
	allow     capability.Mask
	expireAt  int64
	token     *apiproto.SubscriptionTokenInfo
}

func connectionCaps(c Client) *capability.Set {
	ctx := c.Context()
	if ctx == nil {
		return nil
	}
	caps, _ := ctx.Value(connectionCapsKey{}).(*capability.Set)
	return caps
}

// Each successful token subscription gets a distinct entry, even if its first
// token has no grants. A refresh can update only that entry.
func trackSubscription(c Client, channel string, grant *subscriptionGrant) {
	storage, release := c.AcquireStorage()
	defer release(storage)
	grants, _ := storage[subscriptionCapsKey].(map[string]*subscriptionGrant)
	if grants == nil {
		grants = make(map[string]*subscriptionGrant)
		storage[subscriptionCapsKey] = grants
	}
	grants[channel] = grant
}

func subscriptionEntry(c Client, channel string) *subscriptionGrant {
	storage, release := c.AcquireStorage()
	defer release(storage)
	grants, _ := storage[subscriptionCapsKey].(map[string]*subscriptionGrant)
	return grants[channel]
}

func forgetSubscription(c Client, channel string) {
	storage, release := c.AcquireStorage()
	defer release(storage)
	grants, _ := storage[subscriptionCapsKey].(map[string]*subscriptionGrant)
	delete(grants, channel)
}

func (h *Handler) refreshSubscriptionGrant(c Client, channel string, before *subscriptionGrant, token jwtverify.SubscribeToken) {
	if before == nil || before.source != subsource.SubscriptionToken {
		return
	}
	storage, release := c.AcquireStorage()
	defer release(storage)
	grants, _ := storage[subscriptionCapsKey].(map[string]*subscriptionGrant)
	if before == grants[channel] {
		before.allow = token.Allow
		before.expireAt = token.Options.ExpireAt
		before.token = h.inspectedSubscriptionToken(token.Identity)
	}
}

// Grants carried by an individual subscribe result apply only to its live
// subscription. A server-side replacement can use the same channel name.
func operationGranted(c Client, channel string, op capability.Mask) bool {
	if connectionCaps(c).Allows(channel, op) {
		return true
	}
	storage, release := c.AcquireStorage()
	grants, _ := storage[subscriptionCapsKey].(map[string]*subscriptionGrant)
	entry := grants[channel]
	// Check membership while the grant is locked so a concurrent unsubscribe
	// and resubscribe cannot pair this mask with another generation.
	subGranted := false
	if entry != nil && entry.allow&op != 0 && (entry.expireAt == 0 || time.Now().Unix() < entry.expireAt) {
		ch, ok := c.ChannelsWithContext()[channel]
		subGranted = ok && ch.Source == entry.source
	}
	release(storage)
	return subGranted
}
