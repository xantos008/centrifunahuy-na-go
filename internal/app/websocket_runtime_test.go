// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package app

import (
	"bytes"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/centrifugal/protocol"
	"github.com/stretchr/testify/require"
)

func TestWebSocketRuntimeSettings(t *testing.T) {
	const cfg = `{"http_server":{"address":"127.0.0.1"},"client":{"token":{"hmac_secret_key":"test-key"}},"channel":{"without_namespace":{"allow_subscribe_for_client":true}},"usage_stats":{"disabled":true},"websocket":{%s}}`
	for _, enabled := range []bool{false, true} {
		t.Run(fmt.Sprint(enabled), func(t *testing.T) {
			flags := ""
			var budget int64
			if enabled {
				budget = 1 << 20
				flags = `"process_commands_off_read_loop":true,"compression":true,"compression_prepared_message_cache_size":1048576`
			}
			a, err := newTestApp(t, fmt.Sprintf(cfg, flags))
			require.NoError(t, err)
			actual, err := websocketHandlerConfig(*a.container.ConfigRef())
			require.NoError(t, err)
			require.Equal(t, enabled, actual.ProcessCommandsOffReadLoop)
			require.Equal(t, budget, actual.CompressionPreparedMessageCacheSize)
			require.NoError(t, a.Start())
			for _, format := range []string{"json", "protobuf"} {
				c := connectBandwidthDelta(t, a, format)
				// Two pipelined frames, each carrying two commands.
				for _, start := range []uint32{2, 4} {
					var pair [][]byte
					for _, id := range []uint32{start, start + 1} {
						cmd := &protocol.Command{Id: id}
						if id%2 == 0 {
							cmd.Subscribe = &protocol.SubscribeRequest{Channel: "ordered"}
						} else {
							cmd.Unsubscribe = &protocol.UnsubscribeRequest{Channel: "ordered"}
						}
						data, err := c.encoder.Encode(cmd)
						require.NoError(t, err)
						pair = append(pair, data)
					}
					var sep []byte
					if c.json {
						sep = []byte("\n")
					}
					require.NoError(t, c.ws.SetWriteDeadline(time.Now().Add(5*time.Second)))
					require.NoError(t, c.ws.WriteMessage(c.messageType, bytes.Join(pair, sep)))
				}
				for id := uint32(2); id <= 5; id++ {
					reply := c.next(t)
					require.Equal(t, id, reply.GetId())
					require.Nil(t, reply.GetError())
					if id%2 == 0 {
						require.NotNil(t, reply.GetSubscribe())
					} else {
						require.NotNil(t, reply.GetUnsubscribe())
					}
				}
			}
			for _, change := range []string{fmt.Sprintf(`"process_commands_off_read_loop":%t,"compression_prepared_message_cache_size":%d`, !enabled, budget),
				fmt.Sprintf(`"process_commands_off_read_loop":%t,"compression_prepared_message_cache_size":%d`, enabled, budget+1)} {
				require.NoError(t, os.WriteFile(a.configFile, fmt.Appendf(nil, cfg, change), 0600))
				require.ErrorContains(t, a.reloadFromFile(), "require a restart")
			}
		})
	}
	t.Run("environment", func(t *testing.T) {
		t.Setenv("CENTRIFUGO_WEBSOCKET_PROCESS_COMMANDS_OFF_READ_LOOP", "true")
		t.Setenv("CENTRIFUGO_WEBSOCKET_COMPRESSION_PREPARED_MESSAGE_CACHE_SIZE", "2048")
		a, err := newTestApp(t, fmt.Sprintf(cfg, ""))
		require.NoError(t, err)
		actual, err := websocketHandlerConfig(*a.container.ConfigRef())
		require.NoError(t, err)
		require.True(t, actual.ProcessCommandsOffReadLoop)
		require.EqualValues(t, 2048, actual.CompressionPreparedMessageCacheSize)
	})
	_, err := newTestApp(t, fmt.Sprintf(cfg, `"compression_prepared_message_cache_size":-1`))
	require.ErrorContains(t, err, "websocket.compression_prepared_message_cache_size")
}
