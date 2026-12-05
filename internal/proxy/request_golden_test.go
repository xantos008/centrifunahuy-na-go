// Modified by the Cedrazeka authors, 2026. See NOTICE.

package proxy

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/xantos008/centrifunahuy-na-go/internal/config"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
	"github.com/xantos008/centrifunahuy-na-go/internal/tools"

	"github.com/centrifugal/centrifuge"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// recordingProxyServer records the body and content type of every request it
// gets, by path, and answers each one with an error.
type recordingProxyServer struct {
	*httptest.Server
	mu       sync.Mutex
	requests map[string]string
}

func newRecordingProxyServer(t *testing.T) *recordingProxyServer {
	s := &recordingProxyServer{requests: map[string]string{}}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.requests[r.URL.Path] = r.Header.Get("Content-Type") + " " + string(body)
		s.mu.Unlock()
		_, _ = w.Write([]byte(`{"error":{"code":1000,"message":"test"}}`))
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *recordingProxyServer) request(path string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.requests[path]
}

type proxyRequestTestClient struct {
	Client
	labels map[string]string
}

func (c proxyRequestTestClient) Labels() map[string]string {
	return c.labels
}

// TestHTTPProxyRequestBodies pins the requests every proxy handler sends to an
// HTTP proxy.
func TestHTTPProxyRequestBodies(t *testing.T) {
	labels := map[string]string{"region": "eu", "tier": "standard"}
	const wantLabels = `,"labels":{"region":"eu","tier":"standard"}`
	for _, tt := range []struct {
		name        string
		includeMeta bool
		labels      map[string]string
		wantLabels  string
	}{
		{name: "unlabeled_with_meta", includeMeta: true},
		{name: "empty_labels_without_meta", labels: map[string]string{}},
		{name: "labeled_with_meta", includeMeta: true, labels: labels, wantLabels: wantLabels},
		{name: "labeled_without_meta", labels: labels, wantLabels: wantLabels},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Run("standard", func(t *testing.T) {
				testHTTPProxyRequestBodies(t, false, tt.includeMeta, tt.labels, tt.wantLabels)
			})
			t.Run("fast", func(t *testing.T) {
				testHTTPProxyRequestBodies(t, true, tt.includeMeta, tt.labels, tt.wantLabels)
			})
		})
	}
}

func testHTTPProxyRequestBodies(t *testing.T, useFast, includeMeta bool, labels map[string]string, wantLabels string) {
	t.Helper()
	srv := newRecordingProxyServer(t)
	proxyConfig := func(path string) Config {
		return Config{
			Endpoint: srv.URL + path,
			Timeout:  configtypes.Duration(5 * time.Second),
			ProxyCommon: configtypes.ProxyCommon{
				IncludeConnectionMeta: includeMeta,
				HTTP:                  configtypes.ProxyCommonHTTP{UseFastClient: useFast},
			},
		}
	}

	node := tools.NodeWithMemoryEngine()
	t.Cleanup(func() { _ = node.Shutdown(context.Background()) })

	client := proxyRequestTestClient{
		Client: &tools.TestClientMock{
			IDFunc:        func() string { return "client-id" },
			UserIDFunc:    func() string { return "user-id" },
			ContextFunc:   context.Background,
			TransportFunc: func() centrifuge.TransportInfo { return tools.NewTestTransport() },
		},
		labels: labels,
	}
	pcd := PerCallData{Meta: json.RawMessage(`{"m":1}`)}
	chOpts := configtypes.ChannelOptions{
		SubscribeProxyEnabled:  true,
		SubscribeProxyName:     "pp",
		PublishProxyEnabled:    true,
		PublishProxyName:       "pp",
		SubRefreshProxyEnabled: true,
		SubRefreshProxyName:    "pp",
	}
	chOpts.Map.PublishProxyEnabled = true
	chOpts.Map.PublishProxyName = "pp"
	chOpts.Map.RemoveProxyEnabled = true
	chOpts.Map.RemoveProxyName = "pp"

	connectProxy, err := GetConnectProxy("default", proxyConfig("/connect"))
	require.NoError(t, err)
	requireProxyClientMode(t, connectProxy.(*HTTPConnectProxy).httpCaller, useFast)
	_, _, err = NewConnectHandler(ConnectHandlerConfig{Proxy: connectProxy}, nil).Handle()(context.Background(), centrifuge.ConnectEvent{
		ClientID:  "client-id",
		Transport: tools.NewTestTransport(),
		Data:      []byte(`{"d":1}`),
		Name:      "name",
		Version:   "version",
		Channels:  []string{"a", "b"},
	})
	require.Error(t, err)

	refreshProxy, err := GetRefreshProxy("default", proxyConfig("/refresh"))
	require.NoError(t, err)
	requireProxyClientMode(t, refreshProxy.(*HTTPRefreshProxy).httpCaller, useFast)
	_, _, err = NewRefreshHandler(RefreshHandlerConfig{Proxy: refreshProxy}).Handle()(client, centrifuge.RefreshEvent{}, pcd)
	require.NoError(t, err)

	subscribeProxy, err := GetSubscribeProxy("pp", proxyConfig("/subscribe"))
	require.NoError(t, err)
	requireProxyClientMode(t, subscribeProxy.(*HTTPSubscribeProxy).httpCaller, useFast)
	_, _, err = NewSubscribeHandler(SubscribeHandlerConfig{
		Proxies: map[string]SubscribeProxy{"pp": subscribeProxy},
	}).Handle()(client, centrifuge.SubscribeEvent{Channel: "ch", Token: "token", Data: []byte(`{"d":1}`)}, chOpts, pcd)
	require.Error(t, err)

	subRefreshProxy, err := GetSubRefreshProxy("pp", proxyConfig("/sub_refresh"))
	require.NoError(t, err)
	requireProxyClientMode(t, subRefreshProxy.(*HTTPSubRefreshProxy).httpCaller, useFast)
	_, _, err = NewSubRefreshHandler(SubRefreshHandlerConfig{
		Proxies: map[string]SubRefreshProxy{"pp": subRefreshProxy},
	}).Handle()(client, centrifuge.SubRefreshEvent{Channel: "ch"}, chOpts, pcd)
	require.NoError(t, err)

	publishProxy, err := GetPublishProxy("pp", proxyConfig("/publish"))
	require.NoError(t, err)
	requireProxyClientMode(t, publishProxy.(*HTTPPublishProxy).httpCaller, useFast)
	_, err = NewPublishHandler(PublishHandlerConfig{
		Proxies: map[string]PublishProxy{"pp": publishProxy},
	}).Handle(node)(client, centrifuge.PublishEvent{Channel: "ch", Data: []byte(`{"d":1}`)}, chOpts, pcd)
	require.Error(t, err)

	rpcProxy, err := GetRpcProxy("pp", proxyConfig("/rpc"))
	require.NoError(t, err)
	requireProxyClientMode(t, rpcProxy.(*HTTPRPCProxy).httpCaller, useFast)
	cfg := config.DefaultConfig()
	cfg.RPC.WithoutNamespace = configtypes.RpcOptions{ProxyEnabled: true, ProxyName: "pp"}
	cfg.Proxies = configtypes.NamedProxies{{Name: "pp", Proxy: proxyConfig("/rpc")}}
	cfgContainer, err := config.NewContainer(cfg)
	require.NoError(t, err)
	_, err = NewRPCHandler(RPCHandlerConfig{
		Proxies: map[string]RPCProxy{"pp": rpcProxy},
	}).Handle()(client, centrifuge.RPCEvent{Method: "method", Data: []byte(`{"d":1}`)}, cfgContainer, pcd)
	require.Error(t, err)

	mapPublishProxy, err := GetMapPublishProxy("pp", proxyConfig("/map_publish"))
	require.NoError(t, err)
	requireProxyClientMode(t, mapPublishProxy.(*HTTPMapPublishProxy).httpCaller, useFast)
	_, err = NewMapPublishHandler(MapPublishHandlerConfig{
		Proxies: map[string]MapPublishProxy{"pp": mapPublishProxy},
	}).Handle(node)(client, centrifuge.MapPublishEvent{Channel: "ch", Key: "key", Data: []byte(`{"d":1}`)}, chOpts, pcd)
	require.Error(t, err)

	mapRemoveProxy, err := GetMapRemoveProxy("pp", proxyConfig("/map_remove"))
	require.NoError(t, err)
	requireProxyClientMode(t, mapRemoveProxy.(*HTTPMapRemoveProxy).httpCaller, useFast)
	_, err = NewMapRemoveHandler(MapRemoveHandlerConfig{
		Proxies: map[string]MapRemoveProxy{"pp": mapRemoveProxy},
	}).Handle(node)(client, centrifuge.MapRemoveEvent{Channel: "ch", Key: "key"}, chOpts, pcd)
	require.Error(t, err)

	sharedPollProxy, err := GetSharedPollRefreshProxy("pp", proxyConfig("/shared_poll_refresh"))
	require.NoError(t, err)
	requireProxyClientMode(t, sharedPollProxy.(*HTTPSharedPollRefreshProxy).httpCaller, useFast)
	_, err = NewSharedPollRefreshHandler(SharedPollRefreshHandlerConfig{
		Proxy: sharedPollProxy,
		Name:  "pp",
	}).Handle(node)(context.Background(), centrifuge.SharedPollEvent{
		Channel: "ch",
		Items:   []centrifuge.SharedPollItem{{Key: "k", Version: 2}},
	})
	require.Error(t, err)

	var wantMeta string
	if includeMeta {
		wantMeta = `,"meta":{"m":1}`
	}
	for path, expected := range map[string]string{
		"/connect":             `application/json {"client":"client-id","transport":"test_transport","protocol":"json","encoding":"json","data":{"d":1},"name":"name","version":"version","channels":["a","b"]}`,
		"/refresh":             `application/json {"client":"client-id","transport":"test_transport","protocol":"json","encoding":"json","user":"user-id"` + wantMeta + wantLabels + `}`,
		"/subscribe":           `application/json {"client":"client-id","transport":"test_transport","protocol":"json","encoding":"json","user":"user-id","channel":"ch","token":"token"` + wantMeta + `,"data":{"d":1}` + wantLabels + `}`,
		"/sub_refresh":         `application/json {"client":"client-id","transport":"test_transport","protocol":"json","encoding":"json","user":"user-id","channel":"ch"` + wantMeta + wantLabels + `}`,
		"/publish":             `application/json {"client":"client-id","transport":"test_transport","protocol":"json","encoding":"json","user":"user-id","channel":"ch","data":{"d":1}` + wantMeta + wantLabels + `}`,
		"/rpc":                 `application/json {"client":"client-id","transport":"test_transport","protocol":"json","encoding":"json","user":"user-id","method":"method","data":{"d":1}` + wantMeta + wantLabels + `}`,
		"/map_publish":         `application/json {"client":"client-id","transport":"test_transport","protocol":"json","encoding":"json","user":"user-id","channel":"ch","key":"key","data":{"d":1}` + wantMeta + wantLabels + `}`,
		"/map_remove":          `application/json {"client":"client-id","transport":"test_transport","protocol":"json","encoding":"json","user":"user-id","channel":"ch","key":"key"` + wantMeta + wantLabels + `}`,
		"/shared_poll_refresh": `application/json {"channel":"ch","items":[{"key":"k","version":2}]}`,
	} {
		assert.Equal(t, expected, srv.request(path), path)
	}
}
