// Copyright (c) 2026 The Cedrazeka Authors. See LICENSE.

package apiproto

import (
	"bytes"
	"encoding/json"
	"testing"

	"google.golang.org/protobuf/proto"
)

func broadcastJSONReply(responses ...*PublishResponse) *BroadcastResponse {
	return &BroadcastResponse{Result: &BroadcastResult{Responses: responses}}
}

func broadcastJSONSuccesses(count int) *BroadcastResponse {
	results := make([]PublishResult, count)
	values := make([]PublishResponse, count)
	responses := make([]*PublishResponse, count)
	for i := range responses {
		values[i].Result = &results[i]
		responses[i] = &values[i]
	}
	return broadcastJSONReply(responses...)
}

// A new response field needs a decision about when the compact form is valid.
func TestBroadcastJSONSchema(t *testing.T) {
	for message, count := range map[proto.Message]int{
		&BroadcastResponse{}: 2, &BroadcastResult{}: 1,
		&PublishResponse{}: 2, &PublishResult{}: 2,
	} {
		if got := message.ProtoReflect().Descriptor().Fields().Len(); got != count {
			t.Errorf("%T has %d fields, expected %d; review EncodeBroadcast", message, got, count)
		}
	}
}

func TestBroadcastJSONMatchesGeneric(t *testing.T) {
	encoder := NewJSONResponseEncoder()
	success := &PublishResponse{Result: &PublishResult{}}
	failure := &PublishResponse{Error: &Error{Code: 100, Message: "retry <later> \u2028", Temporary: true}}
	tests := []struct {
		name  string
		reply *BroadcastResponse
	}{
		{name: "nil"},
		{name: "missing-result", reply: &BroadcastResponse{}},
		{name: "nil-responses", reply: broadcastJSONReply()},
		{name: "empty-responses", reply: broadcastJSONReply([]*PublishResponse{}...)},
		{name: "mixed", reply: broadcastJSONReply(success, nil, &PublishResponse{}, failure, success)},
		{name: "broadcast-error", reply: &BroadcastResponse{Error: failure.Error}},
		{name: "broadcast-error-with-result", reply: &BroadcastResponse{Error: failure.Error, Result: broadcastJSONSuccesses(1).Result}},
		{name: "publish-error", reply: broadcastJSONReply(failure)},
		{name: "history", reply: broadcastJSONReply(
			&PublishResponse{Result: &PublishResult{Offset: 18446744073709551615, Epoch: "epoch <one> \u2029"}},
			&PublishResponse{Result: &PublishResult{Offset: 1}},
			&PublishResponse{Result: &PublishResult{Epoch: "epoch"}},
		)},
		{name: "success-1", reply: broadcastJSONSuccesses(1)},
		{name: "success-1000", reply: broadcastJSONSuccesses(1000)},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			want, err := json.Marshal(tc.reply)
			if err != nil {
				t.Fatalf("json.Marshal: %v", err)
			}
			got, err := encoder.EncodeBroadcast(tc.reply)
			if err != nil {
				t.Fatalf("EncodeBroadcast: %v", err)
			}
			if !bytes.Equal(got, want) {
				t.Errorf("EncodeBroadcast = %.200q (%d bytes), want %.200q (%d bytes)", got, len(got), want, len(want))
			}
		})
	}
}

func BenchmarkBroadcastJSONSuccess1000(b *testing.B) {
	reply := broadcastJSONSuccesses(1000)
	encoder := NewJSONResponseEncoder()
	for _, tc := range []struct {
		name   string
		encode func(*BroadcastResponse) ([]byte, error)
	}{
		{name: "generic", encode: func(reply *BroadcastResponse) ([]byte, error) { return json.Marshal(reply) }},
		{name: "candidate", encode: encoder.EncodeBroadcast},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				data, err := tc.encode(reply)
				if err != nil || len(data) == 0 {
					b.Fatalf("%s encoded %d bytes: %v", tc.name, len(data), err)
				}
			}
		})
	}
}
