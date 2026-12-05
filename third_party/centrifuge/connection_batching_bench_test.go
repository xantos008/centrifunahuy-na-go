// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package centrifuge

import (
	"bytes"
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/centrifugal/protocol"
	"github.com/stretchr/testify/require"
)

func BenchmarkConnectionBatching(b *testing.B) {
	for _, variant := range []struct {
		name  string
		delay time.Duration
		timer bool
	}{
		{"Default", 0, false},
		{"Delayed", 2 * time.Millisecond, false},
		{"Timer", 2 * time.Millisecond, true},
	} {
		b.Run(variant.name, func(b *testing.B) {
			const channel = "updates"
			const burst = 12
			n, err := New(Config{})
			require.NoError(b, err)
			n.OnConnecting(func(_ context.Context, _ ConnectEvent) (ConnectReply, error) {
				return ConnectReply{Credentials: &Credentials{UserID: "bench"}, WriteDelay: variant.delay, WriteWithTimer: variant.timer}, nil
			})
			n.OnConnect(func(c *Client) {
				c.OnSubscribe(func(_ SubscribeEvent, cb SubscribeCallback) { cb(SubscribeReply{}, nil) })
			})
			require.NoError(b, n.Run())
			b.Cleanup(func() { _ = n.Shutdown(context.Background()) })
			server := httptest.NewServer(NewWebsocketHandler(n, WebsocketConfig{
				PingPongConfig: PingPongConfig{PingInterval: time.Hour, PongTimeout: time.Minute},
			}))
			b.Cleanup(server.Close)
			conn := newRealConnJSONConnect(b, "ws"+server.URL[4:], false)
			b.Cleanup(func() { _ = conn.Close() })
			benchWsRoundTrip(b, conn, &protocol.Command{
				Id: 2, Subscribe: &protocol.SubscribeRequest{Channel: channel},
			})
			require.NoError(b, conn.SetReadDeadline(time.Now().Add(time.Minute)))
			payload := []byte(`{"sequence":1,"message":"example publication"}`)
			var frames int
			var publishTime time.Duration
			b.ReportAllocs()
			for b.Loop() {
				started := time.Now()
				for range burst {
					if _, err := n.Publish(channel, payload); err != nil {
						b.Fatal(err)
					}
				}
				publishTime += time.Since(started)
				for received := 0; received < burst; frames++ {
					_, data, err := conn.ReadMessage()
					if err != nil {
						b.Fatal(err)
					}
					received += bytes.Count(data, payload)
					if received > burst {
						b.Fatalf("received %d publications for a burst of %d", received, burst)
					}
				}
			}
			b.ReportMetric(float64(frames)/float64(b.N), "frames/burst")
			b.ReportMetric(float64(publishTime.Nanoseconds())/float64(b.N), "publish-ns/burst")
		})
	}
}
