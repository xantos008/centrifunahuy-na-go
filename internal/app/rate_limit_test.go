// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package app

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/centrifugal/centrifuge"
	"github.com/centrifugal/protocol"
	"github.com/stretchr/testify/require"
	"github.com/xantos008/centrifunahuy-na-go/internal/brand"
	"github.com/xantos008/centrifunahuy-na-go/internal/client"
	"github.com/xantos008/centrifunahuy-na-go/internal/websocket"
)

// Both features need the node's single processed-command hook. Exercise the
// actual dispatcher and record the refusal while the error layer is observing.
func TestRateLimitedRPCIsTraced(t *testing.T) {
	a, err := newTestApp(t, `{
	  "client":{"token":{"hmac_secret_key":"test-key"},"rate_limit":{
	    "client_command":{"enabled":true,"rpc":{"enabled":true,"buckets":[{"rate":1,"interval":"1h"}]}},
	    "client_error":{"enabled":true,"dry_run":true,"total":{"enabled":true,"buckets":[{"rate":1,"interval":"1h"}]}}
	  }},
	  "admin":{"enabled":true,"insecure":true},
	  "rpc":{"ping":{"enabled":true,"method":"ping"}},
	  "usage_stats":{"disabled":true}
	}`)
	require.NoError(t, err)
	require.NoError(t, a.Start())
	sub, err := a.traceHub.Subscribe("user", "user", "")
	require.NoError(t, err)
	defer sub.Close()
	ws := connectRateLimitClient(t, a)
	request := func(raw string) *protocol.Reply { return rateLimitCommand(t, ws, raw) }
	require.NotNil(t, request(`{"id":2,"rpc":{"method":"ping"}}`).Rpc)
	for _, raw := range []string{`{"id":3,"rpc":{"method":"ping"}}`, `{"id":4,"rpc":{"method":"ping"}}`} {
		e := request(raw).Error
		require.EqualValues(t, 111, e.GetCode())
		require.True(t, e.GetTemporary())
	}
	require.NotNil(t, request(`{"id":5,"unsubscribe":{"channel":"events"}}`).Unsubscribe)
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
trace:
	for {
		select {
		case event := <-sub.Events:
			if event.ID == 4 && event.Direction == "in" {
				require.EqualValues(t, 111, event.Code)
				break trace
			}
		case <-timer.C:
			t.Fatal("trace hook did not receive the rate-limited command")
		}
	}
	families, err := a.metricsRegistry.Gather()
	require.NoError(t, err)
	for _, f := range families {
		if f.GetName() != brand.Ident()+"_rate_limit_client_over_limit_count" {
			continue
		}
		counts := map[string]float64{}
		for _, metric := range f.Metric {
			for _, l := range metric.Label {
				if l.GetName() == "layer" {
					counts[l.GetValue()] += metric.GetCounter().GetValue()
				}
			}
		}
		require.Equal(t, map[string]float64{"client_command": 2, "client_error": 1}, counts)
		return
	}
	t.Fatal("rate limit counter missing")
}

func connectRateLimitClient(t *testing.T, a *App) *websocket.Conn {
	t.Helper()
	var dialer websocket.Dialer
	ws, _, _, err := dialer.Dial("ws://"+httpAddr(t, a)+"/connection/websocket", nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = ws.Close() })
	connect := fmt.Sprintf(`{"id":1,"connect":{"token":%q}}`, hmacToken(t, "test-key", ""))
	require.NotNil(t, rateLimitCommand(t, ws, connect).GetConnect())
	return ws
}

func rateLimitCommand(t *testing.T, ws *websocket.Conn, raw string) *protocol.Reply {
	t.Helper()
	require.NoError(t, ws.SetReadDeadline(time.Now().Add(5*time.Second)))
	require.NoError(t, ws.WriteMessage(websocket.TextMessage, []byte(raw)))
	_, data, err := ws.ReadMessage()
	require.NoError(t, err)
	var reply protocol.Reply
	require.NoError(t, json.Unmarshal(data, &reply))
	return &reply
}

func TestRateLimitedCleanupBeforeDisconnect(t *testing.T) {
	a, err := newTestApp(t, `{
	  "client":{"token":{"hmac_secret_key":"test-key"},"rate_limit":{
	    "client_command":{"enabled":true,
	      "unsubscribe":{"enabled":true,"buckets":[{"rate":1,"interval":"1h"}]},
	      "total":{"enabled":true,"buckets":[{"rate":3,"interval":"1h"}]}},
	    "client_error":{"enabled":true,"total":{"enabled":true,"buckets":[{"rate":1,"interval":"1h"}]}}
	  }},
	  "channel":{"without_namespace":{"allow_subscribe_for_client":true}}
	}`)
	require.NoError(t, err)
	require.NoError(t, a.Start())
	ws := connectRateLimitClient(t, a)
	for i, ch := range []string{"one", "two", "three"} {
		raw := fmt.Sprintf(`{"id":%d,"subscribe":{"channel":%q}}`, 2+i, ch)
		require.NotNil(t, rateLimitCommand(t, ws, raw).GetSubscribe())
		require.Equal(t, 1, a.node.Hub().NumSubscribers(ch))
	}
	// The aggregate budget is already empty. Only the second and third
	// unsubscribe exceed their own bucket and count toward disconnection.
	for i, ch := range []string{"one", "two", "three"} {
		raw := fmt.Sprintf(`{"id":%d,"unsubscribe":{"channel":%q}}`, 5+i, ch)
		require.NotNil(t, rateLimitCommand(t, ws, raw).GetUnsubscribe())
		require.Zero(t, a.node.Hub().NumSubscribers(ch))
	}
	_, _, err = ws.ReadMessage()
	var closeErr *websocket.CloseError
	require.ErrorAs(t, err, &closeErr)
	require.Equal(t, 3509, closeErr.Code)
}

func TestRateLimitDryRunNamespaceMetric(t *testing.T) {
	a, err := newTestApp(t, `{
	  "client":{"token":{"hmac_secret_key":"test-key"},"rate_limit":{
	    "client_command":{"enabled":true,"dry_run":true,"subscribe":{"namespace_overrides":[
	      {"namespace_name":"chat","enabled":true,"buckets":[{"rate":1,"interval":"1h"}]}]}}
	  }},
	  "channel":{"namespaces":[{"name":"chat","allow_subscribe_for_client":true}]},
	  "prometheus":{"channel_namespace_resolution":true}
	}`)
	require.NoError(t, err)
	require.NoError(t, a.Start())
	ws := connectRateLimitClient(t, a)
	for i, ch := range []string{"chat:one", "chat:two"} {
		raw := fmt.Sprintf(`{"id":%d,"subscribe":{"channel":%q}}`, 2+i, ch)
		require.NotNil(t, rateLimitCommand(t, ws, raw).GetSubscribe())
	}
	families, err := a.metricsRegistry.Gather()
	require.NoError(t, err)
	for _, f := range families {
		if f.GetName() != brand.Ident()+"_rate_limit_client_over_limit_count" {
			continue
		}
		require.Len(t, f.Metric, 1)
		metric := f.Metric[0]
		var labels []string
		for _, label := range metric.Label {
			labels = append(labels, label.GetName()+"="+label.GetValue())
		}
		require.ElementsMatch(t, []string{"command=subscribe", "namespace=chat", "layer=client_command", "dry_run=true"}, labels)
		require.Equal(t, 1.0, metric.GetCounter().GetValue())
		return
	}
	t.Fatal("missing dry-run counter")
}

// A second connection for the same subject shares the method override. Server
// errors on either connection leave its per-connection error budget intact.
func TestRateLimitUserRPCOnPeerConnection(t *testing.T) {
	ext := &recorder{setup: func(c *Components) error {
		c.ClientHandler.SetRPCExtension("backend", func(client.Client, centrifuge.RPCEvent) (centrifuge.RPCReply, error) {
			return centrifuge.RPCReply{}, centrifuge.ErrorInternal
		})
		return nil
	}}
	a, err := newTestApp(t, `{
	  "client":{"token":{"hmac_secret_key":"test-key"},"rate_limit":{
	    "user_command":{"enabled":true,"rpc":{"method_overrides":[
	      {"method":"ping","enabled":true,"buckets":[{"rate":1,"interval":"1h"}]}]}},
	    "client_error":{"enabled":true,"total":{"enabled":true,"buckets":[{"rate":1,"interval":"1h"}]}}
	  }},
	  "rpc":{"ping":{"enabled":true,"method":"ping"}}
	}`, ext)
	require.NoError(t, err)
	require.NoError(t, a.Start())
	first := connectRateLimitClient(t, a)
	second := connectRateLimitClient(t, a)
	for _, id := range []int{2, 3} {
		raw := fmt.Sprintf(`{"id":%d,"rpc":{"method":"backend"}}`, id)
		require.EqualValues(t, 100, rateLimitCommand(t, second, raw).GetError().GetCode())
	}
	require.NotNil(t, rateLimitCommand(t, first, `{"id":2,"rpc":{"method":"ping"}}`).GetRpc())
	require.EqualValues(t, 111, rateLimitCommand(t, second, `{"id":4,"rpc":{"method":"ping"}}`).GetError().GetCode())
	require.NotNil(t, rateLimitCommand(t, second, `{"id":5,"unsubscribe":{"channel":"room"}}`).GetUnsubscribe())
}

func TestRateLimitedUntrackReleasesKey(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"result":{}}`))
	}))
	t.Cleanup(backend.Close)
	a, err := newTestApp(t, fmt.Sprintf(`{
	  "client":{"token":{"hmac_secret_key":"test-key"},"rate_limit":{
	    "client_command":{"enabled":true,"untrack":{"enabled":true,"buckets":[{"rate":1,"interval":"1h"}]}}
	  }},
	  "shared_poll":{"hmac_secret_key":"test-poll"},
	  "channel":{"proxy":{"shared_poll_refresh":{"endpoint":%q}},
	    "namespaces":[{"name":"poll","allow_subscribe_for_client":true,"subscription_type":"shared_poll",
	      "shared_poll":{"mode":"versioned","max_keys_per_connection":1}}]}
	}`, backend.URL))
	require.NoError(t, err)
	require.NoError(t, a.Start())
	ws := connectRateLimitClient(t, a)
	sub := rateLimitCommand(t, ws, `{"id":2,"subscribe":{"channel":"poll:room","type":4}}`)
	require.EqualValues(t, 4, sub.GetSubscribe().GetType())

	// With one tracking slot, each successful replacement proves the previous
	// untrack released the key, including the second, over-budget untrack.
	for i, key := range []string{"one", "two", "three"} {
		mac := hmac.New(sha256.New, []byte("test-poll"))
		_, _ = fmt.Fprintf(mac, "1\x000\x00user\x00poll:room\x00%x", sha256.Sum256([]byte(key)))
		track := fmt.Sprintf(`{"id":%d,"sub_refresh":{"channel":"poll:room","type":1,"track":[{"signature":"1:0:%x","items":[{"key":%q,"version":1}]}]}}`, 3+2*i, mac.Sum(nil), key)
		require.NotNil(t, rateLimitCommand(t, ws, track).GetSubRefresh())
		untrack := fmt.Sprintf(`{"id":%d,"sub_refresh":{"channel":"poll:room","type":2,"untrack":[%q]}}`, 4+2*i, key)
		require.NotNil(t, rateLimitCommand(t, ws, untrack).GetSubRefresh())
	}
}
