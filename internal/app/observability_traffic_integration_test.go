// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.
//go:build integration

package app

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	collector "go.opentelemetry.io/proto/otlp/collector/metrics/v1"
	metricspb "go.opentelemetry.io/proto/otlp/metrics/v1"

	"github.com/xantos008/centrifunahuy-na-go/internal/brand"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
)

// TestObservabilityExitTraffic measures an in-process server with real loopback
// clients and local exporters. Runtime allocation counters include the driver,
// server, workload and the local OTLP receiver. ClickHouse runs separately.
func TestObservabilityExitTraffic(t *testing.T) {
	if os.Getenv("CEDRAZEKA_OBSERVABILITY_MEASURE_TRAFFIC") != "1" {
		t.Skip("set CEDRAZEKA_OBSERVABILITY_MEASURE_TRAFFIC=1 for the traffic measurement")
	}
	for _, mode := range []struct {
		name           string
		enabled, fault bool
	}{
		{name: "disabled"},
		{name: "healthy", enabled: true},
		{name: "outage", enabled: true, fault: true},
	} {
		t.Run(mode.name, func(t *testing.T) {
			ctx, conn, address, database := newAnalyticsDeliveryDB(t)
			proxy, proxied := newAnalyticsNativeProxy(t, address)
			c := &mountedOTLPCollector{requests: make(chan *collector.ExportMetricsServiceRequest, 32)}
			var unavailable atomic.Bool
			var failedExports atomic.Uint64
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if unavailable.Load() {
					failedExports.Add(1)
					http.Error(w, "fixture unavailable", http.StatusServiceUnavailable)
					return
				}
				c.ServeHTTP(w, r)
			}))
			t.Cleanup(server.Close)
			mountedOTLPEnv(t, "http/protobuf", server.URL)
			t.Setenv("OTEL_METRIC_EXPORT_INTERVAL", "100")
			t.Setenv(brand.EnvVar("HTTP_SERVER_PORT"), "0")

			cfg := observabilityExitConfig(proxied, database, mode.enabled)
			const capacity = 8192
			opts := configtypes.AnalyticsExportOptions{
				Enabled: true, FlushInterval: configtypes.Duration(25 * time.Millisecond),
				FlushSize: 4096, MaxBufferSize: capacity,
			}
			cfg.ClickHouseAnalytics.Export.Publications.AnalyticsExportOptions = opts
			cfg.ClickHouseAnalytics.Export.Operations.AnalyticsExportOptions = opts
			a := startAnalyticsDeliveryApp(t, cfg)
			const workers, warmPerWorker, operationsPerWorker = 4, 256, 4096
			clients := make([]observabilityExitClient, workers)
			for i := range clients {
				clients[i], _ = connectObservabilityExitClient(t, a, i, map[string]string{"region": fmt.Sprintf("region-%d", i), "tier": "gold"})
				require.NoError(t, clients[i].ws.SetReadDeadline(time.Now().Add(25*time.Second)))
				require.NoError(t, clients[i].ws.SetWriteDeadline(time.Now().Add(25*time.Second)))
			}
			stored := func(tb require.TestingT) uint64 {
				var n uint64
				require.NoError(tb, conn.QueryRow(ctx, "SELECT count() FROM "+database+".publications").Scan(&n))
				return n
			}
			waitStored := func(want uint64) {
				require.EventuallyWithT(t, func(c *assert.CollectT) {
					assert.Equal(c, want, stored(c))
				}, 5*time.Second, 25*time.Millisecond)
			}
			runExitTraffic(t, clients, make([]time.Duration, workers*warmPerWorker))
			if mode.enabled {
				waitStored(workers * warmPerWorker)
				waitMountedOTLP(t, c, func(m map[string]*metricspb.Metric) bool {
					return len(m[brand.Ident()+"_client_connections_inflight"].GetGauge().GetDataPoints()) == workers
				})
			}
			if mode.fault {
				proxy.setMode(analyticsRefuse)
				unavailable.Store(true)
			}
			runExitTraffic(t, clients, make([]time.Duration, workers*warmPerWorker))
			if mode.fault {
				require.Eventually(t, func() bool { return proxy.refused.Load() > 0 && failedExports.Load() > 0 }, 5*time.Second, 10*time.Millisecond)
			}

			latencies := make([]time.Duration, workers*operationsPerWorker)
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			elapsed := runExitTraffic(t, clients, latencies)
			runtime.ReadMemStats(&after)
			slices.Sort(latencies)
			percentile := func(p int) time.Duration { return latencies[(len(latencies)*p+99)/100-1] }
			n := float64(len(latencies))
			t.Logf("%s GOOS=%s GOARCH=%s GOMAXPROCS=%d workers=%d completed=%d elapsed=%s throughput=%.1f op/s p50=%s p95=%s p99=%s B/op=%.1f allocs/op=%.2f",
				runtime.Version(), runtime.GOOS, runtime.GOARCH, runtime.GOMAXPROCS(0), workers, len(latencies), elapsed,
				n/elapsed.Seconds(), percentile(50), percentile(95), percentile(99),
				float64(after.TotalAlloc-before.TotalAlloc)/n, float64(after.Mallocs-before.Mallocs)/n)

			total := uint64(workers*warmPerWorker*2 + len(latencies))
			_, drops := publicationAnalyticsMetric(t, a, "drop_count", "")
			switch {
			case mode.fault:
				failed, _ := publicationAnalyticsMetric(t, a, "flush_duration_seconds_histogram", "error")
				require.Positive(t, failed)
				require.EqualValues(t, workers*warmPerWorker, stored(t))
				require.EqualValues(t, total-workers*warmPerWorker-capacity, drops)
				proxy.setMode(analyticsForward)
				unavailable.Store(false)
				waitStored(total - uint64(drops))
				waitMountedOTLP(t, c, func(m map[string]*metricspb.Metric) bool {
					return mountedOTLPTotal(m[brand.Ident()+"_node_messages_sent_count"].GetSum().GetDataPoints()) >= float64(total)
				})
			case mode.enabled:
				require.Zero(t, drops)
				waitStored(total)
			default:
				require.Nil(t, a.analyticsExporter)
				requireMountedMetricsStatus(t, a, http.StatusNotFound)
				require.Empty(t, c.requests)
			}
			t.Logf("publication accounting total=%d drops=%.0f", total, drops)
			for _, c := range clients {
				require.NoError(t, c.ws.Close())
			}
		})
	}
}

func runExitTraffic(t *testing.T, clients []observabilityExitClient, latencies []time.Duration) time.Duration {
	t.Helper()
	var workers sync.WaitGroup
	start := make(chan struct{})
	errs := make(chan error, len(clients))
	perWorker := len(latencies) / len(clients)
	for i, client := range clients {
		samples := latencies[i*perWorker : (i+1)*perWorker]
		workers.Go(func() {
			<-start
			for i := range samples {
				sent := time.Now()
				if err := client.publish(); err != nil {
					errs <- err
					return
				}
				samples[i] = time.Since(sent)
			}
		})
	}
	started := time.Now()
	close(start)
	workers.Wait()
	elapsed := time.Since(started)
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	return elapsed
}
