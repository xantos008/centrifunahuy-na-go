// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package ratelimit

import (
	"time"

	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
)

type rule struct {
	key     string
	buckets []configtypes.RateLimitBucket
	ttl     time.Duration
}

func newRule(key string, policy configtypes.RateLimitPolicy) *rule {
	if !policy.Enabled || len(policy.Buckets) == 0 {
		return nil
	}
	r := &rule{key: key, buckets: policy.Buckets}
	for _, b := range r.buckets {
		r.ttl = max(r.ttl, b.Interval.ToDuration())
	}
	return r
}

var commands = [...]string{"connect", "subscribe", "unsubscribe", "publish", "history", "presence", "presence_stats", "refresh", "sub_refresh", "rpc", "map_publish", "map_remove", "track", "untrack"}

type commandRules struct {
	base      *rule
	overrides map[string]*rule
}

type layer struct {
	name     string
	dry      bool
	total    *rule
	commands map[string]commandRules
}

type commandLookup func(string) (configtypes.RateLimitPolicy, []configtypes.RateLimitNamespaceOverride)

func newLayer(name string, enabled, dry bool, total, fallback configtypes.RateLimitPolicy, lookup commandLookup, rpc configtypes.RateLimitRPC) *layer {
	if !enabled {
		return nil
	}
	l := &layer{name: name, dry: dry, total: newRule("total", total), commands: make(map[string]commandRules)}
	for _, cmd := range commands {
		base, namespaces := lookup(cmd)
		if !base.Enabled || len(base.Buckets) == 0 {
			base = fallback
		}
		def := commandRules{base: newRule(cmd, base)}
		addOverride := func(scope string, policy configtypes.RateLimitPolicy) {
			if !policy.Enabled {
				return
			}
			if def.overrides == nil {
				def.overrides = make(map[string]*rule)
			}
			if len(policy.Buckets) == 0 {
				policy = fallback
			}
			def.overrides[scope] = newRule(cmd+"."+scope, policy)
		}
		for _, ns := range namespaces {
			addOverride(ns.NamespaceName, ns.RateLimitPolicy)
		}
		if cmd == "rpc" {
			for _, m := range rpc.MethodOverrides {
				addOverride(m.Method, m.RateLimitPolicy)
			}
			for method, p := range rpc.MethodOverride {
				addOverride(method, p)
			}
		}
		l.commands[cmd] = def
	}
	return l
}

func (l *layer) resolve(cmd, scope string) (*rule, string) {
	entry := l.commands[cmd]
	if r, ok := entry.overrides[scope]; ok {
		if cmd == "rpc" {
			return r, "rpc." + scope
		}
		return r, cmd
	}
	return entry.base, cmd
}
