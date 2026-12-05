// Modified by the Cedrazeka authors, 2026. See NOTICE.

package unigrpc

import (
	"bytes"
	"slices"
	"testing"
	"time"

	"github.com/xantos008/centrifunahuy-na-go/internal/unigrpc/unistream"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/mem"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

func TestRawCodec(t *testing.T) {
	var codec RawCodec
	push := &unistream.Push{Channel: "room", Pub: &unistream.Publication{Offset: 7, Data: []byte{0, 0xff}}}
	raw, err := proto.Marshal(push)
	require.NoError(t, err)
	for _, msg := range []any{rawFrame(raw), push} {
		got, err := codec.Marshal(msg)
		require.NoError(t, err)
		require.Equal(t, raw, got.Materialize())
		got.Free()
	}
	_, err = codec.Marshal("invalid")
	require.Error(t, err)
	require.Error(t, codec.Unmarshal(nil, "invalid"))

	req := &unistream.ConnectRequest{
		Token: "test",
		Data:  []byte{1, 2, 3, 4},
		Subs:  map[string]*unistream.SubscribeRequest{"room": {Recover: true, Epoch: "test", Offset: 123}},
	}
	wire, err := proto.Marshal(req)
	require.NoError(t, err)
	unknown := protowire.AppendVarint(protowire.AppendTag(nil, 99, protowire.VarintType), 1)
	req.ProtoReflect().SetUnknown(unknown)
	wire = append(wire, unknown...)
	mid := len(wire) / 2
	var decoded unistream.ConnectRequest
	for _, input := range []mem.BufferSlice{
		{mem.SliceBuffer(wire)},
		{mem.SliceBuffer(wire[:mid]), mem.SliceBuffer(wire[mid:])},
	} {
		require.NoError(t, codec.Unmarshal(input, &decoded))
		require.True(t, proto.Equal(req, &decoded))
	}
	ownedInput := bytes.Clone(wire)
	require.NoError(t, codec.Unmarshal(mem.BufferSlice{mem.SliceBuffer(ownedInput)}, &decoded))
	clear(ownedInput)
	require.True(t, proto.Equal(req, &decoded))
	require.Error(t, codec.Unmarshal(mem.BufferSlice{mem.SliceBuffer([]byte{0xff})}, req))
	require.NoError(t, codec.Unmarshal(nil, req))
	require.True(t, proto.Equal(&unistream.ConnectRequest{}, req))
}

func FuzzUniGRPCConnectDecode(f *testing.F) {
	wire, err := proto.Marshal(&unistream.ConnectRequest{
		Token: "sample",
		Data:  []byte("example"),
		Subs:  map[string]*unistream.SubscribeRequest{"room": {Epoch: "generation", Offset: 1}},
	})
	require.NoError(f, err)
	f.Add(wire, uint16(3))
	f.Add([]byte{}, uint16(0))
	f.Add([]byte{0xff}, uint16(0))
	f.Fuzz(func(t *testing.T, data []byte, split uint16) {
		mid := int(split) % (len(data) + 1)
		var codec RawCodec
		for _, input := range []mem.BufferSlice{
			{mem.SliceBuffer(data)},
			{mem.SliceBuffer(data[:mid]), mem.SliceBuffer(data[mid:])},
		} {
			var want, got unistream.ConnectRequest
			wantErr := proto.Unmarshal(data, &want)
			gotErr := codec.Unmarshal(input, &got)
			require.Equal(t, wantErr, gotErr)
			require.True(t, proto.Equal(&want, &got))
		}
	})
}

func BenchmarkUniGRPCConnectDecode(b *testing.B) {
	req := &unistream.ConnectRequest{
		Token: "test",
		Data:  bytes.Repeat([]byte{1, 2, 3, 4}, 2048),
		Subs:  map[string]*unistream.SubscribeRequest{"room": {Recover: true, Epoch: "test", Offset: 123}},
	}
	wire, err := proto.Marshal(req)
	require.NoError(b, err)
	mid := len(wire) / 2
	for _, workload := range []struct {
		name string
		data mem.BufferSlice
	}{
		{"contiguous", mem.BufferSlice{mem.SliceBuffer(wire)}},
		{"fragmented", mem.BufferSlice{mem.SliceBuffer(wire[:mid]), mem.SliceBuffer(wire[mid:])}},
	} {
		b.Run(workload.name, func(b *testing.B) {
			var codec RawCodec
			b.SetBytes(int64(len(wire)))
			b.ReportAllocs()
			times := make([]time.Duration, 0, 16384)
			var step uint64
			for b.Loop() {
				var decoded unistream.ConnectRequest
				if step%128 == 0 && len(times) < cap(times) {
					started := time.Now()
					err = codec.Unmarshal(workload.data, &decoded)
					times = append(times, time.Since(started))
				} else {
					err = codec.Unmarshal(workload.data, &decoded)
				}
				if err != nil {
					b.Fatal(err)
				}
				step++
			}
			slices.Sort(times)
			b.ReportMetric(float64(times[(len(times)-1)*99/100].Nanoseconds()), "p99-ns")
		})
	}
}
