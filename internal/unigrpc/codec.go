// Modified by the Cedrazeka authors, 2026. See NOTICE.

package unigrpc

import (
	"fmt"

	"google.golang.org/grpc/encoding"
	"google.golang.org/grpc/mem"
	"google.golang.org/protobuf/proto"
)

type rawFrame []byte

// RawCodec allows sending Protobuf encoded Pushes without
// additional wrapping and marshaling.
type RawCodec struct{}

var _ encoding.CodecV2 = (*RawCodec)(nil)

func (c *RawCodec) Marshal(v any) (mem.BufferSlice, error) {
	switch msg := v.(type) {
	case rawFrame:
		return mem.BufferSlice{mem.SliceBuffer(msg)}, nil
	case proto.Message:
		data, err := proto.Marshal(msg)
		if err != nil {
			return nil, err
		}
		return mem.BufferSlice{mem.SliceBuffer(data)}, nil
	default:
		return nil, fmt.Errorf("failed to marshal, message is %T, want proto.Message", v)
	}
}

func (c *RawCodec) Unmarshal(data mem.BufferSlice, v any) error {
	msg, ok := v.(proto.Message)
	if !ok {
		return fmt.Errorf("failed to unmarshal, message is %T, want proto.Message", v)
	}
	// gRPC retains its reference until Unmarshal returns. Skip the copy
	// and reference-count operations for a contiguous message.
	if len(data) == 1 {
		return proto.Unmarshal(data[0].ReadOnlyData(), msg)
	}
	buf := data.MaterializeToBuffer(mem.DefaultBufferPool())
	defer buf.Free()
	return proto.Unmarshal(buf.ReadOnlyData(), msg)
}

func (c *RawCodec) Name() string {
	return "proto"
}
