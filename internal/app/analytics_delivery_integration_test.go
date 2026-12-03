// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.
//go:build integration

package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/centrifugal/centrifuge"
	"github.com/centrifugal/protocol"
	"github.com/cristalhq/jwt/v5"
	"github.com/google/uuid"
	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/xantos008/centrifunahuy-na-go/internal/analytics"
	"github.com/xantos008/centrifunahuy-na-go/internal/brand"
	"github.com/xantos008/centrifunahuy-na-go/internal/config"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
	"github.com/xantos008/centrifunahuy-na-go/internal/websocket"
)

const analyticsDeliveryHMACKey = "analytics-fixture-signing-key"

func newAnalyticsDeliveryDB(t *testing.T) (context.Context, driver.Conn, *url.URL, string) {
	t.Helper()
	dsn, _, _ := strings.Cut(os.Getenv("CEDRAZEKA_ANALYTICS_TEST_CLICKHOUSE"), ",")
	if dsn == "" {
		t.Skip("run bash test/analytics/run.sh for disposable loopback databases")
	}
	address, err := url.Parse(dsn)
	require.NoError(t, err)
	require.Equal(t, "tcp", address.Scheme)
	require.Contains(t, []string{"127.0.0.1", "::1", "localhost"}, address.Hostname())
	require.Empty(t, address.RawQuery)
	options, err := clickhouse.ParseDSN(dsn)
	require.NoError(t, err)
	conn, err := clickhouse.Open(options)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, conn.Close()) })
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	t.Cleanup(cancel)
	database := "analytics_delivery_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	require.NoError(t, conn.Exec(ctx, "CREATE DATABASE "+database))
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		require.NoError(t, conn.Exec(ctx, "DROP DATABASE "+database+" SYNC"))
	})
	return ctx, conn, address, database
}

func analyticsDeliveryConfig(address *url.URL, database string) config.Config {
	cfg := config.DefaultConfig()
	cfg.HTTP.Address = "127.0.0.1"
	cfg.HttpAPI.Key = "api-key"
	cfg.Node.Name = "analytics-fixture"
	cfg.UsageStats.Disabled = true
	cfg.Prometheus.Enabled = true
	cfg.ClickHouseAnalytics.Enabled = true
	cfg.ClickHouseAnalytics.ClickHouseDSN = []string{address.String()}
	cfg.ClickHouseAnalytics.ClickHouseDatabase = database
	return cfg
}

func startAnalyticsDeliveryApp(t *testing.T, cfg config.Config) *App {
	t.Helper()
	data, err := json.Marshal(cfg)
	require.NoError(t, err)
	a, err := newTestApp(t, string(data))
	require.NoError(t, err)
	require.NoError(t, a.Start())
	return a
}

func analyticsDeliveryClient(t *testing.T, a *App, user string) (*websocket.Conn, string) {
	t.Helper()
	signer, err := jwt.NewSignerHS(jwt.HS256, []byte(analyticsDeliveryHMACKey))
	require.NoError(t, err)
	token, err := jwt.NewBuilder(signer).Build(struct {
		Subject string            `json:"sub"`
		Labels  map[string]string `json:"labels"`
	}{Subject: user, Labels: map[string]string{"region": "north"}})
	require.NoError(t, err)
	var dialer websocket.Dialer
	headers := http.Header{
		"X-Export":      {"fixture's safe value"},
		"X-Ignore":      {"outside the allowlist"},
		"Authorization": {"Bearer local-fixture-credential"},
	}
	ws, _, _, err := dialer.DialContext(t.Context(), "ws://"+httpAddr(t, a)+"/connection/websocket", headers)
	require.NoError(t, err)
	t.Cleanup(func() { _ = ws.Close() })
	connect := metricTestCommand(t, ws, fmt.Sprintf(`{"id":1,"connect":{"token":%q,"name":"js","version":"fixture-v1"}}`, token.String())).GetConnect()
	require.NotEmpty(t, connect.GetClient())
	return ws, connect.GetClient()
}

// shutdownAnalyticsWithClients lets each client acknowledge the server's
// WebSocket close frame so the test exercises the normal shutdown handshake.
func shutdownAnalyticsWithClients(t *testing.T, a *App, clients ...*websocket.Conn) {
	t.Helper()
	var readers sync.WaitGroup
	for _, ws := range clients {
		require.NoError(t, ws.SetReadDeadline(time.Now().Add(5*time.Second)))
		readers.Go(func() {
			defer func() { _ = ws.Close() }()
			for {
				if _, _, err := ws.ReadMessage(); err != nil {
					return
				}
			}
		})
	}
	code, err := a.Shutdown(ExitStop, 0)
	readers.Wait()
	require.NoError(t, err)
	require.Zero(t, code)
}

func TestAnalyticsAppDelivery(t *testing.T) {
	ctx, conn, address, database := newAnalyticsDeliveryDB(t)
	cfg := analyticsDeliveryConfig(address, database)
	cfg.Client.Token.HMACSecretKey = analyticsDeliveryHMACKey
	cfg.Channel.Patterns = true
	cfg.Channel.WithoutNamespace.SubscribeForClient = true
	cfg.Channel.Namespaces = []configtypes.ChannelNamespace{{Name: "room", ChannelOptions: configtypes.ChannelOptions{
		Pattern: "/rooms/:id", SubscribeForClient: true, PublishForClient: true,
	}}}
	cfg.RPC.NamespaceBoundary = "/"
	cfg.RPC.Namespaces = []configtypes.RpcNamespace{{Name: "catalog"}}
	cfg.RPC.Ping.Enabled = true
	cfg.RPC.Ping.Method = "catalog/check"
	const (
		retainedUser = "O'Reilly"
		patternRoom  = "/rooms/current"
		apiRoom      = "/rooms/api"
		clientRoom   = "/rooms/client"
	)
	exports := &cfg.ClickHouseAnalytics.Export
	// All five exports have a long periodic interval. The writes after Shutdown
	// prove that the mounted app flushes every residual queue.
	options := configtypes.AnalyticsExportOptions{Enabled: true, FlushInterval: configtypes.Duration(time.Hour)}
	exports.Connections.AnalyticsExportOptions = options
	exports.Connections.ExportUsers = []string{retainedUser}
	exports.Connections.HTTPHeaders = []string{"X-EXPORT", "authorization"}
	exports.Subscriptions.AnalyticsExportOptions = options
	exports.Subscriptions.ExportUsers = []string{retainedUser}
	exports.Operations.AnalyticsExportOptions = options
	exports.Operations.ExportUsers = []string{retainedUser}
	exports.Publications.AnalyticsExportOptions = options
	exports.Publications.ExportChannels = []string{apiRoom, clientRoom}
	exports.Notifications = options
	cfg.ClickHouseAnalytics.SuppressFields = []string{"device_id"}

	a := startAnalyticsDeliveryApp(t, cfg)
	connectedAfter := time.Now().Truncate(time.Second)
	included, clientID := analyticsDeliveryClient(t, a, retainedUser)
	excluded, _ := analyticsDeliveryClient(t, a, "filtered-user")
	for _, ws := range []*websocket.Conn{included, excluded} {
		require.NotNil(t, metricTestCommand(t, ws, `{"id":2,"subscribe":{"channel":"/rooms/current"}}`).GetSubscribe())
		require.NotNil(t, metricTestCommand(t, ws, `{"id":3,"subscribe":{"channel":"plain"}}`).GetSubscribe())
		require.NotNil(t, metricTestCommand(t, ws, `{"id":4,"rpc":{"method":"catalog/check"}}`).GetRpc())
	}
	rejected := rateLimitCommand(t, included, `{"id":6,"subscribe":{"channel":"/rooms/current"}}`)
	require.Equal(t, centrifuge.ErrorAlreadySubscribed.Code, rejected.GetError().GetCode())
	const clientData = `{"text":"quoted ' value"}`
	require.NotNil(t, metricTestCommand(t, included, `{"id":5,"publish":{"channel":"/rooms/client","data":`+clientData+`}}`).GetPublish())
	const apiData = `{"from":"api"}`
	namespaceMetricAPI(t, a, "publish", `{"channel":"/rooms/api","data":`+apiData+`}`)
	namespaceMetricAPI(t, a, "publish", `{"channel":"/rooms/filtered","data":{}}`)

	sampleTime := time.Now().Truncate(time.Second)
	a.sampleAnalytics(ctx, sampleTime)
	row, ok := a.analyticsProjector.ProjectNotification(analytics.NotificationEvent{
		UID: "notification's ID", Provider: "apns", Type: "send", Recipient: "fixture-recipient",
		DeviceID: "suppressed-device", Platform: "ios", User: retainedUser, MsgID: "fixture-message",
		Status: "error", ErrorCode: "fixture-error", Time: sampleTime,
	})
	require.True(t, ok)
	require.True(t, a.analyticsExporter.Enqueue(row))
	var count uint64
	require.NoError(t, conn.QueryRow(ctx, "SELECT count() FROM "+database+".publications").Scan(&count))
	require.Zero(t, count)
	shutdownAnalyticsWithClients(t, a, included, excluded)
	shutDownAt := time.Now().Truncate(time.Second)

	var connections []struct {
		Client      string              `ch:"client"`
		User        string              `ch:"user"`
		Name        string              `ch:"name"`
		Version     string              `ch:"version"`
		Transport   string              `ch:"transport"`
		Headers     map[string][]string `ch:"headers"`
		Metadata    map[string][]string `ch:"metadata"`
		Labels      map[string]string   `ch:"labels"`
		Latency     int64               `ch:"latency"`
		Node        string              `ch:"node"`
		Protocol    string              `ch:"protocol"`
		ConnectedAt time.Time           `ch:"connected_at"`
		Time        time.Time           `ch:"time"`
		Scope       string              `ch:"scope"`
	}
	require.NoError(t, conn.Select(ctx, &connections, "SELECT * FROM "+database+".connections"))
	require.Len(t, connections, 1)
	connection := connections[0]
	require.Equal(t, clientID, connection.Client)
	require.Equal(t, retainedUser, connection.User)
	require.Equal(t, "js", connection.Name)
	require.Equal(t, "fixture-v1", connection.Version)
	require.Equal(t, "websocket", connection.Transport)
	require.Equal(t, map[string][]string{"x-export": {"fixture's safe value"}}, connection.Headers)
	require.Empty(t, connection.Metadata)
	require.Equal(t, map[string]string{"region": "north"}, connection.Labels)
	require.GreaterOrEqual(t, connection.Latency, int64(0))
	require.Equal(t, a.node.ID(), connection.Node)
	require.Equal(t, "json", connection.Protocol)
	require.True(t, connection.ConnectedAt.Equal(connectedAfter) || connection.ConnectedAt.After(connectedAfter))
	require.False(t, connection.ConnectedAt.After(sampleTime))
	require.WithinDuration(t, sampleTime, connection.Time, 0)
	require.Equal(t, "default", connection.Scope)

	type subscription struct {
		Client    string    `ch:"client"`
		User      string    `ch:"user"`
		Channel   string    `ch:"channel"`
		Namespace string    `ch:"namespace"`
		Node      string    `ch:"node"`
		Time      time.Time `ch:"time"`
		Scope     string    `ch:"scope"`
	}
	var subscriptions []subscription
	require.NoError(t, conn.Select(ctx, &subscriptions, "SELECT * FROM "+database+".subscriptions"))
	require.Len(t, subscriptions, 2)
	namespaces := map[string]string{}
	for _, sub := range subscriptions {
		require.Equal(t, clientID, sub.Client)
		require.Equal(t, retainedUser, sub.User)
		require.Equal(t, a.node.ID(), sub.Node)
		require.WithinDuration(t, sampleTime, sub.Time, 0)
		require.Equal(t, "default", sub.Scope)
		namespaces[sub.Channel] = sub.Namespace
	}
	require.Equal(t, map[string]string{patternRoom: "room", "plain": ""}, namespaces)

	var operations []struct {
		Client     string            `ch:"client"`
		User       string            `ch:"user"`
		Op         string            `ch:"op"`
		Channel    string            `ch:"channel"`
		Method     string            `ch:"method"`
		Error      uint32            `ch:"error"`
		Disconnect uint32            `ch:"disconnect"`
		Duration   uint64            `ch:"duration"`
		Labels     map[string]string `ch:"labels"`
		Namespace  string            `ch:"namespace"`
		Node       string            `ch:"node"`
		Time       time.Time         `ch:"time"`
		Scope      string            `ch:"scope"`
	}
	require.NoError(t, conn.Select(ctx, &operations, "SELECT * FROM "+database+".operations"))
	type operationKey struct {
		op, channel, method, namespace string
		errorCode                      uint32
	}
	var keys []operationKey
	for _, op := range operations {
		keys = append(keys, operationKey{op.Op, op.Channel, op.Method, op.Namespace, op.Error})
		require.Equal(t, clientID, op.Client)
		require.Equal(t, retainedUser, op.User)
		require.Equal(t, map[string]string{"region": "north"}, op.Labels)
		require.Equal(t, a.node.ID(), op.Node)
		require.Equal(t, "default", op.Scope)
		if op.Op == "disconnect" {
			require.Equal(t, centrifuge.DisconnectShutdown.Code, op.Disconnect)
		} else {
			require.Zero(t, op.Disconnect)
			require.Positive(t, op.Duration)
		}
		require.False(t, op.Time.Before(connectedAfter))
		require.False(t, op.Time.After(shutDownAt))
	}
	require.ElementsMatch(t, []operationKey{
		{op: "connecting"}, {op: "connect"}, {op: "disconnect"}, {op: "subscribe", channel: patternRoom, namespace: "room"}, {op: "subscribe", channel: "plain"},
		{op: "subscribe", channel: patternRoom, namespace: "room", errorCode: centrifuge.ErrorAlreadySubscribed.Code},
		{op: "rpc", method: "catalog/check", namespace: "catalog"}, {op: "publish", channel: clientRoom, namespace: "room"},
	}, keys)

	var publications []struct {
		UID       string    `ch:"uid"`
		Channel   string    `ch:"channel"`
		Source    string    `ch:"source"`
		Size      uint64    `ch:"size"`
		Client    string    `ch:"client"`
		User      string    `ch:"user"`
		Namespace string    `ch:"namespace"`
		Node      string    `ch:"node"`
		Time      time.Time `ch:"time"`
		Scope     string    `ch:"scope"`
	}
	require.NoError(t, conn.Select(ctx, &publications, "SELECT * FROM "+database+".publications ORDER BY channel"))
	require.Len(t, publications, 2)
	require.NotEmpty(t, publications[0].UID)
	require.NotEmpty(t, publications[1].UID)
	require.NotEqual(t, publications[0].UID, publications[1].UID)
	for _, pub := range publications {
		require.Equal(t, "room", pub.Namespace)
		require.Equal(t, a.node.ID(), pub.Node)
		require.Equal(t, "default", pub.Scope)
		require.WithinDuration(t, sampleTime, pub.Time, 5*time.Second)
	}
	require.Equal(t, apiRoom, publications[0].Channel)
	require.Equal(t, "api", publications[0].Source)
	require.EqualValues(t, len(apiData), publications[0].Size)
	require.Empty(t, publications[0].User)
	require.Empty(t, publications[0].Client)
	require.Equal(t, clientRoom, publications[1].Channel)
	require.Equal(t, "client", publications[1].Source)
	require.EqualValues(t, len(clientData), publications[1].Size)
	require.Equal(t, clientID, publications[1].Client)
	require.Equal(t, retainedUser, publications[1].User)

	type notification struct {
		UID          string    `ch:"uid"`
		Provider     string    `ch:"provider"`
		Type         string    `ch:"type"`
		Recipient    string    `ch:"recipient"`
		DeviceID     string    `ch:"device_id"`
		Platform     string    `ch:"platform"`
		User         string    `ch:"user"`
		MsgID        string    `ch:"msg_id"`
		Status       string    `ch:"status"`
		ErrorMessage string    `ch:"error_message"`
		ErrorCode    string    `ch:"error_code"`
		Time         time.Time `ch:"time"`
		Scope        string    `ch:"scope"`
	}
	var notifications []notification
	require.NoError(t, conn.Select(ctx, &notifications, "SELECT * FROM "+database+".notifications"))
	require.Len(t, notifications, 1)
	require.WithinDuration(t, sampleTime, notifications[0].Time, 0)
	notifications[0].Time = time.Time{}
	require.Equal(t, notification{
		UID: "notification's ID", Provider: "apns", Type: "send", Recipient: "fixture-recipient", Platform: "ios",
		User: retainedUser, MsgID: "fixture-message", Status: "error", ErrorCode: "fixture-error", Scope: "default",
	}, notifications[0])
}

// analyticsNativeProxy only changes the app's local connection. The test's
// independent inspection connection can still query ClickHouse during the cut.
type analyticsNativeProxy struct {
	listener    net.Listener
	upstream    string
	mu          sync.Mutex
	mode        analyticsProxyMode
	conns       map[net.Conn]net.Conn
	refused     atomic.Uint64
	stalled     atomic.Uint64
	stallClosed atomic.Uint64
	done        chan struct{}
	streams     sync.WaitGroup
}

type analyticsProxyMode uint8

const (
	analyticsForward analyticsProxyMode = iota
	analyticsRefuse
	analyticsStall
)

func newAnalyticsNativeProxy(t *testing.T, address *url.URL) (*analyticsNativeProxy, *url.URL) {
	t.Helper()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	proxy := &analyticsNativeProxy{
		listener: listener,
		upstream: address.Host,
		conns:    make(map[net.Conn]net.Conn),
		done:     make(chan struct{}),
	}
	go proxy.serve()
	t.Cleanup(func() {
		require.NoError(t, proxy.listener.Close())
		<-proxy.done
		proxy.setMode(analyticsRefuse)
		proxy.streams.Wait()
	})
	proxied := *address
	proxied.Host = listener.Addr().String()
	return proxy, &proxied
}

func (p *analyticsNativeProxy) setMode(mode analyticsProxyMode) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.mode = mode
	for downstream, upstream := range p.conns {
		_ = downstream.Close()
		if upstream != nil {
			_ = upstream.Close()
		}
		delete(p.conns, downstream)
	}
}

func (p *analyticsNativeProxy) serve() {
	defer close(p.done)
	for {
		downstream, err := p.listener.Accept()
		if err != nil {
			return
		}
		p.accept(downstream)
	}
}

func (p *analyticsNativeProxy) accept(downstream net.Conn) {
	p.mu.Lock()
	defer p.mu.Unlock()
	switch p.mode {
	case analyticsRefuse:
		p.refused.Add(1)
		_ = downstream.Close()
	case analyticsStall:
		p.conns[downstream] = nil
		p.stalled.Add(1)
		p.streams.Go(func() {
			// Withhold the server handshake but detect EOF when the app
			// cancels the caller and closes its socket.
			_, _ = io.Copy(io.Discard, downstream)
			_ = downstream.Close()
			p.stallClosed.Add(1)
			p.mu.Lock()
			delete(p.conns, downstream)
			p.mu.Unlock()
		})
	case analyticsForward:
		upstream, err := net.DialTimeout("tcp", p.upstream, time.Second)
		if err != nil {
			_ = downstream.Close()
			return
		}
		p.conns[downstream] = upstream
		p.streams.Go(func() {
			done := make(chan struct{})
			go func() {
				_, _ = io.Copy(upstream, downstream)
				_ = upstream.Close()
				close(done)
			}()
			_, _ = io.Copy(downstream, upstream)
			_ = downstream.Close()
			<-done
			p.mu.Lock()
			delete(p.conns, downstream)
			p.mu.Unlock()
		})
	}
}

func publicationAnalyticsMetric(t interface {
	require.TestingT
	Helper()
}, a *App, suffix string, result string) (count uint64, sum float64) {
	t.Helper()
	families, err := a.metricsRegistry.Gather()
	require.NoError(t, err)
	for _, family := range families {
		if family.GetName() != brand.Ident()+"_clickhouse_analytics_"+suffix {
			continue
		}
		for _, metric := range family.GetMetric() {
			labels := make(map[string]string, len(metric.GetLabel()))
			for _, label := range metric.GetLabel() {
				labels[label.GetName()] = label.GetValue()
			}
			if labels["type"] != configtypes.AnalyticsPublications || labels["result"] != result {
				continue
			}
			switch family.GetType() {
			case dto.MetricType_COUNTER:
				sum += metric.GetCounter().GetValue()
			case dto.MetricType_HISTOGRAM:
				count += metric.GetHistogram().GetSampleCount()
				sum += metric.GetHistogram().GetSampleSum()
			case dto.MetricType_SUMMARY:
				count += metric.GetSummary().GetSampleCount()
				sum += metric.GetSummary().GetSampleSum()
			}
		}
	}
	return count, sum
}

func TestAnalyticsAppOutageRecovery(t *testing.T) {
	for _, native := range []bool{false, true} {
		t.Run(fmt.Sprintf("native_histograms=%t", native), func(t *testing.T) {
			ctx, conn, address, database := newAnalyticsDeliveryDB(t)
			proxy, proxied := newAnalyticsNativeProxy(t, address)
			cfg := analyticsDeliveryConfig(proxied, database)
			cfg.Prometheus.NativeHistograms = native
			cfg.Client.Token.HMACSecretKey = analyticsDeliveryHMACKey
			cfg.Channel.WithoutNamespace.SubscribeForClient = true
			cfg.ClickHouseAnalytics.Export.Publications.AnalyticsExportOptions = configtypes.AnalyticsExportOptions{
				Enabled: true, MaxBufferSize: 4, FlushSize: 2, FlushInterval: configtypes.Duration(250 * time.Millisecond),
			}
			a := startAnalyticsDeliveryApp(t, cfg)
			ws, _ := analyticsDeliveryClient(t, a, "outage-subscriber")
			require.NotNil(t, metricTestCommand(t, ws, `{"id":2,"subscribe":{"channel":"outage"}}`).GetSubscribe())

			publish := func(i int) {
				payload := fmt.Sprintf(`{"message":%q}`, strings.Repeat("a", i))
				namespaceMetricAPI(t, a, "publish", `{"channel":"outage","data":`+payload+`}`)
				require.NoError(t, ws.SetReadDeadline(time.Now().Add(2*time.Second)))
				_, data, err := ws.ReadMessage()
				require.NoError(t, err)
				var reply protocol.Reply
				require.NoError(t, json.Unmarshal(data, &reply))
				publication := reply.GetPush().GetPub()
				require.NotNil(t, publication)
				require.JSONEq(t, payload, string(publication.Data))
			}
			countPublications := func(c *assert.CollectT, want uint64) {
				var n uint64
				require.NoError(c, conn.QueryRow(ctx, "SELECT count() FROM "+database+".publications").Scan(&n))
				require.Equal(c, want, n)
			}
			publish(1)
			publish(2)
			require.EventuallyWithT(t, func(c *assert.CollectT) {
				countPublications(c, 2)
				successes, _ := publicationAnalyticsMetric(c, a, "flush_duration_seconds_histogram", "ok")
				batches, attempted := publicationAnalyticsMetric(c, a, "batch_size_histogram", "")
				require.Equal(c, successes, batches)
				require.EqualValues(c, 2, attempted)
			}, 5*time.Second, 20*time.Millisecond)

			proxy.setMode(analyticsRefuse)
			publish(3)
			publish(4)
			require.EventuallyWithT(t, func(c *assert.CollectT) {
				failures, _ := publicationAnalyticsMetric(c, a, "flush_duration_seconds_histogram", "error")
				require.Positive(c, failures)
				require.GreaterOrEqual(c, proxy.refused.Load(), uint64(2))
			}, 5*time.Second, 20*time.Millisecond)
			for i := 5; i <= 9; i++ {
				publish(i)
			}
			_, dropped := publicationAnalyticsMetric(t, a, "drop_count", "")
			require.EqualValues(t, 3, dropped)
			var beforeRestore uint64
			require.NoError(t, conn.QueryRow(ctx, "SELECT count() FROM "+database+".publications").Scan(&beforeRestore))
			require.EqualValues(t, 2, beforeRestore)

			proxy.setMode(analyticsForward)
			require.EventuallyWithT(t, func(c *assert.CollectT) { countPublications(c, 6) }, 5*time.Second, 20*time.Millisecond)
			publish(10)
			publish(11)
			require.EventuallyWithT(t, func(c *assert.CollectT) { countPublications(c, 8) }, 5*time.Second, 20*time.Millisecond)
			shutdownAnalyticsWithClients(t, a, ws)

			type storedPublication struct {
				Size uint64 `ch:"size"`
				UID  string `ch:"uid"`
			}
			var stored []storedPublication
			require.NoError(t, conn.Select(ctx, &stored, "SELECT size, uid FROM "+database+".publications ORDER BY size"))
			_, dropped = publicationAnalyticsMetric(t, a, "drop_count", "")
			require.EqualValues(t, 3, dropped)
			require.EqualValues(t, 11, len(stored)+int(dropped))
			var sizes []uint64
			ids := make(map[string]struct{}, len(stored))
			for _, publication := range stored {
				sizes = append(sizes, publication.Size)
				require.NotEmpty(t, publication.UID)
				ids[publication.UID] = struct{}{}
			}
			require.Len(t, ids, len(stored))
			base := uint64(len(`{"message":""}`))
			require.Equal(t, []uint64{base + 1, base + 2, base + 3, base + 4, base + 5, base + 6, base + 10, base + 11}, sizes)
			successes, duration := publicationAnalyticsMetric(t, a, "flush_duration_seconds_histogram", "ok")
			require.GreaterOrEqual(t, successes, uint64(4))
			require.LessOrEqual(t, successes, uint64(8))
			require.Positive(t, duration)
			failures, _ := publicationAnalyticsMetric(t, a, "flush_duration_seconds_histogram", "error")
			require.Positive(t, failures)
			batches, attempted := publicationAnalyticsMetric(t, a, "batch_size_histogram", "")
			require.Equal(t, successes+failures, batches)
			require.GreaterOrEqual(t, attempted, float64(8+failures))
			require.LessOrEqual(t, attempted, float64(8+2*failures))
			summaryCount, summarySum := publicationAnalyticsMetric(t, a, "batch_size", "")
			if native {
				require.Zero(t, summaryCount)
				require.Zero(t, summarySum)
			} else {
				require.Equal(t, batches, summaryCount)
				require.Equal(t, attempted, summarySum)
			}
		})
	}
}

func TestAnalyticsAppShutdownDeadline(t *testing.T) {
	ctx, conn, address, database := newAnalyticsDeliveryDB(t)
	proxy, proxied := newAnalyticsNativeProxy(t, address)
	cfg := analyticsDeliveryConfig(proxied, database)
	cfg.Shutdown.Timeout = configtypes.Duration(750 * time.Millisecond)
	cfg.ClickHouseAnalytics.Export.Publications.AnalyticsExportOptions = configtypes.AnalyticsExportOptions{
		Enabled: true, MaxBufferSize: 3, FlushSize: 3, FlushInterval: configtypes.Duration(50 * time.Millisecond),
	}
	a := startAnalyticsDeliveryApp(t, cfg)
	proxy.setMode(analyticsStall)
	namespaceMetricAPI(t, a, "publish", `{"channel":"outage","data":{}}`)
	require.Eventually(t, func() bool { return proxy.stalled.Load() == 1 }, time.Second, 10*time.Millisecond)
	startedTraffic := time.Now()
	for range 2 {
		namespaceMetricAPI(t, a, "publish", `{"channel":"outage","data":{}}`)
	}
	require.Less(t, time.Since(startedTraffic), 2*time.Second)
	require.Zero(t, proxy.stallClosed.Load())
	_, droppedBefore := publicationAnalyticsMetric(t, a, "drop_count", "")
	require.Zero(t, droppedBefore)
	started := time.Now()
	_, err := a.Shutdown(ExitStop, 0)
	require.Less(t, time.Since(started), 2*time.Second)
	require.True(t, a.shutdownTimedOut() || errors.Is(err, context.DeadlineExceeded), "shutdown result: %v", err)
	require.Eventually(t, func() bool { return proxy.stallClosed.Load() == 1 }, time.Second, 10*time.Millisecond)
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		_, dropped := publicationAnalyticsMetric(c, a, "drop_count", "")
		require.EqualValues(c, 3, dropped)
	}, 2*time.Second, 20*time.Millisecond)
	var n uint64
	require.NoError(t, conn.QueryRow(ctx, "SELECT count() FROM "+database+".publications").Scan(&n))
	require.Zero(t, n)
}
