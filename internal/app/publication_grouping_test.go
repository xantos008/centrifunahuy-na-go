// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package app

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/xantos008/centrifunahuy-na-go/internal/apiproto"
)

func TestAppPublicationGrouping(t *testing.T) {
	const cfg = `{"client":{"insecure":true},"http_api":{"key":"fixture"},"channel":{
		"namespaces":[{"name":"timed","subscribe_for_client":true,"history_size":10,"history_ttl":"1m",
			"publication_grouping_max_delay":"60ms"},{"name":"solo","publication_grouping_disabled":true}]}}`
	a, err := newTestApp(t, cfg)
	require.NoError(t, err)
	require.NoError(t, a.Start())
	disabled, delay := a.centrifugeNodeConfig().GetPublicationGrouping("solo:room")
	require.True(t, disabled)
	require.Zero(t, delay)
	post := func(method, data string, result any) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://"+httpAddr(t, a)+"/api/"+method, strings.NewReader(data))
		require.NoError(t, err)
		req.Header.Set("X-API-Key", "fixture")
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		require.Equal(t, http.StatusOK, resp.StatusCode)
		require.NoError(t, json.NewDecoder(resp.Body).Decode(result))
	}
	ws := connectBatchingClient(t, a, "timed:room")
	next := channelBatchReplies(t, ws)
	start := time.Now()
	var single apiproto.PublishResponse
	post("publish", `{"channel":"timed:room","data":1}`, &single)
	require.Nil(t, single.Error)
	require.EqualValues(t, 1, single.Result.Offset)
	require.GreaterOrEqual(t, time.Since(start), 60*time.Millisecond)
	require.Equal(t, "1", string(next().GetPush().GetPub().Data))
	var batch apiproto.BatchResponse
	post("batch", `{"parallel":true,"commands":[
		{"publish":{"channel":"timed:room","data":2}},{"publish":{"channel":"timed:room","data":3}},
		{"history":{"channel":"timed:room","limit":-1}},{"publish":{"channel":"timed:room","data":4}}]}`, &batch)
	require.Len(t, batch.Replies, 4)
	for _, r := range batch.Replies {
		require.Nil(t, r.Error)
	}
	require.GreaterOrEqual(t, batch.Replies[2].History.Offset, uint64(3))
	require.GreaterOrEqual(t, len(batch.Replies[2].History.Publications), 3)
	for _, want := range []string{"2", "3", "4"} {
		require.Equal(t, want, string(next().GetPush().GetPub().Data))
	}
}
