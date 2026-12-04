// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/centrifugal/centrifuge"
	"github.com/centrifugal/protocol"
	"github.com/cristalhq/jwt/v5"
	"github.com/stretchr/testify/require"
	"github.com/xantos008/centrifunahuy-na-go/internal/jwtverify"
	"github.com/xantos008/centrifunahuy-na-go/internal/websocket"
)

func TestAppPerformanceNamespaceSelection(t *testing.T) {
	const cfg = `{"channel":{"patterns":true,
		"without_namespace":{"shared_position_sync":true},
		"namespaces":[{"name":"feed","shared_position_sync":true},
			{"name":"rooms","pattern":"/rooms/:id","shared_position_sync":true},
			{"name":"plain","pattern":"/rooms/plain"},{"name":"other"}]}}`
	a, err := newTestApp(t, cfg)
	require.NoError(t, err)
	nodeConfig := a.centrifugeNodeConfig()
	require.False(t, nodeConfig.UseReadSingleFlight)
	require.NotNil(t, nodeConfig.GetChannelMediumOptions)
	for ch, enabled := range map[string]bool{
		"default": true, "feed:room": true, "/rooms/one": true,
		"/rooms/plain": false, "rooms:one": false, "other:room": false,
		"missing:room": false, "/unmatched": false,
	} {
		require.Equal(t, enabled, nodeConfig.GetChannelMediumOptions(ch).SharedPositionSync, ch)
	}
}

func TestAppPerformanceReload(t *testing.T) {
	const cfg = `{"client":{"token":{"hmac_secret_key":"secret"}},
		"singleflight":{"enabled":true},"channel":{"patterns":true,
		"namespaces":[{"name":"feed","pattern":"/feed/:id","shared_position_sync":true}%s]}}`
	a, err := newTestApp(t, fmt.Sprintf(cfg, ""))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(a.configFile, fmt.Appendf(nil, cfg, `,{"name":"plain"}`), 0o600))
	require.NoError(t, a.reloadFromFile())
	_, ok, err := a.container.ChannelOptionsRef("plain:room")
	require.NoError(t, err)
	require.True(t, ok)

	require.NoError(t, os.WriteFile(a.configFile, fmt.Appendf(nil, cfg, `,{"name":"plain","pattern":"/feed/room"}`), 0o600))
	require.ErrorContains(t, a.reloadFromFile(), "shared_position_sync routing changed and requires a restart")
	options, ok, err := a.container.ChannelOptionsRef("/feed/room")
	require.NoError(t, err)
	require.True(t, ok)
	require.True(t, options.SharedPositionSync)
}

func TestAppPerformanceReconnect(t *testing.T) {
	const channel = "feed:room"
	const cfg = `{
		"client":{"token":{"hmac_secret_key":"secret"},"presence_update_interval":"25ms","channel_position_check_delay":"100ms"},
		"singleflight":{"enabled":%t},
		"channel":{"namespaces":[{"name":"feed","force_positioning":true,"force_recovery":true,
			"history_size":10,"history_ttl":"1m","shared_position_sync":%t}]},
		"usage_stats":{"disabled":true}
	}`
	for _, enabled := range []bool{false, true} {
		t.Run(fmt.Sprintf("enabled=%t", enabled), func(t *testing.T) {
			a, err := newTestApp(t, fmt.Sprintf(cfg, enabled, enabled))
			require.NoError(t, err)
			nodeConfig := a.centrifugeNodeConfig()
			require.Equal(t, enabled, nodeConfig.UseReadSingleFlight)
			if !enabled {
				require.Nil(t, nodeConfig.GetChannelMediumOptions)
			}

			memory, err := centrifuge.NewMemoryBroker(a.node, centrifuge.MemoryBrokerConfig{})
			require.NoError(t, err)
			broker := &recoveryTestBroker{MemoryBroker: memory}
			a.node.SetBroker(broker)
			a.closeOnStop("recovery test broker", broker)
			require.NoError(t, a.Start())

			signer, err := jwt.NewSignerHS(jwt.HS256, []byte("secret"))
			require.NoError(t, err)
			token, err := jwt.NewBuilder(signer).Build(jwtverify.ConnectTokenClaims{
				RegisteredClaims: jwt.RegisteredClaims{Subject: "user"},
				Channels:         []string{channel},
			})
			require.NoError(t, err)
			url := "ws://" + httpAddr(t, a) + "/connection/websocket"
			connect := func(since *protocol.SubscribeRequest) (*websocket.Conn, *protocol.SubscribeResult) {
				ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
				defer cancel()
				var dialer websocket.Dialer
				ws, _, _, err := dialer.DialContext(ctx, url, nil)
				require.NoError(t, err)
				t.Cleanup(func() { _ = ws.Close() })
				req := &protocol.ConnectRequest{Token: token.String()}
				if since != nil {
					req.Subs = map[string]*protocol.SubscribeRequest{channel: since}
				}
				data, err := json.Marshal(&protocol.Command{Id: 1, Connect: req})
				require.NoError(t, err)
				require.NoError(t, ws.SetWriteDeadline(time.Now().Add(5*time.Second)))
				require.NoError(t, ws.WriteMessage(websocket.TextMessage, data))
				reply := readRecoveryTestReply(t, ws)
				require.EqualValues(t, 1, reply.Id)
				require.Nil(t, reply.Error)
				sub := reply.GetConnect().GetSubs()[channel]
				require.True(t, sub.GetRecoverable())
				require.True(t, sub.GetPositioned())
				return ws, sub
			}
			first, start := connect(nil)
			second, start2 := connect(nil)
			third, start3 := connect(nil)
			initialConnections := []*websocket.Conn{first, second, third}
			require.NotEmpty(t, start.Epoch)
			require.Equal(t, start.Epoch, start2.Epoch)
			require.Equal(t, start.Epoch, start3.Epoch)
			require.Zero(t, start.Offset)
			require.Zero(t, start2.Offset)
			require.Zero(t, start3.Offset)

			publish := func(data string, wantOffset uint64) {
				res, err := a.node.Publish(channel, []byte(data), centrifuge.WithHistory(10, time.Minute))
				require.NoError(t, err)
				require.Equal(t, start.Epoch, res.Epoch)
				require.Equal(t, wantOffset, res.Offset)
			}
			publish(`{"sequence":1}`, 1)
			for _, ws := range initialConnections {
				push := readRecoveryTestReply(t, ws).GetPush()
				require.Equal(t, channel, push.GetChannel())
				require.EqualValues(t, 1, push.GetPub().GetOffset())
				require.JSONEq(t, `{"sequence":1}`, string(push.GetPub().GetData()))
			}

			broker.dropNext.Store(true)
			publish(`{"sequence":2}`, 2)
			for _, ws := range initialConnections {
				require.NoError(t, ws.SetReadDeadline(time.Now().Add(5*time.Second)))
				_, _, err := ws.ReadMessage()
				var closed *websocket.CloseError
				require.ErrorAs(t, err, &closed)
				require.EqualValues(t, centrifuge.DisconnectInsufficientState.Code, closed.Code)
			}
			if enabled {
				// The shared check can confirm the gap with a second broker read.
				require.GreaterOrEqual(t, broker.checksAtGap.Load(), int32(1))
				require.LessOrEqual(t, broker.checksAtGap.Load(), int32(2))
			} else {
				require.GreaterOrEqual(t, broker.checksAtGap.Load(), int32(len(initialConnections)))
			}

			since := &protocol.SubscribeRequest{Recover: true, Epoch: start.Epoch, Offset: 1}
			reconnected := make([]*websocket.Conn, 0, len(initialConnections))
			for range initialConnections {
				ws, sub := connect(since)
				reconnected = append(reconnected, ws)
				require.True(t, sub.Recovered)
				require.True(t, sub.WasRecovering)
				require.Equal(t, start.Epoch, sub.Epoch)
				require.Equal(t, since.Offset, sub.Offset)
				require.Len(t, sub.Publications, 1)
				require.EqualValues(t, 2, sub.Publications[0].Offset)
				require.JSONEq(t, `{"sequence":2}`, string(sub.Publications[0].Data))
			}
			publish(`{"sequence":3}`, 3)
			for _, ws := range reconnected {
				push := readRecoveryTestReply(t, ws).GetPush()
				require.Equal(t, channel, push.GetChannel())
				require.EqualValues(t, 3, push.GetPub().GetOffset())
				require.JSONEq(t, `{"sequence":3}`, string(push.GetPub().GetData()))
			}
		})
	}
}

func readRecoveryTestReply(t *testing.T, ws *websocket.Conn) *protocol.Reply {
	t.Helper()
	require.NoError(t, ws.SetReadDeadline(time.Now().Add(5*time.Second)))
	_, data, err := ws.ReadMessage()
	require.NoError(t, err)
	var reply protocol.Reply
	require.NoError(t, json.Unmarshal(data, &reply))
	return &reply
}

type recoveryTestBroker struct {
	*centrifuge.MemoryBroker
	dropNext    atomic.Bool
	checksAtGap atomic.Int32
}

func (b *recoveryTestBroker) RegisterBrokerEventHandler(handler centrifuge.BrokerEventHandler) error {
	return b.MemoryBroker.RegisterBrokerEventHandler(recoveryTestEventHandler{BrokerEventHandler: handler, dropNext: &b.dropNext})
}

func (b *recoveryTestBroker) History(ch string, opts centrifuge.HistoryOptions) ([]*centrifuge.Publication, centrifuge.StreamPosition, error) {
	pubs, pos, err := b.MemoryBroker.History(ch, opts)
	if opts.Filter.Limit == 0 && pos.Offset == 2 {
		b.checksAtGap.Add(1)
	}
	return pubs, pos, err
}

type recoveryTestEventHandler struct {
	centrifuge.BrokerEventHandler
	dropNext *atomic.Bool
}

func (h recoveryTestEventHandler) HandlePublication(ch string, pub *centrifuge.Publication, pos centrifuge.StreamPosition, delta bool, prev *centrifuge.Publication) error {
	if h.dropNext.Swap(false) {
		return nil
	}
	return h.BrokerEventHandler.HandlePublication(ch, pub, pos, delta, prev)
}
