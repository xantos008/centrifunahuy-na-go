// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package config

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/xantos008/centrifunahuy-na-go/internal/brand"
)

func TestViewDefaultsIgnoreEnvironment(t *testing.T) {
	t.Setenv(brand.EnvVar("HTTP_SERVER_PORT"), "9001")
	t.Setenv(brand.EnvVar("ENGINE_REDIS_PREFIX"), "configured")
	effective := DefaultConfig()
	defaults, err := ViewDefaults()
	require.NoError(t, err)
	require.Equal(t, 9001, effective.HTTP.Port)
	require.Equal(t, 8000, defaults.HTTP.Port)
	require.Equal(t, "configured", effective.Engine.Redis.Prefix)
	require.Equal(t, brand.MapDefault("centrifugo"), defaults.Engine.Redis.Prefix)
}
