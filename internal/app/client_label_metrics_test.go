// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package app

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/cristalhq/jwt/v5"
	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/xantos008/centrifunahuy-na-go/internal/brand"
	"github.com/xantos008/centrifunahuy-na-go/internal/websocket"
)

const clientLabelMetricTestHMACKey = "test-client-labels-key"

type clientLabelMetricTuple struct{ region, tier string }

func newClientLabelMetricApp(t *testing.T, enabled bool) *App {
	t.Helper()
	prometheusConfig := `{"enabled":true}`
	if enabled {
		prometheusConfig = `{"enabled":true,"client_labels":["region","tier"]}`
	}
	cfg := fmt.Sprintf(`{
		"http_server":{"address":"127.0.0.1"},
		"client":{"token":{"hmac_secret_key":%q}},
		"channel":{
			"without_namespace":{"allow_subscribe_for_client":true},
			"namespaces":[{
				"name":"guarded",
				"subscribe_cel":"size(labels) == 3 && labels.region == 'region-0' && labels.tier == 'tier-overflow' && labels.team == 'application'"
			}]
		},
		"prometheus":%s,
		"usage_stats":{"disabled":true}
	}`, clientLabelMetricTestHMACKey, prometheusConfig)
	a, err := newTestApp(t, cfg)
	require.NoError(t, err)
	require.NoError(t, a.Start())
	return a
}

func connectClientLabelMetricClient(t *testing.T, a *App, user, channel string, labels map[string]string) *websocket.Conn {
	t.Helper()
	signer, err := jwt.NewSignerHS(jwt.HS256, []byte(clientLabelMetricTestHMACKey))
	require.NoError(t, err)
	signed, err := jwt.NewBuilder(signer).Build(struct {
		Subject string            `json:"sub"`
		Labels  map[string]string `json:"labels,omitempty"`
	}{Subject: user, Labels: labels})
	require.NoError(t, err)
	ws := dialMetricTestClient(t, a)
	connect := metricTestCommand(t, ws, fmt.Sprintf(`{"id":1,"connect":{"name":"js","token":%q}}`, signed.String()))
	require.NotNil(t, connect.GetConnect())
	subscribe := metricTestCommand(t, ws, fmt.Sprintf(`{"id":2,"subscribe":{"channel":%q}}`, channel))
	require.NotNil(t, subscribe.GetSubscribe())
	return ws
}

func TestAppClientLabelMetricsDisabled(t *testing.T) {
	a := newClientLabelMetricApp(t, false)
	connectClientLabelMetricClient(t, a, "labeled-user", "labeled-channel", map[string]string{"region": "west", "tier": "gold"})
	connectClientLabelMetricClient(t, a, "unlabeled-user", "unlabeled-channel", nil)

	want := map[clientLabelMetricTuple]float64{{}: 2}
	checkClientLabelMetricSeries(t, a, false, want, want)
}

// A configured key can share a name with a built-in dimension. Inspect the
// public scrape to verify both labels and check every sample for raw identifiers.
func TestAppClientLabelMetricsScrape(t *testing.T) {
	a, err := newTestApp(t, fmt.Sprintf(`{
		"http_server":{"address":"127.0.0.1"},
		"client":{"token":{"hmac_secret_key":%q}},
		"channel":{"without_namespace":{"allow_subscribe_for_client":true}},
		"prometheus":{"enabled":true,"client_labels":["transport"]},
		"usage_stats":{"disabled":true}
	}`, clientLabelMetricTestHMACKey))
	require.NoError(t, err)
	require.NoError(t, a.Start())
	connectClientLabelMetricClient(t, a, "private-user", "private-channel", map[string]string{
		"transport": "desktop", "token": "private-token", "session_id": "private-session",
	})
	families := scrapePrometheusMetrics(t, a)
	for _, f := range families {
		for _, sample := range f.GetMetric() {
			for _, label := range sample.GetLabel() {
				require.NotContains(t, label.GetValue(), "private-", f.GetName())
			}
		}
	}
	f := families[brand.Ident()+"_client_connections_accepted"]
	require.Len(t, f.GetMetric(), 1)
	labels := map[string]string{}
	for _, label := range f.GetMetric()[0].GetLabel() {
		labels[label.GetName()] = label.GetValue()
	}
	require.Equal(t, "websocket", labels["transport"])
	require.Equal(t, "desktop", labels["app_transport"])
}

func TestAppClientLabelMetricsPerKeyLimit(t *testing.T) {
	a := newClientLabelMetricApp(t, true)
	want := make(map[clientLabelMetricTuple]float64)
	connectClientLabelMetricClient(t, a, "unsafe-value-user", "unsafe-value-channel", map[string]string{
		"region": strings.Repeat("x", 65),
		"tier":   "line\nbreak",
	})
	want[clientLabelMetricTuple{"other", "other"}] = 1
	connectClientLabelMetricClient(t, a, "nul-value-user", "nul-value-channel", map[string]string{"region": "west\x00east"})
	want[clientLabelMetricTuple{region: "other"}] = 1
	for i := range 17 {
		region := fmt.Sprintf("region-%d", i)
		if i == 15 {
			region = strings.Repeat("x", 64)
		}
		connectClientLabelMetricClient(t, a, "user-"+region, "channel-"+region, map[string]string{"region": region})
		if i == 16 {
			region = "other"
		}
		want[clientLabelMetricTuple{region: region}]++
	}
	// Saturation of the region budget leaves the tier budget available.
	connectClientLabelMetricClient(t, a, "independent-user", "independent-channel", map[string]string{"region": "region-16", "tier": "tier-0"})
	want[clientLabelMetricTuple{region: "other", tier: "tier-0"}] = 1
	for i := range 17 {
		tier := fmt.Sprintf("tier-%d", i)
		connectClientLabelMetricClient(t, a, "user-"+tier, "channel-"+tier, map[string]string{"tier": tier})
		if i == 16 {
			tier = "other"
		}
		want[clientLabelMetricTuple{tier: tier}]++
	}
	connectClientLabelMetricClient(t, a, "unlabeled-user", "unlabeled-channel", nil)
	connectClientLabelMetricClient(t, a, "empty-label-user", "empty-label-channel", map[string]string{"region": ""})
	want[clientLabelMetricTuple{}] = 2

	checkClientLabelMetricSeries(t, a, true, want, want)
}

func TestAppClientLabelMetricsTupleLimitAndCleanup(t *testing.T) {
	a := newClientLabelMetricApp(t, true)
	want := make(map[clientLabelMetricTuple]float64)
	var connections []*websocket.Conn
	for i := range 8 {
		for j := range 8 {
			region, tier := fmt.Sprintf("region-%d", i), fmt.Sprintf("tier-%d", j)
			id := fmt.Sprintf("%d-%d", i, j)
			ws := connectClientLabelMetricClient(t, a, "user-"+id, "channel-"+id, map[string]string{"region": region, "tier": tier})
			connections = append(connections, ws)
			want[clientLabelMetricTuple{region, tier}] = 1
		}
	}

	// Admission has saturated, but the guarded subscription checks application labels.
	raw := map[string]string{"region": "region-0", "tier": "tier-overflow", "team": "application"}
	connections = append(connections, connectClientLabelMetricClient(t, a, "overflow-user", "guarded:overflow-channel", raw))
	clients := a.node.Hub().UserConnections("overflow-user")
	require.Len(t, clients, 1)
	for _, client := range clients {
		require.Equal(t, raw, client.Labels())
	}
	want[clientLabelMetricTuple{"other", "other"}] = 1
	connections = append(connections, connectClientLabelMetricClient(t, a, "region-only-user", "region-only-channel", map[string]string{"region": "region-0"}))
	want[clientLabelMetricTuple{region: "other"}] = 1
	connections = append(connections, connectClientLabelMetricClient(t, a, "tier-only-user", "tier-only-channel", map[string]string{"tier": "tier-0"}))
	want[clientLabelMetricTuple{tier: "other"}] = 1
	connections = append(connections, connectClientLabelMetricClient(t, a, "unlabeled-user", "unlabeled-channel", nil))
	want[clientLabelMetricTuple{}] = 1

	// Previously admitted tuples keep their original values after saturation.
	connections = append(connections, connectClientLabelMetricClient(t, a, "existing-user", "existing-channel", map[string]string{"region": "region-0", "tier": "tier-0"}))
	want[clientLabelMetricTuple{"region-0", "tier-0"}] = 2
	checkClientLabelMetricSeries(t, a, true, want, want)
	t.Logf("%d clients produced %d series in each connection and subscription family", len(connections), len(want))

	for _, ws := range connections {
		require.NoError(t, ws.Close())
	}
	zero := make(map[clientLabelMetricTuple]float64, len(want))
	for tuple := range want {
		zero[tuple] = 0
	}
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		checkClientLabelMetricSeries(c, a, true, want, zero)
	}, 5*time.Second, 10*time.Millisecond)

	connectClientLabelMetricClient(t, a, "reconnected-user", "guarded:reconnected-channel", raw)
	overflow := clientLabelMetricTuple{"other", "other"}
	want[overflow]++
	zero[overflow]++
	checkClientLabelMetricSeries(t, a, true, want, zero)
}

func TestAppClientLabelMetricsConcurrentChurn(t *testing.T) {
	a := newClientLabelMetricApp(t, true)
	const clients = 96
	t.Run("clients", func(t *testing.T) {
		for i := range clients {
			id := fmt.Sprintf("%02d", i)
			t.Run(id, func(t *testing.T) {
				t.Parallel()
				connectClientLabelMetricClient(t, a, "user-"+id, "channel-"+id, map[string]string{
					"region": "region-" + id,
					"tier":   "tier-" + id,
				})
			})
		}
	})

	// The first 16 distinct regions and tiers are observed in the same order
	// at connection time, and all later clients share the overflow series.
	families, err := a.metricsRegistry.Gather()
	require.NoError(t, err)
	counts := clientLabelMetricSeries(t, families, "connections_accepted", true, dto.MetricType_COUNTER)
	require.Len(t, counts, 17)
	require.EqualValues(t, clients-16, counts[clientLabelMetricTuple{"other", "other"}])
	zero := make(map[clientLabelMetricTuple]float64, len(counts))
	for tuple, count := range counts {
		zero[tuple] = 0
		if tuple != (clientLabelMetricTuple{"other", "other"}) {
			require.EqualValues(t, 1, count)
		}
	}
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		checkClientLabelMetricSeries(c, a, true, counts, zero)
	}, 5*time.Second, 10*time.Millisecond)
	t.Logf("%d concurrent clients produced %d series in each connection and subscription family", clients, len(counts))
}

func checkClientLabelMetricSeries(t require.TestingT, a *App, enabled bool, accepted, inflight map[clientLabelMetricTuple]float64) {
	families, err := a.metricsRegistry.Gather()
	require.NoError(t, err)
	for _, resource := range []string{"connections", "subscriptions"} {
		require.Equal(t, accepted, clientLabelMetricSeries(t, families, resource+"_accepted", enabled, dto.MetricType_COUNTER), resource)
		require.Equal(t, inflight, clientLabelMetricSeries(t, families, resource+"_inflight", enabled, dto.MetricType_GAUGE), resource)
	}
}

func clientLabelMetricSeries(t require.TestingT, families []*dto.MetricFamily, suffix string, enabled bool, kind dto.MetricType) map[clientLabelMetricTuple]float64 {
	name := brand.Ident() + "_client_" + suffix
	for _, family := range families {
		if family.GetName() != name {
			continue
		}
		require.Equal(t, kind, family.GetType(), name)
		got := make(map[clientLabelMetricTuple]float64)
		for _, sample := range family.GetMetric() {
			values := make(map[string]string, len(sample.GetLabel()))
			for _, label := range sample.GetLabel() {
				values[label.GetName()] = label.GetValue()
			}
			var tuple clientLabelMetricTuple
			if enabled {
				require.Contains(t, values, "app_region", name)
				require.Contains(t, values, "app_tier", name)
				tuple = clientLabelMetricTuple{values["app_region"], values["app_tier"]}
				delete(values, "app_region")
				delete(values, "app_tier")
			}
			if suffix == "connections_accepted" || suffix == "connections_inflight" {
				require.Equal(t, map[string]string{"transport": "websocket", "accept_protocol": "", "client_name": "js", "client_version": "unversioned"}, values, name)
			} else {
				require.Equal(t, map[string]string{"channel_namespace": "", "client_name": "js"}, values, name)
			}
			require.NotContains(t, got, tuple, name)
			switch kind {
			case dto.MetricType_COUNTER:
				got[tuple] = sample.GetCounter().GetValue()
			case dto.MetricType_GAUGE:
				got[tuple] = sample.GetGauge().GetValue()
			}
		}
		return got
	}
	require.FailNow(t, "metric family missing", "%s", name)
	return nil
}
