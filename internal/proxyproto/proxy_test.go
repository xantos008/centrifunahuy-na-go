// Modified by the Cedrazeka authors, 2026. See NOTICE.

package proxyproto

import (
	"encoding/json"
	"testing"

	"github.com/centrifugal/centrifuge"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

func TestMarshalJSON(t *testing.T) {
	msg := &RPCRequest{
		Data: []byte(`{"input": "привет"}`),
	}
	_, err := json.Marshal(msg)
	require.NoError(t, err)
}

func TestMarshalProtobuf(t *testing.T) {
	msg := &RPCRequest{
		Data: []byte(`{"input": "привет"}`),
	}
	_, err := proto.Marshal(msg)
	require.NoError(t, err)
}

func TestDecodeConnectResponseLabels(t *testing.T) {
	tests := []struct {
		name    string
		fields  string
		want    map[string]string
		invalid bool
	}{
		{name: "omitted"},
		{name: "null", fields: `,"labels":null`},
		{name: "empty object", fields: `,"labels":{}`},
		{
			name:   "string values",
			fields: `,"labels":{"tenant":"east","optional":""}`,
			want:   map[string]string{"tenant": "east", "optional": ""},
		},
		{name: "array labels", fields: `,"labels":[]`, invalid: true},
		{name: "string labels", fields: `,"labels":"east"`, invalid: true},
		{name: "number value", fields: `,"labels":{"tenant":42}`, invalid: true},
		{name: "null value", fields: `,"labels":{"tenant":"east","optional":null}`, invalid: true},
	}
	const response = `{"result":{"user":"42","expire_at":123,"info":{"name":"Alice"},
		"b64info":"e30=","data":{"status":"ok"},"b64data":"e30=","channels":["room"],
		"subs":{"room":{"cache_recover":true}},"meta":{"account":"test"},"profile":"mobile"`
	decoder := &JSONDecoder{}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reply, err := decoder.DecodeConnectResponse([]byte(response + tt.fields + "}}"))
			if tt.invalid {
				require.Error(t, err)
				require.Nil(t, reply)
				return
			}

			require.NoError(t, err)
			result := reply.GetResult()
			require.NotNil(t, result)
			require.Equal(t, tt.want, result.Labels)
			require.Equal(t, "42", result.User)
			require.Equal(t, int64(123), result.ExpireAt)
			require.JSONEq(t, `{"name":"Alice"}`, string(result.Info))
			require.Equal(t, "e30=", result.B64Info)
			require.JSONEq(t, `{"status":"ok"}`, string(result.Data))
			require.Equal(t, "e30=", result.B64Data)
			require.Equal(t, []string{"room"}, result.Channels)
			require.True(t, result.Subs["room"].GetCacheRecover())
			require.JSONEq(t, `{"account":"test"}`, string(result.Meta))
			require.Equal(t, "mobile", result.Profile)
		})
	}
}

func TestDecodeSubscribeResponseServerTagsFilter(t *testing.T) {
	decoder := &JSONDecoder{}
	reply, err := decoder.DecodeSubscribeResponse([]byte(`{"result":{"server_tags_filter":{
		"op":"and","nodes":[{"key":"team","cmp":"eq","val":"engineering"},null]
	}}}`))
	require.NoError(t, err)
	require.Equal(t, &centrifuge.FilterNode{
		Op: "and",
		Nodes: []*centrifuge.FilterNode{
			{Key: "team", Cmp: "eq", Val: "engineering"},
			nil,
		},
	}, FilterNodeFromProto(reply.GetResult().GetServerTagsFilter()))

	reply, err = decoder.DecodeSubscribeResponse([]byte(`{"result":{"server_tags_filter":null}}`))
	require.NoError(t, err)
	require.Nil(t, FilterNodeFromProto(reply.GetResult().GetServerTagsFilter()))
}
