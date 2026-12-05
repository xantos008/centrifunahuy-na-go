// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package app

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"time"
	"unicode/utf8"

	"github.com/centrifugal/centrifuge"
	"github.com/rs/zerolog/log"

	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
	"github.com/xantos008/centrifunahuy-na-go/internal/pubsub"
)

const (
	maxSharedPollNotificationBytes = 256 << 10
	maxSharedPollNotificationItems = 4096
	sharedPollNotificationRetry    = time.Second
)

func (a *App) startSharedPollNotifications() error {
	cfg := a.cfg.SharedPoll.Notification
	if !cfg.Enabled {
		return nil
	}
	source, err := pubsub.New(pubsub.Config{
		Type: cfg.Type, Channel: cfg.Channel, Redis: cfg.Redis, Nats: cfg.Nats,
	})
	if err != nil {
		// Connection setup errors may contain credential-bearing Redis or
		// NATS URLs, including malformed ones that cannot be redacted.
		if cfg.Type == "nats" {
			return errors.New("could not initialize shared_poll.notification.nats; check the URL, credentials and TLS settings")
		}
		return errors.New("could not initialize shared_poll.notification.redis; check the address, credentials and TLS settings")
	}
	if !a.lifecycle.Go("shared poll notifications", func(ctx context.Context) {
		runSharedPollNotifications(ctx, source, a.node.SharedPollNotify)
	}) {
		closeSharedPollNotificationSource(source)
		return errShutdownDuringStart
	}
	return nil
}

func runSharedPollNotifications(ctx context.Context, source pubsub.PubSub, notify func([]centrifuge.SharedPollNotificationItem)) {
	defer closeSharedPollNotificationSource(source)
	var warned bool
	for ctx.Err() == nil {
		err := source.Subscribe(ctx, func(data []byte) {
			warned = false
			if items := decodeSharedPollNotification(data); len(items) > 0 {
				notify(items)
			}
		})
		if ctx.Err() != nil {
			return
		}
		if err != nil && !warned {
			// Backend errors can include connection details. Log without the raw error.
			log.Warn().Msg("shared poll notification subscription interrupted; retrying")
			warned = true
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(sharedPollNotificationRetry):
		}
	}
}

func closeSharedPollNotificationSource(source pubsub.PubSub) {
	if err := source.Close(); err != nil {
		log.Warn().Msg("error closing shared poll notification subscription")
	}
}

func decodeSharedPollNotification(data []byte) []centrifuge.SharedPollNotificationItem {
	if len(data) > maxSharedPollNotificationBytes || !utf8.Valid(data) {
		return nil
	}
	var notification centrifuge.SharedPollNotification
	if err := json.Unmarshal(data, &notification); err != nil || len(notification.Items) > maxSharedPollNotificationItems {
		return nil
	}
	items := notification.Items[:0]
	for _, item := range notification.Items {
		if item.Channel != "" && item.Key != "" {
			items = append(items, item)
		}
	}
	return items
}

func sharedPollNotificationSourceChanged(old, next configtypes.SharedPollNotification) bool {
	if !old.Enabled && !next.Enabled {
		return false
	}
	if old.Enabled != next.Enabled || old.Type != next.Type || old.Channel != next.Channel {
		return true
	}
	if old.Type == "nats" {
		return !reflect.DeepEqual(old.Nats, next.Nats)
	}
	return !reflect.DeepEqual(old.Redis, next.Redis)
}
