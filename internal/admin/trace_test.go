// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package admin

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/xantos008/centrifunahuy-na-go/internal/admintrace"
	"github.com/xantos008/centrifunahuy-na-go/internal/middleware"
)

const (
	testTraceKey     = "fixture-trace-key"
	testTraceSecret  = "fixture-trace-token-secret"
	testTraceRequest = `{"type":"channel","entity":"fixture-trace-channel"}`
)

func traceTestHub(t *testing.T, handler *Handler) *admintrace.Hub {
	t.Helper()
	hub := admintrace.New()
	t.Cleanup(hub.Close)
	handler.MountTrace(hub)
	return hub
}

func traceTestResponse(t *testing.T, client *http.Client, req *http.Request, expectedStatus int) *http.Response {
	t.Helper()
	resp, err := client.Do(req)
	require.NoError(t, err)
	t.Cleanup(func() { _ = resp.Body.Close() })
	require.Equal(t, expectedStatus, resp.StatusCode)
	return resp
}

func traceTestRequest(t *testing.T, endpoint, body string) *http.Request {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, endpoint, strings.NewReader(body))
	require.NoError(t, err)
	return req
}

func TestMountedTraceAccessAndValidation(t *testing.T) {
	node, executor := newAdminTestExecutor(t)
	cfg := Config{HandlerPrefix: "/ops/", Secret: testTraceSecret, Password: "fixture-admin-password", APIKey: testTraceKey}
	cfg.Audit.Log.Enabled = true
	processLog := captureAuditProcessLog(t, "error")
	handler, err := NewHandler(node, executor, cfg)
	require.NoError(t, err)
	traceTestHub(t, handler)
	server := httptest.NewServer(middleware.LogRequest(handler))
	t.Cleanup(server.Close)
	client := server.Client()
	client.Timeout = 5 * time.Second
	endpoint := server.URL + "/ops/admin/trace"

	form := url.Values{"password": {cfg.Password}}
	login := traceTestRequest(t, server.URL+"/ops/admin/auth", form.Encode())
	login.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	loginResp := traceTestResponse(t, client, login, http.StatusOK)
	var credentials struct{ Token string }
	require.NoError(t, json.NewDecoder(loginResp.Body).Decode(&credentials))
	require.NotEmpty(t, credentials.Token)

	for _, tc := range []struct {
		name, body, key, authorization string
		status                         int
	}{
		{name: "anonymous", body: testTraceRequest, status: http.StatusUnauthorized},
		{name: "wrong key overrides token", body: testTraceRequest, key: "fixture-wrong-key", authorization: "token " + credentials.Token, status: http.StatusUnauthorized},
		{name: "token", body: testTraceRequest, authorization: "token " + credentials.Token, status: http.StatusOK},
		{name: "key", body: testTraceRequest, key: testTraceKey, status: http.StatusOK},
		{name: "wrong kind", body: `{"type":"connection","entity":"fixture"}`, key: testTraceKey, status: http.StatusBadRequest},
		{name: "missing entity", body: `{"type":"channel"}`, key: testTraceKey, status: http.StatusBadRequest},
		{name: "unknown field", body: `{"type":"user","entity":"fixture","token":"fixture-request-token"}`, key: testTraceKey, status: http.StatusBadRequest},
		{name: "invalid filter", body: `{"type":"user","entity":"fixture","filter":"???"}`, key: testTraceKey, status: http.StatusBadRequest},
		{name: "trailing object", body: testTraceRequest + `{}`, key: testTraceKey, status: http.StatusBadRequest},
		{name: "oversize", body: testTraceRequest + strings.Repeat(" ", traceBodyLimit), key: testTraceKey, status: http.StatusBadRequest},
		{name: "negative limit", body: `{"type":"user","entity":"fixture","limit":-1}`, key: testTraceKey, status: http.StatusBadRequest},
		{name: "excessive duration", body: `{"type":"user","entity":"fixture","duration_seconds":3601}`, key: testTraceKey, status: http.StatusBadRequest},
		{name: "excessive sample interval", body: `{"type":"user","entity":"fixture","sample_every":1001}`, key: testTraceKey, status: http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := traceTestRequest(t, endpoint, tc.body)
			if tc.key != "" {
				req.Header.Set("X-API-Key", tc.key)
			}
			if tc.authorization != "" {
				req.Header.Set("Authorization", tc.authorization)
			}
			resp := traceTestResponse(t, client, req, tc.status)
			require.Equal(t, "no-store", resp.Header.Get("Cache-Control"))
			if tc.status == http.StatusOK {
				require.Equal(t, traceMediaType, resp.Header.Get("Content-Type"))
			}
		})
	}

	wrongMethod := traceTestRequest(t, endpoint, testTraceRequest)
	wrongMethod.Method = http.MethodGet
	require.Equal(t, http.MethodPost, traceTestResponse(t, client, wrongMethod, http.StatusMethodNotAllowed).Header.Get("Allow"))
	duplicateKey := traceTestRequest(t, endpoint, testTraceRequest)
	duplicateKey.Header.Add("X-API-Key", testTraceKey)
	duplicateKey.Header.Add("X-API-Key", testTraceKey)
	traceTestResponse(t, client, duplicateKey, http.StatusUnauthorized)
	commands := traceTestRequest(t, server.URL+"/ops/admin/api", testOIDCPublish)
	commands.Header.Set("X-API-Key", testTraceKey)
	traceTestResponse(t, client, commands, http.StatusUnauthorized)

	log := processLog()
	for _, value := range []string{testTraceKey, testTraceSecret, credentials.Token, "fixture-wrong-key", "fixture-request-token", "fixture-trace-channel"} {
		require.NotContains(t, log, value)
	}
	events := readProcessAuditRecords(t, log)
	require.Len(t, events, 16)
	require.Equal(t, "login", events[0].Action)
	require.Equal(t, traceAction, events[1].Action)
	require.Equal(t, "denied", events[1].Result)
	require.Equal(t, "password", events[3].Auth)
	require.Equal(t, "ok", events[3].Result)
	require.Equal(t, "api_key", events[4].Actor)
	require.Equal(t, "api_key", events[4].Auth)
	require.Equal(t, "admin", events[4].Role)
	require.Equal(t, "ok", events[4].Result)
}

func TestMountedTraceOIDCSession(t *testing.T) {
	provider := newTestOIDCProvider(t)
	cfg := provider.confidentialConfig()
	node, executor := newAdminTestExecutor(t)
	handler, err := newOIDCHandler(node, executor, cfg, provider.server.Client(), nil)
	require.NoError(t, err)
	traceTestHub(t, handler)
	admin := completeOIDCLogin(t, handler, provider)
	adminSession := readOIDCSession(t, handler, admin, "admin")
	provider.setIdentity(func(claims *testOIDCClaims) { claims.Groups = []string{"readers"} })
	viewer := completeOIDCLogin(t, handler, provider)
	viewerSession := readOIDCSession(t, handler, viewer, "viewer")

	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)
	client := server.Client()
	client.Timeout = 5 * time.Second
	for _, tc := range []struct {
		name   string
		cookie *http.Cookie
		csrf   string
		status int
	}{
		{"missing CSRF", admin, "", http.StatusForbidden},
		{"viewer", viewer, viewerSession.CSRFToken, http.StatusForbidden},
		{"admin", admin, adminSession.CSRFToken, http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := traceTestRequest(t, server.URL+"/ops/admin/trace", testTraceRequest)
			req.AddCookie(tc.cookie)
			req.Header.Set("X-CSRF-Token", tc.csrf)
			traceTestResponse(t, client, req, tc.status)
		})
	}
}

func TestMountedTraceCapacity(t *testing.T) {
	node, executor := newAdminTestExecutor(t)
	handler, err := NewHandler(node, executor, Config{Insecure: true})
	require.NoError(t, err)
	hub := traceTestHub(t, handler)
	for range 128 {
		_, err = hub.Subscribe("channel", "fixture-trace-channel", "")
		if err != nil {
			break
		}
	}
	require.ErrorIs(t, err, admintrace.ErrCapacity)
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	client := server.Client()
	client.Timeout = 5 * time.Second
	endpoint := server.URL + "/admin/trace"
	traceTestResponse(t, client, traceTestRequest(t, endpoint, testTraceRequest), http.StatusTooManyRequests)
	hub.Close()
	traceTestResponse(t, client, traceTestRequest(t, endpoint, testTraceRequest), http.StatusServiceUnavailable)
}

func TestMountedTraceStreamsUntilLimit(t *testing.T) {
	node, executor := newAdminTestExecutor(t)
	handler, err := NewHandler(node, executor, Config{Insecure: true})
	require.NoError(t, err)
	hub := traceTestHub(t, handler)
	server := httptest.NewUnstartedServer(handler)
	server.Config.WriteTimeout = 500 * time.Millisecond
	server.Start()
	t.Cleanup(server.Close)
	client := server.Client()
	client.Timeout = 5 * time.Second
	const body = `{"type":"user","entity":"fixture","filter":"event.type == 'publish'","limit":2,"sample_every":2}`
	resp := traceTestResponse(t, client, traceTestRequest(t, server.URL+"/admin/trace", body), http.StatusOK)
	// An idle trace must outlive the ordinary HTTP request write timeout.
	time.Sleep(2 * server.Config.WriteTimeout)
	for id := range uint32(9) {
		event := admintrace.Event{Type: "publish", Direction: "out", User: "fixture", ID: id + 1}
		if id%2 == 0 {
			event.Type = "subscribe"
		}
		hub.Emit(event)
	}
	lines := bufio.NewScanner(resp.Body)
	for _, id := range []uint32{2, 6} {
		require.True(t, lines.Scan())
		var event admintrace.Event
		require.NoError(t, json.Unmarshal(lines.Bytes(), &event))
		require.Equal(t, id, event.ID)
		require.Equal(t, "publish", event.Type)
	}
	require.False(t, lines.Scan())
	require.NoError(t, lines.Err())
}

func TestMountedTraceTermination(t *testing.T) {
	for _, how := range []string{"client cancellation", "hub shutdown", "duration"} {
		t.Run(how, func(t *testing.T) {
			node, executor := newAdminTestExecutor(t)
			handler, err := NewHandler(node, executor, Config{Insecure: true})
			require.NoError(t, err)
			hub := traceTestHub(t, handler)
			done := make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				defer close(done)
				handler.ServeHTTP(w, r)
			}))
			t.Cleanup(server.Close)
			client := server.Client()
			client.Timeout = 5 * time.Second
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			body := testTraceRequest
			if how == "duration" {
				body = `{"type":"channel","entity":"fixture-trace-channel","duration_seconds":1}`
			}
			req := traceTestRequest(t, server.URL+"/admin/trace", body).WithContext(ctx)
			resp := traceTestResponse(t, client, req, http.StatusOK)
			switch how {
			case "client cancellation":
				cancel()
			case "hub shutdown":
				hub.Close()
			}
			select {
			case <-done:
			case <-time.After(4 * time.Second):
				t.Fatal("trace handler did not return")
			}
			if how != "client cancellation" {
				data, err := io.ReadAll(resp.Body)
				require.NoError(t, err)
				require.Empty(t, data)
			}
		})
	}
}

func FuzzDecodeTraceRequest(f *testing.F) {
	f.Add([]byte(testTraceRequest))
	f.Add([]byte(`{"type":"user","entity":"fixture","limit":1,"duration_seconds":1,"sample_every":1}`))
	f.Add([]byte(`{"type":"channel","entity":"fixture","filter":[1]}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		body := http.MaxBytesReader(nil, io.NopCloser(bytes.NewReader(data)), traceBodyLimit)
		req, valid := decodeTraceRequest(body)
		if valid {
			require.Contains(t, []string{"user", "channel"}, req.Type)
			require.NotEmpty(t, req.Entity)
			require.Positive(t, req.SampleEvery)
			require.LessOrEqual(t, len(data), traceBodyLimit)
		}
	})
}
