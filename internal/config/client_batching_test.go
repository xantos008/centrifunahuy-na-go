// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/xantos008/centrifunahuy-na-go/internal/brand"
)

func TestClientBatchingConfiguration(t *testing.T) {
	defaults := DefaultConfig()
	require.Zero(t, defaults.Client.WriteDelay)
	require.False(t, defaults.Client.WriteWithTimer)
	require.Zero(t, defaults.Client.QueueShrinkDelay)
	require.Equal(t, 16, defaults.Client.MaxMessagesInFrame)
	require.False(t, defaults.Client.ReplyWithoutQueue)

	path := filepath.Join(t.TempDir(), "batching.json")
	require.NoError(t, os.WriteFile(path, []byte(`{"client":{
		"write_delay":"20ms",
		"write_with_timer":true,
		"queue_shrink_delay":"-1s",
		"max_messages_in_frame":-1,
		"reply_without_queue":true
	}}`), 0o600))
	t.Setenv(brand.EnvVar("CLIENT_WRITE_DELAY"), "35ms")
	cfg, meta := getConfig(t, path)
	require.Empty(t, meta.UnknownKeys)
	require.Empty(t, meta.UnknownEnvs)
	require.NoError(t, cfg.Validate())

	client := EffectiveView(&defaults, &cfg).Client
	require.Equal(t, 35*time.Millisecond, client.WriteDelay.ToDuration())
	require.True(t, client.WriteWithTimer)
	require.Equal(t, -time.Second, client.QueueShrinkDelay.ToDuration())
	require.Equal(t, -1, client.MaxMessagesInFrame)
	require.True(t, client.ReplyWithoutQueue)
}

func TestClientBatchingValidation(t *testing.T) {
	for _, tt := range []struct {
		name          string
		settings      string
		errorContains string
	}{
		{"negative write delay", `"write_delay":"-1ms"`, "client.write_delay must be non-negative"},
		{"timer without delay", `"write_with_timer":true`, "client.write_with_timer requires"},
		{"positive shrink without delay", `"queue_shrink_delay":"1ms"`, "positive client.queue_shrink_delay requires"},
		{"negative shrink without delay", `"queue_shrink_delay":"-1ms"`, ""},
		{"positive shrink with delay", `"queue_shrink_delay":"1ms","write_delay":"1ms"`, ""},
		{"invalid negative frame limit", `"max_messages_in_frame":-2`, "client.max_messages_in_frame"},
		{"zero frame limit", `"max_messages_in_frame":0`, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "batching.json")
			require.NoError(t, os.WriteFile(path, []byte(`{"client":{`+tt.settings+`}}`), 0o600))
			cfg, _ := getConfig(t, path)
			if tt.errorContains == "" {
				require.NoError(t, cfg.Validate())
			} else {
				require.ErrorContains(t, cfg.Validate(), tt.errorContains)
			}
		})
	}
}
