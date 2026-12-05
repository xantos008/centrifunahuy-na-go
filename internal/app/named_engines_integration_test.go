//go:build integration

// Copyright (c) 2026 The Cedrazeka Authors. See LICENSE.

package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/centrifugal/protocol"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/nats-io/nats.go"
	"github.com/redis/rueidis"
	"github.com/stretchr/testify/require"

	"github.com/xantos008/centrifunahuy-na-go/internal/pgtest"
	"github.com/xantos008/centrifunahuy-na-go/internal/websocket"
)

func TestNamedEnginesIntegration(t *testing.T) {
	redisAddr := os.Getenv("CEDRAZEKA_TEST_REDIS_ADDR")
	natsURL := os.Getenv("CEDRAZEKA_TEST_NATS_URL")
	if redisAddr == "" || natsURL == "" || os.Getenv("CENTRIFUGE_POSTGRES_URL") == "" {
		t.Skip("run test/integration/run-namespace-engines.sh to set up the backend fixtures")
	}
	pgDSN := pgtest.SchemaDSN(t)
	prefix := "named" + uuid.NewString()[:8]
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()

	redis, err := rueidis.NewClient(rueidis.ClientOption{InitAddress: []string{redisAddr}})
	require.NoError(t, err)
	t.Cleanup(redis.Close)
	nc, err := nats.Connect(natsURL, nats.Timeout(3*time.Second), nats.NoReconnect())
	require.NoError(t, err)
	t.Cleanup(nc.Close)
	pg, err := pgx.Connect(ctx, pgDSN)
	require.NoError(t, err)
	t.Cleanup(func() { _ = pg.Close(context.Background()) })

	cfg := fmt.Sprintf(`{
		"client":{"token":{"hmac_secret_key":"secret"}}, "http_api":{"key":"api-key"},
		"engine":{"type":"redis","redis":{"address":%q,"prefix":%q}},
		"map_broker":{"type":"redis","redis":{"address":%q,"prefix":%q}},
		"brokers":[
			{"name":"redis","enabled":true,"type":"redis","redis":{"address":%q,"prefix":%q}},
			{"name":"nats","enabled":true,"type":"nats","nats":{"url":%q,"prefix":%q}},
			{"name":"pg","enabled":true,"type":"postgres","postgres":{"dsn":%q,"table_prefix":"namedstream","num_shards":1}}
		],
		"presence_managers":[{"name":"redis","enabled":true,"type":"redis","redis":{"address":%q,"prefix":%q}}],
		"map_brokers":[
			{"name":"redis","enabled":true,"type":"redis","redis":{"address":%q,"prefix":%q}},
			{"name":"pg","enabled":true,"type":"postgres","postgres":{"dsn":%q,"table_prefix":"namedmap","num_shards":1}}
		],
		"channel":{
			"patterns":true,
			"without_namespace":{"allow_subscribe_for_client":true,"presence":true,"history_size":8,"history_ttl":"10m","allow_recovery":true},
			"namespaces":[
				{"name":"redis","broker_name":"redis","presence_manager_name":"redis","allow_subscribe_for_client":true,"presence":true,"history_size":8,"history_ttl":"10m","allow_recovery":true},
				{"name":"nats","broker_name":"nats","allow_subscribe_for_client":true},
				{"name":"pg","pattern":"/pg/:room","broker_name":"pg","allow_subscribe_for_client":true,"history_size":8,"history_ttl":"10m","allow_recovery":true},
				{"name":"fallback_map","subscription_type":"map","map":{"mode":"persistent"},"allow_subscribe_for_client":true},
				{"name":"redis_map","subscription_type":"map","map":{"mode":"persistent","broker_name":"redis"},"allow_subscribe_for_client":true},
				{"name":"pg_map","subscription_type":"map","map":{"mode":"persistent","broker_name":"pg"},"allow_subscribe_for_client":true}
			]
		}
	}`, redisAddr, prefix+"fallback", redisAddr, prefix+"fallbackmap", redisAddr, prefix+"stream",
		natsURL, prefix+"nats", pgDSN, redisAddr, prefix+"presence", redisAddr, prefix+"map", pgDSN)

	pub, err := newTestApp(t, cfg)
	require.NoError(t, err)
	require.NoError(t, pub.Start())
	sub, err := newTestApp(t, cfg)
	require.NoError(t, err)
	require.NoError(t, sub.Start())
	pubAddr, subAddr := httpAddr(t, pub), httpAddr(t, sub)
	httpClient := testHTTPClient(t)

	const data = `{"marker":"namespace-engine"}`

	for _, tc := range []struct {
		name     string
		channel  string
		redisKey string
		presence string
		history  bool
	}{
		{name: "default Redis", channel: "lobby", redisKey: prefix + "fallback.stream.lobby", presence: prefix + "fallback.presence.data.lobby", history: true},
		{name: "named Redis", channel: "redis:lobby", redisKey: prefix + "stream.stream.redis:lobby", presence: prefix + "presence.presence.data.redis:lobby", history: true},
		{name: "named NATS", channel: "nats:lobby"},
		{name: "named PostgreSQL pattern", channel: "/pg/lobby", history: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ws := namedEngineConnect(t, subAddr)
			defer func() { _ = ws.Close() }()
			namedEngineSubscribe(t, ws, 2, tc.channel, "")

			var natsSub *nats.Subscription
			if tc.name == "named NATS" {
				subject := prefix + "nats.client." + tc.channel
				natsSub, err = nc.SubscribeSync(subject)
				require.NoError(t, err)
				require.NoError(t, nc.FlushTimeout(3*time.Second))
				defer func() { require.NoError(t, natsSub.Unsubscribe()) }()
			}
			position := namedEngineAPI(t, httpClient, pubAddr, "publish", fmt.Sprintf(`{"channel":%q,"data":%s}`, tc.channel, data))
			require.Nil(t, position.Error)
			push := namedEngineRead(t, ws).GetPush()
			require.Equal(t, tc.channel, push.GetChannel())
			require.JSONEq(t, data, string(push.GetPub().GetData()))
			if natsSub != nil {
				msg, err := natsSub.NextMsg(3 * time.Second)
				require.NoError(t, err)
				require.Contains(t, string(msg.Data), "namespace-engine")
				require.Zero(t, position.Result.Offset)
				require.Empty(t, position.Result.Epoch)
			}
			history := namedEngineAPI(t, httpClient, subAddr, "history", fmt.Sprintf(`{"channel":%q,"limit":8}`, tc.channel))
			if !tc.history {
				require.EqualValues(t, 108, history.Error.GetCode())
				return
			}
			require.Nil(t, history.Error)
			require.EqualValues(t, 1, position.Result.Offset)
			require.Equal(t, position.Result.Epoch, history.Result.Epoch)
			require.Len(t, history.Result.Publications, 1)
			require.JSONEq(t, data, string(history.Result.Publications[0].Data))
			if tc.redisKey != "" {
				require.EqualValues(t, 1, namedEngineRedisCount(t, redis, tc.redisKey))
				require.Zero(t, namedEngineRedisCount(t, redis, prefix+"fallback.stream./pg/lobby"))
			}
			if tc.presence != "" {
				presence := namedEngineAPI(t, httpClient, pubAddr, "presence", fmt.Sprintf(`{"channel":%q}`, tc.channel))
				require.Nil(t, presence.Error)
				require.Len(t, presence.Result.Presence, 1)
				require.EqualValues(t, 1, namedEngineRedisCount(t, redis, tc.presence))
				stats := namedEngineAPI(t, httpClient, pubAddr, "presence_stats", fmt.Sprintf(`{"channel":%q}`, tc.channel))
				require.Nil(t, stats.Error)
				require.EqualValues(t, 1, stats.Result.NumClients)
			}
			// Recover the publication written after recording this position.
			const missed = `{"marker":"recovered"}`
			apiPublish(t, httpClient, pubAddr, tc.channel, missed)
			recovered := namedEngineConnect(t, subAddr)
			defer func() { _ = recovered.Close() }()
			reply := namedEngineSubscribe(t, recovered, 2, tc.channel, fmt.Sprintf(`,"recoverable":true,"recover":true,"offset":%d,"epoch":%q`, position.Result.Offset, position.Result.Epoch))
			require.True(t, reply.Recovered)
			require.Len(t, reply.Publications, 1)
			require.JSONEq(t, missed, string(reply.Publications[0].Data))
		})
	}

	require.Zero(t, namedEngineRedisCount(t, redis, prefix+"fallback.stream.redis:lobby"))
	require.Zero(t, namedEngineRedisCount(t, redis, prefix+"fallback.presence.data.redis:lobby"))
	require.Zero(t, namedEngineRedisCount(t, redis, prefix+"fallback.stream.nats:lobby"))
	var stored string
	require.NoError(t, pg.QueryRow(ctx, `SELECT data FROM namedstream_stream WHERE channel = '/pg/lobby' AND channel_offset = 1`).Scan(&stored))
	require.JSONEq(t, data, stored)

	for _, channel := range []string{"fallback_map:lobby", "redis_map:lobby", "pg_map:lobby"} {
		t.Run(channel, func(t *testing.T) {
			ws := namedEngineConnect(t, subAddr)
			defer func() { _ = ws.Close() }()
			namedEngineSubscribe(t, ws, 2, channel, `,"type":1,"phase":2`)
			payload := fmt.Sprintf(`{"channel":%q,"key":"marker","data":%s}`, channel, data)
			result := namedEngineAPI(t, httpClient, pubAddr, "map_publish", payload)
			require.Nil(t, result.Error)
			push := namedEngineRead(t, ws).GetPush()
			require.Equal(t, channel, push.GetChannel())
			require.Equal(t, "marker", push.GetPub().GetKey())
			require.JSONEq(t, data, string(push.GetPub().GetData()))
			for _, method := range []string{"map_read_state", "map_read_stream"} {
				state := namedEngineAPI(t, httpClient, subAddr, method, fmt.Sprintf(`{"channel":%q,"limit":8}`, channel))
				require.Nil(t, state.Error)
				require.Len(t, state.Result.Entries, 1)
				require.Equal(t, "marker", state.Result.Entries[0].Key)
				require.JSONEq(t, data, string(state.Result.Entries[0].Data))
			}
		})
	}
	require.EqualValues(t, 1, namedEngineRedisCount(t, redis, prefix+"fallbackmap:state:fallback_map:lobby"))
	require.EqualValues(t, 1, namedEngineRedisCount(t, redis, prefix+"map:state:redis_map:lobby"))
	require.Zero(t, namedEngineRedisCount(t, redis, prefix+"fallbackmap:state:redis_map:lobby"))
	require.Zero(t, namedEngineRedisCount(t, redis, prefix+"fallbackmap:state:pg_map:lobby"))
	require.NoError(t, pg.QueryRow(ctx, `SELECT data FROM namedmap_map_state WHERE channel = 'pg_map:lobby' AND key = 'marker'`).Scan(&stored))
	require.JSONEq(t, data, stored)

	t.Run("non-owning PostgreSQL outbox cannot deliver", func(t *testing.T) {
		ws := namedEngineConnect(t, subAddr)
		defer func() { _ = ws.Close() }()
		namedEngineSubscribe(t, ws, 2, "redis:lobby", "")
		namedEngineSubscribe(t, ws, 3, "/pg/barrier", "")
		foreignCfg := strings.Replace(cfg, `"name":"redis","broker_name":"redis"`, `"name":"redis","broker_name":"pg"`, 1)
		require.NotEqual(t, cfg, foreignCfg)
		foreignCfg = strings.Replace(foreignCfg, `"mode":"persistent","broker_name":"redis"`, `"mode":"persistent","broker_name":"pg"`, 1)
		foreign, err := newTestApp(t, foreignCfg)
		require.NoError(t, err)
		require.NoError(t, foreign.Start())
		apiPublish(t, httpClient, httpAddr(t, foreign), "redis:lobby", `{"foreign":true}`)
		apiPublish(t, httpClient, pubAddr, "/pg/barrier", data)
		// Both rows are committed in the same shard. A broker forwarding all
		// outbox rows would emit the foreign row before the barrier on this client.
		push := namedEngineRead(t, ws).GetPush()
		require.Equal(t, "/pg/barrier", push.GetChannel())
		require.JSONEq(t, data, string(push.GetPub().GetData()))

		const foreignMap = "redis_map:foreign"
		const mapBarrier = "pg_map:barrier"
		namedEngineSubscribe(t, ws, 4, foreignMap, `,"type":1,"phase":2`)
		namedEngineSubscribe(t, ws, 5, mapBarrier, `,"type":1,"phase":2`)
		writeMap := func(addr, channel string) {
			t.Helper()
			result := namedEngineAPI(t, httpClient, addr, "map_publish", fmt.Sprintf(`{"channel":%q,"key":"marker","data":%s}`, channel, data))
			require.Nil(t, result.Error)
		}
		writeMap(httpAddr(t, foreign), foreignMap)
		writeMap(pubAddr, mapBarrier)
		push = namedEngineRead(t, ws).GetPush()
		require.Equal(t, mapBarrier, push.GetChannel())
		require.JSONEq(t, data, string(push.GetPub().GetData()))
		require.NoError(t, pg.QueryRow(ctx, `SELECT data FROM namedmap_map_state WHERE channel = $1 AND key = 'marker'`, foreignMap).Scan(&stored))
		require.JSONEq(t, data, stored)
	})
}

type namedEngineReply struct {
	Error  *protocol.Error
	Result struct {
		Offset       uint64
		Epoch        string
		Publications []*protocol.Publication
		Presence     map[string]json.RawMessage
		NumClients   int `json:"num_clients"`
		Entries      []struct {
			Key  string
			Data json.RawMessage
		}
	}
}

func namedEngineAPI(t *testing.T, client *http.Client, addr, method, body string) namedEngineReply {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+addr+"/api/"+method, strings.NewReader(body))
	require.NoError(t, err)
	req.Header.Set("X-API-Key", "api-key")
	res, err := client.Do(req)
	require.NoError(t, err)
	defer func() { _ = res.Body.Close() }()
	require.Equal(t, http.StatusOK, res.StatusCode)
	var reply namedEngineReply
	require.NoError(t, json.NewDecoder(res.Body).Decode(&reply))
	return reply
}

func namedEngineRedisCount(t *testing.T, client rueidis.Client, key string) int64 {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	count, err := client.Do(ctx, client.B().Exists().Key(key).Build()).AsInt64()
	require.NoError(t, err)
	return count
}

func namedEngineConnect(t *testing.T, addr string) *websocket.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var dialer websocket.Dialer
	ws, _, _, err := dialer.DialContext(ctx, "ws://"+addr+"/connection/websocket", nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = ws.Close() })
	require.NoError(t, ws.WriteMessage(websocket.TextMessage, fmt.Appendf(nil, `{"id":1,"connect":{"token":%q}}`, hmacToken(t, "secret", ""))))
	reply := namedEngineRead(t, ws)
	require.Nil(t, reply.Error)
	require.NotEmpty(t, reply.GetConnect().GetClient())
	return ws
}

func namedEngineSubscribe(t *testing.T, ws *websocket.Conn, id uint32, channel, options string) *protocol.SubscribeResult {
	t.Helper()
	require.NoError(t, ws.SetWriteDeadline(time.Now().Add(5*time.Second)))
	require.NoError(t, ws.WriteMessage(websocket.TextMessage, fmt.Appendf(nil, `{"id":%d,"subscribe":{"channel":%q%s}}`, id, channel, options)))
	reply := namedEngineRead(t, ws)
	require.Equal(t, id, reply.Id)
	require.Nil(t, reply.Error)
	require.NotNil(t, reply.Subscribe)
	return reply.Subscribe
}

func namedEngineRead(t *testing.T, ws *websocket.Conn) *protocol.Reply {
	t.Helper()
	require.NoError(t, ws.SetReadDeadline(time.Now().Add(5*time.Second)))
	_, data, err := ws.ReadMessage()
	require.NoError(t, err)
	var reply protocol.Reply
	require.NoError(t, json.Unmarshal(data, &reply))
	return &reply
}
