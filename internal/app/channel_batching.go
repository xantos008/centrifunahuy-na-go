// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package app

import (
	"maps"
	"slices"

	"github.com/centrifugal/centrifuge"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
)

func channelBatchConfig(opts *configtypes.ChannelOptions) centrifuge.ChannelBatchConfig {
	if !channelBatchingEnabled(opts) {
		return centrifuge.ChannelBatchConfig{}
	}
	return centrifuge.ChannelBatchConfig{
		MaxSize:                opts.BatchMaxSize,
		MaxDelay:               opts.BatchMaxDelay.ToDuration(),
		FlushLatestPublication: opts.BatchFlushLatest,
	}
}

func channelBatchingEnabled(opts *configtypes.ChannelOptions) bool {
	return opts.BatchMaxSize > 0 || opts.BatchMaxDelay > 0
}

func hasChannelBatching(cfg configtypes.Channel) bool {
	return channelBatchingEnabled(&cfg.WithoutNamespace) || slices.ContainsFunc(cfg.Namespaces, func(ns configtypes.ChannelNamespace) bool {
		return channelBatchingEnabled(&ns.ChannelOptions)
	})
}

func channelBatchingChanged(old, next configtypes.Channel) bool {
	if !hasChannelBatching(old) && !hasChannelBatching(next) {
		return false
	}
	if channelFlagRoutesChanged(old, next, channelBatchingEnabled) ||
		channelBatchConfig(&old.WithoutNamespace) != channelBatchConfig(&next.WithoutNamespace) {
		return true
	}
	values := func(cfg configtypes.Channel) map[string]centrifuge.ChannelBatchConfig {
		batches := make(map[string]centrifuge.ChannelBatchConfig)
		for _, ns := range cfg.Namespaces {
			if channelBatchingEnabled(&ns.ChannelOptions) {
				batches[ns.Name] = channelBatchConfig(&ns.ChannelOptions)
			}
		}
		return batches
	}
	return !maps.Equal(values(old), values(next))
}
