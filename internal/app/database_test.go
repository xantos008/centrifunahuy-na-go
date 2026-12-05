// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package app

import (
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/require"
	metricspb "go.opentelemetry.io/proto/otlp/metrics/v1"

	"github.com/xantos008/centrifunahuy-na-go/internal/brand"
)

func TestSharedDatabasePoolMetricExport(t *testing.T) {
	for _, tc := range []struct {
		mode  brand.Mode
		ident string
	}{
		{brand.ModeDefault, "cedrazeka"},
		{brand.ModeCentrifugo, "centrifugo"},
	} {
		t.Run(tc.ident, func(t *testing.T) {
			previous := brand.Current()
			brand.Set(tc.mode)
			t.Cleanup(func() { brand.Set(previous) })
			t.Setenv(brand.EnvVar("HTTP_SERVER_PORT"), "0")
			collector := startMountedOTLPCollector(t, "http/protobuf")
			a, err := newTestApp(t, `{
				"http_server":{"address":"127.0.0.1"},
				"usage_stats":{"disabled":true},
				"prometheus":{"enabled":true},
				"opentelemetry":{"enabled":true,"metrics":true},
				"database":{"enabled":true,"postgresql":{
					"dsn":"postgres://primary:secret@127.0.0.1:1/test",
					"replica_dsn":["postgres://replica:secret@127.0.0.1:2/test"],
					"pool_max_size":2
				}}
			}`)
			require.NoError(t, err)
			require.NoError(t, a.Start())

			prefix := tc.ident + "_database_pool_"
			prom := scrapePrometheusMetrics(t, a)
			req, otlp := waitMountedOTLP(t, collector, func(metrics map[string]*metricspb.Metric) bool {
				return len(metrics[prefix+"max_conns"].GetGauge().GetDataPoints()) == 2
			})
			resource := mountedOTLPAttrs(req.GetResourceMetrics()[0].GetResource().GetAttributes())
			require.Equal(t, tc.ident, resource["service.name"])
			require.Equal(t, a.node.ID(), resource["service.instance.id"])

			for _, family := range []struct {
				name  string
				typ   dto.MetricType
				value float64
			}{
				{"max_conns", dto.MetricType_GAUGE, 2},
				{"total_conns", dto.MetricType_GAUGE, 0},
				{"idle_conns", dto.MetricType_GAUGE, 0},
				{"acquired_conns", dto.MetricType_GAUGE, 0},
				{"acquires_total", dto.MetricType_COUNTER, 0},
				{"empty_acquires_total", dto.MetricType_COUNTER, 0},
				{"canceled_acquires_total", dto.MetricType_COUNTER, 0},
				{"acquire_wait_seconds_total", dto.MetricType_COUNTER, 0},
			} {
				name := prefix + family.name
				require.Equal(t, family.typ, prom[name].GetType(), name)
				require.Len(t, prom[name].GetMetric(), 2, name)
				var points []*metricspb.NumberDataPoint
				if family.typ == dto.MetricType_GAUGE {
					points = otlp[name].GetGauge().GetDataPoints()
				} else {
					sum := otlp[name].GetSum()
					require.True(t, sum.GetIsMonotonic(), name)
					require.Equal(t, metricspb.AggregationTemporality_AGGREGATION_TEMPORALITY_CUMULATIVE, sum.GetAggregationTemporality(), name)
					points = sum.GetDataPoints()
				}
				poolValues := make(map[string]float64, len(points))
				for _, point := range points {
					labels := mountedOTLPAttrs(point.GetAttributes())
					require.Len(t, labels, 1, name)
					poolValues[labels["pool"]] = mountedOTLPTotal([]*metricspb.NumberDataPoint{point})
				}
				require.Equal(t, map[string]float64{"primary": family.value, "replica_0": family.value}, poolValues, name)
			}
		})
	}
}

func TestSharedDatabasePoolMetricsMounted(t *testing.T) {
	const configJSON = `{
		"database":{"enabled":true,"postgresql":{
			"dsn":"postgres://main:some-secret@127.0.0.1:1/test?pool_max_conns=6",
			"replica_dsn":["postgres://replica:another-secret@127.0.0.1:2/test"],
			"pool_max_size":2
		}}
	}`
	a, err := newTestApp(t, configJSON)
	require.NoError(t, err)
	body := scrapeDatabaseMetrics(t, a)
	for _, family := range []struct {
		name string
		kind string
		max  bool
	}{
		{"max_conns", "gauge", true},
		{"total_conns", "gauge", false},
		{"idle_conns", "gauge", false},
		{"acquired_conns", "gauge", false},
		{"acquires_total", "counter", false},
		{"empty_acquires_total", "counter", false},
		{"canceled_acquires_total", "counter", false},
		{"acquire_wait_seconds_total", "counter", false},
	} {
		name := brand.Ident() + "_database_pool_" + family.name
		require.Contains(t, body, "# TYPE "+name+" "+family.kind+"\n")
		expected := " 0\n"
		if family.max {
			expected = " 2\n"
		}
		for _, label := range []string{"primary", "replica_0"} {
			require.Contains(t, body, name+`{pool="`+label+`"}`+expected)
		}
	}
	require.NotContains(t, body, "some-secret")
	require.NotContains(t, body, "another-secret")

	require.NoError(t, os.WriteFile(a.configFile, []byte(configJSON), 0o600))
	require.NoError(t, a.reloadFromFile())
	require.NoError(t, os.WriteFile(a.configFile, []byte(`{"database":{"enabled":false}}`), 0o600))
	require.ErrorContains(t, a.reloadFromFile(), "database pools require a restart")
	a.Close()
	families, err := a.metricsRegistry.Gather()
	require.NoError(t, err)
	for _, family := range families {
		require.NotContains(t, family.GetName(), "_database_pool_")
	}
}

func scrapeDatabaseMetrics(t *testing.T, a *App) string {
	t.Helper()
	mux, _, err := a.Mux(HandlerPrometheus, nil, nil)
	require.NoError(t, err)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	require.Equal(t, http.StatusOK, w.Code)
	return w.Body.String()
}
