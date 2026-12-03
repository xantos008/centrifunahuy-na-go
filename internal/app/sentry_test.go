// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package app

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rs/zerolog/log"
	"github.com/stretchr/testify/require"
)

func TestAppSentryEnvelope(t *testing.T) {
	type envelope struct{ path, auth, contentType, body string }
	received := make(chan envelope, 4)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		received <- envelope{r.URL.Path, r.Header.Get("X-Sentry-Auth"), r.Header.Get("Content-Type"), string(body)}
		http.Error(w, "private-receiver-details", http.StatusBadRequest)
	}))
	t.Cleanup(server.Close)
	dsn := strings.Replace(server.URL, "://", "://test-public-key@", 1) + "/relay/123"
	logFile := filepath.Join(t.TempDir(), "server.log")
	a, err := newTestApp(t, fmt.Sprintf(`{"log":{"level":"warn","file":%q},"sentry":{"enabled":true,"dsn":%q,"environment":"local-test"},"usage_stats":{"disabled":true}}`, logFile, dsn))
	require.NoError(t, err)
	require.NoError(t, a.Start())
	log.Warn().Msg("private-warning-message")
	log.Error().Err(errors.New("private-request-token")).Str("user", "private-user").Str("channel", "private-channel").Msg("private-log-message")
	a.Close()
	require.Len(t, received, 1)
	e := <-received
	require.Equal(t, "/relay/api/123/envelope/", e.path)
	require.Equal(t, "application/x-sentry-envelope", e.contentType)
	require.Contains(t, e.auth, "sentry_key=test-public-key")
	require.NotContains(t, e.body, "private-")
	require.NotContains(t, e.body, logFile)
	scan := bufio.NewScanner(strings.NewReader(e.body))
	var header, item, event map[string]any
	for _, v := range []*map[string]any{&header, &item, &event} {
		require.True(t, scan.Scan())
		require.NoError(t, json.Unmarshal(scan.Bytes(), v))
	}
	require.False(t, scan.Scan())
	require.NoError(t, scan.Err())
	require.Equal(t, "event", item["type"])
	require.Equal(t, header["event_id"], event["event_id"])
	require.Len(t, event["event_id"], 32)
	require.Equal(t, "error", event["level"])
	require.Equal(t, "local-test", event["environment"])
	require.Contains(t, event["message"], "internal/app.TestAppSentryEnvelope:")
	for _, k := range []string{"request", "contexts", "server_name", "extra", "breadcrumbs", "exception", "threads", "modules"} {
		require.NotContains(t, event, k)
	}
	logData, err := os.ReadFile(logFile)
	require.NoError(t, err)
	require.NotContains(t, string(logData), "test-public-key")
	require.NotContains(t, string(logData), "private-receiver-details")
}

func TestAppSentryDisabled(t *testing.T) {
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { requests.Add(1); w.WriteHeader(http.StatusAccepted) }))
	t.Cleanup(server.Close)
	dsn := strings.Replace(server.URL, "://", "://test-public-key@", 1) + "/123"
	t.Setenv("SENTRY_DSN", dsn)
	for _, cfg := range []string{`{}`, fmt.Sprintf(`{"sentry":{"enabled":false,"dsn":%q}}`, dsn), fmt.Sprintf(`{"sentry":{"enabled":true,"dsn":%q,"sample_rate":0}}`, dsn)} {
		a, err := newTestApp(t, cfg)
		require.NoError(t, err)
		log.Error().Msg("simulated server error")
		a.Close()
	}
	require.Zero(t, requests.Load())
}

func TestAppSentryStalledReceiver(t *testing.T) {
	started := make(chan struct{})
	disconnected := make(chan struct{})
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		close(started)
		select {
		case <-r.Context().Done():
			close(disconnected)
		case <-release:
		}
	}))
	t.Cleanup(server.Close)
	t.Cleanup(func() { close(release) })
	dsn := strings.Replace(server.URL, "://", "://test-public-key@", 1) + "/123"
	a, err := newTestApp(t, fmt.Sprintf(`{"shutdown":{"timeout":"500ms"},"sentry":{"enabled":true,"dsn":%q},"usage_stats":{"disabled":true}}`, dsn))
	require.NoError(t, err)
	require.NoError(t, a.Start())
	log.Error().Msg("simulated error")
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("receiver got no envelope")
	}
	before := time.Now()
	a.Close()
	require.Less(t, time.Since(before), time.Second)
	select {
	case <-disconnected:
	case <-time.After(time.Second):
		t.Fatal("shutdown left HTTP export running")
	}
}
