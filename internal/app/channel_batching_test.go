// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package app

import (
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/centrifugal/centrifuge"
	"github.com/centrifugal/protocol"
	"github.com/stretchr/testify/require"
	"github.com/xantos008/centrifunahuy-na-go/internal/websocket"
)

func TestAppChannelBatching(t *testing.T) {
	const cfg = `{
		"client":{"token":{"hmac_secret_key":"test-key"}},
		"rpc":{"ping":{"enabled":true,"method":"ping"}},
		"channel":{"patterns":true,"without_namespace":{"allow_subscribe_for_client":true,"batch_max_size":2},"namespaces":[
			{"name":"timed","pattern":"/timed/:id","allow_subscribe_for_client":true,"batch_max_delay":"150ms"},
			{"name":"latest","allow_subscribe_for_client":true,"force_push_join_leave":true,"batch_flush_latest":true,"batch_max_size":4},
			{"name":"maps","allow_subscribe_for_client":true,"subscription_type":"map","map":{"mode":"ephemeral","key_ttl":"1m"},"batch_flush_latest":true,"batch_max_size":4},
			{"name":"plain","allow_subscribe_for_client":true,"batch_flush_latest":true}
		]},
		"http_server":{"address":"127.0.0.1"},
		"usage_stats":{"disabled":true}
	}`
	a, err := newTestApp(t, cfg)
	require.NoError(t, err)
	require.NoError(t, a.Start())
	ws := connectRateLimitClient(t, a)
	subscribe := func(channel string, mapType bool) {
		t.Helper()
		typ := 0
		if mapType {
			typ = 1
		}
		reply := metricTestCommand(t, ws, fmt.Sprintf(`{"id":2,"subscribe":{"channel":%q,"type":%d}}`, channel, typ))
		require.NotNil(t, reply.GetSubscribe())
	}
	publish := func(channel, payload string) {
		t.Helper()
		_, err := a.node.Publish(channel, []byte(payload))
		require.NoError(t, err)
	}
	next := channelBatchReplies(t, ws)
	// A size-only batch is isolated by channel and does not hold RPC replies.
	subscribe("first", false)
	subscribe("second", false)
	publish("first", `1`)
	publish("second", `10`)
	require.NoError(t, ws.WriteMessage(websocket.TextMessage, []byte(`{"id":3,"rpc":{"method":"ping"}}`)))
	require.EqualValues(t, 3, next().GetId())
	publish("first", `2`)
	for _, value := range []string{"1", "2"} {
		push := next().GetPush()
		require.Equal(t, "first", push.GetChannel())
		require.Equal(t, value, string(push.GetPub().GetData()))
	}
	publish("second", `11`)
	for _, value := range []string{"10", "11"} {
		push := next().GetPush()
		require.Equal(t, "second", push.GetChannel())
		require.Equal(t, value, string(push.GetPub().GetData()))
	}

	subscribe("plain:state", false)
	publish("plain:state", `1`)
	require.Equal(t, "1", string(next().GetPush().GetPub().GetData()))

	subscribe("/timed/state", false)
	started := time.Now()
	publish("/timed/state", `1`)
	require.Equal(t, "1", string(next().GetPush().GetPub().GetData()))
	require.GreaterOrEqual(t, time.Since(started), 150*time.Millisecond)

	subscribe("latest:state", false)
	_, err = a.node.Publish("latest:state", []byte(`1`), centrifuge.WithKey("old"))
	require.NoError(t, err)
	info := &centrifuge.ClientInfo{ClientID: "visitor", UserID: "visitor"}
	require.NoError(t, a.node.HandleJoin("latest:state", info))
	_, err = a.node.Publish("latest:state", []byte(`2`), centrifuge.WithKey("new"))
	require.NoError(t, err)
	require.NoError(t, a.node.HandleLeave("latest:state", info))
	require.Equal(t, "visitor", next().GetPush().GetJoin().GetInfo().GetClient())
	require.Equal(t, "2", string(next().GetPush().GetPub().GetData()))
	require.Equal(t, "visitor", next().GetPush().GetLeave().GetInfo().GetClient())

	for _, key := range []string{"a", "b", "c", "d"} {
		_, err = a.node.Publish("latest:state", fmt.Appendf(nil, "%q", key), centrifuge.WithKey(key), centrifuge.WithHistory(4, time.Minute))
		require.NoError(t, err)
	}
	pub := next().GetPush().GetPub()
	require.Equal(t, "d", pub.GetKey())
	require.Equal(t, `"d"`, string(pub.GetData()))

	subscribe("maps:state", true)
	for _, update := range []struct{ key, data string }{{"a", "1"}, {"b", "2"}, {"a", "3"}, {"a", "4"}} {
		_, err := a.node.MapPublish(t.Context(), "maps:state", update.key, centrifuge.MapPublishOptions{Data: []byte(update.data)})
		require.NoError(t, err)
	}
	for _, update := range []struct{ key, data string }{{"b", "2"}, {"a", "4"}} {
		pub := next().GetPush().GetPub()
		require.Equal(t, update.key, pub.GetKey())
		require.Equal(t, update.data, string(pub.GetData()))
	}
	for _, update := range []struct{ key, data string }{{"a", "5"}, {"b", "6"}, {"b", "7"}} {
		_, err := a.node.MapPublish(t.Context(), "maps:state", update.key, centrifuge.MapPublishOptions{Data: []byte(update.data)})
		require.NoError(t, err)
	}
	_, err = a.node.MapRemove(t.Context(), "maps:state", "a", centrifuge.MapRemoveOptions{})
	require.NoError(t, err)
	pub = next().GetPush().GetPub()
	require.Equal(t, "b", pub.GetKey())
	require.Equal(t, "7", string(pub.GetData()))
	removed := next().GetPush().GetPub()
	require.Equal(t, "a", removed.GetKey())
	require.True(t, removed.GetRemoved())
}

func TestAppChannelBatchingSlowClient(t *testing.T) {
	const cfg = `{
		"client":{"token":{"hmac_secret_key":"test-key"},"queue_max_size":1024},
		"channel":{"without_namespace":{"allow_subscribe_for_client":true,"batch_max_delay":"1h"}},
		"http_server":{"address":"127.0.0.1"},
		"usage_stats":{"disabled":true}
	}`
	a, err := newTestApp(t, cfg)
	require.NoError(t, err)
	require.NoError(t, a.Start())
	ws := connectRateLimitClient(t, a)
	for _, channel := range []string{"first", "second"} {
		require.NotNil(t, metricTestCommand(t, ws, fmt.Sprintf(`{"id":2,"subscribe":{"channel":%q}}`, channel)).GetSubscribe())
		_, err := a.node.Publish(channel, fmt.Appendf(nil, `{"data":%q}`, strings.Repeat("x", 600)))
		require.NoError(t, err)
	}
	require.NoError(t, ws.SetReadDeadline(time.Now().Add(5*time.Second)))
	_, data, err := ws.ReadMessage()
	if err == nil {
		reply, decodeErr := protocol.NewJSONReplyDecoder(data).Decode()
		require.NoError(t, decodeErr)
		require.EqualValues(t, centrifuge.DisconnectSlow.Code, reply.GetPush().GetDisconnect().GetCode())
		return
	}
	var closeErr *websocket.CloseError
	require.ErrorAs(t, err, &closeErr)
	require.EqualValues(t, centrifuge.DisconnectSlow.Code, closeErr.Code)
}

func TestAppChannelBatchingValidation(t *testing.T) {
	for _, tt := range []struct {
		options string
		wantErr string
	}{
		{`"batch_max_size":-1`, "batch_max_size can not be negative"},
		{`"batch_max_delay":"-1s"`, "batch_max_delay can not be negative"},
		{`"batch_flush_latest":true,"allowed_delta_types":["fossil"]`, "batch_flush_latest can not be used with allowed_delta_types"},
	} {
		for _, route := range []string{
			`"without_namespace":{%s}`,
			`"namespaces":[{"name":"test",%s}]`,
		} {
			_, err := newTestApp(t, fmt.Sprintf(`{"channel":{%s}}`, fmt.Sprintf(route, tt.options)))
			require.ErrorContains(t, err, tt.wantErr)
		}
	}
}

func TestAppChannelBatchingReload(t *testing.T) {
	const cfg = `{
		"client":{"token":{"hmac_secret_key":"test-key"}},
		"channel":{"without_namespace":{"batch_max_size":%d},"namespaces":[{"name":"unbatched","allow_subscribe_for_client":%t}]}
	}`
	a, err := newTestApp(t, fmt.Sprintf(cfg, 2, false))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(a.configFile, fmt.Appendf(nil, cfg, 2, true), 0o600))
	require.NoError(t, a.reloadFromFile())
	require.NoError(t, os.WriteFile(a.configFile, fmt.Appendf(nil, cfg, 3, true), 0o600))
	require.ErrorContains(t, a.reloadFromFile(), "channel batching configuration changed and requires a restart")
	require.EqualValues(t, 2, a.centrifugeNodeConfig().GetChannelBatchConfig("state").MaxSize)
}

func channelBatchReplies(t *testing.T, ws *websocket.Conn) func() *protocol.Reply {
	t.Helper()
	var decoder *protocol.JSONReplyDecoder
	return func() *protocol.Reply {
		t.Helper()
		if decoder != nil {
			reply, err := decoder.Decode()
			if err == nil {
				return reply
			}
			require.ErrorIs(t, err, io.EOF)
		}
		require.NoError(t, ws.SetReadDeadline(time.Now().Add(5*time.Second)))
		_, data, err := ws.ReadMessage()
		require.NoError(t, err)
		decoder = protocol.NewJSONReplyDecoder(data)
		reply, err := decoder.Decode()
		require.NoError(t, err)
		return reply
	}
}
