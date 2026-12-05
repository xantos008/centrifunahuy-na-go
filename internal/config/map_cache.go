// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package config

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/centrifugal/centrifuge"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
)

func validateMapBrokerCache(path string, cache configtypes.MapBrokerCache) error {
	if !cache.Enabled {
		return nil
	}
	switch {
	case cache.MaxChannels < -1:
		return fmt.Errorf("%s.max_channels must be at least -1", path)
	case cache.IdleTimeout > 0 && cache.IdleTimeout.ToDuration() < time.Second:
		return fmt.Errorf("%s.idle_timeout must be at least 1s or negative to disable idle eviction", path)
	case cache.StreamSize < 0:
		return fmt.Errorf("%s.stream_size must be non-negative", path)
	case cache.SyncInterval < 0:
		return fmt.Errorf("%s.sync_interval must be non-negative", path)
	case cache.SyncConcurrency < 0:
		return fmt.Errorf("%s.sync_concurrency must be non-negative", path)
	case cache.SyncBatchSize < 0:
		return fmt.Errorf("%s.sync_batch_size must be non-negative", path)
	case cache.LoadTimeout < 0:
		return fmt.Errorf("%s.load_timeout must be non-negative", path)
	default:
		return nil
	}
}

func (c *Config) validateMapFullState() error {
	type fullStateRoute struct {
		prefix string
		source string
	}
	var routes []fullStateRoute
	validate := func(source string, opts *configtypes.ChannelOptions) error {
		name := "channel.without_namespace"
		if source != "" {
			name = "namespace " + source
		}
		if opts.Map.FullStateTickInterval < 0 {
			return fmt.Errorf("%s: map.full_state_tick_interval must be non-negative", name)
		}
		prefix := opts.Map.FullStateChannelPrefix
		if prefix == "" {
			return nil
		}
		switch opts.SubscriptionType {
		case "map", "map_clients", "map_users":
		default:
			return fmt.Errorf("%s: map.full_state_channel_prefix requires a map subscription type", name)
		}
		cacheEnabled := c.MapBroker.Cache.Enabled
		if opts.Map.BrokerName != "" {
			cacheEnabled = slices.ContainsFunc(c.MapBrokers, func(b configtypes.NamedMapBroker) bool {
				return b.Name == opts.Map.BrokerName && b.Enabled && b.Cache.Enabled
			})
		}
		if !cacheEnabled {
			return fmt.Errorf("%s: map.full_state_channel_prefix requires the selected map broker cache to be enabled", name)
		}
		routes = append(routes, fullStateRoute{prefix: prefix, source: source})
		return nil
	}
	if err := validate("", &c.Channel.WithoutNamespace); err != nil {
		return err
	}
	for i := range c.Channel.Namespaces {
		ns := &c.Channel.Namespaces[i]
		if err := validate(ns.Name, &ns.ChannelOptions); err != nil {
			return err
		}
	}
	slices.SortFunc(routes, func(a, b fullStateRoute) int { return strings.Compare(a.prefix, b.prefix) })
	for i := 1; i < len(routes); i++ {
		if strings.HasPrefix(routes[i].prefix, routes[i-1].prefix) {
			return fmt.Errorf("map.full_state_channel_prefix values %q and %q overlap", routes[i-1].prefix, routes[i].prefix)
		}
	}
	for _, route := range routes {
		if err := c.validateStaticFullStateTarget(route.prefix, route.source); err != nil {
			return err
		}
	}
	return nil
}

func (c *Config) validateStaticFullStateTarget(prefix, source string) error {
	ch := &c.Channel
	if ch.Patterns && strings.HasPrefix(prefix, "/") {
		// A pattern can match a suffix supplied by the subscriber. The
		// resolved channel options are checked at subscription time.
		return c.validateDynamicFullStateTarget(prefix, true)
	}
	if ch.NamespaceBoundary == "" {
		return c.validateFullStateTarget(prefix, "")
	}
	// If the prefix contains only part of the private prefix or namespace,
	// the suffix can affect which namespace the derived channel resolves to.
	if prefix != ch.PrivatePrefix && strings.HasPrefix(ch.PrivatePrefix, prefix) {
		return c.validateDynamicFullStateTarget(prefix, false)
	}
	trimmed := strings.TrimPrefix(prefix, ch.PrivatePrefix)
	if namespace, _, ok := strings.Cut(trimmed, ch.NamespaceBoundary); ok {
		return c.validateFullStateTarget(prefix, namespace)
	}
	sourceOpts, _, _ := channelOpts(c, source)
	if source == "" || (ch.Patterns && sourceOpts.Pattern != "") {
		return c.validateDynamicFullStateTarget(prefix, false)
	}
	// A conventional named source provides the missing separator. The raw
	// channel may also be private, yielding a second candidate target.
	suffix := source + ch.NamespaceBoundary
	public, _, _ := strings.Cut(trimmed+suffix, ch.NamespaceBoundary)
	private, _, _ := strings.Cut(trimmed+ch.PrivatePrefix+suffix, ch.NamespaceBoundary)
	if !strings.HasPrefix(suffix, ch.PrivatePrefix) || ch.PrivatePrefix == "" {
		if c.validateFullStateTarget(prefix, public) == nil {
			return nil
		}
	}
	return c.validateFullStateTarget(prefix, private)
}

func (c *Config) validateFullStateTarget(prefix, namespace string) error {
	opts, found, _ := channelOpts(c, namespace)
	if !found || (c.Channel.Patterns && opts.Pattern != "") || !supportsFullState(&opts) {
		return fmt.Errorf("map.full_state_channel_prefix %q must resolve to a stream namespace allowing Fossil deltas", prefix)
	}
	return nil
}

func (c *Config) validateDynamicFullStateTarget(prefix string, patternOnly bool) error {
	if !patternOnly && supportsFullState(&c.Channel.WithoutNamespace) {
		return nil
	}
	for i := range c.Channel.Namespaces {
		opts := &c.Channel.Namespaces[i].ChannelOptions
		pattern := c.Channel.Patterns && opts.Pattern != ""
		if pattern == patternOnly && supportsFullState(opts) {
			return nil
		}
	}
	return fmt.Errorf("map.full_state_channel_prefix %q requires a stream namespace allowing Fossil deltas", prefix)
}

func supportsFullState(opts *configtypes.ChannelOptions) bool {
	return (opts.SubscriptionType == "" || opts.SubscriptionType == "stream") &&
		slices.Contains(opts.AllowedDeltaTypes, centrifuge.DeltaTypeFossil)
}
