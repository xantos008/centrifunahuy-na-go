// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package app

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/centrifugal/protocol"
	"github.com/stretchr/testify/require"
)

const latestPollKey = "quote"

func latestPollValue(version int) string {
	return fmt.Sprintf(`{"label":%q,"version":%d}`, strings.Repeat("метео", 128), version)
}

func newLatestPollApp(t *testing.T, versionless, keepLatest bool) (*App, *atomic.Int64, *atomic.Int32) {
	t.Helper()
	var calls atomic.Int64
	var current atomic.Int32
	current.Store(1)
	mode, interval := "versioned", "1h"
	if versionless {
		mode, interval = "versionless", "50ms"
	}
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		version := current.Load()
		wireVersion := version
		if versionless {
			wireVersion = 0
		}
		_, _ = fmt.Fprintf(w, `{"result":{"items":[{"key":%q,"version":%d,"data":%s}]}}`, latestPollKey, wireVersion, latestPollValue(int(version)))
	}))
	t.Cleanup(backend.Close)
	a, err := newTestApp(t, fmt.Sprintf(`{
		"client":{"token":{"hmac_secret_key":"test-key"}},
		"http_server":{"address":"127.0.0.1"},
		"http_api":{"key":"api-key"},
		"channel":{"proxy":{"shared_poll_refresh":{"endpoint":%q}},
			"namespaces":[{"name":"poll","subscription_type":"shared_poll","allow_subscribe_for_client":true,
				"allowed_delta_types":["fossil"],
				"shared_poll":{"mode":%q,"refresh_interval":%q,"keep_latest_data":%t,"publish_enabled":%t}}]},
		"shared_poll":{"hmac_secret_key":"test-poll"},
		"usage_stats":{"disabled":true}
	}`, backend.URL, mode, interval, keepLatest, !versionless))
	require.NoError(t, err)
	require.NoError(t, a.Start())
	return a, &calls, &current
}

func subscribeLatestPollClient(t *testing.T, a *App, format, channel, delta string) *bandwidthDeltaClient {
	t.Helper()
	c := connectBandwidthDelta(t, a, format)
	r := c.command(t, &protocol.Command{Id: 2, Subscribe: &protocol.SubscribeRequest{Channel: channel, Type: 4, Delta: delta}}).GetSubscribe()
	require.NotNil(t, r)
	require.EqualValues(t, 4, r.GetType())
	require.Equal(t, delta == "fossil", r.GetDelta())
	return c
}

func trackLatestPollClient(t *testing.T, c *bandwidthDeltaClient, channel string, id uint32, version uint64) []*protocol.Publication {
	t.Helper()
	mac := hmac.New(sha256.New, []byte("test-poll"))
	_, _ = fmt.Fprintf(mac, "1\x000\x00user\x00%s\x00%x", channel, sha256.Sum256([]byte(latestPollKey)))
	res := c.command(t, &protocol.Command{Id: id, SubRefresh: &protocol.SubRefreshRequest{
		Type: 1, Channel: channel, Track: []*protocol.TrackBatch{{
			Signature: fmt.Sprintf("1:0:%x", mac.Sum(nil)),
			Items:     []*protocol.KeyedItem{{Key: latestPollKey, Version: version}},
		}},
	}}).GetSubRefresh()
	require.NotNil(t, res)
	return res.GetItems()
}

func TestAppSharedPollLatestData(t *testing.T) {
	for _, format := range []string{"json", "protobuf"} {
		t.Run(format, func(t *testing.T) {
			a, backendCalls, _ := newLatestPollApp(t, false, true)
			const channel = "poll:cache"
			value1, value2, value3 := latestPollValue(1), latestPollValue(2), `{"short":true}`

			legacy := subscribeLatestPollClient(t, a, format, channel, "")
			require.Empty(t, trackLatestPollClient(t, legacy, channel, 3, 0))
			requireBandwidthDeltaPublication(t, legacy, channel, latestPollKey, nil, []byte(value1), false, false)
			calls := backendCalls.Load()

			fossil := subscribeLatestPollClient(t, a, format, channel, "fossil")
			cached := trackLatestPollClient(t, fossil, channel, 3, 0)
			require.Len(t, cached, 1)
			require.Equal(t, latestPollKey, cached[0].GetKey())
			require.EqualValues(t, 1, cached[0].GetVersion())
			require.False(t, cached[0].GetDelta())
			data := string(cached[0].GetData())
			if fossil.json {
				require.NoError(t, json.Unmarshal(cached[0].GetData(), &data))
			}
			require.Equal(t, value1, data)
			require.Empty(t, trackLatestPollClient(t, legacy, channel, 4, 1))

			publish := func(version int, data string) {
				t.Helper()
				namespaceMetricAPI(t, a, "shared_poll_publish", fmt.Sprintf(`{"channel":%q,"key":%q,"version":%d,"data":%s}`, channel, latestPollKey, version, data))
			}
			publish(2, value2)
			requireBandwidthDeltaPublication(t, legacy, channel, latestPollKey, nil, []byte(value2), false, false)
			requireBandwidthDeltaPublication(t, fossil, channel, latestPollKey, []byte(value1), []byte(value2), true, true)
			require.Less(t, fossil.lastMessageBytes, legacy.lastMessageBytes)
			t.Logf("version 2 WebSocket payload: full %d bytes, Fossil %d bytes", legacy.lastMessageBytes, fossil.lastMessageBytes)
			publish(3, value3)
			requireBandwidthDeltaPublication(t, fossil, channel, latestPollKey, nil, []byte(value3), true, false)
			require.Equal(t, calls, backendCalls.Load(), "warm track and direct writes should use the existing state")
		})
	}
}

func TestAppSharedPollLatestDataFallback(t *testing.T) {
	for _, versionless := range []bool{false, true} {
		t.Run(fmt.Sprintf("versionless=%t", versionless), func(t *testing.T) {
			a, _, current := newLatestPollApp(t, versionless, versionless)
			const channel = "poll:fallback"
			first := subscribeLatestPollClient(t, a, "json", channel, "fossil")
			require.Empty(t, trackLatestPollClient(t, first, channel, 3, 0))
			base, next := []byte(latestPollValue(1)), []byte(latestPollValue(2))
			requireBandwidthDeltaPublication(t, first, channel, latestPollKey, nil, base, true, false)
			second := subscribeLatestPollClient(t, a, "json", channel, "fossil")
			require.Empty(t, trackLatestPollClient(t, second, channel, 3, 0))
			requireBandwidthDeltaPublication(t, second, channel, latestPollKey, nil, base, true, false)

			if versionless {
				current.Store(2)
			} else {
				namespaceMetricAPI(t, a, "shared_poll_publish", fmt.Sprintf(`{"channel":%q,"key":%q,"version":2,"data":%s}`, channel, latestPollKey, next))
			}
			requireBandwidthDeltaPublication(t, first, channel, latestPollKey, base, next, true, versionless)
			requireBandwidthDeltaPublication(t, second, channel, latestPollKey, base, next, true, versionless)
		})
	}
}

func TestAppSharedPollLatestDataJavaScript(t *testing.T) {
	sdk := os.Getenv("TEST_CENTRIFUGE_JS_PACKAGE")
	if sdk == "" {
		t.Skip("set TEST_CENTRIFUGE_JS_PACKAGE to an extracted centrifuge npm package directory")
	}
	sdk, err := filepath.Abs(sdk)
	require.NoError(t, err)
	a, calls, _ := newLatestPollApp(t, false, true)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, "node", "../../test/compat/javascript/shared-poll-latest-data.cjs",
		sdk, httpAddr(t, a), hmacToken(t, "test-key", "")).CombinedOutput()
	require.NoError(t, err, "%s", output)
	require.EqualValues(t, 1, calls.Load())
}
