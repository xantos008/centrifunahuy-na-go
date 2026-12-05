// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package app

import (
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMapCacheReload(t *testing.T) {
	const initial = `{
		"map_broker":{"cache":{"enabled":true,"max_channels":10000}},
		"channel":{"patterns":true,"namespaces":[
			{"name":"maps","pattern":"/maps/:id","subscription_type":"map","allow_subscribe_for_client":true,
				"map":{"mode":"persistent","stream_size":15,"full_state_channel_prefix":"frames:","full_state_tick_interval":"250ms"}},
			{"name":"frames","allowed_delta_types":["fossil"]}
		]}
	}`
	a, err := newTestApp(t, initial)
	require.NoError(t, err)

	tests := []struct {
		name        string
		before      string
		after       string
		wantRestart string
	}{
		{"global cache setting", `"max_channels":10000`, `"max_channels":500`, "map broker cache configuration changed"},
		{"cache route pattern", `"/maps/:id"`, `"/maps-alt/:id"`, "cached map channel routing"},
		{"cache route shadow", `"allowed_delta_types":["fossil"]}`, `"allowed_delta_types":["fossil"]},{"name":"shadow","pattern":"/maps/one"}`, "cached map channel routing"},
		{"map stream size", `"stream_size":15`, `"stream_size":25`, "cached map channel routing"},
		{"map mode", `"mode":"persistent"`, `"mode":"recoverable","key_ttl":"1m"`, "cached map channel routing"},
		{"map stream retention", `"stream_size":15`, `"stream_size":15,"stream_ttl":"2m"`, "cached map channel routing"},
		{"full-state prefix", `"frames:"`, `"frames:new:"`, "cached map channel routing"},
		{"full-state interval", `"250ms"`, `"50ms"`, "cached map channel routing"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := strings.Replace(initial, tt.before, tt.after, 1)
			require.NotEqual(t, initial, cfg)
			require.NoError(t, os.WriteFile(a.configFile, []byte(cfg), 0o600))
			before := a.container.ConfigRef()
			err := a.reloadFromFile()
			require.ErrorContains(t, err, tt.wantRestart)
			require.ErrorContains(t, err, "requires a restart")
			require.Same(t, before, a.container.ConfigRef())
		})
	}

	cfg := strings.NewReplacer(
		`"max_channels":10000`, `"max_channels":0`,
		`"250ms"`, `"0s"`,
		`"allow_subscribe_for_client":true`, `"allow_subscribe_for_client":false`,
	).Replace(initial)
	require.NoError(t, os.WriteFile(a.configFile, []byte(cfg), 0o600))
	require.NoError(t, a.reloadFromFile())
	opts, found, err := a.container.ChannelOptionsRef("/maps/one")
	require.NoError(t, err)
	require.True(t, found)
	require.False(t, opts.SubscribeForClient)
}
