// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

//go:build linux || (darwin && !ios)

package app

import (
	"encoding/json"
	"math"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/xantos008/centrifunahuy-na-go/internal/apiproto"
)

func TestAppInfoReportsProcessStats(t *testing.T) {
	a, err := newTestApp(t, `{
		"http_api": {"key": "process-stats-test-key"},
		"usage_stats": {"disabled": true}
	}`)
	require.NoError(t, err)
	require.NoError(t, a.Start())

	url := "http://" + httpAddr(t, a) + "/api/info"
	uid := a.node.ID()
	client := testHTTPClient(t)
	client.Timeout = 2 * time.Second

	// Startup establishes a baseline. The next node heartbeat carries a sample.
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, url, strings.NewReader(`{}`))
		if !assert.NoError(c, err) {
			return
		}
		req.Header.Set("X-API-Key", "process-stats-test-key")
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if !assert.NoError(c, err) {
			return
		}
		defer func() { _ = resp.Body.Close() }()
		if !assert.Equal(c, http.StatusOK, resp.StatusCode) {
			return
		}
		var reply apiproto.InfoResponse
		if !assert.NoError(c, json.NewDecoder(resp.Body).Decode(&reply)) || !assert.Nil(c, reply.GetError()) {
			return
		}
		nodes := reply.GetResult().GetNodes()
		if !assert.Len(c, nodes, 1) || !assert.Equal(c, uid, nodes[0].GetUid()) {
			return
		}
		process := nodes[0].GetProcess()
		if assert.NotNil(c, process, "the running node did not report process stats") {
			assert.Positive(c, process.GetRss())
			cpu := process.GetCpu()
			assert.True(c, cpu >= 0 && !math.IsInf(cpu, 1), "invalid CPU percentage %v", cpu)
		}
	}, 12*time.Second, 100*time.Millisecond)
}
