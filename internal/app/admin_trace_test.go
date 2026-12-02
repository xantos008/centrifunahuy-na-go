// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package app

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/xantos008/centrifunahuy-na-go/internal/admintrace"
)

func TestAppChannelTraceIncludesOutgoingPublication(t *testing.T) {
	cfg := strings.Replace(testConfig, "{", `{"admin":{"enabled":true,"external":true,"handler_prefix":"/ops","api_key":"local-trace-test"},`, 1)
	a, err := newTestApp(t, cfg)
	require.NoError(t, err)
	require.NoError(t, a.Start())
	addr := httpAddr(t, a)
	stream := connectUniHTTPStream(t, addr, "user", "room")
	defer func() { _ = stream.Close() }()

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+addr+"/ops/admin/trace", strings.NewReader(`{"type":"channel","entity":"room","limit":1}`))
	require.NoError(t, err)
	req.Header.Set("X-API-Key", "local-trace-test")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	_, err = a.node.Publish("room", []byte(`{"secret":"fixture only"}`))
	require.NoError(t, err)
	require.Equal(t, "room", stream.next(t).Channel)
	reader := bufio.NewScanner(resp.Body)
	require.True(t, reader.Scan(), "trace read: %v", reader.Err())
	require.NotContains(t, reader.Text(), "secret")
	var frame admintrace.Event
	require.NoError(t, json.Unmarshal(reader.Bytes(), &frame))
	require.Equal(t, "push_publication", frame.Type)
	require.Equal(t, "out", frame.Direction)
	require.Equal(t, "room", frame.Channel)
	require.Equal(t, "user", frame.User)
	require.Equal(t, a.node.ID(), frame.Node)
	require.False(t, reader.Scan())
	require.NoError(t, reader.Err())
}
