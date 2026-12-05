// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package app

import (
	"errors"
	"maps"
	"reflect"
	"time"

	"github.com/xantos008/centrifunahuy-na-go/internal/config"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
)

func checkMapCacheReload(old, next *config.Config) error {
	if old.MapBroker.Cache.Enabled || next.MapBroker.Cache.Enabled {
		oldBroker, nextBroker := old.MapBroker, next.MapBroker
		oldBroker.Cache = oldBroker.Cache.WithDefaults()
		nextBroker.Cache = nextBroker.Cache.WithDefaults()
		if !reflect.DeepEqual(oldBroker, nextBroker) {
			return errors.New("map broker cache configuration changed and requires a restart")
		}
	}
	oldRoutes, nextRoutes := cachedMapRoutes(old), cachedMapRoutes(next)
	if len(oldRoutes)+len(nextRoutes) == 0 {
		return nil
	}
	if !maps.Equal(oldRoutes, nextRoutes) ||
		channelFlagRoutesChanged(old.Channel, next.Channel, func(opts *configtypes.ChannelOptions) bool {
			return opts.Map.FullStateChannelPrefix != ""
		}) {
		return errors.New("cached map channel routing or state retention changed and requires a restart")
	}
	return nil
}

type cachedMapRoute struct {
	brokerName, pattern, subscriptionType, mode string
	keyTTL, streamTTL, metaTTL                  configtypes.Duration
	streamSize                                  int
	fullStatePrefix                             string
	fullStateInterval                           time.Duration
}

func cachedMapRoutes(cfg *config.Config) map[string]cachedMapRoute {
	cachedBrokers := map[string]bool{"": cfg.MapBroker.Cache.Enabled}
	for _, broker := range cfg.MapBrokers {
		cachedBrokers[broker.Name] = broker.Enabled && broker.Cache.Enabled
	}
	routes := make(map[string]cachedMapRoute)
	add := func(name string, opts *configtypes.ChannelOptions) {
		switch opts.SubscriptionType {
		case "map", "map_clients", "map_users":
		default:
			return
		}
		m := opts.Map
		if !cachedBrokers[m.BrokerName] {
			return
		}
		route := cachedMapRoute{
			brokerName: m.BrokerName, subscriptionType: opts.SubscriptionType, mode: m.Mode,
			keyTTL: m.KeyTTL, streamTTL: m.StreamTTL, metaTTL: m.MetaTTL, streamSize: m.StreamSize,
			fullStatePrefix: m.FullStateChannelPrefix,
		}
		if cfg.Channel.Patterns {
			route.pattern = opts.Pattern
		}
		if route.fullStatePrefix != "" {
			route.fullStateInterval = m.FullStateInterval()
		}
		routes[name] = route
	}
	add("", &cfg.Channel.WithoutNamespace)
	for i := range cfg.Channel.Namespaces {
		ns := &cfg.Channel.Namespaces[i]
		add(ns.Name, &ns.ChannelOptions)
	}
	return routes
}
