//go:build integration

// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/centrifugal/centrifuge"
	"github.com/centrifugal/protocol"
	"github.com/cristalhq/jwt/v5"
	"github.com/stretchr/testify/require"

	"github.com/xantos008/centrifunahuy-na-go/internal/jwtverify"
	"github.com/xantos008/centrifunahuy-na-go/internal/websocket"
)

const (
	mapCacheChannel = "map:room"
	mapCachePrefix  = "map-cache-test"
)

func mapCacheConfig(broker string) string {
	return fmt.Sprintf(`{
		"client":{"token":{"hmac_secret_key":"secret"}},
		"http_api":{"key":"api-key"},
		"http_server":{"address":"127.0.0.1"},
		"usage_stats":{"disabled":true},
		"log":{"level":"error"},
		"map_broker":{%s},
		"channel":{"namespaces":[{"name":"map","subscription_type":"map","map":{
			"mode":"persistent","stream_size":64,"min_page_size":1},"allow_subscribe_for_client":true}]}
	}`, broker)
}

func startMapCacheApp(t testing.TB, cfg string) *App {
	t.Helper()
	a, err := newTestApp(t, cfg)
	require.NoError(t, err)
	require.NoError(t, a.Start())
	return a
}

func mapCacheWrite(t *testing.T, client *http.Client, addr, key, team string, offset uint64) string {
	t.Helper()
	method := "map_remove"
	body := fmt.Sprintf(`{"channel":%q,"key":%q}`, mapCacheChannel, key)
	if team != "" {
		method = "map_publish"
		body = fmt.Sprintf(`{"channel":%q,"key":%q,"data":{"n":%d},"tags":{"team":%q}}`, mapCacheChannel, key, offset, team)
	}
	reply := namedEngineAPI(t, client, addr, method, body)
	require.Nil(t, reply.Error)
	require.Equal(t, offset, reply.Result.Offset)
	require.NotEmpty(t, reply.Result.Epoch)
	return reply.Result.Epoch
}

func mapCacheFilteredSubscribe(t *testing.T, ws *websocket.Conn, id uint32, options string) *protocol.SubscribeResult {
	t.Helper()
	signer, err := jwt.NewSignerHS(jwt.HS256, []byte("secret"))
	require.NoError(t, err)
	token, err := jwt.NewBuilder(signer).Build(jwtverify.SubscribeTokenClaims{
		RegisteredClaims: jwt.RegisteredClaims{Subject: "user"},
		Channel:          mapCacheChannel,
		SubscribeOptions: jwtverify.SubscribeOptions{
			ServerTagsFilter: json.RawMessage(`{"key":"team","cmp":"eq","val":"engineering"}`),
		},
	})
	require.NoError(t, err)
	return namedEngineSubscribe(t, ws, id, mapCacheChannel, fmt.Sprintf(`,"type":1,"token":%q%s`, token.String(), options))
}

func mapCacheCheckPublication(t *testing.T, pub *protocol.Publication, offset uint64, removed bool) {
	t.Helper()
	require.NotNil(t, pub)
	require.Equal(t, "visible", pub.GetKey())
	require.Equal(t, offset, pub.GetOffset())
	require.Equal(t, removed, pub.GetRemoved())
	if !removed {
		require.JSONEq(t, fmt.Sprintf(`{"n":%d}`, offset), string(pub.GetData()))
	}
}

func TestRedisTopologyMapCache(t *testing.T) {
	redisTopologyEnabled(t)
	redis := redisTopologyPorts(t, 1)[0]
	redis.start(t, false)
	cfg := mapCacheConfig(fmt.Sprintf(`"type":"redis","redis":{"address":%q,"prefix":%q},
		"cache":{"enabled":true,"sync_interval":"1s","sync_batch_size":1}`, redis.addr(), mapCachePrefix))
	first, second := startMapCacheApp(t, cfg), startMapCacheApp(t, cfg)
	client := testHTTPClient(t)
	firstAddr := httpAddr(t, first)
	secondAddr := httpAddr(t, second)
	mapCacheWrite(t, client, firstAddr, "hidden", "sales", 1)
	epoch := mapCacheWrite(t, client, secondAddr, "visible", "engineering", 2)

	firstWS := namedEngineConnect(t, firstAddr)
	secondWS := namedEngineConnect(t, secondAddr)
	for _, ws := range []*websocket.Conn{firstWS, secondWS} {
		state := mapCacheFilteredSubscribe(t, ws, 2, `,"phase":2`)
		require.Equal(t, centrifuge.MapPhaseLive, state.GetPhase())
		require.Equal(t, epoch, state.GetEpoch())
		require.EqualValues(t, 2, state.GetOffset())
		require.Len(t, state.State, 1)
		mapCacheCheckPublication(t, state.State[0], 2, false)
	}

	mapCacheWrite(t, client, firstAddr, "hidden", "", 3)
	mapCacheWrite(t, client, secondAddr, "visible", "", 4)
	for _, ws := range []*websocket.Conn{firstWS, secondWS} {
		push := namedEngineRead(t, ws).GetPush()
		require.Equal(t, mapCacheChannel, push.GetChannel())
		mapCacheCheckPublication(t, push.GetPub(), 4, true)
		require.NoError(t, ws.Close())
	}

	mapCacheWrite(t, client, secondAddr, "hidden", "sales", 5)
	mapCacheWrite(t, client, firstAddr, "visible", "engineering", 6)
	firstWS = namedEngineConnect(t, firstAddr)
	secondWS = namedEngineConnect(t, secondAddr)
	for _, ws := range []*websocket.Conn{firstWS, secondWS} {
		page := mapCacheFilteredSubscribe(t, ws, 2, fmt.Sprintf(
			`,"phase":1,"recover":true,"offset":2,"epoch":%q,"limit":2`, epoch))
		require.Equal(t, centrifuge.MapPhaseStream, page.GetPhase())
		require.EqualValues(t, 4, page.GetOffset())
		require.Len(t, page.Publications, 1)
		mapCacheCheckPublication(t, page.Publications[0], 4, true)
	}

	mapCacheWrite(t, client, firstAddr, "visible", "", 7)
	mapCacheWrite(t, client, secondAddr, "visible", "engineering", 8)
	for _, ws := range []*websocket.Conn{firstWS, secondWS} {
		recovered := mapCacheFilteredSubscribe(t, ws, 3, fmt.Sprintf(
			`,"phase":1,"recover":true,"offset":4,"epoch":%q`, epoch))
		require.Equal(t, centrifuge.MapPhaseLive, recovered.GetPhase())
		require.True(t, recovered.GetRecovered())
		require.EqualValues(t, 8, recovered.GetOffset())
		require.Len(t, recovered.Publications, 3)
		mapCacheCheckPublication(t, recovered.Publications[0], 6, false)
		mapCacheCheckPublication(t, recovered.Publications[1], 7, true)
		mapCacheCheckPublication(t, recovered.Publications[2], 8, false)
		require.NoError(t, ws.Close())
	}

	// Bypass PUB/SUB for two mutations while the cached channel is retained.
	// Poll only state reads so stream catch-up cannot repair the cache.
	reader := centrifuge.MapReadStateOptions{AllowCached: true, Limit: -1}
	before, err := second.node.MapStateRead(t.Context(), mapCacheChannel, reader)
	require.NoError(t, err)
	require.EqualValues(t, 8, before.Position.Offset)
	shard, err := centrifuge.NewRedisShard(second.node, centrifuge.RedisShardConfig{Address: redis.addr()})
	require.NoError(t, err)
	t.Cleanup(shard.Close)
	storage, err := centrifuge.NewRedisMapBroker(second.node, centrifuge.RedisMapBrokerConfig{
		Shards: []*centrifuge.RedisShard{shard}, Prefix: mapCachePrefix, SkipPubSub: true,
	})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, storage.Close(context.WithoutCancel(t.Context()))) })
	removed, err := storage.Remove(t.Context(), mapCacheChannel, "visible", centrifuge.MapRemoveOptions{})
	require.NoError(t, err)
	require.EqualValues(t, 9, removed.Position.Offset)
	published, err := storage.Publish(t.Context(), mapCacheChannel, "replacement", centrifuge.MapPublishOptions{Data: []byte(`{"n":10}`)})
	require.NoError(t, err)
	require.EqualValues(t, 10, published.Position.Offset)

	for _, app := range []*App{first, second} {
		require.Eventually(t, func() bool {
			state, err := app.node.MapStateRead(t.Context(), mapCacheChannel, reader)
			return err == nil && state.Position.Offset == 10
		}, 10*time.Second, 50*time.Millisecond)
		ws := namedEngineConnect(t, httpAddr(t, app))
		state := namedEngineSubscribe(t, ws, 2, mapCacheChannel, `,"type":1,"phase":2`)
		require.EqualValues(t, 10, state.GetOffset())
		require.Len(t, state.State, 2)
		require.ElementsMatch(t, []string{"hidden", "replacement"}, []string{state.State[0].GetKey(), state.State[1].GetKey()})
	}
}

func TestPostgresTopologyMapCacheReplicaLag(t *testing.T) {
	top := openPGTopology(t)
	pgConfig := func(replica string) string {
		return mapCacheConfig(fmt.Sprintf(`"type":"postgres","postgres":{
			"dsn":%q,"table_prefix":"top","num_shards":1,"outbox":{"poll_interval":"50ms"}%s},
			"cache":{"enabled":true,"sync_interval":"1s","sync_batch_size":1}`, top.primaryDSN, replica))
	}
	first := startMapCacheApp(t, pgConfig(""))
	top.waitForReplay(t)
	second := startMapCacheApp(t, pgConfig(fmt.Sprintf(`,"replica":{"enabled":true,"dsn":[%q]}`, top.standbyDSN)))
	writer, reader := httpAddr(t, first), httpAddr(t, second)
	client := testHTTPClient(t)
	epoch := mapCacheWrite(t, client, writer, "old", "engineering", 1)
	top.waitForReplay(t)

	top.standbyReplay(t, true)
	defer top.standbyReplay(t, false)
	mapCacheWrite(t, client, writer, "visible", "engineering", 2)
	var standbyOffset int
	require.NoError(t, top.standby.QueryRow(t.Context(),
		"SELECT max(key_offset) FROM top_map_state WHERE channel = $1", mapCacheChannel).Scan(&standbyOffset))
	require.Equal(t, 1, standbyOffset, "map state on paused standby")
	state := pgTopologyMapSnapshot(t, reader)
	require.EqualValues(t, 2, state.GetOffset(), "cold cache load with standby replay paused")
	require.Len(t, state.State, 2)

	mapCacheWrite(t, client, writer, "old", "", 3)
	mapCacheWrite(t, client, writer, "visible", "engineering", 4)
	require.Eventually(t, func() bool {
		got, err := second.node.MapStateRead(t.Context(), pgTopologyMap, centrifuge.MapReadStateOptions{
			AllowCached: true, Limit: -1,
		})
		return err == nil && got.Position.Offset == 4 && len(got.Publications) == 1 && got.Publications[0].Key == "visible"
	}, 10*time.Second, 50*time.Millisecond, "cache sync with standby replay paused")

	ws := namedEngineConnect(t, reader)
	recovered := mapCacheFilteredSubscribe(t, ws, 2, fmt.Sprintf(`,"phase":1,"recover":true,"offset":2,"epoch":%q`, epoch))
	require.True(t, recovered.GetRecovered())
	require.EqualValues(t, 4, recovered.GetOffset())
	require.Len(t, recovered.Publications, 2)
	require.Equal(t, "old", recovered.Publications[0].GetKey())
	require.True(t, recovered.Publications[0].GetRemoved())
	mapCacheCheckPublication(t, recovered.Publications[1], 4, false)
}
