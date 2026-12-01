// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package app

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/xantos008/centrifunahuy-na-go/internal/proxyproto"
	"github.com/xantos008/centrifunahuy-na-go/internal/websocket"

	"github.com/centrifugal/centrifuge"
	"github.com/centrifugal/protocol"
	"github.com/stretchr/testify/require"
)

func TestAppCacheEmpty(t *testing.T) {
	type callbackCall struct{ path, channel string }
	calls := make(chan callbackCall, 10)
	canceled := make(chan struct{})
	var node atomic.Pointer[centrifuge.Node]
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req proxyproto.NotifyCacheEmptyRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "invalid cache-empty request", http.StatusBadRequest)
			return
		}
		select {
		case calls <- callbackCall{r.URL.Path, req.GetChannel()}:
		default:
			t.Error("too many cache-empty callbacks")
		}
		switch req.GetChannel() {
		case "populate":
			_, err := node.Load().Publish(req.GetChannel(), []byte(`{"ready":true}`), centrifuge.WithHistory(5, time.Minute, time.Hour))
			if err != nil {
				t.Errorf("populate cache: %v", err)
				http.Error(w, "publish failed", http.StatusInternalServerError)
				return
			}
			_, _ = io.WriteString(w, `{"result":{"populated":true}}`)
		case "named:still-empty":
			_, _ = io.WriteString(w, `{"result":{"populated":true}}`)
		case "failure":
			http.Error(w, "backend failed", http.StatusBadGateway)
		case "missing-result":
			_, _ = io.WriteString(w, `{}`)
		case "shutdown":
			<-r.Context().Done()
			close(canceled)
		default:
			_, _ = io.WriteString(w, `{"result":{}}`)
		}
	}))
	t.Cleanup(backend.Close)
	const recovery = `"allow_subscribe_for_client":true,"allow_subscribe_for_anonymous":true,"history_size":5,"history_ttl":"1m","force_recovery":true,"force_recovery_mode":"cache"`
	cfg := fmt.Sprintf(`{
	  "client":{"allow_anonymous_connect_without_token":true},
	  "channel":{
	    "proxy":{"cache_empty":{"endpoint":%q,"timeout":"10s"}},
	    "without_namespace":{%s,"cache_empty_proxy_enabled":true,"allow_tags_filter":true},
	    "namespaces":[
	      {"name":"off",%s},
	      {"name":"named",%s,"cache_empty_proxy_enabled":true,"cache_empty_proxy_name":"fill","auto_cache_recover":true}
	    ]
	  },
	  "proxies":[{"name":"fill","endpoint":%q}],
	  "usage_stats":{"disabled":true}
	}`, backend.URL+"/default", recovery, recovery, recovery, backend.URL+"/named")
	a, err := newTestApp(t, cfg)
	require.NoError(t, err)
	node.Store(a.node)
	require.NoError(t, a.Start())

	for _, tc := range []struct {
		channel     string
		options     string
		callback    string
		recovering  bool
		recovered   bool
		publication string
		disconnect  bool
	}{
		{channel: "plain"},
		{channel: "off:empty", options: `,"recover":true`, recovering: true},
		{channel: "empty", options: `,"recover":true`, recovering: true, callback: "/default"},
		{channel: "populate", options: `,"recover":true`, recovering: true, recovered: true, publication: `{"ready":true}`, callback: "/default"},
		{channel: "populate", options: `,"recover":true`, recovering: true, recovered: true, publication: `{"ready":true}`},
		{channel: "filtered", options: `,"recover":true,"tf":{"key":"team","cmp":"eq","val":"engineering"}`, recovering: true},
		{channel: "named:still-empty", recovering: true, callback: "/named"},
		{channel: "failure", options: `,"recover":true`, callback: "/default", disconnect: true},
		{channel: "missing-result", options: `,"recover":true`, callback: "/default", disconnect: true},
	} {
		t.Run(tc.channel, func(t *testing.T) {
			if tc.channel == "filtered" {
				_, err := a.node.Publish(tc.channel, []byte(`{"ready":true}`), centrifuge.WithHistory(5, time.Minute, time.Hour), centrifuge.WithTags(map[string]string{"team": "sales"}))
				require.NoError(t, err)
			}
			ws := connectCacheEmptyTestClient(t, a)
			command := fmt.Sprintf(`{"id":2,"subscribe":{"channel":%q%s}}`, tc.channel, tc.options)
			require.NoError(t, ws.WriteMessage(websocket.TextMessage, []byte(command)))
			_, data, err := ws.ReadMessage()
			if tc.disconnect {
				var closeErr *websocket.CloseError
				require.ErrorAs(t, err, &closeErr)
				require.Equal(t, 3004, closeErr.Code)
			} else {
				require.NoError(t, err)
				var reply protocol.Reply
				require.NoError(t, json.Unmarshal(data, &reply))
				require.Equal(t, uint32(2), reply.GetId())
				require.Nil(t, reply.Error)
				result := reply.GetSubscribe()
				require.NotNil(t, result)
				require.Equal(t, tc.recovering, result.GetWasRecovering())
				require.Equal(t, tc.recovered, result.GetRecovered())
				if tc.publication == "" {
					require.Empty(t, result.GetPublications())
				} else {
					require.Len(t, result.GetPublications(), 1)
					require.JSONEq(t, tc.publication, string(result.GetPublications()[0].GetData()))
				}
			}
			if tc.callback != "" {
				select {
				case call := <-calls:
					require.Equal(t, callbackCall{tc.callback, tc.channel}, call)
				default:
					t.Fatal("expected cache-empty callback")
				}
			}
			require.Empty(t, calls)
		})
	}

	t.Run("shutdown cancels outbound request", func(t *testing.T) {
		ws := connectCacheEmptyTestClient(t, a)
		require.NoError(t, ws.WriteMessage(websocket.TextMessage, []byte(`{"id":2,"subscribe":{"channel":"shutdown","recover":true}}`)))
		select {
		case call := <-calls:
			require.Equal(t, callbackCall{"/default", "shutdown"}, call)
		case <-time.After(3 * time.Second):
			t.Fatal("cache-empty callback did not start")
		}
		stopped := make(chan struct{})
		go func() {
			defer close(stopped)
			a.Close()
		}()
		select {
		case <-canceled:
		case <-time.After(3 * time.Second):
			t.Fatal("cache-empty callback did not cancel before its configured timeout")
		}
		_ = ws.Close()
		select {
		case <-stopped:
		case <-time.After(3 * time.Second):
			t.Fatal("app shutdown did not finish")
		}
	})
}

func connectCacheEmptyTestClient(t *testing.T, a *App) *websocket.Conn {
	t.Helper()
	var dialer websocket.Dialer
	ws, _, _, err := dialer.Dial("ws://"+httpAddr(t, a)+"/connection/websocket", nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = ws.Close() })
	require.NoError(t, ws.SetReadDeadline(time.Now().Add(5*time.Second)))
	require.NoError(t, ws.WriteMessage(websocket.TextMessage, []byte(`{"id":1,"connect":{}}`)))
	_, data, err := ws.ReadMessage()
	require.NoError(t, err)
	var reply protocol.Reply
	require.NoError(t, json.Unmarshal(data, &reply))
	require.NotNil(t, reply.GetConnect())
	return ws
}
