// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"testing"
	"time"

	"github.com/centrifugal/centrifuge"
	"github.com/centrifugal/protocol"
	"github.com/stretchr/testify/require"
	"github.com/xantos008/centrifunahuy-na-go/internal/websocket"
)

func startClientBatchingApp(t *testing.T, settings string) *App {
	t.Helper()
	cfg := `{"client":{"insecure":true,` + settings + `},
		"channel":{"without_namespace":{"subscribe_for_client":true}},
		"usage_stats":{"disabled":true}}`
	a, err := newTestApp(t, cfg)
	require.NoError(t, err)
	require.NoError(t, a.Start())
	return a
}

func connectBatchingClient(t *testing.T, a *App, channel string) *websocket.Conn {
	t.Helper()
	var dialer websocket.Dialer
	ws, _, _, err := dialer.DialContext(t.Context(), "ws://"+httpAddr(t, a)+"/connection/websocket", nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = ws.Close() })
	writeBatchingCommand(t, ws, `{"id":1,"connect":{}}`)
	reply := readBatchingFrame(t, ws)
	require.Len(t, reply, 1)
	require.EqualValues(t, 1, reply[0].Id)
	require.NotNil(t, reply[0].Connect)
	writeBatchingCommand(t, ws, fmt.Sprintf(`{"id":2,"subscribe":{"channel":%q}}`, channel))
	reply = readBatchingFrame(t, ws)
	require.Len(t, reply, 1)
	require.EqualValues(t, 2, reply[0].Id)
	require.NotNil(t, reply[0].Subscribe)
	return ws
}

func writeBatchingCommand(t *testing.T, ws *websocket.Conn, command string) {
	t.Helper()
	require.NoError(t, ws.SetWriteDeadline(time.Now().Add(5*time.Second)))
	require.NoError(t, ws.WriteMessage(websocket.TextMessage, []byte(command)))
}

func readBatchingFrame(t *testing.T, ws *websocket.Conn) []*protocol.Reply {
	t.Helper()
	require.NoError(t, ws.SetReadDeadline(time.Now().Add(6*time.Second)))
	kind, data, err := ws.ReadMessage()
	require.NoError(t, err)
	require.Equal(t, websocket.TextMessage, kind)
	var replies []*protocol.Reply
	for _, raw := range bytes.Split(bytes.TrimSpace(data), []byte("\n")) {
		var reply protocol.Reply
		require.NoError(t, json.Unmarshal(raw, &reply))
		replies = append(replies, &reply)
	}
	return replies
}

func publishBatchingBurst(t *testing.T, a *App, channel string, count int) {
	t.Helper()
	for i := 1; i <= count; i++ {
		_, err := a.node.Publish(channel, []byte(strconv.Itoa(i)))
		require.NoError(t, err)
	}
}

func checkBatchingBurst(t *testing.T, ws *websocket.Conn, channel string, count, limit int) int {
	t.Helper()
	frames := 0
	for received := 0; received < count; frames++ {
		frame := readBatchingFrame(t, ws)
		require.LessOrEqual(t, len(frame), limit)
		for _, reply := range frame {
			received++
			require.Equal(t, channel, reply.GetPush().GetChannel())
			require.Equal(t, strconv.Itoa(received), string(reply.GetPush().GetPub().GetData()))
		}
		require.LessOrEqual(t, received, count)
	}
	return frames
}

func TestAppClientBatchingFrames(t *testing.T) {
	const n = 20
	for _, tt := range []struct {
		name     string
		settings string
		limit    int
	}{
		{"default maximum", `"write_delay":"200ms"`, 16},
		{"explicit goroutine", `"write_delay":"200ms","max_messages_in_frame":3`, 3},
		{"explicit timer", `"write_delay":"200ms","max_messages_in_frame":3,"write_with_timer":true,"queue_shrink_delay":"50ms"`, 3},
		{"no delay", `"max_messages_in_frame":1`, 1},
		{"unlimited timer", `"write_delay":"200ms","max_messages_in_frame":-1,"write_with_timer":true,"queue_shrink_delay":"-1ms"`, n},
	} {
		t.Run(tt.name, func(t *testing.T) {
			a := startClientBatchingApp(t, tt.settings+`,"reply_without_queue":true`)
			ws := connectBatchingClient(t, a, "updates")
			publishBatchingBurst(t, a, "updates", n)
			count := checkBatchingBurst(t, ws, "updates", n, tt.limit)
			if tt.limit == n {
				require.Equal(t, 1, count)
			}
			if tt.name == "explicit timer" {
				started := time.Now()
				publishBatchingBurst(t, a, "updates", 1)
				checkBatchingBurst(t, ws, "updates", 1, 1)
				require.GreaterOrEqual(t, time.Since(started), 180*time.Millisecond)
			}
		})
	}
}

func TestAppClientBatchingReplyBypass(t *testing.T) {
	for _, bypass := range []bool{false, true} {
		t.Run(fmt.Sprintf("bypass=%t", bypass), func(t *testing.T) {
			a := startClientBatchingApp(t, fmt.Sprintf(`"write_delay":"800ms","write_with_timer":true,
				"max_messages_in_frame":-1,"reply_without_queue":%t`, bypass))
			ws := connectBatchingClient(t, a, "updates")
			publishBatchingBurst(t, a, "updates", 1)
			writeBatchingCommand(t, ws, `{"id":3,"subscribe":{"channel":"other"}}`)
			first := readBatchingFrame(t, ws)
			if bypass {
				require.Len(t, first, 1)
				require.EqualValues(t, 3, first[0].Id)
				require.NotNil(t, first[0].Subscribe)
				checkBatchingBurst(t, ws, "updates", 1, 1)
			} else {
				require.Len(t, first, 2)
				require.Equal(t, "1", string(first[0].GetPush().GetPub().GetData()))
				require.EqualValues(t, 3, first[1].Id)
				require.NotNil(t, first[1].Subscribe)
			}
		})
	}
}

func TestAppClientBatchingSlowClient(t *testing.T) {
	a := startClientBatchingApp(t, `"write_delay":"800ms","write_with_timer":true,
		"max_messages_in_frame":-1,"reply_without_queue":true,"queue_max_size":128`)
	slow := connectBatchingClient(t, a, "slow")
	other := connectBatchingClient(t, a, "other")
	publishBatchingBurst(t, a, "slow", 20)
	publishBatchingBurst(t, a, "other", 1)
	require.NoError(t, slow.SetReadDeadline(time.Now().Add(5*time.Second)))
	_, _, err := slow.ReadMessage()
	var closed *websocket.CloseError
	require.ErrorAs(t, err, &closed)
	require.EqualValues(t, centrifuge.DisconnectSlow.Code, closed.Code)
	checkBatchingBurst(t, other, "other", 1, 1)
}

func TestAppClientBatchingShutdown(t *testing.T) {
	a := startClientBatchingApp(t, `"write_delay":"30s","write_with_timer":true,
		"max_messages_in_frame":2,"reply_without_queue":true`)
	ws := connectBatchingClient(t, a, "updates")
	publishBatchingBurst(t, a, "updates", 7)
	done := make(chan error, 1)
	go func() {
		_, err := a.Shutdown(ExitStop, 0)
		done <- err
	}()
	t.Cleanup(func() {
		_ = ws.Close()
		require.NoError(t, <-done)
	})
	require.Equal(t, 4, checkBatchingBurst(t, ws, "updates", 7, 2))
	_, _, err := ws.ReadMessage()
	var closed *websocket.CloseError
	require.ErrorAs(t, err, &closed)
	require.EqualValues(t, centrifuge.DisconnectShutdown.Code, closed.Code)
}
