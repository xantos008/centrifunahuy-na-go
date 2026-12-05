// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package app

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/centrifugal/centrifuge"
	"github.com/centrifugal/protocol"
	dto "github.com/prometheus/client_model/go"
	"github.com/prometheus/common/expfmt"
	"github.com/prometheus/common/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/xantos008/centrifunahuy-na-go/internal/brand"
)

func TestAppNamespaceMetricScrape(t *testing.T) {
	const streamOptions = `"allow_subscribe_for_client":true,"history_size":10,"history_ttl":"1m","force_recovery":true,"allow_tags_filter":true`
	for _, tt := range []struct {
		name    string
		enabled bool
		mode    brand.Mode
	}{
		{name: "enabled", enabled: true},
		{name: "disabled"},
		{name: "compatibility", enabled: true, mode: brand.ModeCentrifugo},
	} {
		t.Run(tt.name, func(t *testing.T) {
			previous := brand.Current()
			brand.Set(tt.mode)
			t.Cleanup(func() { brand.Set(previous) })
			t.Setenv(brand.EnvVar("HTTP_SERVER_PORT"), "0")
			cfg := fmt.Sprintf(`{
				"client":{"token":{"hmac_secret_key":"test-key"},"rate_limit":{"client_command":{
					"enabled":true,"dry_run":true,"total":{"enabled":true,"buckets":[{"rate":1,"interval":"1h"}]}
				}}},
				"http_server":{"address":"127.0.0.1"},
				"http_api":{"key":"api-key"},
				"rpc":{"ping":{"enabled":true,"method":"ping"}},
				"channel":{"patterns":true,"without_namespace":{%[1]s},"namespaces":[
					{"name":"chat",%[1]s},
					{"name":"room","pattern":"/rooms/:id",%[1]s},
					{"name":"inventory","allow_subscribe_for_client":true,"subscription_type":"map","map":{"mode":"ephemeral","key_ttl":"1m"}}
				]},
				"prometheus":{"enabled":true,"channel_namespace_resolution":%[2]t,"recovered_publications_histogram":true},
				"usage_stats":{"disabled":true}
			}`, streamOptions, tt.enabled)
			a, err := newTestApp(t, cfg)
			require.NoError(t, err)
			require.NoError(t, a.Start())
			ws := connectRateLimitClient(t, a)
			// Spend the dry-run limiter's total budget before opening subscriptions.
			require.NotNil(t, metricTestCommand(t, ws, `{"id":30,"rpc":{"method":"ping"}}`).GetRpc())
			validChannels := []string{"metric-default", "chat:metric-one", "/rooms/metric-two", "/rooms/metric-three"}
			// A publish with the same idempotency key is suppressed on the second
			// call. The first call delivers a push to the active subscriber.
			for i, channel := range validChannels {
				t.Run(channel, func(t *testing.T) {
					command := fmt.Sprintf(`{"id":%d,"subscribe":{"channel":%q,"recover":true,"tf":{"key":"team","cmp":"eq","val":"eng"}}}`, i+2, channel)
					require.NotNil(t, metricTestCommand(t, ws, command).GetSubscribe())
					publish := fmt.Sprintf(`{"channel":%q,"data":{"hello":true},"idempotency_key":"metric-fixture","tags":{"team":"eng"}}`, channel)
					namespaceMetricAPI(t, a, "publish", publish)
					namespaceMetricAPI(t, a, "publish", publish)
					namespaceMetricAPI(t, a, "publish", fmt.Sprintf(`{"channel":%q,"data":{"hello":true},"tags":{"team":"sales"}}`, channel))
					_, data, err := ws.ReadMessage()
					require.NoError(t, err)
					var reply protocol.Reply
					require.NoError(t, json.Unmarshal(data, &reply))
					require.NotNil(t, reply.GetPush().GetPub())
					require.Equal(t, channel, reply.GetPush().GetChannel())
				})
			}
			for i, channel := range []string{"unregistered-a:metric-four", "unregistered-b:metric-five", "/unknown/metric-six", "room:metric-seven"} {
				raw := fmt.Sprintf(`{"id":%d,"subscribe":{"channel":%q}}`, i+10, channel)
				require.Equal(t, centrifuge.ErrorUnknownChannel.Code, rateLimitCommand(t, ws, raw).GetError().GetCode())
			}

			metrics := scrapePrometheusMetrics(t, a)
			wantLive := map[string]float64{"": 4}
			validNamespaces, unknownNamespaces, allNamespaces := []string{""}, []string{""}, []string{""}
			if tt.enabled {
				wantLive = map[string]float64{"": 1, "chat": 1, "room": 2}
				validNamespaces = []string{"", "chat", "room"}
				unknownNamespaces = []string{"?"}
				allNamespaces = []string{"", "chat", "room", "?"}
			}
			require.Equal(t, wantLive, namespaceSubscriptionSamples(metrics, "client_subscriptions_accepted"))
			require.Equal(t, wantLive, namespaceSubscriptionSamples(metrics, "client_subscriptions_inflight"))
			for _, family := range []string{
				"node_messages_sent_count", "node_messages_received_count",
				"node_pub_sub_lag_seconds", "node_broadcast_duration_seconds", "broker_publish_suppressed_count", "node_tags_filter_dropped_publications",
				"client_recover", "client_recovered_publications",
			} {
				require.ElementsMatch(t, validNamespaces, positiveNamespaceLabels(t, metrics, family, "channel_namespace", "", ""), family)
			}
			for _, family := range []string{"client_command_duration_seconds", "client_command_duration_seconds_histogram"} {
				require.ElementsMatch(t, allNamespaces, positiveNamespaceLabels(t, metrics, family, "channel_namespace", "method", "subscribe"), family)
			}
			for _, family := range []string{"transport_messages_received", "transport_messages_received_size"} {
				require.ElementsMatch(t, allNamespaces, positiveNamespaceLabels(t, metrics, family, "channel_namespace", "frame_type", "subscribe"), family)
			}
			for _, family := range []string{"transport_messages_sent", "transport_messages_sent_size"} {
				require.ElementsMatch(t, validNamespaces, positiveNamespaceLabels(t, metrics, family, "channel_namespace", "frame_type", "push_publication"), family)
				require.ElementsMatch(t, allNamespaces, positiveNamespaceLabels(t, metrics, family, "channel_namespace", "frame_type", "subscribe"), family)
			}
			require.ElementsMatch(t, validNamespaces, positiveNamespaceLabels(t, metrics, "node_action_count", "channel_namespace", "action", "add_subscription"))
			require.ElementsMatch(t, unknownNamespaces, positiveNamespaceLabels(t, metrics, "client_num_reply_errors", "channel_namespace", "method", "subscribe"))
			require.ElementsMatch(t, allNamespaces, positiveNamespaceLabels(t, metrics, "rate_limit_client_over_limit_count", "namespace", "command", "subscribe"))
			require.Equal(t, []string{""}, positiveNamespaceLabels(t, metrics, "client_command_duration_seconds_histogram", "channel_namespace", "method", "connect"))

			for _, channel := range validChannels {
				namespaceMetricAPI(t, a, "unsubscribe", fmt.Sprintf(`{"user":"user","channel":%q}`, channel))
				_, data, err := ws.ReadMessage()
				require.NoError(t, err)
				var reply protocol.Reply
				require.NoError(t, json.Unmarshal(data, &reply))
				require.NotNil(t, reply.GetPush().GetUnsubscribe())
			}
			metrics = scrapePrometheusMetrics(t, a)
			require.ElementsMatch(t, validNamespaces, positiveNamespaceLabels(t, metrics, "client_num_server_unsubscribes", "channel_namespace", "", ""))
			require.Equal(t, wantLive, namespaceSubscriptionSamples(metrics, "client_subscriptions_accepted"))
			for namespace := range wantLive {
				wantLive[namespace] = 0
			}
			require.Equal(t, wantLive, namespaceSubscriptionSamples(metrics, "client_subscriptions_inflight"))

			publishItem := `{"channel":"inventory:metric-map","key":"item","data":{"quantity":1},"idempotency_key":"metric-put"}`
			removeItem := `{"channel":"inventory:metric-map","key":"item","idempotency_key":"metric-remove"}`
			namespaceMetricAPI(t, a, "map_publish", publishItem)
			namespaceMetricAPI(t, a, "map_publish", publishItem)
			namespaceMetricAPI(t, a, "map_remove", removeItem)
			namespaceMetricAPI(t, a, "map_remove", removeItem)
			require.NotNil(t, metricTestCommand(t, ws, `{"id":20,"subscribe":{"channel":"inventory:metric-map","type":1}}`).GetSubscribe())
			mapNamespace := ""
			if tt.enabled {
				mapNamespace = "inventory"
				allNamespaces = append(allNamespaces, mapNamespace)
			}
			metrics = scrapePrometheusMetrics(t, a)
			for _, family := range []string{"map_broker_publish_suppressed_count", "map_broker_remove_suppressed_count"} {
				require.Equal(t, []string{mapNamespace}, positiveNamespaceLabels(t, metrics, family, "channel_namespace", "", ""), family)
			}
			// The subscribe reply can reach the socket before its timing observation.
			require.EventuallyWithT(t, func(check *assert.CollectT) {
				current := scrapePrometheusMetrics(t, a)
				assert.ElementsMatch(check, allNamespaces, positiveNamespaceLabels(t, current, "client_command_duration_seconds_histogram", "channel_namespace", "method", "subscribe"))
			}, time.Second, 5*time.Millisecond)
		})
	}
}

func TestAppNamespaceMetricSubscriptionCleanupAfterReload(t *testing.T) {
	const cfg = `{
		"client":{"allow_anonymous_connect_without_token":true},
		"http_server":{"address":"127.0.0.1"},
		"channel":{"patterns":true,"namespaces":[{"name":%q,"pattern":"/rooms/:id","allow_subscribe_for_client":true,"allow_subscribe_for_anonymous":true}]},
		"prometheus":{"enabled":true,"channel_namespace_resolution":true},
		"usage_stats":{"disabled":true}
	}`
	a, err := newTestApp(t, fmt.Sprintf(cfg, "before"))
	require.NoError(t, err)
	require.NoError(t, a.Start())
	const subscribe = `{"id":2,"subscribe":{"channel":"/rooms/metric-reload"}}`
	old := connectMetricTestClient(t, a, "js")
	require.NotNil(t, metricTestCommand(t, old, subscribe).GetSubscribe())
	require.Equal(t, map[string]float64{"before": 1}, namespaceSubscriptionSamples(scrapePrometheusMetrics(t, a), "client_subscriptions_inflight"))

	require.NoError(t, os.WriteFile(a.configFile, fmt.Appendf(nil, cfg, "after"), 0600))
	require.NoError(t, a.reloadFromFile())
	next := connectMetricTestClient(t, a, "js")
	require.NotNil(t, metricTestCommand(t, next, subscribe).GetSubscribe())
	wantAccepted := map[string]float64{"before": 1, "after": 1}
	metrics := scrapePrometheusMetrics(t, a)
	require.Equal(t, wantAccepted, namespaceSubscriptionSamples(metrics, "client_subscriptions_inflight"))

	require.NoError(t, next.Close())
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		metrics := scrapePrometheusMetrics(c, a)
		assert.Equal(c, map[string]float64{"before": 1, "after": 0}, namespaceSubscriptionSamples(metrics, "client_subscriptions_inflight"))
	}, 5*time.Second, 10*time.Millisecond)
	require.NotNil(t, metricTestCommand(t, old, `{"id":3,"unsubscribe":{"channel":"/rooms/metric-reload"}}`).GetUnsubscribe())
	metrics = scrapePrometheusMetrics(t, a)
	require.Equal(t, map[string]float64{"before": 0, "after": 0}, namespaceSubscriptionSamples(metrics, "client_subscriptions_inflight"))
	require.Equal(t, wantAccepted, namespaceSubscriptionSamples(metrics, "client_subscriptions_accepted"))
}

func TestAppNamespaceMetricSharedPoll(t *testing.T) {
	var failed atomic.Bool
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if !failed.Swap(true) {
			http.Error(w, "fixture unavailable", http.StatusServiceUnavailable)
			return
		}
		_, _ = io.WriteString(w, `{"result":{"items":[{"key":"item","data":{"quantity":1},"version":2}]}}`)
	}))
	t.Cleanup(backend.Close)
	a, err := newTestApp(t, fmt.Sprintf(`{
		"client":{"token":{"hmac_secret_key":"test-key"}},
		"http_server":{"address":"127.0.0.1"},
		"http_api":{"key":"api-key"},
		"channel":{"proxy":{"shared_poll_refresh":{"endpoint":%q}},
			"namespaces":[{"name":"poll","subscription_type":"shared_poll","allow_subscribe_for_client":true,
				"shared_poll":{"mode":"versioned","publish_enabled":true,"refresh_interval":"20ms"}}]},
		"shared_poll":{"hmac_secret_key":"test-poll"},
		"prometheus":{"enabled":true,"channel_namespace_resolution":true},
		"usage_stats":{"disabled":true}
	}`, backend.URL))
	require.NoError(t, err)
	require.NoError(t, a.Start())
	ws := connectRateLimitClient(t, a)
	require.NotNil(t, metricTestCommand(t, ws, `{"id":2,"subscribe":{"channel":"poll:metric-room","type":4}}`).GetSubscribe())
	mac := hmac.New(sha256.New, []byte("test-poll"))
	_, _ = fmt.Fprintf(mac, "1\x000\x00user\x00poll:metric-room\x00%x", sha256.Sum256([]byte("item")))
	track := fmt.Sprintf(`{"id":3,"sub_refresh":{"channel":"poll:metric-room","type":1,"track":[{"signature":"1:0:%x","items":[{"key":"item","version":1}]}]}}`, mac.Sum(nil))
	require.NotNil(t, metricTestCommand(t, ws, track).GetSubRefresh())
	_, data, err := ws.ReadMessage()
	require.NoError(t, err)
	var reply protocol.Reply
	require.NoError(t, json.Unmarshal(data, &reply))
	require.EqualValues(t, 2, reply.GetPush().GetPub().GetVersion())
	publish := `{"channel":"poll:metric-room","key":"item","data":{"quantity":2},"version":3}`
	namespaceMetricAPI(t, a, "shared_poll_publish", publish)
	namespaceMetricAPI(t, a, "shared_poll_publish", publish)

	require.EventuallyWithT(t, func(c *assert.CollectT) {
		metrics := scrapePrometheusMetrics(c, a)
		for _, family := range []string{
			"cycle_duration_seconds", "cycle_work_duration_seconds", "handler_duration_seconds", "sem_wait_duration_seconds",
			"handler_error_count", "items_count", "publish_count",
		} {
			require.Equal(c, []string{"poll"}, positiveNamespaceLabels(c, metrics, "shared_poll_"+family, "channel_namespace", "", ""), family)
		}
	}, 5*time.Second, 10*time.Millisecond)
}

func namespaceMetricAPI(t *testing.T, a *App, method, body string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://"+httpAddr(t, a)+"/api/"+method, strings.NewReader(body))
	require.NoError(t, err)
	req.Header.Set("X-API-Key", "api-key")
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.NotContains(t, string(data), `"error"`)
}

func scrapePrometheusMetrics(t interface {
	require.TestingT
	Helper()
}, a *App) map[string]*dto.MetricFamily {
	t.Helper()
	// Use the registered metrics handler on the real HTTP listener.
	addrs := a.Addrs()
	require.NotEmpty(t, addrs)
	_, port, err := net.SplitHostPort(addrs[0].String())
	require.NoError(t, err)
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Get("http://127.0.0.1:" + port + "/metrics")
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	parser := expfmt.NewTextParser(model.LegacyValidation)
	families, err := parser.TextToMetricFamilies(resp.Body)
	require.NoError(t, err)
	return families
}

func namespaceSubscriptionSamples(metrics map[string]*dto.MetricFamily, family string) map[string]float64 {
	result := map[string]float64{}
	for _, sample := range metrics[brand.Ident()+"_"+family].GetMetric() {
		for _, label := range sample.GetLabel() {
			if label.GetName() == "channel_namespace" {
				result[label.GetValue()] += sample.GetGauge().GetValue() + sample.GetCounter().GetValue()
			}
		}
	}
	return result
}

func positiveNamespaceLabels(t interface {
	require.TestingT
	Helper()
}, metrics map[string]*dto.MetricFamily, family, namespaceKey, filterKey, filterValue string) []string {
	t.Helper()
	f := metrics[brand.Ident()+"_"+family]
	require.NotNil(t, f, family)
	seen := map[string]bool{}
	for _, sample := range f.GetMetric() {
		if sample.GetCounter().GetValue() == 0 && sample.GetHistogram().GetSampleCount() == 0 && sample.GetSummary().GetSampleCount() == 0 {
			continue
		}
		labels := map[string]string{}
		for _, label := range sample.GetLabel() {
			labels[label.GetName()] = label.GetValue()
		}
		if filterKey != "" && labels[filterKey] != filterValue {
			continue
		}
		require.Contains(t, labels, namespaceKey, family)
		seen[labels[namespaceKey]] = true
	}
	var result []string
	for namespace := range seen {
		result = append(result, namespace)
	}
	return result
}
