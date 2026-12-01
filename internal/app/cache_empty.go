// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package app

import (
	"fmt"

	"github.com/xantos008/centrifunahuy-na-go/internal/client"
	"github.com/xantos008/centrifunahuy-na-go/internal/config"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
	"github.com/xantos008/centrifunahuy-na-go/internal/proxy"
)

func buildCacheEmptyProxies(cfg config.Config, proxyMap *client.ProxyMap, named map[string]configtypes.Proxy) error {
	build := func(opts configtypes.ChannelOptions) error {
		if !opts.CacheEmptyProxyEnabled {
			return nil
		}
		name := config.CacheEmptyProxyName(opts.CacheEmptyProxyName)
		if _, ok := proxyMap.CacheEmptyProxies[name]; ok {
			return nil
		}
		p, ok := named[name]
		if name == config.DefaultProxyName {
			p, ok = cfg.Channel.Proxy.CacheEmpty, true
		}
		if !ok {
			return fmt.Errorf("cache empty proxy %q not found", name)
		}
		outbound, err := proxy.GetCacheEmptyProxy(name, p)
		if err != nil {
			return fmt.Errorf("error creating cache empty proxy %q: %w", name, err)
		}
		proxyMap.CacheEmptyProxies[name] = outbound
		return nil
	}
	if err := build(cfg.Channel.WithoutNamespace); err != nil {
		return fmt.Errorf("channels without namespace: %w", err)
	}
	for _, ns := range cfg.Channel.Namespaces {
		if err := build(ns.ChannelOptions); err != nil {
			return fmt.Errorf("channel namespace %s: %w", ns.Name, err)
		}
	}
	return nil
}
