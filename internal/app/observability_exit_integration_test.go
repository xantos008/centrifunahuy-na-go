// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.
//go:build integration

package app

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/centrifugal/centrifuge"
	"github.com/centrifugal/protocol"
	"github.com/cristalhq/jwt/v5"
	dto "github.com/prometheus/client_model/go"
	"github.com/prometheus/common/expfmt"
	"github.com/prometheus/common/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metricspb "go.opentelemetry.io/proto/otlp/metrics/v1"
	"google.golang.org/protobuf/proto"

	"github.com/xantos008/centrifunahuy-na-go/internal/brand"
	"github.com/xantos008/centrifunahuy-na-go/internal/config"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
	"github.com/xantos008/centrifunahuy-na-go/internal/websocket"
)

const (
	exitPrivate = "exit-private-"
	exitKey     = exitPrivate + "signing-key"
	exitAPIKey  = exitPrivate + "api-key"
	exitPayload = `{"message":"exit-private-publication-payload"}`
)

type observabilityExitClient struct {
	ws      *websocket.Conn
	id      string
	channel string
	command []byte
}

func observabilityExitConfig(address *url.URL, database string, enabled bool) config.Config {
	cfg := analyticsDeliveryConfig(address, database)
	cfg.HttpAPI.Key = exitAPIKey
	cfg.Client.Token.HMACSecretKey = exitKey
	cfg.Channel.Namespaces = []configtypes.ChannelNamespace{{
		Name:           "room",
		ChannelOptions: configtypes.ChannelOptions{SubscribeForClient: true, PublishForClient: true},
	}}
	cfg.Shutdown.Timeout = configtypes.Duration(2 * time.Second)
	cfg.ClickHouseAnalytics.Enabled = enabled
	cfg.Prometheus.Enabled = enabled
	cfg.OpenTelemetry.Enabled = enabled
	cfg.OpenTelemetry.Metrics = enabled
	if enabled {
		cfg.Prometheus.ChannelNamespaceResolution = true
		cfg.Prometheus.ExposeTransportAcceptProtocol = true
		cfg.Prometheus.ClientLabels = []string{"region", "tier"}
	}
	return cfg
}

func connectObservabilityExitClient(t *testing.T, a *App, index int, labels map[string]string) (observabilityExitClient, string) {
	t.Helper()
	signer, err := jwt.NewSignerHS(jwt.HS256, []byte(exitKey))
	require.NoError(t, err)
	token, err := jwt.NewBuilder(signer).Build(struct {
		Subject string            `json:"sub"`
		Labels  map[string]string `json:"labels"`
	}{
		Subject: fmt.Sprintf("%suser-%d", exitPrivate, index),
		Labels:  labels,
	})
	require.NoError(t, err)
	rawToken := token.String()
	var dialer websocket.Dialer
	ws, _, _, err := dialer.DialContext(t.Context(), "ws://"+httpAddr(t, a)+"/connection/websocket", http.Header{
		"Authorization": {"Bearer " + exitPrivate + "header-credential"},
		"Cookie":        {"session=" + exitPrivate + "session-id"},
		"X-Request-ID":  {fmt.Sprintf("%srequest-%d", exitPrivate, index)},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = ws.Close() })
	connect := fmt.Sprintf(`{"id":1,"connect":{"name":%q,"version":%q,"token":%q}}`,
		fmt.Sprintf("%ssdk-%d", exitPrivate, index), fmt.Sprintf("%sversion-%d", exitPrivate, index), rawToken)
	clientID := metricTestCommand(t, ws, connect).GetConnect().GetClient()
	require.NotEmpty(t, clientID)
	channel := fmt.Sprintf("room:%schannel-%d", exitPrivate, index)
	require.NotNil(t, metricTestCommand(t, ws, fmt.Sprintf(`{"id":2,"subscribe":{"channel":%q}}`, channel)).GetSubscribe())
	return observabilityExitClient{
		ws:      ws,
		id:      clientID,
		channel: channel,
		command: fmt.Appendf(nil, `{"id":4,"publish":{"channel":%q,"data":%s}}`, channel, exitPayload),
	}, rawToken
}

func (c observabilityExitClient) publish() error {
	if err := c.ws.WriteMessage(websocket.TextMessage, c.command); err != nil {
		return err
	}
	var acknowledged, delivered bool
	for !acknowledged || !delivered {
		_, frame, err := c.ws.ReadMessage()
		if err != nil {
			return err
		}
		decoder := protocol.NewJSONReplyDecoder(frame)
		for {
			reply, err := decoder.Decode()
			if err == io.EOF {
				break
			}
			if err != nil {
				return err
			}
			switch {
			case !acknowledged && reply.GetId() == 4 && reply.GetPublish() != nil:
				acknowledged = true
			case !delivered && reply.GetPush().GetChannel() == c.channel && string(reply.GetPush().GetPub().GetData()) == exitPayload:
				delivered = true
			default:
				return fmt.Errorf("unexpected publish reply: id=%d code=%d", reply.GetId(), reply.GetError().GetCode())
			}
		}
	}
	return nil
}

func TestObservabilityExitMetricFixtures(t *testing.T) {
	for _, mode := range []brand.Mode{brand.ModeDefault, brand.ModeCentrifugo} {
		for _, native := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/native=%t", mode, native), func(t *testing.T) {
				oldMode := brand.Current()
				brand.Set(mode)
				t.Cleanup(func() { brand.Set(oldMode) })
				ctx, conn, address, database := newAnalyticsDeliveryDB(t)
				proxy, proxied := newAnalyticsNativeProxy(t, address)
				collector := startMountedOTLPCollector(t, "http/protobuf")
				t.Setenv("OTEL_METRIC_EXPORT_INTERVAL", "250")
				t.Setenv("OTEL_METRIC_EXPORT_TIMEOUT", "3000")
				t.Setenv(brand.EnvVar("HTTP_SERVER_PORT"), "0")
				cfg := observabilityExitConfig(proxied, database, true)
				cfg.Prometheus.NativeHistograms = native
				cfg.Log.Level = "warn"
				cfg.Client.PingPong.PingInterval = configtypes.Duration(time.Hour)
				cfg.Shutdown.Timeout = configtypes.Duration(10 * time.Second)
				cfg.Client.RateLimit.ClientCommand.RateLimitLayer = configtypes.RateLimitLayer{Enabled: true, DryRun: true}
				cfg.Client.RateLimit.ClientCommand.Total = configtypes.RateLimitPolicy{
					Enabled: true, Buckets: configtypes.RateLimitBuckets{{Interval: configtypes.Duration(time.Hour), Rate: 1}},
				}
				cfg.RPC.Ping = configtypes.RPCPing{Enabled: true, Method: "ping"}
				cfg.Client.RateLimit.UserCommand.Enabled = true
				cfg.Client.RateLimit.UserCommand.RPC.RateLimitPolicy = cfg.Client.RateLimit.ClientCommand.Total
				cfg.ClickHouseAnalytics.Export.Publications.AnalyticsExportOptions = configtypes.AnalyticsExportOptions{
					Enabled: true, FlushInterval: configtypes.Duration(40 * time.Millisecond), FlushSize: 4, MaxBufferSize: 8,
				}
				a := startAnalyticsDeliveryApp(t, cfg)
				t.Cleanup(func() { proxy.setMode(analyticsForward) })
				publish := func(c observabilityExitClient) {
					deadline := time.Now().Add(5 * time.Second)
					require.NoError(t, c.ws.SetReadDeadline(deadline))
					require.NoError(t, c.ws.SetWriteDeadline(deadline))
					require.NoError(t, c.publish())
				}

				// Admit 64 tuples, then churn unique values on both keys and
				// a different unrecognized channel namespace on every socket.
				const clients = 130
				var connections []observabilityExitClient
				var privateValues []string
				addClient := func(i int) {
					labels := map[string]string{
						"region": fmt.Sprintf("region-%d", i/4), "tier": fmt.Sprintf("tier-%d", i%4),
						"user_id": exitPrivate + "unapproved-user-id", "token": exitPrivate + "unapproved-token",
					}
					switch {
					case i == clients-2:
						delete(labels, "region")
						delete(labels, "tier")
					case i == clients-1:
						labels["region"], labels["tier"] = "region-0", "tier-0"
					case i >= 64:
						labels["tier"] = fmt.Sprintf("tier-%d", i)
					}
					c, token := connectObservabilityExitClient(t, a, i, labels)
					connections = append(connections, c)
					privateValues = append(privateValues, token, c.id)
					command := fmt.Sprintf(`{"id":3,"subscribe":{"channel":%q}}`,
						fmt.Sprintf("%snamespace-%d:channel", exitPrivate, i))
					require.Equal(t, centrifuge.ErrorUnknownChannel.Code, rateLimitCommand(t, c.ws, command).GetError().GetCode())
				}

				for i := range clients - 2 {
					addClient(i)
				}
				rateLimitedRPC := func(c observabilityExitClient) {
					const rpc = `{"id":5,"rpc":{"method":"ping"}}`
					require.NotNil(t, metricTestCommand(t, c.ws, rpc).GetRpc())
					require.Equal(t, centrifuge.ErrorTooManyRequests.Code, rateLimitCommand(t, c.ws, rpc).GetError().GetCode())
				}
				rateLimitedRPC(connections[0])
				for _, c := range connections[:4] {
					publish(c)
				}
				waitStored := func(want uint64) {
					require.Eventually(t, func() bool {
						var stored uint64
						return conn.QueryRow(ctx, "SELECT count() FROM "+database+".publications").Scan(&stored) == nil && stored == want
					}, 5*time.Second, 20*time.Millisecond)
				}
				waitStored(4)
				cutAndCapture := func(name string) map[string]*dto.MetricFamily {
					failedBefore, _ := publicationAnalyticsMetric(t, a, "flush_duration_seconds_histogram", "error")
					proxy.setMode(analyticsRefuse)
					for _, c := range connections {
						publish(c)
					}
					require.EventuallyWithT(t, func(c *assert.CollectT) {
						failed, _ := publicationAnalyticsMetric(c, a, "flush_duration_seconds_histogram", "error")
						assert.Greater(c, failed, failedBefore)
					}, 5*time.Second, 10*time.Millisecond)
					return captureExitMetrics(t, a, native, privateValues, name)
				}
				before := cutAndCapture("before")
				proxy.setMode(analyticsForward)
				waitStored(12)

				addClient(clients - 2)
				// Reuse an existing tuple so its cumulative counters advance
				// between snapshots as well as overall membership.
				addClient(clients - 1)
				rateLimitedRPC(connections[1])
				after := cutAndCapture("after")

				for _, name := range []string{"rate_limit_client_over_limit_count", "clickhouse_analytics_drop_count", "client_connections_accepted", "client_subscriptions_accepted", "transport_messages_sent", "transport_messages_received"} {
					family := brand.Ident() + "_" + name
					require.Greater(t, exitPromMetricTotal(after[family]), exitPromMetricTotal(before[family]), name)
				}

				for _, name := range []string{"client_connections_accepted", "client_connections_inflight", "client_subscriptions_accepted", "client_subscriptions_inflight"} {
					require.EqualValues(t, clients, exitPromMetricTotal(after[brand.Ident()+"_"+name]), name)
				}

				prefix := brand.Ident() + "_"
				req, families := waitMountedOTLP(t, collector, func(metrics map[string]*metricspb.Metric) bool {
					seen := metrics[prefix+"transport_messages_received"]
					drops := metrics[prefix+"clickhouse_analytics_drop_count"]
					return mountedOTLPTotal(seen.GetSum().GetDataPoints()) >= exitPromMetricTotal(after[prefix+"transport_messages_received"]) &&
						mountedOTLPTotal(drops.GetSum().GetDataPoints()) >= exitPromMetricTotal(after[prefix+"clickhouse_analytics_drop_count"])
				})
				require.Len(t, req.GetResourceMetrics(), 1)
				resource := mountedOTLPAttrs(req.GetResourceMetrics()[0].GetResource().GetAttributes())
				require.Equal(t, brand.Ident(), resource["service.name"])
				require.Equal(t, a.node.ID(), resource["service.instance.id"])
				payload, err := proto.Marshal(req)
				require.NoError(t, err)
				assertExitMetricsPrivate(t, payload, privateValues)
				writeExitMetricFixture(t, native, "after.otlp", payload)
				checkExitMetricBudgets(t, after, families, native)
				proxy.setMode(analyticsForward)
				waitStored(20)
				for _, c := range connections {
					require.NoError(t, c.ws.Close())
				}
			})
		}
	}
}

func captureExitMetrics(t *testing.T, a *App, native bool, privateValues []string, name string) map[string]*dto.MetricFamily {
	t.Helper()
	client := &http.Client{Timeout: 5 * time.Second}
	defer client.CloseIdleConnections()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+httpAddr(t, a)+"/metrics", nil)
	require.NoError(t, err)
	if native {
		req.Header.Set("Accept", string(expfmt.NewFormat(expfmt.TypeProtoDelim)))
	}
	res, err := client.Do(req)
	require.NoError(t, err)
	defer func() { _ = res.Body.Close() }()
	require.Equal(t, http.StatusOK, res.StatusCode)
	payload, err := io.ReadAll(res.Body)
	require.NoError(t, err)
	assertExitMetricsPrivate(t, payload, privateValues)

	if native {
		require.Equal(t, expfmt.TypeProtoDelim, expfmt.ResponseFormat(res.Header).FormatType())
		decoder := expfmt.NewDecoder(bytes.NewReader(payload), expfmt.NewFormat(expfmt.TypeProtoDelim))
		families := map[string]*dto.MetricFamily{}
		for {
			family := &dto.MetricFamily{}
			err := decoder.Decode(family)
			if err == io.EOF {
				break
			}
			require.NoError(t, err)
			families[family.GetName()] = family
		}
		writeExitMetricFixture(t, true, name+".pb", payload)
		return families
	}
	parser := expfmt.NewTextParser(model.LegacyValidation)
	families, err := parser.TextToMetricFamilies(bytes.NewReader(payload))
	require.NoError(t, err)
	writeExitMetricFixture(t, false, name+".prom", payload)
	return families
}

func writeExitMetricFixture(t *testing.T, native bool, name string, payload []byte) {
	t.Helper()
	dir := os.Getenv("CEDRAZEKA_OBSERVABILITY_FIXTURE_DIR")
	if dir == "" {
		return
	}
	require.NoError(t, os.MkdirAll(dir, 0700))
	prefix := brand.Ident()
	if native {
		prefix += ".native"
	}
	require.NoError(t, os.WriteFile(filepath.Join(dir, prefix+"."+name), payload, 0600))
}

func assertExitMetricsPrivate(t *testing.T, payload []byte, privateValues []string) {
	t.Helper()
	require.False(t, bytes.Contains(payload, []byte(exitPrivate)), "a private fixture value appeared in metrics")
	for _, value := range privateValues {
		require.False(t, bytes.Contains(payload, []byte(value)), "a JWT or client identifier appeared in metrics")
	}
}

func exitPromMetricTotal(family *dto.MetricFamily) float64 {
	var total float64
	for _, metric := range family.GetMetric() {
		total += metric.GetCounter().GetValue() + metric.GetGauge().GetValue()
	}
	return total
}

func checkExitMetricBudgets(t *testing.T, prom map[string]*dto.MetricFamily, otlp map[string]*metricspb.Metric, native bool) {
	t.Helper()
	// These bounds are for this fixture's transport, SDK bucket, namespace
	// and commands. The tuples are 64 admitted, 1 both-key overflow mask and
	// 1 empty tuple. Command duration adds startup series and the two RPC clients.
	const tuples = 64 + 2
	for _, family := range []struct {
		name string
		max  int
	}{
		{"client_connections_accepted", tuples},
		{"client_connections_inflight", tuples},
		{"client_subscriptions_accepted", tuples},
		{"client_subscriptions_inflight", tuples},
		{"client_command_duration_seconds_histogram", 4*tuples + 13 + 2},
		{"client_command_duration_seconds", 4*tuples + 13 + 2},
		{"client_num_reply_errors", tuples + 2},
		{"transport_messages_received", 4*tuples + 2},
		{"transport_messages_received_size", 4*tuples + 2},
		{"transport_messages_sent", 5*tuples + 2},
		{"transport_messages_sent_size", 5*tuples + 2},
		{"node_messages_sent_count", 5},
		{"node_messages_received_count", 5},
		{"node_pub_sub_lag_seconds", 1},
		{"node_broadcast_duration_seconds", 1},
		{"rate_limit_client_over_limit_count", 4},
		{"clickhouse_analytics_drop_count", 1},
		{"clickhouse_analytics_batch_size_histogram", 1},
		{"clickhouse_analytics_batch_size", 1},
		{"clickhouse_analytics_flush_duration_seconds_histogram", 3},
		{"clickhouse_analytics_flush_duration_seconds", 3},
	} {
		name := brand.Ident() + "_" + family.name
		m := otlp[name]
		nProm := len(prom[name].GetMetric())
		nOTLP := len(m.GetSum().GetDataPoints()) + len(m.GetGauge().GetDataPoints()) + len(m.GetSummary().GetDataPoints()) +
			len(m.GetHistogram().GetDataPoints()) + len(m.GetExponentialHistogram().GetDataPoints())
		if native && slices.Contains([]string{"client_command_duration_seconds", "clickhouse_analytics_batch_size", "clickhouse_analytics_flush_duration_seconds"}, family.name) {
			require.Zero(t, nProm, name)
			require.Zero(t, nOTLP, name)
			continue
		}
		require.Equal(t, nProm, nOTLP, name)
		require.Greater(t, nProm, 0, name)
		require.LessOrEqual(t, nProm, family.max, name)
		if strings.HasPrefix(family.name, "client_connections_") || strings.HasPrefix(family.name, "client_subscriptions_") {
			require.Equal(t, family.max, nProm, name)
		}
		t.Logf("%s fixture budget=%d scrape=%d OTLP=%d", name, family.max, nProm, nOTLP)
	}
}
