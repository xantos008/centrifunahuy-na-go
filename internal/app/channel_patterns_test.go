// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/centrifugal/protocol"
	"github.com/stretchr/testify/require"
	"github.com/xantos008/centrifunahuy-na-go/internal/websocket"
)

func TestAppChannelPatterns(t *testing.T) {
	const key = "test-key"
	const cfg = `{
		"client": {"token": {"hmac_secret_key": "test-key"}},
		"http_api": {"key": "test-key"},
		"channel": {
			"patterns": true,
			"without_namespace": {"allow_subscribe_for_client": true},
			"namespaces": [
				{"name": "rooms", "pattern": "/a/:room/b", "allow_subscribe_for_client": true,
				 "history_size": 5, "history_ttl": "1m"},
				{"name": "closed", "pattern": "/a/c/b"},
				{"name": "events", "pattern": "/a/:room/e", "allow_subscribe_for_client": true,
				 "channel_regex": "^/a/[a-z]+/e$", "history_size": 5, "history_ttl": "1m"},
				{"name": "legacy", "allow_subscribe_for_client": true, "channel_regex": "^room$"}
			]
		},
		"usage_stats": {"disabled": true}
	}`
	a, err := newTestApp(t, cfg)
	require.NoError(t, err)
	require.NoError(t, a.Start())
	addr := httpAddr(t, a)

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var dialer websocket.Dialer
	ws, _, _, err := dialer.DialContext(ctx, "ws://"+addr+"/connection/websocket", nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = ws.Close() })
	read := func(t *testing.T) *protocol.Reply {
		t.Helper()
		require.NoError(t, ws.SetReadDeadline(time.Now().Add(5*time.Second)))
		_, data, err := ws.ReadMessage()
		require.NoError(t, err)
		var reply protocol.Reply
		require.NoError(t, json.Unmarshal(data, &reply))
		return &reply
	}
	request := func(t *testing.T, id uint32, command string) *protocol.Reply {
		t.Helper()
		require.NoError(t, ws.SetWriteDeadline(time.Now().Add(5*time.Second)))
		require.NoError(t, ws.WriteMessage(websocket.TextMessage, []byte(command)))
		reply := read(t)
		require.Equal(t, id, reply.Id)
		return reply
	}
	connect := request(t, 1, fmt.Sprintf(`{"id":1,"connect":{"token":%q}}`, hmacToken(t, key, "")))
	require.Nil(t, connect.Error)
	require.NotEmpty(t, connect.GetConnect().GetClient())

	for i, tc := range []struct {
		name    string
		channel string
		code    uint32
	}{
		{name: "variable route grants access", channel: "/a/other/b"},
		{name: "static route takes precedence", channel: "/a/c/b", code: 103},
		{name: "incomplete static route falls back to variable", channel: "/a/c/e"},
		{name: "pattern regex rejects the whole channel", channel: "/a/42/e", code: 107},
		{name: "unmatched slash channel is unknown", channel: "/missing", code: 102},
		{name: "standard namespace regex matches the suffix", channel: "legacy:room"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id := uint32(i + 2)
			reply := request(t, id, fmt.Sprintf(`{"id":%d,"subscribe":{"channel":%q}}`, id, tc.channel))
			if tc.code == 0 {
				require.Nil(t, reply.Error)
				require.NotNil(t, reply.Subscribe)
			} else {
				require.NotNil(t, reply.Error)
				require.Equal(t, tc.code, reply.Error.Code)
				require.Nil(t, reply.Subscribe)
			}
		})
	}

	type apiReply struct {
		Error  *protocol.Error
		Result *struct {
			Offset       uint64
			Publications []*protocol.Publication
		}
	}
	callAPI := func(method, body string) apiReply {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+addr+"/api/"+method, strings.NewReader(body))
		require.NoError(t, err)
		req.Header.Set("X-API-Key", key)
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		require.Equal(t, http.StatusOK, resp.StatusCode)
		var reply apiReply
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&reply))
		return reply
	}

	publish := callAPI("publish", `{"channel":"/a/c/e","data":{"event":"created"}}`)
	require.Nil(t, publish.Error)
	require.NotNil(t, publish.Result)
	require.EqualValues(t, 1, publish.Result.Offset)
	push := read(t).Push
	require.NotNil(t, push)
	require.Equal(t, "/a/c/e", push.Channel)
	require.NotNil(t, push.Pub)
	require.Equal(t, publish.Result.Offset, push.Pub.Offset)
	require.JSONEq(t, `{"event":"created"}`, string(push.Pub.Data))

	history := callAPI("history", `{"channel":"/a/c/e","limit":1}`)
	require.Nil(t, history.Error)
	require.NotNil(t, history.Result)
	require.Len(t, history.Result.Publications, 1)
	require.Equal(t, push.Pub.Offset, history.Result.Publications[0].Offset)
	require.JSONEq(t, string(push.Pub.Data), string(history.Result.Publications[0].Data))

	closed := callAPI("history", `{"channel":"/a/c/b","limit":1}`)
	require.Nil(t, closed.Result)
	require.NotNil(t, closed.Error)
	require.EqualValues(t, 108, closed.Error.Code)

	unmatched := callAPI("publish", `{"channel":"/missing","data":{}}`)
	require.Nil(t, unmatched.Result)
	require.NotNil(t, unmatched.Error)
	require.EqualValues(t, 102, unmatched.Error.Code)
}
