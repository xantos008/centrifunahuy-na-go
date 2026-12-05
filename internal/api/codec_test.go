// Modified by the Cedrazeka authors, 2026. See NOTICE.

package api

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/xantos008/centrifunahuy-na-go/internal/apiproto"
)

func TestHistoryJSONWireParity(t *testing.T) {
	var handler Handler
	for _, response := range []*apiproto.HistoryResponse{
		nil,
		{},
		{Error: &apiproto.Error{Code: 100, Message: "error <&>"}},
		{Result: &apiproto.HistoryResult{
			Epoch:  "generation",
			Offset: 9007199254740993,
			Publications: []*apiproto.Publication{
				nil,
				{Offset: 1, Data: apiproto.Raw(`{"name":"<>&\u2028","name":null,"n":9007199254740993}`)},
				{Offset: 2, Data: apiproto.Raw("null")},
			},
		}},
	} {
		recorder := httptest.NewRecorder()
		want, err := responseEncoder.EncodeHistory(response)
		require.NoError(t, err)
		require.NoError(t, handler.writeHistoryJSON(recorder, response))
		require.Equal(t, "application/json", recorder.Header().Get("Content-Type"))
		require.Equal(t, want, recorder.Body.Bytes())
	}

	recorder := httptest.NewRecorder()
	err := handler.writeHistoryJSON(recorder, &apiproto.HistoryResponse{
		Result: &apiproto.HistoryResult{Publications: []*apiproto.Publication{{Data: apiproto.Raw("{")}}},
	})
	require.Error(t, err)
	require.Empty(t, recorder.Header())
	require.Empty(t, recorder.Body.Bytes())
}

func TestLegacyJSONReplyEncoding(t *testing.T) {
	var encoder JSONReplyEncoder
	replies := []*LegacyReply{
		{Id: 1, Result: apiproto.Raw(`{"v":"<>&","v":[ null ]}`)},
		{Id: 2, Error: &apiproto.Error{Code: 100, Message: "error <&>"}},
		nil,
	}
	want := make([][]byte, 0, len(replies))
	for _, reply := range replies {
		b, err := json.Marshal(reply)
		require.NoError(t, err)
		want = append(want, b)
		require.NoError(t, encoder.Encode(reply))
	}
	got := encoder.Finish()
	require.Equal(t, bytes.Join(want, []byte("\n")), got)
	encoder.Reset()
	require.Empty(t, encoder.Finish())
	require.Error(t, encoder.Encode(&LegacyReply{Result: apiproto.Raw("{")}))
	require.Empty(t, encoder.Finish())
	require.NoError(t, encoder.Encode(&LegacyReply{Id: 42}))
	require.Equal(t, []byte(`{"id":42}`), encoder.Finish())
	require.Equal(t, bytes.Join(want, []byte("\n")), got)
}
