//go:build integration

// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package app

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/centrifugal/protocol"
	"github.com/nats-io/nats.go"
	"github.com/redis/rueidis"
	"github.com/stretchr/testify/require"

	"github.com/xantos008/centrifunahuy-na-go/internal/proxyproto"
)

const (
	notificationPollRoom   = "poll:room"
	notificationPollAux    = "poll:aux"
	notificationPollSecret = "test-shared-poll-secret"
)

func TestSharedPollNotificationsTwoNodes(t *testing.T) {
	for _, backend := range []string{"redis", "nats"} {
		t.Run(backend, func(t *testing.T) {
			// Give each invocation its own topic on the local backend.
			prefix := fmt.Sprintf("cedrazeka-%d.", time.Now().UnixNano())
			topic := prefix + "poll_hints"
			settings, publish := sharedPollNotificationPublisher(t, backend, prefix, topic)
			var version atomic.Uint64
			version.Store(1)

			type connection struct {
				ws       *bandwidthDeltaClient
				requests <-chan *proxyproto.SharedPollRefreshRequest
			}
			var nodes [2]connection
			for i := range nodes {
				proxy, requests := sharedPollNotificationProxy(t, &version)
				cfg := fmt.Sprintf(`{
					"client":{"token":{"hmac_secret_key":"test-key"}},
					"http_server":{"address":"127.0.0.1"},
					"usage_stats":{"disabled":true},
					"log":{"level":"error"},
					"shared_poll":{"hmac_secret_key":%q,"notification":{
						"enabled":true,"type":%q,"channel":"poll_hints",%s,
						"batch_max_size":2,"batch_max_delay":"250ms"
					}},
					"channel":{
						"proxy":{"shared_poll_refresh":{"endpoint":%q,"timeout":"2s"}},
						"namespaces":[{
							"name":"poll","subscription_type":"shared_poll","allow_subscribe_for_client":true,
							"shared_poll":{"refresh_interval":"3s","refresh_batch_size":20,"mode":"versioned"}
						}]
					}
				}`, notificationPollSecret, backend, settings, proxy.URL)
				app, err := newTestApp(t, cfg)
				require.NoError(t, err)
				require.NoError(t, app.Start())
				ws := connectBandwidthDelta(t, app, "json")
				nodes[i] = connection{ws: ws, requests: requests}
				for i, channel := range []string{notificationPollRoom, notificationPollAux} {
					reply := ws.command(t, &protocol.Command{
						Id: uint32(i + 2), Subscribe: &protocol.SubscribeRequest{Channel: channel, Type: 4},
					})
					require.EqualValues(t, 4, reply.GetSubscribe().GetType())
				}
				trackSharedPollNotificationKeys(t, ws, 4, notificationPollRoom, "a", "b", "c")
				trackSharedPollNotificationKeys(t, ws, 5, notificationPollAux, "c")
			}

			// Observe a regular poll with all keys first. The next requests
			// must be scoped by the notifications sent between regular polls.
			for _, node := range nodes {
				requireNotificationPollRequests(t, node.requests, 5*time.Second, map[string][]string{
					notificationPollRoom: {"a", "b", "c"},
					notificationPollAux:  {"c"},
				})
			}

			updatedAt := time.Now()
			version.Store(2)
			publish(`{"items":[{"channel":"poll:room","key":"a"},{"channel":"poll:room","key":"a"},{"channel":"poll:unknown","key":"c"}]}`)
			publish(`{"items":[{"channel":"poll:aux","key":"c"},{"channel":"poll:room","key":"b"}]}`)
			for _, node := range nodes {
				requireNotificationPollRequests(t, node.requests, 2*time.Second, map[string][]string{
					notificationPollRoom: {"a", "b"},
					notificationPollAux:  {"c"},
				})
				requireNotificationPollPushes(t, node.ws, 2, map[string][]string{
					notificationPollRoom: {"a", "b"},
					notificationPollAux:  {"c"},
				})
			}
			t.Logf("both clients received the hinted updates after %v; each node requested 2 room keys and 1 auxiliary key", time.Since(updatedAt))

			// The room's c notification was lost. Timer polling delivers the
			// update, even after a delayed duplicate for an already-known key.
			publish(`{"items":[{"channel":"poll:room","key":"a"}]}`)
			for _, node := range nodes {
				requireNotificationPollRequests(t, node.requests, 2*time.Second, map[string][]string{
					notificationPollRoom: {"a"},
				})
				requireNotificationPollPushes(t, node.ws, 2, map[string][]string{notificationPollRoom: {"c"}})
			}
			t.Logf("both clients received the missed room key through polling after %v", time.Since(updatedAt))
		})
	}
}

func sharedPollNotificationPublisher(t *testing.T, backend, prefix, topic string) (string, func(string)) {
	t.Helper()
	if backend == "redis" {
		addr := os.Getenv("CEDRAZEKA_TEST_REDIS_ADDR")
		if addr == "" {
			t.Skip("CEDRAZEKA_TEST_REDIS_ADDR is required")
		}
		conn, err := rueidis.NewClient(rueidis.ClientOption{InitAddress: []string{addr}})
		require.NoError(t, err)
		t.Cleanup(conn.Close)
		return fmt.Sprintf(`"redis":{"address":%q,"prefix":%q}`, addr, prefix), func(data string) {
			t.Helper()
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			subscribers, err := conn.Do(ctx, conn.B().Publish().Channel(topic).Message(data).Build()).AsInt64()
			require.NoError(t, err)
			require.EqualValues(t, 2, subscribers)
		}
	}
	addr := os.Getenv("CEDRAZEKA_TEST_NATS_URL")
	if addr == "" {
		t.Skip("CEDRAZEKA_TEST_NATS_URL is required")
	}
	conn, err := nats.Connect(addr, nats.Timeout(2*time.Second), nats.NoReconnect())
	require.NoError(t, err)
	t.Cleanup(conn.Close)
	return fmt.Sprintf(`"nats":{"url":%q,"prefix":%q}`, addr, prefix), func(data string) {
		t.Helper()
		require.NoError(t, conn.Publish(topic, []byte(data)))
		require.NoError(t, conn.FlushTimeout(2*time.Second))
	}
}

func sharedPollNotificationProxy(t *testing.T, version *atomic.Uint64) (*httptest.Server, <-chan *proxyproto.SharedPollRefreshRequest) {
	t.Helper()
	requests := make(chan *proxyproto.SharedPollRefreshRequest, 32)
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request proxyproto.SharedPollRefreshRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			http.Error(w, "decode refresh", http.StatusBadRequest)
			return
		}
		latest := version.Load()
		select {
		case requests <- &request:
		default:
			http.Error(w, "too many refreshes", http.StatusInternalServerError)
			return
		}
		result := &proxyproto.SharedPollRefreshResult{}
		for _, item := range request.Items {
			if item.GetVersion() < latest {
				result.Items = append(result.Items, &proxyproto.SharedPollRefreshResultItem{
					Key: item.Key, Version: latest, Data: fmt.Appendf(nil, `{"version":%d}`, latest),
				})
			}
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(&proxyproto.SharedPollRefreshResponse{Result: result}); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(proxy.Close)
	return proxy, requests
}

func trackSharedPollNotificationKeys(t *testing.T, ws *bandwidthDeltaClient, id uint32, channel string, keys ...string) {
	t.Helper()
	sum := sha256.Sum256([]byte(strings.Join(keys, "\x00")))
	mac := hmac.New(sha256.New, []byte(notificationPollSecret))
	_, _ = fmt.Fprintf(mac, "1\x000\x00user\x00%s\x00%x", channel, sum)
	items := make([]*protocol.KeyedItem, len(keys))
	for i, key := range keys {
		// Track the known initial version so that cold keys start on the
		// regular poll schedule instead of triggering an immediate fetch.
		items[i] = &protocol.KeyedItem{Key: key, Version: 1}
	}
	reply := ws.command(t, &protocol.Command{
		Id: id,
		SubRefresh: &protocol.SubRefreshRequest{
			Channel: channel, Type: 1,
			Track: []*protocol.TrackBatch{{Signature: fmt.Sprintf("1:0:%x", mac.Sum(nil)), Items: items}},
		},
	})
	require.NotNil(t, reply.GetSubRefresh())
}

func requireNotificationPollRequests(t *testing.T, requests <-chan *proxyproto.SharedPollRefreshRequest, timeout time.Duration, want map[string][]string) {
	t.Helper()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for range len(want) {
		select {
		case request := <-requests:
			keys := make([]string, len(request.Items))
			for i, item := range request.Items {
				keys[i] = item.Key
			}
			require.Contains(t, want, request.Channel)
			require.ElementsMatch(t, want[request.Channel], keys)
			delete(want, request.Channel)
		case <-timer.C:
			t.Fatalf("timed out waiting for shared poll requests for %v", want)
		}
	}
}

func requireNotificationPollPushes(t *testing.T, ws *bandwidthDeltaClient, version uint64, want map[string][]string) {
	t.Helper()
	pending := 0
	for _, keys := range want {
		pending += len(keys)
	}
	got := make(map[string][]string, len(want))
	for range pending {
		push := ws.next(t).GetPush()
		require.NotNil(t, push)
		pub := push.GetPub()
		require.NotNil(t, pub)
		require.Equal(t, version, pub.GetVersion())
		require.JSONEq(t, fmt.Sprintf(`{"version":%d}`, version), string(pub.GetData()))
		got[push.GetChannel()] = append(got[push.GetChannel()], pub.GetKey())
	}
	require.Len(t, got, len(want))
	for channel, keys := range want {
		require.ElementsMatch(t, keys, got[channel], "channel %s", channel)
	}
}
