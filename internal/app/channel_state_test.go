// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package app

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/xantos008/centrifunahuy-na-go/internal/config"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
)

func TestChannelStateReload(t *testing.T) {
	makeConfig := func() config.Config {
		cfg := config.DefaultConfig()
		cfg.Engine.Type = "redis"
		cfg.Channel.Proxy.State.Endpoint = "http://localhost:3000/channel_state"
		cfg.Channel.Namespaces = []configtypes.ChannelNamespace{{
			Name:           "chat",
			ChannelOptions: configtypes.ChannelOptions{Presence: true, StateProxyEnabled: true},
		}}
		return cfg
	}
	for _, tt := range []struct {
		name   string
		change func(*config.Config)
		want   string
	}{
		{"unchanged", func(*config.Config) {}, ""},
		{"unrelated_channel_option", func(c *config.Config) { c.Channel.Namespaces[0].JoinLeave = true }, ""},
		{"new_unmonitored_namespace", func(c *config.Config) {
			c.Channel.Namespaces = append(c.Channel.Namespaces, configtypes.ChannelNamespace{Name: "new"})
		}, ""},
		{"endpoint", func(c *config.Config) { c.Channel.Proxy.State.Endpoint = "grpc://localhost:3001" }, "proxy or Redis presence settings changed"},
		{"partitions", func(c *config.Config) { c.Engine.Redis.ChannelState.NumPartitions = 32 }, "proxy or Redis presence settings changed"},
		{"vacated_delay", func(c *config.Config) {
			c.Engine.Redis.ChannelState.VacatedEventDelay = configtypes.Duration(time.Second)
		}, "proxy or Redis presence settings changed"},
		{"redis_addresses", func(c *config.Config) { c.Engine.Redis.Address = []string{"redis://localhost:6390"} }, "proxy or Redis presence settings changed"},
		{"namespace_boundary", func(c *config.Config) { c.Channel.NamespaceBoundary = "|" }, "state routing changed"},
		{"disable", func(c *config.Config) { c.Channel.Namespaces[0].StateProxyEnabled = false }, "state routing changed"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			old, next := makeConfig(), makeConfig()
			tt.change(&next)
			err := checkChannelStateReload(&old, &next)
			if tt.want == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, tt.want)
			}
		})
	}
	old, next := config.DefaultConfig(), makeConfig()
	require.ErrorContains(t, checkChannelStateReload(&old, &next), "state routing changed")
}
