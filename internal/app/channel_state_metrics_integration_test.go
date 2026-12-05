// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.
//go:build integration

package app

import (
	"fmt"
	"hash/crc32"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/require"
	"github.com/xantos008/centrifunahuy-na-go/internal/brand"
)

func TestChannelStateMetricScrape(t *testing.T) {
	port := os.Getenv("CEDRAZEKA_TEST_STATE_REDIS_PORT")
	if port == "" {
		t.Skip("set CEDRAZEKA_TEST_STATE_REDIS_PORT to the disposable loopback Redis port")
	}
	n, err := strconv.ParseUint(port, 10, 16)
	require.NoError(t, err)
	require.NotZero(t, n)
	for _, mode := range []brand.Mode{brand.ModeDefault, brand.ModeCentrifugo} {
		t.Run(mode.String(), func(t *testing.T) {
			prior := brand.Current()
			brand.Set(mode)
			t.Cleanup(func() { brand.Set(prior) })
			t.Setenv(brand.EnvVar("HTTP_SERVER_PORT"), "0")
			var recoverHook atomic.Bool
			var acked atomic.Int32
			hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if !recoverHook.Load() {
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				acked.Add(1)
				_, _ = io.WriteString(w, `{"result":{}}`)
			}))
			t.Cleanup(hook.Close)
			cfg := fmt.Sprintf(`{
			  "http_server":{"address":"127.0.0.1"}, "usage_stats":{"disabled":true},
			  "prometheus":{"enabled":true}, "rpc":{"ping":{"enabled":true,"method":"ping"}},
			  "client":{"token":{"hmac_secret_key":"test-key"},"rate_limit":{
			    "client_command":{"enabled":true,"rpc":{"enabled":true,"buckets":[{"rate":1,"interval":"1h"}]}}
			  }},
			  "presence_manager":{"enabled":true,"type":"redis","redis":{"address":"127.0.0.1:%d",
			    "prefix":"metrics-fixture-%d","channel_state":{"num_partitions":2}}},
			  "channel":{"proxy":{"state":{"endpoint":%q,"timeout":"1s"}},
			    "without_namespace":{"presence":true,"state_proxy_enabled":true,"allow_subscribe_for_client":true}}
			}`, n, time.Now().UnixNano(), hook.URL)
			a, err := newTestApp(t, cfg)
			require.NoError(t, err)
			require.NoError(t, a.Start())
			const ch = "exit-private-channel-state"
			target := strconv.Itoa(int(crc32.ChecksumIEEE([]byte(ch)) % 2))
			name := brand.Ident() + "_channel_state_events_queue_consuming_lag_milliseconds"
			observe := func(backlog bool, snapshot string) {
				t.Helper()
				require.Eventually(t, func() bool {
					f := scrapePrometheusMetrics(t, a)[name]
					if len(f.GetMetric()) != 2 {
						return false
					}
					require.Equal(t, dto.MetricType_GAUGE, f.GetType())
					seen := map[string]bool{}
					for _, m := range f.GetMetric() {
						labels := map[string]string{}
						for _, l := range m.GetLabel() {
							labels[l.GetName()] = l.GetValue()
						}
						part := labels["partition"]
						require.Contains(t, []string{"0", "1"}, part)
						require.Equal(t, map[string]string{"name": "default", "partition": part}, labels)
						seen[part] = true
						if backlog && part == target {
							if m.GetGauge().GetValue() < 500 {
								return false
							}
						} else if m.GetGauge().GetValue() != 0 {
							return false
						}
					}
					return len(seen) == 2
				}, 8*time.Second, 100*time.Millisecond)
				captureExitMetrics(t, a, false, []string{ch}, snapshot)
			}
			observe(false, "state-idle")
			ws := connectRateLimitClient(t, a)
			require.NotNil(t, rateLimitCommand(t, ws, fmt.Sprintf(`{"id":2,"subscribe":{"channel":%q}}`, ch)).Subscribe)
			require.NotNil(t, rateLimitCommand(t, ws, `{"id":3,"rpc":{"method":"ping"}}`).Rpc)
			require.EqualValues(t, 111, rateLimitCommand(t, ws, `{"id":4,"rpc":{"method":"ping"}}`).GetError().GetCode())
			observe(true, "state-retry")
			recoverHook.Store(true)
			require.Eventually(t, func() bool { return acked.Load() > 0 }, 8*time.Second, 50*time.Millisecond)
			observe(false, "state-drained")
		})
	}
}

func TestNamedStatePresenceIntegration(t *testing.T) {
	port := os.Getenv("CEDRAZEKA_TEST_STATE_REDIS_PORT")
	if port == "" {
		t.Skip("set CEDRAZEKA_TEST_STATE_REDIS_PORT to the disposable loopback Redis port")
	}
	var notified atomic.Bool
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		notified.Store(true)
		_, _ = io.WriteString(w, `{"result":{}}`)
	}))
	t.Cleanup(hook.Close)
	cfg := fmt.Sprintf(`{"http_server":{"address":"127.0.0.1","port":"0"},
		"client":{"token":{"hmac_secret_key":"test-key"}},"usage_stats":{"disabled":true},
		"presence_managers":[{"name":"events","enabled":true,"type":"redis","redis":{
			"address":%q,"prefix":"named-state-%d","channel_state":{"num_partitions":1}}}],
		"channel":{"proxy":{"state":{"endpoint":%q,"timeout":"1s"}},
			"namespaces":[{"name":"room","presence":true,"state_proxy_enabled":true,
			"allow_subscribe_for_client":true,"presence_manager_name":"events"}]}}`,
		"127.0.0.1:"+port, time.Now().UnixNano(), hook.URL)
	a, err := newTestApp(t, cfg)
	require.NoError(t, err)
	require.NoError(t, a.Start())
	ws := connectRateLimitClient(t, a)
	require.NotNil(t, rateLimitCommand(t, ws, `{"id":2,"subscribe":{"channel":"room:one"}}`).Subscribe)
	stats, err := a.node.PresenceStats("room:one")
	require.NoError(t, err)
	require.Equal(t, 1, stats.NumClients)
	require.Eventually(t, notified.Load, 8*time.Second, 50*time.Millisecond)
}
