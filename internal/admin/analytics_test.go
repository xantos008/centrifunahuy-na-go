// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package admin

import (
	"bytes"
	"context"
	"encoding/csv"
	jsonv2 "encoding/json/v2"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/xantos008/centrifunahuy-na-go/internal/analytics"
)

type analyticsReaderFunc func(context.Context, string, analytics.Query) (analytics.Result, error)

func (f analyticsReaderFunc) Query(ctx context.Context, view string, query analytics.Query) (analytics.Result, error) {
	return f(ctx, view, query)
}

const (
	analyticsTestPath  = testOIDCPrefix + "/admin/x/v1/analytics/"
	analyticsTestQuery = `{"from":"2026-12-01T10:00:00Z","to":"2026-12-01T10:10:00Z","user":"private-user","limit":100}`
)

func TestMountedAdminAnalyticsRolesAndAudit(t *testing.T) {
	processLog := captureAuditProcessLog(t, "error")
	provider := newTestOIDCProvider(t)
	cfg := provider.confidentialConfig()
	cfg.Audit.Log.Enabled = true
	node, executor := newAdminTestExecutor(t)
	h, err := newOIDCHandler(node, executor, cfg, provider.server.Client(), nil)
	require.NoError(t, err)

	adminCookie := completeOIDCLogin(t, h, provider)
	adminSession := readOIDCSession(t, h, adminCookie, "admin")
	provider.setIdentity(func(claims *testOIDCClaims) { claims.Groups = []string{"readers"} })
	viewerCookie := completeOIDCLogin(t, h, provider)
	viewerSession := readOIDCSession(t, h, viewerCookie, "viewer")

	var gotViews []string
	h.MountAnalytics(analyticsReaderFunc(func(_ context.Context, view string, query analytics.Query) (analytics.Result, error) {
		require.Equal(t, "private-user", query.User)
		require.Equal(t, 100, query.Limit)
		require.Equal(t, 10*time.Minute, query.To.Sub(query.From))
		gotViews = append(gotViews, view)
		return analytics.Result{Partial: view == "export", Events: []analytics.Event{{
			Time: query.From, User: query.User, Channel: " \u200b=1+1", Client: "fixture,client", Node: "\tserver",
			Op: "connect", Duration: 125,
		}}}, nil
	}), []string{"operations"}, true)

	t.Run("capabilities require authentication and allow viewers", func(t *testing.T) {
		path := analyticsTestPath + "capabilities"
		resp := oidcRequest(t, h, http.MethodGet, path, "", "")
		require.Equal(t, http.StatusUnauthorized, resp.StatusCode)
		require.NoError(t, resp.Body.Close())
		resp = oidcRequest(t, h, http.MethodGet, path, "", "", viewerCookie)
		require.Equal(t, http.StatusOK, resp.StatusCode)
		require.Equal(t, "no-store", resp.Header.Get("Cache-Control"))
		body, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		require.NoError(t, resp.Body.Close())
		require.JSONEq(t, `{"exports":["operations"],"flight_recorder":true}`, string(body))
	})

	t.Run("cookie csrf and export permissions", func(t *testing.T) {
		post := func(view, csrf string, cookie *http.Cookie, status int) *http.Response {
			t.Helper()
			resp := oidcRequest(t, h, http.MethodPost, analyticsTestPath+view, analyticsTestQuery, csrf, cookie)
			require.Equal(t, status, resp.StatusCode)
			t.Cleanup(func() { _ = resp.Body.Close() })
			return resp
		}
		post("recorder", "", viewerCookie, http.StatusForbidden)
		post("trends", "wrong", adminCookie, http.StatusForbidden)
		post("export", viewerSession.CSRFToken, viewerCookie, http.StatusForbidden)
		for _, view := range []string{"trends", "leaderboard", "user", "channel", "connection", "recorder"} {
			post(view, viewerSession.CSRFToken, viewerCookie, http.StatusOK)
		}
		resp := post("export", adminSession.CSRFToken, adminCookie, http.StatusOK)
		require.Equal(t, "text/csv; charset=utf-8", resp.Header.Get("Content-Type"))
		require.Equal(t, `attachment; filename="analytics-flight-recorder.csv"`, resp.Header.Get("Content-Disposition"))
		require.Equal(t, "true", resp.Header.Get("X-Analytics-Partial"))
		require.Equal(t, "false", resp.Header.Get("X-Analytics-Truncated"))
		rows, err := csv.NewReader(resp.Body).ReadAll()
		require.NoError(t, err)
		require.Equal(t, [][]string{
			{"time", "client", "user", "channel", "op", "method", "namespace", "node", "error", "disconnect", "duration_ns"},
			{"2026-12-01T10:00:00Z", "fixture,client", "private-user", "' \u200b=1+1", "connect", "", "", "'\tserver", "0", "0", "125"},
		}, rows)
	})

	require.Equal(t, []string{"trends", "leaderboard", "user", "channel", "connection", "recorder", "export"}, gotViews)
	transcript := processLog()
	for _, private := range []string{"private-user", "fixture,client", "2026-12-01T10:00:00Z", viewerSession.CSRFToken, adminSession.CSRFToken} {
		require.NotContains(t, transcript, private)
	}
	var records []string
	for _, event := range readProcessAuditRecords(t, transcript) {
		if strings.HasPrefix(event.Action, "analytics.") {
			records = append(records, event.Action+"/"+event.Role+"/"+event.Result)
		}
	}
	require.Equal(t, []string{
		"analytics.capabilities/anonymous/denied", "analytics.capabilities/viewer/ok",
		"analytics.recorder/viewer/denied", "analytics.trends/admin/denied", "analytics.export/viewer/denied",
		"analytics.trends/viewer/ok", "analytics.leaderboard/viewer/ok", "analytics.user/viewer/ok",
		"analytics.channel/viewer/ok", "analytics.connection/viewer/ok", "analytics.recorder/viewer/ok",
		"analytics.export/admin/partial",
	}, records)
}

func TestMountedAdminAnalyticsLimits(t *testing.T) {
	processLog := captureAuditProcessLog(t, "error")
	cfg := Config{Insecure: true}
	cfg.Audit.Log.Enabled = true
	h, err := NewHandler(nil, nil, cfg)
	require.NoError(t, err)
	var queries int
	readerErr := analytics.ErrInvalidQuery
	reader := analyticsReaderFunc(func(_ context.Context, _ string, _ analytics.Query) (analytics.Result, error) {
		queries++
		return analytics.Result{}, readerErr
	})
	h.MountAnalytics(reader, []string{"operations"}, false)
	path := "/admin/x/v1/analytics/"
	for _, tc := range []struct {
		method, view, body string
		want               int
	}{
		{http.MethodGet, "trends", "", http.StatusMethodNotAllowed},
		{http.MethodPost, "capabilities", "", http.StatusMethodNotAllowed},
		{http.MethodPost, "trends?user=private-url", "{}", http.StatusBadRequest},
		{http.MethodPost, "trends", `{"private": 1}`, http.StatusBadRequest},
		{http.MethodPost, "trends", `{"limit":1,"limit":2}`, http.StatusBadRequest},
		{http.MethodPost, "trends", `{"Limit":1}`, http.StatusBadRequest},
		{http.MethodPost, "trends", `{} {}`, http.StatusBadRequest},
		{http.MethodPost, "trends", `{"user":12}`, http.StatusBadRequest},
		{http.MethodPost, "trends", `{"from":"yesterday"}`, http.StatusBadRequest},
		{http.MethodPost, "trends", `null`, http.StatusBadRequest},
		{http.MethodPost, "trends", `{"user":"` + string([]byte{0xff}) + `"}`, http.StatusBadRequest},
		{http.MethodPost, "trends", "{}" + strings.Repeat(" ", analyticsBodyLimit), http.StatusRequestEntityTooLarge},
		{http.MethodPost, "recorder", analyticsTestQuery, http.StatusNotFound},
		{http.MethodPost, "export", analyticsTestQuery, http.StatusNotFound},
	} {
		resp := auditRequest(t, h, tc.method, path+tc.view, "", tc.body)
		require.Equal(t, tc.want, resp.StatusCode, "%s %s", tc.method, tc.view)
		require.NoError(t, resp.Body.Close())
	}
	require.Zero(t, queries)

	for _, tc := range []struct {
		err  error
		want int
	}{
		{analytics.ErrInvalidQuery, http.StatusBadRequest},
		{analytics.ErrExportDisabled, http.StatusNotFound},
		{analytics.ErrQueryBusy, http.StatusTooManyRequests},
		{errors.New("private-storage-error"), http.StatusServiceUnavailable},
	} {
		readerErr = tc.err
		resp := auditRequest(t, h, http.MethodPost, path+"trends", "", analyticsTestQuery)
		require.Equal(t, tc.want, resp.StatusCode)
		b, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		require.Empty(t, b)
		require.NoError(t, resp.Body.Close())
	}
	require.Equal(t, 4, queries)
	transcript := processLog()
	for _, private := range []string{"private-storage-error", "private-url", "private-user"} {
		require.NotContains(t, transcript, private)
	}
	records := readProcessAuditRecords(t, transcript)
	require.Len(t, records, 18)
	for _, record := range records {
		require.True(t, strings.HasPrefix(record.Action, "analytics."))
		require.Equal(t, "error", record.Result)
	}

	disabled, err := NewHandler(nil, nil, Config{Insecure: true})
	require.NoError(t, err)
	disabled.MountAnalytics(nil, nil, false)
	resp := auditRequest(t, disabled, http.MethodGet, path+"capabilities", "", "")
	require.Equal(t, http.StatusNotFound, resp.StatusCode)
	require.NoError(t, resp.Body.Close())
}

func TestAnalyticsCSVTruncatesAtRowBoundary(t *testing.T) {
	events := make([]analytics.Event, analyticsCSVRows+1)
	body, truncated, err := encodeAnalyticsCSV(events)
	require.NoError(t, err)
	require.True(t, truncated)
	rows, err := csv.NewReader(strings.NewReader(string(body))).ReadAll()
	require.NoError(t, err)
	require.Len(t, rows, analyticsCSVRows+1)

	events = []analytics.Event{{User: "preserved"}, {User: strings.Repeat(`"`, analyticsCSVLimit/2)}}
	body, truncated, err = encodeAnalyticsCSV(events)
	require.NoError(t, err)
	require.True(t, truncated)
	require.LessOrEqual(t, len(body), analyticsCSVLimit)
	rows, err = csv.NewReader(strings.NewReader(string(body))).ReadAll()
	require.NoError(t, err)
	require.Len(t, rows, 2)
	require.Equal(t, "preserved", rows[1][2])
}

func FuzzDecodeAnalyticsQuery(f *testing.F) {
	f.Add(analyticsTestQuery)
	f.Add(`{"user":"first","user":"second"}`)
	f.Add(`{"namespace":null}`)
	f.Fuzz(func(t *testing.T, input string) {
		if len(input) > analyticsBodyLimit {
			t.Skip()
		}
		query, err := decodeAnalyticsQuery(strings.NewReader(input))
		if err != nil {
			return
		}
		encoded, err := jsonv2.Marshal(query)
		require.NoError(t, err)
		decoded, err := decodeAnalyticsQuery(bytes.NewReader(encoded))
		require.NoError(t, err)
		require.Equal(t, query, decoded)
	})
}
