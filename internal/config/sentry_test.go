// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package config

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/xantos008/centrifunahuy-na-go/internal/brand"
	"github.com/xantos008/centrifunahuy-na-go/internal/configredact"
)

const sentryTestDSN = "https://dev-public-key@error-sink.test/relay/123"

func TestConfigSentryFile(t *testing.T) {
	defaults, _ := getConfig(t, "")
	require.False(t, defaults.Sentry.Enabled)
	require.Empty(t, defaults.Sentry.DSN)
	require.Equal(t, 1.0, defaults.Sentry.SampleRate)
	require.NoError(t, defaults.Validate())
	viewDefaults, err := ViewDefaults()
	require.NoError(t, err)
	require.Equal(t, defaults.Sentry.SampleRate, viewDefaults.Sentry.SampleRate)

	path := filepath.Join(t.TempDir(), "config.json")
	require.NoError(t, os.WriteFile(path, []byte(`{
		"sentry": {"enabled": true, "dsn": "`+sentryTestDSN+`", "environment": "staging", "sample_rate": 0}
	}`), 0o600))
	cfg, meta := getConfig(t, path)
	require.Empty(t, meta.UnknownKeys)
	require.True(t, cfg.Sentry.Enabled)
	require.Equal(t, sentryTestDSN, cfg.Sentry.DSN)
	require.Equal(t, "staging", cfg.Sentry.Environment)
	require.Zero(t, cfg.Sentry.SampleRate, "explicit zero is preserved")
	require.NoError(t, cfg.Validate())

	t.Run("environment overrides explicit file zero", func(t *testing.T) {
		t.Setenv(brand.EnvVar("SENTRY_SAMPLE_RATE"), "0.5")
		cfg, _ := getConfig(t, path)
		require.Equal(t, 0.5, cfg.Sentry.SampleRate)
	})

	require.NoError(t, os.WriteFile(path, []byte(`{"sentry": {"sample_rates": 0.5}}`), 0o600))
	_, meta = getConfig(t, path)
	require.Equal(t, []string{"sentry.sample_rates"}, meta.UnknownKeys)
}

func TestConfigSentryEnv(t *testing.T) {
	for _, mode := range []brand.Mode{brand.ModeDefault, brand.ModeCentrifugo} {
		t.Run(string(mode), func(t *testing.T) {
			previous := brand.Current()
			brand.Set(mode)
			t.Cleanup(func() { brand.Set(previous) })
			t.Setenv(brand.EnvVar("SENTRY_ENABLED"), "true")
			t.Setenv(brand.EnvVar("SENTRY_DSN"), "http://dev-public-key@127.0.0.1:8081/123")
			t.Setenv(brand.EnvVar("SENTRY_ENVIRONMENT"), "dev-local")
			t.Setenv(brand.EnvVar("SENTRY_SAMPLE_RATE"), "0.25")

			cfg, meta := getConfig(t, "")
			require.Empty(t, meta.UnknownEnvs)
			require.True(t, cfg.Sentry.Enabled)
			require.Equal(t, "http://dev-public-key@127.0.0.1:8081/123", cfg.Sentry.DSN)
			require.Equal(t, "dev-local", cfg.Sentry.Environment)
			require.Equal(t, 0.25, cfg.Sentry.SampleRate)
			require.NoError(t, cfg.Validate())
			t.Setenv(brand.EnvVar("SENTRY_SAMPLE_RATE"), "0")
			cfg, _ = getConfig(t, "")
			require.Zero(t, cfg.Sentry.SampleRate, "explicit environment zero is preserved")
		})
	}
}

func TestConfigSentryValidation(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Sentry.Enabled = true
	for _, tc := range []struct{ name, dsn string }{
		{"missing", ""},
		{"scheme", "ftp://dev-key@error-sink.test/123"},
		{"host", "https://dev-key@/123"},
		{"key", "https://error-sink.test/123"},
		{"empty key", "https://@error-sink.test/123"},
		{"password", "https://dev-key:private-password@error-sink.test/123"},
		{"empty password", "https://dev-key:@error-sink.test/123"},
		{"missing project", "https://dev-key@error-sink.test/"},
		{"non-numeric project", "https://dev-key@error-sink.test/project"},
		{"query", "https://dev-key@error-sink.test/123?token=private-query"},
		{"empty query", "https://dev-key@error-sink.test/123?"},
		{"fragment", "https://dev-key@error-sink.test/123#private-fragment"},
		{"empty fragment", "https://dev-key@error-sink.test/123#"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			invalid := cfg
			invalid.Sentry.DSN = tc.dsn
			err := invalid.Validate()
			require.ErrorContains(t, err, "sentry.dsn")
			require.NotContains(t, err.Error(), "private-")
			require.NotContains(t, err.Error(), "dev-key")
		})
	}

	cfg.Sentry.DSN = sentryTestDSN
	for _, environment := range []string{"", "staging", strings.Repeat("a", 64)} {
		cfg.Sentry.Environment = environment
		require.NoError(t, cfg.Validate())
	}
	for _, environment := range []string{"staging blue", "staging\tblue", "staging\u00a0blue", "deploy/staging", "None", strings.Repeat("a", 65)} {
		cfg.Sentry.Environment = environment
		require.ErrorContains(t, cfg.Validate(), "sentry.environment")
	}

	cfg.Sentry.Environment = "staging"
	for _, rate := range []float64{0, 0.3, 1} {
		cfg.Sentry.SampleRate = rate
		require.NoError(t, cfg.Validate())
	}
	for _, rate := range []float64{-0.1, 1.1, math.NaN(), math.Inf(1), math.Inf(-1)} {
		cfg.Sentry.SampleRate = rate
		require.ErrorContains(t, cfg.Validate(), "sentry.sample_rate")
	}
}

func TestConfigSentryRedaction(t *testing.T) {
	defaults, err := ViewDefaults()
	require.NoError(t, err)
	cfg := *defaults
	cfg.Sentry.Enabled = true
	cfg.Sentry.DSN = sentryTestDSN
	cfg.Sentry.Environment = "dev-local"
	cfg.Sentry.SampleRate = 0
	for _, view := range []struct {
		name string
		tree configredact.Response
	}{
		{"default", configredact.Build(cfg, defaults, configredact.Options{})},
		{"admin", configredact.BuildAdmin(cfg, defaults, false)},
		{"admin overrides", configredact.BuildAdmin(cfg, defaults, true)},
	} {
		t.Run(view.name, func(t *testing.T) {
			data, err := json.Marshal(view.tree)
			require.NoError(t, err)
			require.Contains(t, string(data), `"key":"dsn","kind":"secret","set":true`)
			require.Contains(t, string(data), `"key":"environment","kind":"string","value":"dev-local"`)
			require.Contains(t, string(data), `"key":"sample_rate","kind":"number","value":0,"overridden":true`)
			require.NotContains(t, string(data), "dev-public-key")
			require.NotContains(t, string(data), "error-sink.test")
		})
	}
}
