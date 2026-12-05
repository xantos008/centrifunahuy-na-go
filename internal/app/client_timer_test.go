// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package app

import (
	"context"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/xantos008/centrifunahuy-na-go/internal/websocket"

	"github.com/centrifugal/centrifuge"
	"github.com/centrifugal/protocol"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
)

func TestClientPeriodicEventsReload(t *testing.T) {
	const disabled = `{"client":{"token":{"hmac_secret_key":"test-key"}}}`
	const enabled = `{"client":{"token":{"hmac_secret_key":"test-key"},"batch_periodic_events":true}}`
	a, err := newTestApp(t, disabled)
	require.NoError(t, err)
	require.Nil(t, a.nodeCfg.ClientTimerScheduler)
	require.NoError(t, os.WriteFile(a.configFile, []byte(enabled), 0o600))
	require.ErrorContains(t, a.reloadFromFile(), "client.batch_periodic_events changed and requires a restart")
	require.False(t, a.container.ConfigRef().Client.BatchPeriodicEvents)
	a.Close()

	a, err = newTestApp(t, enabled)
	require.NoError(t, err)
	scheduler, ok := a.nodeCfg.ClientTimerScheduler.(*clientTimerScheduler)
	require.True(t, ok)
	require.NoError(t, a.reloadFromFile())
	require.NoError(t, os.WriteFile(a.configFile, []byte(disabled), 0o600))
	require.ErrorContains(t, a.reloadFromFile(), "client.batch_periodic_events changed and requires a restart")
	require.True(t, a.container.ConfigRef().Client.BatchPeriodicEvents)
	code, err := a.Shutdown(ExitStop, 0)
	require.NoError(t, err)
	require.Zero(t, code)
	select {
	case <-scheduler.done:
	default:
		t.Fatal("scheduler still running after shutdown")
	}
}

func TestAppClientPeriodicEventsWebSocket(t *testing.T) {
	a, err := newTestApp(t, `{
		"client": {"allow_anonymous_connect_without_token":true,"batch_periodic_events":true,
			"ping_interval":"400ms","pong_timeout":"200ms"},
		"usage_stats": {"disabled":true}
	}`)
	require.NoError(t, err)
	require.NoError(t, a.Start())
	responds := connectMetricTestClient(t, a, "responds")
	ignores := connectMetricTestClient(t, a, "ignores")

	readPing := func(ws *websocket.Conn) {
		t.Helper()
		kind, data, err := ws.ReadMessage()
		require.NoError(t, err)
		require.Equal(t, websocket.TextMessage, kind)
		require.Equal(t, "{}", string(data))
	}
	readPing(ignores)
	for range 2 {
		readPing(responds)
		require.NoError(t, responds.WriteMessage(websocket.TextMessage, []byte(`{}`)))
	}
	_, _, err = ignores.ReadMessage()
	var closeErr *websocket.CloseError
	require.ErrorAs(t, err, &closeErr)
	require.EqualValues(t, centrifuge.DisconnectNoPong.Code, closeErr.Code)

	type shutdownResult struct {
		code int
		err  error
	}
	stopped := make(chan shutdownResult, 1)
	go func() {
		code, err := a.Shutdown(ExitStop, 0)
		stopped <- shutdownResult{code: code, err: err}
	}()
	_, _, err = responds.ReadMessage()
	require.ErrorAs(t, err, &closeErr)
	require.EqualValues(t, centrifuge.DisconnectShutdown.Code, closeErr.Code)
	result := <-stopped
	require.NoError(t, result.err)
	require.Zero(t, result.code)
}

func TestClientTimerScheduler(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		scheduler := newClientTimerScheduler()
		t.Cleanup(scheduler.stop)
		var fired atomic.Int64
		count := func() { fired.Add(1) }
		scheduler.ScheduleTimer(clientTimerTick+time.Millisecond, count)
		scheduler.ScheduleTimer(clientTimerTick, count).Cancel()
		const rotation = clientTimerSlots * clientTimerTick
		scheduler.ScheduleTimer(rotation+clientTimerTick, count)
		time.Sleep(clientTimerTick + time.Millisecond)
		synctest.Wait()
		require.Zero(t, fired.Load(), "timer fired before its rounded-up deadline")
		time.Sleep(clientTimerTick - time.Millisecond)
		synctest.Wait()
		require.EqualValues(t, 1, fired.Load())
		time.Sleep(rotation - clientTimerTick)
		synctest.Wait()
		require.EqualValues(t, 2, fired.Load(), "timer was lost after a full wheel rotation")
		pending := scheduler.ScheduleTimer(time.Second, count)
		scheduler.stop()
		pending.Cancel()
		scheduler.ScheduleTimer(0, count).Cancel()
		time.Sleep(2 * time.Second)
		synctest.Wait()
		require.EqualValues(t, 2, fired.Load(), "timer fired after shutdown")
	})
}

func TestClientTimerCancellationWithinBatch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		scheduler := newClientTimerScheduler()
		t.Cleanup(scheduler.stop)
		var fired atomic.Bool
		pending := scheduler.ScheduleTimer(clientTimerTick, func() { fired.Store(true) })
		for range clientTimerShards - 1 {
			scheduler.ScheduleTimer(time.Hour, func() {}).Cancel()
		}
		// Insertion at the start of the same bucket lets this callback cancel a
		// timer that the scheduler has already removed from the wheel.
		scheduler.ScheduleTimer(clientTimerTick, pending.Cancel)
		time.Sleep(clientTimerTick)
		synctest.Wait()
		require.False(t, fired.Load())
	})
}

func TestClientPeriodicEventsWithNode(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		scheduler := newClientTimerScheduler()
		t.Cleanup(scheduler.stop)
		const presenceInterval = 100 * time.Millisecond
		node, err := centrifuge.New(centrifuge.Config{
			Metrics:                      centrifuge.MetricsConfig{RegistererGatherer: prometheus.NewRegistry()},
			ClientStaleCloseDelay:        60 * time.Millisecond,
			ClientPresenceUpdateInterval: presenceInterval,
			ClientTimerScheduler:         scheduler,
		})
		require.NoError(t, err)
		require.NoError(t, node.Run())
		t.Cleanup(func() { require.NoError(t, node.Shutdown(context.WithoutCancel(t.Context()))) })
		manager, err := centrifuge.NewMemoryPresenceManager(node, centrifuge.MemoryPresenceManagerConfig{})
		require.NoError(t, err)
		presence := &timerTestPresence{PresenceManager: manager, blocked: make(chan struct{}), release: make(chan struct{})}
		var releaseOnce sync.Once
		release := func() { releaseOnce.Do(func() { close(presence.release) }) }
		t.Cleanup(release)
		node.SetPresenceManager(presence)
		expires := time.Now().Add(2 * time.Second)
		node.OnConnecting(func(_ context.Context, event centrifuge.ConnectEvent) (centrifuge.ConnectReply, error) {
			creds := &centrifuge.Credentials{UserID: event.Token}
			reply := centrifuge.ConnectReply{Credentials: creds}
			switch event.Token {
			case "subscriber":
				reply.Subscriptions = map[string]centrifuge.SubscribeOptions{"room": {EmitPresence: true}}
			case "expires":
				creds.ExpireAt = expires.Unix()
			}
			return reply, nil
		})
		node.OnConnect(func(client *centrifuge.Client) {
			if client.UserID() == "expires" {
				client.OnRefresh(func(_ centrifuge.RefreshEvent, cb centrifuge.RefreshCallback) {
					cb(centrifuge.RefreshReply{Expired: true}, nil)
				})
			}
		})
		subscriber := &timerTestTransport{pingInterval: 100 * time.Millisecond, pongTimeout: 40 * time.Millisecond}
		connectTimerTestClient(t, node, subscriber, "subscriber")
		expiring := &timerTestTransport{}
		connectTimerTestClient(t, node, expiring, "expires")
		missingPong := &timerTestTransport{pingInterval: 100 * time.Millisecond, pongTimeout: 40 * time.Millisecond}
		connectTimerTestClient(t, node, missingPong, "missing-pong")
		stale := &timerTestTransport{}
		_, _, err = centrifuge.NewClient(t.Context(), node, stale)
		require.NoError(t, err)

		<-presence.blocked
		time.Sleep(3 * presenceInterval)
		synctest.Wait()
		require.GreaterOrEqual(t, subscriber.pings.Load(), int64(3), "presence refresh delayed pings")
		require.Zero(t, subscriber.disconnect.Load(), "client that answers pings was disconnected")
		require.Equal(t, centrifuge.DisconnectStale.Code, stale.disconnect.Load())
		require.Equal(t, centrifuge.DisconnectNoPong.Code, missingPong.disconnect.Load())
		release()
		time.Sleep(2 * presenceInterval)
		synctest.Wait()
		require.Greater(t, presence.adds.Load(), int64(2), "presence refresh did not resume")
		require.Zero(t, expiring.disconnect.Load(), "client was disconnected before expiry")
		time.Sleep(time.Until(expires) + 2*clientTimerTick)
		synctest.Wait()
		require.Equal(t, centrifuge.DisconnectExpired.Code, expiring.disconnect.Load())
		require.NoError(t, node.Shutdown(t.Context()))
		require.Equal(t, centrifuge.DisconnectShutdown.Code, subscriber.disconnect.Load())
		entries, err := presence.Presence("room")
		require.NoError(t, err)
		require.Empty(t, entries)
	})
}

type timerTestPresence struct {
	centrifuge.PresenceManager
	adds    atomic.Int64
	blocked chan struct{}
	release chan struct{}
}

func (p *timerTestPresence) AddPresence(channel, client string, info *centrifuge.ClientInfo) error {
	if p.adds.Add(1) == 2 {
		close(p.blocked)
		<-p.release
	}
	return p.PresenceManager.AddPresence(channel, client, info)
}

type timerTestTransport struct {
	pingInterval time.Duration
	pongTimeout  time.Duration
	client       *centrifuge.Client
	pings        atomic.Int64
	disconnect   atomic.Uint32
	observePing  func(time.Time)
}

func (t *timerTestTransport) Name() string                      { return "periodic-test" }
func (t *timerTestTransport) AcceptProtocol() string            { return "" }
func (t *timerTestTransport) Protocol() centrifuge.ProtocolType { return centrifuge.ProtocolTypeJSON }
func (t *timerTestTransport) ProtocolVersion() centrifuge.ProtocolVersion {
	return centrifuge.ProtocolVersion2
}
func (t *timerTestTransport) Unidirectional() bool      { return false }
func (t *timerTestTransport) Emulation() bool           { return false }
func (t *timerTestTransport) DisabledPushFlags() uint64 { return 0 }
func (t *timerTestTransport) PingPongConfig() centrifuge.PingPongConfig {
	return centrifuge.PingPongConfig{PingInterval: t.pingInterval, PongTimeout: t.pongTimeout}
}
func (t *timerTestTransport) Write(data []byte) error {
	if string(data) == "{}" {
		t.pings.Add(1)
		if t.observePing != nil {
			t.observePing(time.Now())
		}
		if t.client != nil {
			t.client.HandleCommand(&protocol.Command{}, 2)
		}
	}
	return nil
}
func (t *timerTestTransport) WriteMany(data ...[]byte) error {
	for _, msg := range data {
		// Write is infallible for this in-memory transport.
		_ = t.Write(msg)
	}
	return nil
}
func (t *timerTestTransport) Close(disconnect centrifuge.Disconnect) error {
	t.disconnect.Store(disconnect.Code)
	return nil
}

func connectTimerTestClient(t testing.TB, node *centrifuge.Node, transport *timerTestTransport, user string) {
	t.Helper()
	client, _, err := centrifuge.NewClient(t.Context(), node, transport)
	require.NoError(t, err)
	if user != "missing-pong" {
		transport.client = client
	}
	require.True(t, client.HandleCommand(&protocol.Command{Id: 1, Connect: &protocol.ConnectRequest{Token: user}}, 0))
}
