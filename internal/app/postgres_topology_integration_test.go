//go:build integration

// Copyright (c) 2026 The Cedrazeka Authors. See LICENSE.

package app

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/centrifugal/protocol"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/nats-io/nats.go"
	"github.com/redis/rueidis"
	"github.com/stretchr/testify/require"

	"github.com/xantos008/centrifunahuy-na-go/internal/pgtest"
	"github.com/xantos008/centrifunahuy-na-go/internal/websocket"
)

const (
	pgTopologyStream = "room"
	pgTopologyMap    = "map:room"
)

type pgTopology struct {
	primaryDSN string
	standbyDSN string
	primary    *pgxpool.Pool
	standby    *pgxpool.Pool
}

func openPGTopology(t *testing.T) pgTopology {
	t.Helper()
	standby := os.Getenv("CEDRAZEKA_TEST_PG_STANDBY")
	if standby == "" {
		t.Skip("run test/integration/run-postgres-topology.sh")
	}
	require.NotEmpty(t, os.Getenv("CENTRIFUGE_POSTGRES_URL"))
	primary := pgtest.SchemaDSN(t)
	u, err := url.Parse(primary)
	require.NoError(t, err)
	standby = pgTopologyDSNParam(t, standby, "search_path", u.Query().Get("search_path"))
	pool := func(dsn string) *pgxpool.Pool {
		p, err := pgxpool.New(t.Context(), dsn)
		require.NoError(t, err)
		t.Cleanup(p.Close)
		return p
	}
	top := pgTopology{primaryDSN: primary, standbyDSN: standby, primary: pool(primary), standby: pool(standby)}
	top.waitForReplay(t)
	return top
}

func (p pgTopology) waitForReplay(t *testing.T) {
	t.Helper()
	var lsn string
	require.NoError(t, p.primary.QueryRow(t.Context(), "SELECT pg_current_wal_insert_lsn()::text").Scan(&lsn))
	require.Eventually(t, func() bool {
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		var replayed bool
		err := p.standby.QueryRow(ctx, "SELECT pg_is_in_recovery() AND pg_last_wal_replay_lsn() >= $1::pg_lsn", lsn).Scan(&replayed)
		return err == nil && replayed
	}, 15*time.Second, 50*time.Millisecond, "standby must replay primary WAL through %s", lsn)
}

func (p pgTopology) standbyReplay(t *testing.T, pause bool) {
	t.Helper()
	if pause {
		_, err := p.standby.Exec(t.Context(), "SELECT pg_wal_replay_pause()")
		require.NoError(t, err)
		require.Eventually(t, func() bool {
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			var state string
			err := p.standby.QueryRow(ctx, "SELECT pg_get_wal_replay_pause_state()").Scan(&state)
			return err == nil && state == "paused"
		}, 10*time.Second, 50*time.Millisecond)
		return
	}
	_, err := p.standby.Exec(t.Context(), "SELECT pg_wal_replay_resume()")
	require.NoError(t, err)
	p.waitForReplay(t)
}

func (p pgTopology) compose(t *testing.T, args ...string) string {
	t.Helper()
	project, file := os.Getenv("CEDRAZEKA_TEST_PG_PROJECT"), os.Getenv("CEDRAZEKA_TEST_PG_COMPOSE")
	require.NotEmpty(t, project)
	require.NotEmpty(t, file)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "docker", append([]string{"compose", "-p", project, "-f", file}, args...)...)
	output, err := cmd.CombinedOutput()
	require.NoErrorf(t, err, "Docker Compose %v: %s", args, output)
	return strings.TrimSpace(string(output))
}

func pgTopologyHistory(t *testing.T, ws *websocket.Conn, id uint32) *protocol.HistoryResult {
	t.Helper()
	require.NoError(t, ws.WriteMessage(websocket.TextMessage, fmt.Appendf(nil, `{"id":%d,"history":{"channel":%q,"limit":8}}`, id, pgTopologyStream)))
	reply := namedEngineRead(t, ws)
	require.Equal(t, id, reply.Id)
	require.Nil(t, reply.Error)
	require.NotNil(t, reply.History)
	return reply.History
}

func pgTopologyAPI(t *testing.T, client *http.Client, addr, method, channel string) namedEngineReply {
	t.Helper()
	return namedEngineAPI(t, client, addr, method, fmt.Sprintf(`{"channel":%q,"limit":8}`, channel))
}

func pgTopologyMapSnapshot(t *testing.T, addr string) *protocol.SubscribeResult {
	t.Helper()
	ws := namedEngineConnect(t, addr)
	defer func() { _ = ws.Close() }()
	return namedEngineSubscribe(t, ws, 2, pgTopologyMap, `,"type":1,"phase":2`)
}

func pgTopologyPublish(t *testing.T, ws *websocket.Conn, client *http.Client, addr, channel, marker string) namedEngineReply {
	t.Helper()
	reply := redisTopologyPublish(t, client, addr, channel, marker)
	redisTopologyPush(t, ws, channel, marker)
	return reply
}

func TestPostgresTopologyReplica(t *testing.T) {
	top := openPGTopology(t)
	pub := httpAddr(t, startPGTopologyApp(t, top.primaryDSN, "", "replica-writer", ""))
	top.waitForReplay(t)
	sub := httpAddr(t, startPGTopologyApp(t, top.primaryDSN, top.standbyDSN, "replica-reader", ""))
	client := testHTTPClient(t)
	streamWS, mapWS := namedEngineConnect(t, sub), namedEngineConnect(t, sub)
	namedEngineSubscribe(t, streamWS, 2, pgTopologyStream, "")
	namedEngineSubscribe(t, mapWS, 2, pgTopologyMap, `,"type":1,"phase":2`)

	stream := pgTopologyPublish(t, streamWS, client, pub, pgTopologyStream, "initial")
	mapping := pgTopologyPublish(t, mapWS, client, pub, pgTopologyMap, "initial")
	require.EqualValues(t, 1, stream.Result.Offset)
	require.EqualValues(t, 1, mapping.Result.Offset)

	top.standbyReplay(t, true)
	replayPaused := true
	defer func() {
		if replayPaused {
			top.standbyReplay(t, false)
		}
	}()
	stream = redisTopologyPublish(t, client, sub, pgTopologyStream, "lagged")
	mapping = redisTopologyPublish(t, client, sub, pgTopologyMap, "lagged")
	require.EqualValues(t, 2, stream.Result.Offset)
	require.EqualValues(t, 2, mapping.Result.Offset)

	history := pgTopologyAPI(t, client, sub, "history", pgTopologyStream)
	require.Nil(t, history.Error)
	require.EqualValues(t, 1, history.Result.Offset)
	require.Len(t, history.Result.Publications, 1)
	require.JSONEq(t, `{"marker":"initial"}`, string(history.Result.Publications[0].Data))
	require.EqualValues(t, 1, pgTopologyHistory(t, streamWS, 3).Offset)
	state := pgTopologyMapSnapshot(t, sub)
	require.EqualValues(t, 1, state.Offset)
	require.Len(t, state.State, 1)
	require.JSONEq(t, `{"marker":"initial"}`, string(state.State[0].Data))
	reconnectingMap := namedEngineConnect(t, sub)
	recoveredMap := namedEngineSubscribe(t, reconnectingMap, 2, pgTopologyMap,
		fmt.Sprintf(`,"type":1,"phase":1,"recover":true,"offset":1,"epoch":%q`, mapping.Result.Epoch))
	require.True(t, recoveredMap.Recovered)
	require.EqualValues(t, 1, recoveredMap.Offset)
	require.Empty(t, recoveredMap.Publications)

	mapAPI := pgTopologyAPI(t, client, sub, "map_read_state", pgTopologyMap)
	require.Nil(t, mapAPI.Error)
	require.EqualValues(t, 2, mapAPI.Result.Offset)
	require.Len(t, mapAPI.Result.Entries, 1)
	require.JSONEq(t, `{"marker":"lagged"}`, string(mapAPI.Result.Entries[0].Data))

	top.standbyReplay(t, false)
	replayPaused = false
	redisTopologyPush(t, streamWS, pgTopologyStream, "lagged")
	redisTopologyPush(t, mapWS, pgTopologyMap, "lagged")
	require.EqualValues(t, 2, pgTopologyHistory(t, streamWS, 4).Offset)
	require.EqualValues(t, 2, pgTopologyMapSnapshot(t, sub).Offset)

	standbyURL, err := url.Parse(top.standbyDSN)
	require.NoError(t, err)
	require.Equal(t, standbyURL.Host, top.compose(t, "port", "standby", "5432"))
	startStandby := func() {
		top.compose(t, "exec", "-T", "-u", "postgres", "standby", "pg_ctl", "-w", "-l", "/tmp/restarted-standby.log", "start")
	}
	top.compose(t, "exec", "-T", "-u", "postgres", "standby", "pg_ctl", "-m", "fast", "-w", "stop")
	standbyStopped := true
	defer func() {
		if standbyStopped {
			startStandby()
		}
	}()
	history = pgTopologyAPI(t, client, sub, "history", pgTopologyStream)
	require.NotNil(t, history.Error, "API history must report replica loss")
	require.Nil(t, pgTopologyAPI(t, client, sub, "map_read_state", pgTopologyMap).Error)
	unavailable := namedEngineConnect(t, sub)
	require.NoError(t, unavailable.WriteMessage(websocket.TextMessage,
		fmt.Appendf(nil, `{"id":2,"subscribe":{"channel":%q,"type":1,"phase":2}}`, pgTopologyMap)))
	reply := namedEngineRead(t, unavailable)
	require.EqualValues(t, 2, reply.Id)
	require.NotNil(t, reply.Error, "subscriber state read must report replica loss")

	stream = redisTopologyPublish(t, client, sub, pgTopologyStream, "offline")
	mapping = redisTopologyPublish(t, client, sub, pgTopologyMap, "offline")
	require.EqualValues(t, 3, stream.Result.Offset)
	require.EqualValues(t, 3, mapping.Result.Offset)

	startStandby()
	standbyStopped = false
	require.Equal(t, standbyURL.Host, top.compose(t, "port", "standby", "5432"))
	top.waitForReplay(t)
	history = pgTopologyAPI(t, client, sub, "history", pgTopologyStream)
	require.Nil(t, history.Error)
	require.EqualValues(t, 3, history.Result.Offset)
	require.Len(t, history.Result.Publications, 3)
	require.JSONEq(t, `{"marker":"offline"}`, string(history.Result.Publications[2].Data))
	state = pgTopologyMapSnapshot(t, sub)
	require.EqualValues(t, 3, state.Offset)
	require.Len(t, state.State, 1)
	require.JSONEq(t, `{"marker":"offline"}`, string(state.State[0].Data))

	var stored string
	require.NoError(t, top.standby.QueryRow(t.Context(),
		"SELECT data FROM top_map_state WHERE channel=$1 AND key='marker'", pgTopologyMap).Scan(&stored))
	require.JSONEq(t, `{"marker":"offline"}`, stored)
}

func (p pgTopology) waitForOwners(t *testing.T, name string) {
	t.Helper()
	require.Eventually(t, func() bool {
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		var count int
		err := p.primary.QueryRow(ctx, `
			SELECT count(*) FROM pg_locks JOIN pg_stat_activity USING (pid)
			WHERE locktype='advisory' AND classid=0 AND objsubid=1 AND granted
			  AND objid IN ($1, $2) AND application_name=$3
		`, pgTopologyStreamLock, pgTopologyMapLock, name).Scan(&count)
		return err == nil && count == 2
	}, 15*time.Second, 50*time.Millisecond, "both fan-out lock owners must be %s", name)
}

func (p pgTopology) queueLockGuards(t *testing.T) func() {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	t.Cleanup(cancel)
	guardDSN := pgTopologyDSNParam(t, p.primaryDSN, "application_name", "gap-guard")
	type guard struct {
		conn *pgx.Conn
		lock int64
		done chan struct{}
		err  error
	}
	guards := make([]*guard, 0, 2)
	for _, id := range []int64{pgTopologyStreamLock, pgTopologyMapLock} {
		conn, err := pgx.Connect(ctx, guardDSN)
		require.NoError(t, err)
		g := &guard{conn: conn, lock: id, done: make(chan struct{})}
		guards = append(guards, g)
		go func() {
			_, g.err = g.conn.Exec(ctx, "SELECT pg_advisory_lock($1)", g.lock)
			close(g.done)
		}()
		t.Cleanup(func() {
			cancel()
			<-g.done
			_ = g.conn.Close(context.Background())
		})
	}
	require.Eventually(t, func() bool {
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		var count int
		err := p.primary.QueryRow(ctx, `
			SELECT count(*) FROM pg_locks JOIN pg_stat_activity USING (pid)
			WHERE locktype='advisory' AND classid=0 AND objsubid=1 AND NOT granted
			  AND objid IN ($1, $2) AND application_name='gap-guard'
		`, pgTopologyStreamLock, pgTopologyMapLock).Scan(&count)
		return err == nil && count == 2
	}, 5*time.Second, 25*time.Millisecond)
	return func() {
		for _, g := range guards {
			<-g.done
			require.NoError(t, g.err)
			var unlocked bool
			require.NoError(t, g.conn.QueryRow(ctx, "SELECT pg_advisory_unlock($1)", g.lock).Scan(&unlocked))
			require.True(t, unlocked)
		}
	}
}

// pgTopologyReplay captures one real publication on each external broker topic
// so the test can replay identical messages through the actual wire transport.
func pgTopologyReplay(t *testing.T, fanout string) (func(string) []byte, func(string, []byte)) {
	t.Helper()
	topic := func(channel string) string {
		broker := "stream"
		if channel == pgTopologyMap {
			broker = "map"
		}
		if fanout == "nats" {
			channel = base64.RawURLEncoding.EncodeToString([]byte(channel))
		}
		return "topology.postgres." + broker + ".client." + channel
	}
	streamTopic, mapTopic := topic(pgTopologyStream), topic(pgTopologyMap)
	switch fanout {
	case "nats":
		client, err := nats.Connect(os.Getenv("CEDRAZEKA_TEST_PG_NATS_URL"), nats.Timeout(3*time.Second), nats.NoReconnect())
		require.NoError(t, err)
		t.Cleanup(client.Close)
		subs := make(map[string]*nats.Subscription)
		for _, topic := range []string{streamTopic, mapTopic} {
			sub, err := client.SubscribeSync(topic)
			require.NoError(t, err)
			subs[topic] = sub
		}
		require.NoError(t, client.FlushTimeout(3*time.Second))
		return func(channel string) []byte {
				t.Helper()
				msg, err := subs[topic(channel)].NextMsg(5 * time.Second)
				require.NoError(t, err)
				return msg.Data
			}, func(channel string, payload []byte) {
				t.Helper()
				require.NoError(t, client.Publish(topic(channel), payload))
				require.NoError(t, client.FlushTimeout(3*time.Second))
			}
	case "redis":
		client, err := rueidis.NewClient(rueidis.ClientOption{InitAddress: []string{os.Getenv("CEDRAZEKA_TEST_PG_REDIS_ADDR")}})
		require.NoError(t, err)
		t.Cleanup(client.Close)
		dedicated, release := client.Dedicate()
		t.Cleanup(release)
		inbox := map[string]chan string{
			streamTopic: make(chan string, 16),
			mapTopic:    make(chan string, 16),
		}
		dedicated.SetPubSubHooks(rueidis.PubSubHooks{
			OnMessage: func(message rueidis.PubSubMessage) {
				if records := inbox[message.Channel]; records != nil {
					records <- message.Message
				}
			},
		})
		require.NoError(t, dedicated.Do(t.Context(), dedicated.B().Subscribe().Channel(streamTopic, mapTopic).Build()).Error())
		return func(channel string) []byte {
				t.Helper()
				select {
				case payload := <-inbox[topic(channel)]:
					return []byte(payload)
				case <-time.After(5 * time.Second):
					t.Fatalf("no publication on %s", topic(channel))
					return nil
				}
			}, func(channel string, payload []byte) {
				t.Helper()
				require.NoError(t, client.Do(t.Context(), client.B().Publish().Channel(topic(channel)).Message(string(payload)).Build()).Error())
			}
	default:
		t.Fatalf("unknown fan-out transport %q", fanout)
		return nil, nil
	}
}

func TestPostgresTopologyFanout(t *testing.T) {
	for _, transport := range []string{"redis", "nats"} {
		t.Run(transport, func(t *testing.T) {
			top := openPGTopology(t)
			var replicaDSN string
			if transport == "nats" {
				replicaDSN = top.standbyDSN
			}
			owner := startPGTopologyApp(t, top.primaryDSN, replicaDSN, "owner", transport)
			top.waitForReplay(t)
			top.waitForOwners(t, "owner")
			follower := startPGTopologyApp(t, top.primaryDSN, replicaDSN, "follower", transport)
			top.waitForOwners(t, "owner")
			pub, sub := httpAddr(t, owner), httpAddr(t, follower)
			capture, replay := pgTopologyReplay(t, transport)
			client := testHTTPClient(t)
			streamWS, mapWS := namedEngineConnect(t, sub), namedEngineConnect(t, sub)
			namedEngineSubscribe(t, streamWS, 2, pgTopologyStream, "")
			namedEngineSubscribe(t, mapWS, 2, pgTopologyMap, `,"type":1,"phase":2`)

			replayPaused := false
			defer func() {
				if replayPaused {
					top.standbyReplay(t, false)
				}
			}()
			if replicaDSN != "" {
				top.standbyReplay(t, true)
				replayPaused = true
			}
			stream := redisTopologyPublish(t, client, pub, pgTopologyStream, "initial")
			mapping := redisTopologyPublish(t, client, pub, pgTopologyMap, "initial")
			if replayPaused {
				history := pgTopologyAPI(t, client, sub, "history", pgTopologyStream)
				require.Nil(t, history.Error)
				require.Empty(t, history.Result.Publications)
				require.Never(t, func() bool {
					ctx, cancel := context.WithTimeout(t.Context(), time.Second)
					defer cancel()
					var advanced bool
					err := top.primary.QueryRow(ctx, `
						SELECT EXISTS (SELECT 1 FROM top_stream_fanout WHERE lock_id=$1 AND last_id>0)
						    OR EXISTS (SELECT 1 FROM top_map_fanout WHERE lock_id=$2 AND last_id>0)
					`, pgTopologyStreamLock, pgTopologyMapLock).Scan(&advanced)
					return err == nil && advanced
				}, 350*time.Millisecond, 25*time.Millisecond, "fan-out checkpoints must await standby replay")
				top.standbyReplay(t, false)
				replayPaused = false
			}
			redisTopologyPush(t, streamWS, pgTopologyStream, "initial")
			redisTopologyPush(t, mapWS, pgTopologyMap, "initial")
			replay(pgTopologyStream, capture(pgTopologyStream))
			replay(pgTopologyMap, capture(pgTopologyMap))
			require.EqualValues(t, 1, stream.Result.Offset)
			require.EqualValues(t, 1, mapping.Result.Offset)

			// A repeated transport message keeps its offset and must not
			// reach the client before the next distinct publication.
			pgTopologyPublish(t, streamWS, client, pub, pgTopologyStream, "barrier")
			pgTopologyPublish(t, mapWS, client, pub, pgTopologyMap, "barrier")

			release := top.queueLockGuards(t)
			_, err := owner.Shutdown(ExitStop, 0)
			require.NoError(t, err)
			top.waitForOwners(t, "gap-guard")

			// Commit application data and both broker publications during
			// the worker gap. Rollback must undo all three writes together.
			_, err = top.primary.Exec(t.Context(), "CREATE TABLE business (marker text PRIMARY KEY)")
			require.NoError(t, err)
			for _, marker := range []string{"rolled-back", "committed"} {
				tx, err := top.primary.Begin(t.Context())
				require.NoError(t, err)
				_, err = tx.Exec(t.Context(), "INSERT INTO business VALUES ($1)", marker)
				require.NoError(t, err)
				data := fmt.Sprintf(`{"marker":%q}`, marker)
				_, err = tx.Exec(t.Context(), `SELECT * FROM top_stream_publish($1, $2::jsonb, p_history_ttl => interval '10 minute', p_history_size => 32)`, pgTopologyStream, data)
				require.NoError(t, err)
				_, err = tx.Exec(t.Context(), `SELECT * FROM top_map_publish($1, 'marker', $2::jsonb)`, pgTopologyMap, data)
				require.NoError(t, err)
				if marker == "rolled-back" {
					require.NoError(t, tx.Rollback(t.Context()))
				} else {
					require.NoError(t, tx.Commit(t.Context()))
				}
			}

			release()
			top.waitForOwners(t, "follower")
			redisTopologyPush(t, streamWS, pgTopologyStream, "committed")
			redisTopologyPush(t, mapWS, pgTopologyMap, "committed")

			history := pgTopologyAPI(t, client, sub, "history", pgTopologyStream)
			require.Nil(t, history.Error)
			require.EqualValues(t, 3, history.Result.Offset)
			require.Equal(t, stream.Result.Epoch, history.Result.Epoch)
			require.Len(t, history.Result.Publications, 3)
			require.JSONEq(t, `{"marker":"committed"}`, string(history.Result.Publications[2].Data))
			reconnect := namedEngineConnect(t, sub)
			recovered := namedEngineSubscribe(t, reconnect, 2, pgTopologyStream, fmt.Sprintf(`,"recoverable":true,"recover":true,"offset":%d,"epoch":%q`, stream.Result.Offset, stream.Result.Epoch))
			require.True(t, recovered.Recovered)
			require.Len(t, recovered.Publications, 2)
			require.JSONEq(t, `{"marker":"committed"}`, string(recovered.Publications[1].Data))
			recoveredMap := namedEngineSubscribe(t, reconnect, 3, pgTopologyMap, fmt.Sprintf(`,"type":1,"phase":1,"recover":true,"offset":%d,"epoch":%q`, mapping.Result.Offset, mapping.Result.Epoch))
			require.True(t, recoveredMap.Recovered)
			require.Len(t, recoveredMap.Publications, 2)
			require.JSONEq(t, `{"marker":"committed"}`, string(recoveredMap.Publications[1].Data))

			top.waitForReplay(t)
			var committed, stored string
			require.NoError(t, top.standby.QueryRow(t.Context(), "SELECT marker FROM business").Scan(&committed))
			require.Equal(t, "committed", committed)
			require.NoError(t, top.standby.QueryRow(t.Context(), "SELECT data FROM top_map_state WHERE channel=$1 AND key='marker'", pgTopologyMap).Scan(&stored))
			require.JSONEq(t, `{"marker":"committed"}`, stored)

			removed := namedEngineAPI(t, client, sub, "map_remove", fmt.Sprintf(`{"channel":%q,"key":"marker"}`, pgTopologyMap))
			require.Nil(t, removed.Error)
			push := namedEngineRead(t, mapWS).GetPush()
			require.Equal(t, pgTopologyMap, push.GetChannel())
			require.Equal(t, "marker", push.GetPub().GetKey())
			require.True(t, push.GetPub().GetRemoved())
			require.EqualValues(t, 4, push.GetPub().GetOffset())

			if transport == "redis" {
				testPGRedisRelayRetry(t, top, client, sub, streamWS)
			}
		})
	}
}

func testPGRedisRelayRetry(t *testing.T, top pgTopology, client *http.Client, addr string, ws *websocket.Conn) {
	t.Helper()
	transport, err := rueidis.NewClient(rueidis.ClientOption{InitAddress: []string{os.Getenv("CEDRAZEKA_TEST_PG_REDIS_ADDR")}})
	require.NoError(t, err)
	defer transport.Close()

	permission := func(rule string) {
		t.Helper()
		require.NoError(t, transport.Do(t.Context(), transport.B().Arbitrary("ACL", "SETUSER", "default", rule).Build()).Error())
	}
	require.NoError(t, transport.Do(t.Context(), transport.B().Arbitrary("ACL", "LOG", "RESET").Build()).Error())
	permission("-publish")
	denied := true
	defer func() {
		if denied {
			permission("+publish")
		}
	}()
	res := redisTopologyPublish(t, client, addr, pgTopologyStream, "relay-retry")
	require.EqualValues(t, 4, res.Result.Offset)
	require.Eventually(t, func() bool {
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		records, err := transport.Do(ctx, transport.B().Arbitrary("ACL", "LOG").Build()).ToArray()
		if err != nil {
			return false
		}
		for _, record := range records {
			fields, err := record.AsMap()
			if err == nil {
				object := fields["object"]
				command, _ := object.ToString()
				if command == "publish" {
					return true
				}
			}
		}
		return false
	}, 5*time.Second, 50*time.Millisecond, "Redis must reject the outbox forward attempt")

	var storedID, checkpoint int64
	require.NoError(t, top.primary.QueryRow(t.Context(),
		"SELECT id FROM top_stream WHERE channel=$1 AND channel_offset=$2", pgTopologyStream, res.Result.Offset).Scan(&storedID))
	require.NoError(t, top.primary.QueryRow(t.Context(),
		"SELECT last_id FROM top_stream_fanout WHERE lock_id=$1", pgTopologyStreamLock).Scan(&checkpoint))
	require.Less(t, checkpoint, storedID)

	permission("+publish")
	denied = false
	require.Eventually(t, func() bool {
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		var current int64
		err := top.primary.QueryRow(ctx, "SELECT last_id FROM top_stream_fanout WHERE lock_id=$1", pgTopologyStreamLock).Scan(&current)
		return err == nil && current >= storedID
	}, 12*time.Second, 50*time.Millisecond, "outbox checkpoint must advance once the relay accepts the publication")
	redisTopologyPush(t, ws, pgTopologyStream, "relay-retry")
	pgTopologyPublish(t, ws, client, addr, pgTopologyStream, "relay-restored")
}
