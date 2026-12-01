// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package config

import "fmt"

// CacheEmptyProxyName resolves an omitted name to the default proxy.
func CacheEmptyProxyName(name string) string {
	if name == "" {
		return DefaultProxyName
	}
	return name
}

func validateCacheEmptyProxy(name string, cfg Config) error {
	if name == DefaultProxyName {
		p := cfg.Channel.Proxy.CacheEmpty
		if err := validateProxy(name, p); err != nil {
			return fmt.Errorf("in channel.proxy.cache_empty: %w", err)
		}
		if p.Timeout < 0 {
			return fmt.Errorf("in channel.proxy.cache_empty: timeout must be positive")
		}
		return nil
	}
	for _, p := range cfg.Proxies {
		if p.Name == name && p.Timeout < 0 {
			return fmt.Errorf("in cache empty proxy %q: timeout must be positive", name)
		}
	}
	return nil
}
