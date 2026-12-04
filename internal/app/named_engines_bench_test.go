// Copyright (c) 2026 The Cedrazeka Authors. See LICENSE.

package app

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/centrifugal/centrifuge"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// BenchmarkNamespaceRedis uses the same channel, payload, Redis history and
// node operation in both cases. The control builds without named engine support.
func BenchmarkNamespaceRedis(b *testing.B) {
	addr := os.Getenv("CEDRAZEKA_TEST_REDIS_ADDR")
	if addr == "" {
		b.Skip("CEDRAZEKA_TEST_REDIS_ADDR is required")
	}
	for _, name := range []string{"default", "named"} {
		for _, operation := range []string{"publish", "history"} {
			b.Run(name+"/"+operation, func(b *testing.B) {
				if name == "named" && os.Getenv("CEDRAZEKA_TEST_NAMED_ENGINES") == "" {
					b.Skip("CEDRAZEKA_TEST_NAMED_ENGINES is required for the named route")
				}
				const channel = "chat:lobby"
				data := []byte(`{"number":1,"text":"namespace benchmark"}`)
				prefix := "namespacebench" + uuid.NewString()[:8]
				backend := fmt.Sprintf(`"broker":{"enabled":true,"type":"redis","redis":{"address":%q,"prefix":%q}}`, addr, prefix)
				var route string
				if name == "named" {
					backend = fmt.Sprintf(`"brokers":[{"name":"chat","enabled":true,"type":"redis","redis":{"address":%q,"prefix":%q}}]`, addr, prefix)
					route = `,"broker_name":"chat"`
				}
				cfg := fmt.Sprintf(`{"log":{"level":"error"}, %s,"channel":{"namespaces":[{"name":"chat","history_size":8,"history_ttl":"10m"%s}]}}`, backend, route)
				path := filepath.Join(b.TempDir(), "config.json")
				require.NoError(b, os.WriteFile(path, []byte(cfg), 0600))
				b.Setenv("CENTRIFUGO_HTTP_SERVER_PORT", "0")
				opts := Options{}
				a, err := New(Centrifugo(opts), path, opts)
				require.NoError(b, err)
				defer a.Close()
				require.NoError(b, a.Start())

				history := centrifuge.WithHistory(8, 10*time.Minute, 10*time.Minute)
				filter := centrifuge.WithLimit(8)
				for range 8 {
					_, err := a.node.Publish(channel, data, history)
					require.NoError(b, err)
				}
				b.ReportAllocs()
				if operation == "publish" {
					for b.Loop() {
						if _, err := a.node.Publish(channel, data, history); err != nil {
							b.Fatal(err)
						}
					}
					return
				}
				for b.Loop() {
					result, err := a.node.History(channel, filter)
					if err != nil || len(result.Publications) != 8 {
						b.Fatalf("history returned %d publications, err: %v", len(result.Publications), err)
					}
				}
			})
		}
	}
}
