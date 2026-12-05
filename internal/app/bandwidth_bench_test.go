//go:build darwin || linux

// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package app

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/centrifugal/centrifuge"
	"github.com/centrifugal/protocol"
	"github.com/stretchr/testify/require"
	"github.com/xantos008/centrifunahuy-na-go/internal/websocket"
	"golang.org/x/sys/unix"
)

// Count the actual bytes read below WebSocket framing, including fragmented
// frames. Take the baseline after the handshake, subscription and first push.
type bandwidthCountingConn struct {
	net.Conn
	received *atomic.Int64
}

func (c bandwidthCountingConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	c.received.Add(int64(n))
	return n, err
}

func bandwidthCPU(b *testing.B) int64 {
	b.Helper()
	var usage unix.Rusage
	require.NoError(b, unix.Getrusage(unix.RUSAGE_SELF, &usage))
	return usage.Utime.Nano() + usage.Stime.Nano()
}

type bandwidthMode struct {
	name                    string
	delta, compact, replace bool
}

func BenchmarkBandwidth(b *testing.B) {
	for _, encoding := range []string{"json", "protobuf"} {
		for _, size := range []int{64, 1024, 16384} {
			for _, mode := range []bandwidthMode{
				{name: "plain"}, {name: "compact", compact: true}, {name: "fossil", delta: true},
				{name: "both", delta: true, compact: true}, {name: "fallback", delta: true, replace: true},
			} {
				b.Run(fmt.Sprintf("%s/%d/%s", encoding, size, mode.name), func(b *testing.B) {
					benchmarkBandwidth(b, encoding, size, mode)
				})
			}
		}
	}
}

func benchmarkBandwidth(b *testing.B, encoding string, size int, mode bandwidthMode) {
	opts := `"allow_subscribe_for_client":true`
	if mode.compact {
		opts += `,"allow_channel_compaction":true`
	}
	if mode.delta {
		opts += `,"keep_latest_publication":true,"allowed_delta_types":["fossil"]`
	}
	a, err := newTestApp(b, `{"http_server":{"address":"127.0.0.1"},"client":{"insecure":true},"usage_stats":{"disabled":true},"channel":{"without_namespace":{`+opts+`}}}`)
	require.NoError(b, err)
	require.NoError(b, a.Start())

	const channel = "building.17.floor.03.sensor.temperature"
	var received atomic.Int64
	dialer := websocket.Dialer{NetDialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		var dial net.Dialer
		conn, err := dial.DialContext(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		return bandwidthCountingConn{conn, &received}, nil
	}}
	conn, _, _, err := dialer.DialContext(b.Context(), "ws://"+httpAddr(b, a)+"/connection/websocket?format="+encoding, nil)
	require.NoError(b, err)
	b.Cleanup(func() { _ = conn.Close() })
	require.NoError(b, conn.SetReadDeadline(time.Now().Add(time.Minute)))
	pb := encoding == "protobuf"
	roundTrip := func(cmd *protocol.Command) *protocol.Reply {
		var data []byte
		kind := websocket.TextMessage
		if pb {
			kind = websocket.BinaryMessage
			data, err = protocol.NewProtobufCommandEncoder().Encode(cmd)
		} else {
			data, err = protocol.NewJSONCommandEncoder().Encode(cmd)
		}
		require.NoError(b, err)
		require.NoError(b, conn.WriteMessage(kind, data))
		_, data, err = conn.ReadMessage()
		require.NoError(b, err)
		reply := bandwidthDecode(b, pb, data)
		require.Nil(b, reply.Error)
		return reply
	}
	roundTrip(&protocol.Command{Id: 1, Connect: &protocol.ConnectRequest{}})
	sub := &protocol.SubscribeRequest{Channel: channel}
	if mode.delta {
		sub.Delta = "fossil"
	}
	if mode.compact {
		sub.Flag = 1
	}
	subReply := roundTrip(&protocol.Command{Id: 2, Subscribe: sub}).Subscribe
	require.NotNil(b, subReply)
	require.Equal(b, mode.compact, subReply.Id > 0)
	require.Equal(b, mode.delta, subReply.Delta)
	first := bytes.Repeat([]byte{'a'}, size)
	first[0], first[size-1] = '"', '"'
	second := bytes.Clone(first)
	if mode.replace {
		for i := 1; i < len(second)-1; i++ {
			second[i] = 'z'
		}
	} else {
		second[size/2] = 'z'
	}
	payloads := [2][]byte{first, second}
	publishOptions := []centrifuge.PublishOption{centrifuge.WithDelta(mode.delta)}
	send := func(payload []byte) []byte {
		if _, err := a.node.Publish(channel, payload, publishOptions...); err != nil {
			b.Fatal(err)
		}
		_, data, err := conn.ReadMessage()
		if err != nil {
			b.Fatal(err)
		}
		return data
	}
	for i, payload := range payloads {
		push := bandwidthDecode(b, pb, send(payload)).Push
		require.NotNil(b, push)
		require.NotNil(b, push.Pub)
		require.Equal(b, mode.delta && !mode.replace && i == 1, push.Pub.Delta)
		require.Equal(b, subReply.Id, push.Id)
		if mode.compact {
			require.Empty(b, push.Channel)
		} else {
			require.Equal(b, channel, push.Channel)
		}
	}

	initial := received.Load()
	b.ReportAllocs()
	cpu := bandwidthCPU(b)
	index := 0
	for b.Loop() {
		send(payloads[index])
		index ^= 1
	}
	cpu = bandwidthCPU(b) - cpu
	b.ReportMetric(float64(cpu)/float64(b.N), "process-cpu-ns/op")
	b.ReportMetric(float64(received.Load()-initial)/float64(b.N), "wire-B/op")
}

func bandwidthDecode(b *testing.B, pb bool, data []byte) *protocol.Reply {
	b.Helper()
	var decoder protocol.ReplyDecoder
	if pb {
		decoder = protocol.NewProtobufReplyDecoder(data)
	} else {
		decoder = protocol.NewJSONReplyDecoder(data)
	}
	reply, err := decoder.Decode()
	require.NoError(b, err)
	return reply
}
