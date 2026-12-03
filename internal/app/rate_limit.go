// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package app

import (
	"context"

	"github.com/centrifugal/centrifuge"
	"github.com/xantos008/centrifunahuy-na-go/internal/brand"
	"github.com/xantos008/centrifunahuy-na-go/internal/pro/ratelimit"
)

func (a *App) configureRateLimit() (centrifuge.CommandProcessedHandler, error) {
	cfg := a.container.ConfigRef()
	limits := cfg.Client.RateLimit
	var store ratelimit.RedisStore
	if limits.RedisUserCommand.Enabled {
		redis, err := ratelimit.NewRedis(cfg.RateLimitRedis())
		if err != nil {
			return nil, err
		}
		a.lifecycle.OnStop("operation limit Redis", func(context.Context) error { redis.Close(); return nil })
		store = redis
	}
	m, err := ratelimit.New(limits, store, brand.Ident(), a.metricsRegistry, a.container.OperationNamespace, cfg.Prometheus.ChannelNamespaceResolution)
	if err != nil || m == nil {
		return nil, err
	}
	a.clientHandler.SetRateLimit(m)
	if limits.ClientCommand.Enabled || limits.UserCommand.Enabled || limits.RedisUserCommand.Enabled {
		a.node.OnCommandRead(m.Read)
	}
	if limits.UserCommand.Enabled && !a.lifecycle.Go("expire user operation limits", m.PruneUsers) {
		return nil, errShutdownDuringStart
	}
	if limits.ClientError.Enabled {
		return m.Processed, nil
	}
	return nil, nil
}
