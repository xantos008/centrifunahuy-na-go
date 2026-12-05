// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package app

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"strconv"
	"time"

	"github.com/centrifugal/centrifuge"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/xantos008/centrifunahuy-na-go/internal/brand"
	"github.com/xantos008/centrifunahuy-na-go/internal/config"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
	"github.com/xantos008/centrifunahuy-na-go/internal/metrics"
	"github.com/xantos008/centrifunahuy-na-go/internal/pro/channelstate"
	"github.com/xantos008/centrifunahuy-na-go/internal/proxy"
	"github.com/xantos008/centrifunahuy-na-go/internal/proxyproto"
)

func (a *App) configureChannelState(name string, fallback centrifuge.PresenceManager) (centrifuge.PresenceManager, error) {
	cfg := a.container.ConfigRef()
	if !cfg.HasChannelStateFor(name) {
		return fallback, nil
	}
	presence, ok := cfg.ChannelStatePresenceFor(name)
	if !ok {
		return nil, errors.New("channel state events require Redis presence")
	}
	notifier, err := proxy.NewChannelStateProxy(cfg.Channel.Proxy.State)
	if err != nil {
		return nil, fmt.Errorf("create channel state proxy: %w", err)
	}
	a.lifecycle.OnStop("channel state proxy", func(context.Context) error { return notifier.Close() })
	labels := []string{notifier.Protocol(), "channel_state", config.DefaultProxyName}
	summary := metrics.ProxyCallDurationSummary.WithLabelValues(labels...)
	histogram := metrics.ProxyCallDurationHistogram.WithLabelValues(labels...)
	failures := metrics.ProxyCallErrorCount.WithLabelValues(labels...)
	queueName := config.DefaultProxyName
	if name != "" {
		queueName = "presence:" + name
	}
	lag := prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Namespace: brand.Ident(), Name: "channel_state_events_queue_consuming_lag_milliseconds",
		Help:        "Age in milliseconds of the oldest queued channel state event at the last Redis poll.",
		ConstLabels: prometheus.Labels{"name": queueName},
	}, []string{"partition"})
	if err := a.metricsRegistry.Register(lag); err != nil {
		return nil, fmt.Errorf("register channel state queue metric: %w", err)
	}
	manager, err := channelstate.New(channelstate.Options{
		ObserveQueueLag: func(partition int, milliseconds int64, available bool) {
			label := strconv.Itoa(partition)
			if available {
				lag.WithLabelValues(label).Set(float64(milliseconds))
			} else {
				lag.DeleteLabelValues(label)
			}
		},
		Redis:        presence.Redis,
		Prefix:       presence.Prefix,
		TTL:          presence.PresenceTTL.ToDuration(),
		VacatedDelay: presence.ChannelState.VacatedEventDelay.ToDuration(),
		Partitions:   presence.ChannelState.NumPartitions,
		Enabled: func(channel string) bool {
			opts, found, err := a.container.ChannelOptionsRef(channel)
			return err == nil && found && opts.StateProxyEnabled && opts.PresenceManagerName == name
		},
		Fallback: fallback,
		Notify: func(ctx context.Context, events []*proxyproto.ChannelEvent) error {
			start := time.Now()
			err := notifier.Notify(ctx, events)
			seconds := time.Since(start).Seconds()
			summary.Observe(seconds)
			histogram.Observe(seconds)
			if err != nil {
				failures.Inc()
			}
			return err
		},
	})
	if err != nil {
		return nil, fmt.Errorf("create channel state presence manager: %w", err)
	}
	a.closeOnStop("channel state presence manager", manager)
	a.services.Register(manager)
	return manager, nil
}

func checkChannelStateReload(old, next *config.Config) error {
	oldEnabled, nextEnabled := old.HasChannelState(), next.HasChannelState()
	if !oldEnabled && !nextEnabled {
		return nil
	}
	if oldEnabled != nextEnabled || channelFlagRoutesChanged(old.Channel, next.Channel, func(opts *configtypes.ChannelOptions) bool { return opts.StateProxyEnabled }) {
		return errors.New("channel state routing changed and requires a restart")
	}
	oldProxy, nextProxy := old.Channel.Proxy.State, next.Channel.Proxy.State
	oldProxy.TestGrpcDialer, nextProxy.TestGrpcDialer = nil, nil
	oldPresence, oldRedis := old.ChannelStatePresence()
	newPresence, newRedis := next.ChannelStatePresence()
	if oldRedis != newRedis || old.PresenceManager.Enabled != next.PresenceManager.Enabled ||
		!reflect.DeepEqual(oldPresence, newPresence) || !reflect.DeepEqual(oldProxy, nextProxy) {
		return errors.New("channel state proxy or Redis presence settings changed and require a restart")
	}
	return nil
}

func channelFlagRoutesChanged(old, next configtypes.Channel, enabled func(*configtypes.ChannelOptions) bool) bool {
	if enabled(&old.WithoutNamespace) != enabled(&next.WithoutNamespace) || old.Patterns != next.Patterns ||
		old.PrivatePrefix != next.PrivatePrefix || old.NamespaceBoundary != next.NamespaceBoundary {
		return true
	}
	// An opted-out slash pattern can take precedence over an opted-in one.
	type route struct {
		pattern string
		enabled bool
	}
	routes := func(c configtypes.Channel) map[string]route {
		matches := make(map[string]route)
		for _, ns := range c.Namespaces {
			active := enabled(&ns.ChannelOptions)
			pattern := ""
			if c.Patterns {
				pattern = ns.Pattern
			}
			if active || pattern != "" {
				matches[ns.Name] = route{pattern: pattern, enabled: active}
			}
		}
		return matches
	}
	return !maps.Equal(routes(old), routes(next))
}
