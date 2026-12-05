// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package app

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/centrifugal/centrifuge"
	"github.com/centrifugal/fdelta"
	"github.com/centrifugal/protocol"
	"github.com/stretchr/testify/require"
	"github.com/xantos008/centrifunahuy-na-go/internal/apiproto"
	"github.com/xantos008/centrifunahuy-na-go/internal/websocket"
)

const bandwidthDeltaConfig = `{
	"http_server":{"address":"127.0.0.1"},
	"http_api":{"key":"api-key"},
	"client":{"token":{"hmac_secret_key":"test-key"}},
	"usage_stats":{"disabled":true},
	%s
	"channel":{"patterns":true,
		"without_namespace":{"allow_subscribe_for_client":true,"allowed_delta_types":["fossil"],"keep_latest_publication":true},
		"namespaces":[
			{"name":"auto","allow_subscribe_for_client":true,"allowed_delta_types":["fossil"],"keep_latest_publication":true,
				"delta_publish":true,"publication_data_format":%q},
			{"name":"plain","pattern":"/plain/:room","allow_subscribe_for_client":true,"allowed_delta_types":["fossil"]},
			{"name":"blocked","allow_subscribe_for_client":true,"keep_latest_publication":true}
		]}
}`

func TestAppAtMostOnceFossil(t *testing.T) {
	for _, format := range []string{"json", "protobuf"} {
		t.Run(format, func(t *testing.T) {
			dataFormat := "json"
			if format == "protobuf" {
				dataFormat = "binary"
			}
			a, err := newTestApp(t, fmt.Sprintf(bandwidthDeltaConfig, "", dataFormat))
			require.NoError(t, err)
			require.NoError(t, a.Start())
			checkAtMostOnceFossil(t, a, a, format)
		})
	}
}

func checkAtMostOnceFossil(t *testing.T, listener, publisher *App, format string) {
	t.Helper()
	const room = "room"
	const auto = "auto:room"
	const plain = "/plain/room"
	const blocked = "blocked:room"
	negotiated := connectBandwidthDelta(t, listener, format)
	legacy := connectBandwidthDelta(t, listener, format)
	requireBandwidthDeltaSubscription(t, negotiated, room, "fossil", true)
	requireBandwidthDeltaSubscription(t, legacy, room, "", false)

	client := testHTTPClient(t)
	publish := func(channel string, data []byte, delta bool) {
		t.Helper()
		publishBandwidthDelta(t, client, publisher, channel, data, delta)
	}
	payload := func(fill, suffix string) []byte {
		return fmt.Appendf(nil, `{"state":%q,"version":%q}`, strings.Repeat(fill, 128), suffix)
	}
	base, change, next := payload("метео", "1"), payload("метео", "2"), payload("метео", "3")
	publish(room, base, true)
	requireBandwidthDeltaPublication(t, negotiated, room, "", nil, base, true, false)
	requireBandwidthDeltaPublication(t, legacy, room, "", nil, base, false, false)
	publish(room, change, true)
	requireBandwidthDeltaPublication(t, negotiated, room, "", base, change, true, true)
	requireBandwidthDeltaPublication(t, legacy, room, "", nil, change, false, false)

	// A second channel and an opted-out pattern must never reuse the room's base.
	requireBandwidthDeltaSubscription(t, negotiated, "second", "fossil", true)
	separate := payload("other", "1")
	publish("second", separate, true)
	requireBandwidthDeltaPublication(t, negotiated, "second", "", nil, separate, true, false)
	publish(room, next, true)
	requireBandwidthDeltaPublication(t, negotiated, room, "", change, next, true, true)
	requireBandwidthDeltaPublication(t, legacy, room, "", nil, next, false, false)
	requireBandwidthDeltaSubscription(t, negotiated, plain, "fossil", true)
	publish(plain, base, true)
	requireBandwidthDeltaPublication(t, negotiated, plain, "", nil, base, true, false)
	publish(plain, change, true)
	requireBandwidthDeltaPublication(t, negotiated, plain, "", nil, change, true, false)
	requireBandwidthDeltaSubscription(t, negotiated, blocked, "fossil", false)
	publish(blocked, change, true)
	requireBandwidthDeltaPublication(t, negotiated, blocked, "", nil, change, false, false)

	// An unmarked update is sent in full and then serves as the next base.
	unmarked := payload("sailing", "1")
	publish(room, unmarked, false)
	requireBandwidthDeltaPublication(t, negotiated, room, "", nil, unmarked, true, false)
	requireBandwidthDeltaPublication(t, legacy, room, "", nil, unmarked, false, false)
	unmarkedChange := payload("sailing", "2")
	publish(room, unmarkedChange, true)
	requireBandwidthDeltaPublication(t, negotiated, room, "", unmarked, unmarkedChange, true, true)
	requireBandwidthDeltaPublication(t, legacy, room, "", nil, unmarkedChange, false, false)

	// A keyed publication can refresh the base of an ordinary stream subscriber.
	keyed := payload("sailing", "3")
	_, err := publisher.node.Publish(room, keyed, centrifuge.WithKey("state"), centrifuge.WithDelta(true))
	require.NoError(t, err)
	requireBandwidthDeltaPublication(t, negotiated, room, "state", unmarkedChange, keyed, true, true)
	requireBandwidthDeltaPublication(t, legacy, room, "state", nil, keyed, false, false)
	afterKey := payload("sailing", "4")
	publish(room, afterKey, true)
	requireBandwidthDeltaPublication(t, negotiated, room, "", keyed, afterKey, true, true)
	requireBandwidthDeltaPublication(t, legacy, room, "", nil, afterKey, false, false)

	// Full-payload fallback when a patch isn't smaller. The client's base is
	// replaced even though the subscription stays in delta mode.
	tiny := []byte("1")
	publish(room, tiny, true)
	requireBandwidthDeltaPublication(t, negotiated, room, "", nil, tiny, true, false)
	requireBandwidthDeltaPublication(t, legacy, room, "", nil, tiny, false, false)
	publish(room, next, true)
	requireBandwidthDeltaPublication(t, negotiated, room, "", nil, next, true, false)
	requireBandwidthDeltaPublication(t, legacy, room, "", nil, next, false, false)

	// The second subscriber keeps the node's channel medium alive while the
	// delta client is away. After reconnect it still needs a fresh full base.
	require.NoError(t, negotiated.ws.Close())
	away := payload("метео", "4")
	publish(room, away, true)
	requireBandwidthDeltaPublication(t, legacy, room, "", nil, away, false, false)
	reconnected := connectBandwidthDelta(t, listener, format)
	requireBandwidthDeltaSubscription(t, reconnected, room, "fossil", true)
	resumed := payload("метео", "5")
	publish(room, resumed, true)
	requireBandwidthDeltaPublication(t, reconnected, room, "", nil, resumed, true, false)
	publish(room, next, true)
	requireBandwidthDeltaPublication(t, reconnected, room, "", resumed, next, true, true)

	// The namespace can mark publications for deltas without a publish flag.
	// Use a binary payload with invalid UTF-8 for Protobuf.
	requireBandwidthDeltaSubscription(t, reconnected, auto, "fossil", true)
	if format == "protobuf" {
		base = append(bytes.Repeat([]byte{0xff, 0x00, 0x81}, 256), 1)
		change = append(bytes.Repeat([]byte{0xff, 0x00, 0x81}, 256), 2)
	}
	publish(auto, base, false)
	requireBandwidthDeltaPublication(t, reconnected, auto, "", nil, base, true, false)
	publish(auto, change, false)
	requireBandwidthDeltaPublication(t, reconnected, auto, "", base, change, true, true)
}

func TestAppAtMostOnceFossilReload(t *testing.T) {
	const cfg = `{"client":{"token":{"hmac_secret_key":"test-key"}},"channel":{"patterns":true,
		"namespaces":[{"name":"feed","pattern":"/feed/:id","keep_latest_publication":%t}%s]}}`
	for _, enabled := range []bool{false, true} {
		t.Run(fmt.Sprint(enabled), func(t *testing.T) {
			a, err := newTestApp(t, fmt.Sprintf(cfg, enabled, ""))
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(a.configFile, fmt.Appendf(nil, cfg, !enabled, ""), 0o600))
			require.ErrorContains(t, a.reloadFromFile(), "keep_latest_publication routing changed and requires a restart")
			if enabled {
				require.NoError(t, os.WriteFile(a.configFile, fmt.Appendf(nil, cfg, enabled, `,{"name":"plain","pattern":"/feed/room"}`), 0o600))
				require.ErrorContains(t, a.reloadFromFile(), "keep_latest_publication routing changed and requires a restart")
				require.True(t, a.centrifugeNodeConfig().GetChannelMediumOptions("/feed/room").KeepLatestPublication)
			} else {
				require.Nil(t, a.centrifugeNodeConfig().GetChannelMediumOptions)
			}
		})
	}
}

type bandwidthDeltaClient struct {
	lastMessageBytes int
	ws               *websocket.Conn
	encoder          protocol.CommandEncoder
	decoder          protocol.ReplyDecoder
	messageType      int
	json             bool
}

func connectBandwidthDelta(t *testing.T, a *App, format string) *bandwidthDeltaClient {
	t.Helper()
	var dialer websocket.Dialer
	ws, _, _, err := dialer.DialContext(t.Context(), "ws://"+httpAddr(t, a)+"/connection/websocket?format="+format, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = ws.Close() })
	c := &bandwidthDeltaClient{ws: ws, json: format == "json"}
	if c.json {
		c.encoder, c.decoder, c.messageType = protocol.NewJSONCommandEncoder(), protocol.NewJSONReplyDecoder(nil), websocket.TextMessage
	} else {
		c.encoder, c.decoder, c.messageType = protocol.NewProtobufCommandEncoder(), protocol.NewProtobufReplyDecoder(nil), websocket.BinaryMessage
	}
	token := hmacToken(t, "test-key", "")
	require.NotNil(t, c.command(t, &protocol.Command{Id: 1, Connect: &protocol.ConnectRequest{Token: token}}).GetConnect())
	return c
}

func (c *bandwidthDeltaClient) command(t *testing.T, cmd *protocol.Command) *protocol.Reply {
	t.Helper()
	data, err := c.encoder.Encode(cmd)
	require.NoError(t, err)
	require.NoError(t, c.ws.SetWriteDeadline(time.Now().Add(5*time.Second)))
	require.NoError(t, c.ws.WriteMessage(c.messageType, data))
	reply := c.next(t)
	require.Equal(t, cmd.GetId(), reply.GetId())
	require.Nil(t, reply.GetError())
	return reply
}

func (c *bandwidthDeltaClient) next(t *testing.T) *protocol.Reply {
	t.Helper()
	require.NoError(t, c.ws.SetReadDeadline(time.Now().Add(5*time.Second)))
	for {
		reply, err := c.decoder.Decode()
		if err == nil {
			return reply
		}
		require.ErrorIs(t, err, io.EOF)
		messageType, data, err := c.ws.ReadMessage()
		require.NoError(t, err)
		require.Equal(t, c.messageType, messageType)
		c.lastMessageBytes = len(data)
		require.NoError(t, c.decoder.Reset(data))
	}
}

func requireBandwidthDeltaSubscription(t *testing.T, c *bandwidthDeltaClient, channel, requested string, negotiated bool) {
	t.Helper()
	res := c.command(t, &protocol.Command{Id: 2, Subscribe: &protocol.SubscribeRequest{Channel: channel, Delta: requested}}).GetSubscribe()
	require.NotNil(t, res)
	require.Equal(t, negotiated, res.GetDelta())
	require.False(t, res.GetPositioned())
	require.False(t, res.GetRecoverable())
	require.Empty(t, res.GetPublications())
	require.Zero(t, res.GetOffset())
	require.Empty(t, res.GetEpoch())
}

func requireBandwidthDeltaPublication(t *testing.T, c *bandwidthDeltaClient, channel, key string, base, want []byte, negotiated, delta bool) {
	t.Helper()
	push := c.next(t).GetPush()
	require.Equal(t, channel, push.GetChannel())
	pub := push.GetPub()
	require.NotNil(t, pub)
	require.Equal(t, key, pub.GetKey())
	require.Zero(t, pub.GetOffset())
	require.Equal(t, delta, pub.GetDelta())
	data := []byte(pub.GetData())
	if c.json && negotiated {
		var text string
		require.NoError(t, json.Unmarshal(data, &text))
		data = []byte(text)
	}
	if delta {
		require.Less(t, len(data), len(want))
		var err error
		data, err = fdelta.Apply(base, data)
		require.NoError(t, err)
	}
	require.Equal(t, want, data)
}

func publishBandwidthDelta(t *testing.T, client *http.Client, a *App, channel string, payload []byte, delta bool) {
	t.Helper()
	data, err := json.Marshal(&apiproto.PublishRequest{Channel: channel, B64Data: base64.StdEncoding.EncodeToString(payload), Delta: delta})
	require.NoError(t, err)
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://"+httpAddr(t, a)+"/api/publish", bytes.NewReader(data))
	require.NoError(t, err)
	req.Header.Set("X-API-Key", "api-key")
	resp, err := client.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var reply apiproto.PublishResponse
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&reply))
	require.Nil(t, reply.GetError())
	require.NotNil(t, reply.GetResult())
}
