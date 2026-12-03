// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package app

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/xantos008/centrifunahuy-na-go/internal/brand"
	"github.com/xantos008/centrifunahuy-na-go/internal/unigrpc/unistream"
	"github.com/xantos008/centrifunahuy-na-go/internal/websocket"

	"github.com/centrifugal/protocol"
	dto "github.com/prometheus/client_model/go"
	"github.com/quic-go/webtransport-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

func TestAppConnectionMetricLabels(t *testing.T) {
	for _, tt := range []struct {
		name          string
		prometheus    string
		protocolLabel string
		counts        map[string]float64
	}{
		{
			name:       "defaults",
			prometheus: `{"enabled":true}`,
			counts:     map[string]float64{"js": 1, "go": 1, "unregistered": 3, "unnamed": 1},
		},
		{
			name:          "additional client names and accept protocol",
			prometheus:    `{"enabled":true,"additional_client_names":["custom-sdk"],"expose_transport_accept_protocol":true}`,
			protocolLabel: "h1",
			counts:        map[string]float64{"js": 1, "go": 1, "custom-sdk": 1, "unregistered": 2, "unnamed": 1},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cfg := fmt.Sprintf(`{
				"client":{"allow_anonymous_connect_without_token":true},
				"channel":{"without_namespace":{"allow_subscribe_for_client":true,"allow_subscribe_for_anonymous":true}},
				"prometheus":%s,
				"usage_stats":{"disabled":true}
			}`, tt.prometheus)
			a, err := newTestApp(t, cfg)
			require.NoError(t, err)
			require.NoError(t, a.Start())

			var connections []*websocket.Conn
			for _, name := range []string{"js", "go", "custom-sdk", "other-sdk-1", "other-sdk-2", ""} {
				ws := connectMetricTestClient(t, a, name)
				connections = append(connections, ws)
			}
			for _, name := range []string{"swift", "java", "dart", "python", "rust", "csharp"} {
				connections = append(connections, connectMetricTestClient(t, a, name))
				tt.counts[name] = 1
			}
			for i := 0; i < 32; i++ {
				connections = append(connections, connectMetricTestClient(t, a, fmt.Sprintf("unknown-%d", i)))
				tt.counts["unregistered"]++
			}
			// A handshake can upgrade to WebSocket without registering a client.
			rejected := dialMetricTestClient(t, a)
			require.NoError(t, rejected.WriteMessage(websocket.TextMessage, []byte(`{"id":1,"connect":{"name":"js","token":"invalid"}}`)))
			_, body, err := rejected.ReadMessage()
			if err == nil {
				var reply protocol.Reply
				require.NoError(t, json.Unmarshal(body, &reply))
				require.Nil(t, reply.GetConnect())
				require.True(t, reply.GetError() != nil || reply.GetPush().GetDisconnect() != nil)
			} else {
				var closeErr *websocket.CloseError
				require.ErrorAs(t, err, &closeErr)
			}
			require.NotNil(t, metricTestCommand(t, connections[0], `{"id":2,"subscribe":{"channel":"metrics"}}`).GetSubscribe())

			checkConnectionMetricLabels(t, a, "accepted", "websocket", tt.protocolLabel, tt.counts)
			checkConnectionMetricLabels(t, a, "inflight", "websocket", tt.protocolLabel, tt.counts)
			subscriptionLabels := map[string]string{"channel_namespace": ""}
			subscriptionCounts := map[string]float64{"js": 1}
			checkClientMetricLabels(t, a, "subscriptions_accepted", subscriptionLabels, subscriptionCounts)
			checkClientMetricLabels(t, a, "subscriptions_inflight", subscriptionLabels, subscriptionCounts)

			for _, ws := range connections {
				require.NoError(t, ws.Close())
			}
			empty := make(map[string]float64, len(tt.counts))
			for name := range tt.counts {
				empty[name] = 0
			}
			require.EventuallyWithT(t, func(c *assert.CollectT) {
				checkConnectionMetricLabels(c, a, "inflight", "websocket", tt.protocolLabel, empty)
				checkClientMetricLabels(c, a, "subscriptions_inflight", subscriptionLabels, map[string]float64{"js": 0})
			}, 5*time.Second, 10*time.Millisecond)
			checkConnectionMetricLabels(t, a, "accepted", "websocket", tt.protocolLabel, tt.counts)
			checkClientMetricLabels(t, a, "subscriptions_accepted", subscriptionLabels, subscriptionCounts)
			connectMetricTestClient(t, a, "js")
			tt.counts["js"]++
			empty["js"] = 1
			checkConnectionMetricLabels(t, a, "accepted", "websocket", tt.protocolLabel, tt.counts)
			checkConnectionMetricLabels(t, a, "inflight", "websocket", tt.protocolLabel, empty)
		})
	}
}

func TestAppConnectionMetricAcceptProtocolHTTP2(t *testing.T) {
	a, err := newTestApp(t, `{
		"client":{"allow_anonymous_connect_without_token":true},
		"prometheus":{"enabled":true,"expose_transport_accept_protocol":true},
		"usage_stats":{"disabled":true}
	}`)
	require.NoError(t, err)
	require.NoError(t, a.Start())
	mux, _, err := a.Mux(HandlerUniHTTPStream, nil, nil)
	require.NoError(t, err)
	server := httptest.NewUnstartedServer(mux)
	server.EnableHTTP2 = true
	server.StartTLS()
	t.Cleanup(server.Close)

	client := server.Client()
	client.Timeout = 5 * time.Second
	body := strings.NewReader(`{"name":"js","version":"unique-client-version"}`)
	resp, err := client.Post(server.URL+a.cfg.UniHTTPStream.HandlerPrefix, "application/json", body)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Equal(t, 2, resp.ProtoMajor)
	stream := &uniStream{body: resp.Body, scanner: bufio.NewScanner(resp.Body)}
	require.NotEmpty(t, stream.next(t).Connect)

	counts := map[string]float64{"js": 1}
	checkConnectionMetricLabels(t, a, "accepted", "uni_http_stream", "h2", counts)
	checkConnectionMetricLabels(t, a, "inflight", "uni_http_stream", "h2", counts)
}

func TestAppConnectionMetricScrape(t *testing.T) {
	fixture := httptest.NewTLSServer(nil)
	fixture.Close()
	cert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: fixture.Certificate().Raw})
	keyDER, err := x509.MarshalPKCS8PrivateKey(fixture.TLS.Certificates[0].PrivateKey)
	require.NoError(t, err)
	key := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
	roots := x509.NewCertPool()
	roots.AddCert(fixture.Certificate())
	cfg := fmt.Sprintf(`{
		"http_server":{"address":"127.0.0.1","http3":{"enabled":true},"tls":{"enabled":true,"cert_pem":%q,"key_pem":%q}},
		"client":{"allow_anonymous_connect_without_token":true},
		"prometheus":{"enabled":true,"expose_transport_accept_protocol":true},
		"webtransport":{"enabled":true},
		"uni_grpc":{"enabled":true,"address":"127.0.0.1"},
		"usage_stats":{"disabled":true}
	}`, cert, key)
	for _, tt := range []struct {
		mode    brand.Mode
		prefix  string
		omitted string
	}{
		{mode: brand.ModeDefault, prefix: "cedrazeka", omitted: "centrifugo"},
		{mode: brand.ModeCentrifugo, prefix: "centrifugo", omitted: "cedrazeka"},
	} {
		t.Run(tt.mode.String(), func(t *testing.T) {
			previous := brand.Current()
			brand.Set(tt.mode)
			t.Cleanup(func() { brand.Set(previous) })
			t.Setenv(brand.EnvVar("HTTP_SERVER_PORT"), "0")
			t.Setenv(brand.EnvVar("UNI_GRPC_PORT"), "0")
			opts := Options{}
			a, err := New(Centrifugo(opts), writeConfig(t, cfg), opts)
			require.NoError(t, err)
			t.Cleanup(a.Close)
			require.NoError(t, a.Start())

			tlsConfig := &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS13}
			connectMetricTestWebTransport(t, a, tlsConfig)
			connectMetricTestUniGRPC(t, a)
			connectMetricTestUnknownProtocol(t, a)

			client := &http.Client{Transport: &http.Transport{TLSClientConfig: tlsConfig}, Timeout: 5 * time.Second}
			defer client.CloseIdleConnections()
			resp, err := client.Get("https://" + httpAddr(t, a) + "/metrics")
			require.NoError(t, err)
			defer func() { _ = resp.Body.Close() }()
			require.Equal(t, http.StatusOK, resp.StatusCode)
			data, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			for _, family := range []string{"accepted", "inflight"} {
				for _, conn := range []struct{ transport, acceptProtocol string }{
					{"webtransport", "h3"},
					{"uni_grpc", "h2"},
					{"uni_http_stream", "unknown"},
				} {
					want := fmt.Sprintf(`%s_client_connections_%s{accept_protocol=%q,client_name="js",client_version="unversioned",transport=%q} 1`,
						tt.prefix, family, conn.acceptProtocol, conn.transport)
					require.Contains(t, string(data), want+"\n")
				}
				require.NotContains(t, string(data), tt.omitted+"_client_connections_"+family)
			}
		})
	}
}

func connectMetricTestWebTransport(t *testing.T, a *App, tlsConfig *tls.Config) {
	t.Helper()
	var address string
	for _, addr := range a.Addrs() {
		if udp, ok := addr.(*net.UDPAddr); ok {
			address = udp.String()
			break
		}
	}
	require.NotEmpty(t, address)
	transport := &webtransport.Transport{TLSClientConfig: tlsConfig}
	t.Cleanup(func() { _ = transport.Close() })
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	response, session, err := transport.Dial(ctx, "https://"+address+a.cfg.WebTransport.HandlerPrefix, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = session.CloseWithError(0, "") })
	if response.Body != nil {
		t.Cleanup(func() { _ = response.Body.Close() })
	}
	require.Equal(t, http.StatusOK, response.StatusCode)
	require.Equal(t, 3, response.ProtoMajor)
	stream, err := session.OpenStreamSync(ctx)
	require.NoError(t, err)
	require.NoError(t, stream.SetDeadline(time.Now().Add(5*time.Second)))
	_, err = io.WriteString(stream, "{\"id\":1,\"connect\":{\"name\":\"js\"}}\n")
	require.NoError(t, err)
	frame, err := bufio.NewReader(stream).ReadBytes('\n')
	require.NoError(t, err)
	var reply protocol.Reply
	require.NoError(t, json.Unmarshal(frame, &reply))
	require.NotNil(t, reply.GetConnect())
}

func connectMetricTestUniGRPC(t *testing.T, a *App) {
	t.Helper()
	conn, err := grpc.NewClient(a.grpcUniServer.ln.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	t.Cleanup(cancel)
	client := unistream.NewCentrifugoUniStreamClient(brand.GRPCClientConn(conn))
	stream, err := client.Consume(ctx, &unistream.ConnectRequest{Name: "js"})
	require.NoError(t, err)
	reply, err := stream.Recv()
	require.NoError(t, err)
	require.NotNil(t, reply.GetConnect())
}

func connectMetricTestUnknownProtocol(t *testing.T, a *App) {
	t.Helper()
	mux, _, err := a.Mux(HandlerUniHTTPStream, nil, nil)
	require.NoError(t, err)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Exercise the transport's fallback with missing request metadata.
		r = r.Clone(r.Context())
		r.ProtoMajor = 0
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	client := server.Client()
	client.Timeout = 5 * time.Second
	resp, err := client.Post(server.URL+a.cfg.UniHTTPStream.HandlerPrefix, "application/json", strings.NewReader(`{"name":"js"}`))
	require.NoError(t, err)
	t.Cleanup(func() { _ = resp.Body.Close() })
	require.Equal(t, http.StatusOK, resp.StatusCode)
	stream := &uniStream{body: resp.Body, scanner: bufio.NewScanner(resp.Body)}
	require.NotEmpty(t, stream.next(t).Connect)
}

func dialMetricTestClient(t *testing.T, a *App) *websocket.Conn {
	t.Helper()
	var dialer websocket.Dialer
	ws, _, _, err := dialer.DialContext(t.Context(), "ws://"+httpAddr(t, a)+"/connection/websocket", nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = ws.Close() })
	require.NoError(t, ws.SetReadDeadline(time.Now().Add(5*time.Second)))
	return ws
}

func connectMetricTestClient(t *testing.T, a *App, name string) *websocket.Conn {
	t.Helper()
	ws := dialMetricTestClient(t, a)
	request := fmt.Sprintf(`{"id":1,"connect":{"name":%q,"version":"unique-client-version"}}`, name)
	require.NotNil(t, metricTestCommand(t, ws, request).GetConnect())
	return ws
}

func metricTestCommand(t *testing.T, ws *websocket.Conn, request string) *protocol.Reply {
	t.Helper()
	require.NoError(t, ws.SetReadDeadline(time.Now().Add(5*time.Second)))
	require.NoError(t, ws.WriteMessage(websocket.TextMessage, []byte(request)))
	_, data, err := ws.ReadMessage()
	require.NoError(t, err)
	var reply protocol.Reply
	require.NoError(t, json.Unmarshal(data, &reply))
	require.Nil(t, reply.GetError())
	return &reply
}

func checkConnectionMetricLabels(t require.TestingT, a *App, familySuffix, transport, acceptProtocol string, want map[string]float64) {
	checkClientMetricLabels(t, a, "connections_"+familySuffix, map[string]string{
		"transport":       transport,
		"accept_protocol": acceptProtocol,
		"client_version":  "unregistered",
	}, want)
}

func checkClientMetricLabels(t require.TestingT, a *App, familySuffix string, wantLabels map[string]string, want map[string]float64) {
	families, err := a.metricsRegistry.Gather()
	require.NoError(t, err)
	familyName := brand.Ident() + "_client_" + familySuffix
	for _, family := range families {
		if family.GetName() != familyName {
			continue
		}
		got := make(map[string]float64, len(want))
		for _, sample := range family.GetMetric() {
			labels := make(map[string]string, len(sample.GetLabel()))
			for _, label := range sample.GetLabel() {
				labels[label.GetName()] = label.GetValue()
			}
			name := labels["client_name"]
			delete(labels, "client_name")
			require.Equal(t, wantLabels, labels)
			require.NotContains(t, got, name, familyName)
			switch family.GetType() {
			case dto.MetricType_COUNTER:
				got[name] = sample.GetCounter().GetValue()
			case dto.MetricType_GAUGE:
				got[name] = sample.GetGauge().GetValue()
			default:
				require.FailNow(t, "unexpected metric type", "%s: %s", familyName, family.GetType())
			}
		}
		require.Equal(t, want, got, familyName)
		return
	}
	require.FailNow(t, "metric family missing", "%s", familyName)
}
