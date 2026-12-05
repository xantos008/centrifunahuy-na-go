//go:build integration

// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package app

import (
	"fmt"
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestAppAtMostOnceFossilRedis(t *testing.T) {
	addr := os.Getenv("CEDRAZEKA_TEST_REDIS_ADDR")
	if addr == "" {
		t.Skip("set CEDRAZEKA_TEST_REDIS_ADDR to the disposable loopback Redis address")
	}
	for _, format := range []string{"json", "protobuf"} {
		t.Run(format, func(t *testing.T) {
			dataFormat := "json"
			if format == "protobuf" {
				dataFormat = "binary"
			}
			engine := fmt.Sprintf(`"engine":{"type":"redis","redis":{"address":%q,"prefix":%q}},`,
				addr, "bandwidth-"+uuid.NewString())
			cfg := fmt.Sprintf(bandwidthDeltaConfig, engine, dataFormat)
			listener, err := newTestApp(t, cfg)
			require.NoError(t, err)
			require.NoError(t, listener.Start())
			publisher, err := newTestApp(t, cfg)
			require.NoError(t, err)
			require.NoError(t, publisher.Start())
			checkAtMostOnceFossil(t, listener, publisher, format)
		})
	}
}
