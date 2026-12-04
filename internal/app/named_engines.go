// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package app

import (
	"fmt"
	"maps"
	"reflect"
	"slices"

	"github.com/centrifugal/centrifuge"
	"github.com/xantos008/centrifunahuy-na-go/internal/config"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
)

// The registry is built before Start. Readers use the configuration container
// for the same namespace and pattern resolution as subscriptions.
type namedEngines struct {
	brokers  map[string]centrifuge.Broker
	presence map[string]centrifuge.PresenceManager
	maps     map[string]centrifuge.MapBroker
}

func engineSelector[T any](container *config.Container, engines map[string]T, name func(*configtypes.ChannelOptions) string) func(string) (T, bool) {
	return func(ch string) (T, bool) {
		opts, ok, _ := container.ChannelOptionsRef(ch)
		if !ok {
			var zero T
			return zero, false
		}
		engine, found := engines[name(opts)]
		return engine, found
	}
}

func newNamedEngines(cfg *config.Config) namedEngines {
	var engines namedEngines
	if slices.ContainsFunc(cfg.Brokers, func(b configtypes.NamedBroker) bool { return b.Enabled }) {
		engines.brokers = make(map[string]centrifuge.Broker)
	}
	if slices.ContainsFunc(cfg.PresenceManagers, func(m configtypes.NamedPresenceManager) bool { return m.Enabled }) {
		engines.presence = make(map[string]centrifuge.PresenceManager)
	}
	if slices.ContainsFunc(cfg.MapBrokers, func(b configtypes.NamedMapBroker) bool { return b.Enabled }) {
		engines.maps = make(map[string]centrifuge.MapBroker)
	}
	return engines
}

func (a *App) setNamedEngineSelectors(cfg *centrifuge.Config) {
	if a.named.brokers != nil {
		cfg.GetBroker = engineSelector(a.container, a.named.brokers, func(o *configtypes.ChannelOptions) string { return o.BrokerName })
	}
	if a.named.presence != nil {
		cfg.GetPresenceManager = engineSelector(a.container, a.named.presence, func(o *configtypes.ChannelOptions) string { return o.PresenceManagerName })
	}
	if a.named.maps != nil {
		cfg.Map.GetMapBroker = engineSelector(a.container, a.named.maps, func(o *configtypes.ChannelOptions) string { return o.Map.BrokerName })
	}
}

func (a *App) configureNamedEngines() error {
	cfg := a.container.ConfigRef()
	for _, entry := range cfg.Brokers {
		if !entry.Enabled {
			continue
		}
		label := "broker " + entry.Name
		broker, _, err := a.newStreamBroker(entry.Name, entry.Broker)
		if err != nil {
			return fmt.Errorf("%s: %w", label, err)
		}
		a.closeOnStop(label, broker)
		a.named.brokers[entry.Name] = broker
	}
	for _, entry := range cfg.PresenceManagers {
		if !entry.Enabled {
			continue
		}
		label := "presence manager " + entry.Name
		manager, _, err := a.createRedisPresenceManager(label, entry.Redis)
		if err != nil {
			return fmt.Errorf("%s: %w", label, err)
		}
		a.closeOnStop(label, manager)
		manager, err = a.configureChannelState(entry.Name, manager)
		if err != nil {
			return fmt.Errorf("%s channel state: %w", label, err)
		}
		a.named.presence[entry.Name] = manager
	}
	for _, entry := range cfg.MapBrokers {
		if !entry.Enabled {
			continue
		}
		label := "map broker " + entry.Name
		broker, _, err := a.newMapBroker(entry.Name, entry.MapBroker)
		if err != nil {
			return fmt.Errorf("%s: %w", label, err)
		}
		a.closeOnStop(label, broker)
		a.named.maps[entry.Name] = broker
	}
	return nil
}

// Run initializes shared poll and the default handlers. Register additional
// data-plane handlers afterwards, before exposing the transport listeners.
func (a *App) startNamedEngines() error {
	for _, entry := range a.cfg.Brokers {
		if broker := a.named.brokers[entry.Name]; broker != nil {
			if err := broker.RegisterBrokerEventHandler(a.node); err != nil {
				return fmt.Errorf("start broker %s: %w", entry.Name, err)
			}
		}
	}
	for _, entry := range a.cfg.MapBrokers {
		if broker := a.named.maps[entry.Name]; broker != nil {
			if err := broker.RegisterEventHandler(a.node); err != nil {
				return fmt.Errorf("start map broker %s: %w", entry.Name, err)
			}
		}
	}
	return nil
}

type engineRoute struct {
	pattern, broker, presence, mapBroker string
}

func engineRoutes(ch configtypes.Channel) map[string]engineRoute {
	routes := make(map[string]engineRoute)
	add := func(ns, pattern string, opts *configtypes.ChannelOptions) {
		r := engineRoute{broker: opts.BrokerName, presence: opts.PresenceManagerName, mapBroker: opts.Map.BrokerName}
		if ch.Patterns {
			r.pattern = pattern
		}
		if r != (engineRoute{}) {
			routes[ns] = r
		}
	}
	add("", "", &ch.WithoutNamespace)
	for _, ns := range ch.Namespaces {
		add(ns.Name, ns.Pattern, &ns.ChannelOptions)
	}
	return routes
}

func namedEnginesChanged(old, next *config.Config) bool {
	if len(old.Brokers)+len(next.Brokers)+len(old.MapBrokers)+len(next.MapBrokers)+len(old.PresenceManagers)+len(next.PresenceManagers) == 0 {
		return false
	}
	return !reflect.DeepEqual(old.Brokers, next.Brokers) || !reflect.DeepEqual(old.PresenceManagers, next.PresenceManagers) ||
		!reflect.DeepEqual(old.MapBrokers, next.MapBrokers) || old.Channel.NamespaceBoundary != next.Channel.NamespaceBoundary ||
		old.Channel.PrivatePrefix != next.Channel.PrivatePrefix || old.Channel.Patterns != next.Channel.Patterns ||
		!maps.Equal(engineRoutes(old.Channel), engineRoutes(next.Channel))
}
