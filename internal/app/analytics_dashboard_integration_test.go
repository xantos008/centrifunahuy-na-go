// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.
//go:build integration

package app

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"encoding/csv"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cristalhq/jwt/v5"
	"github.com/rakutentech/jwk-go/jwk"
	"github.com/stretchr/testify/require"

	"github.com/xantos008/centrifunahuy-na-go/internal/adminaudit"
	"github.com/xantos008/centrifunahuy-na-go/internal/analytics"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
)

const analyticsDashboardPrefix = "/ops/admin/x/v1/analytics/"

// The public-client fixture supplies signed viewer and operator claims through
// the same discovery and JWKS endpoints as a deployed identity provider.
func analyticsDashboardOIDC(t *testing.T) (configtypes.AdminOIDC, string, string) {
	t.Helper()
	const clientID = "analytics-console"
	const keyID = "analytics-fixture-key"
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	publicKey := jwk.NewSpecWithID(keyID, &key.PublicKey)
	publicKey.Algorithm, publicKey.Use = "RS256", "sig"
	keys, err := json.Marshal(struct {
		Keys []*jwk.KeySpec `json:"keys"`
	}{[]*jwk.KeySpec{publicKey}})
	require.NoError(t, err)
	idp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		issuer := "http://" + r.Host
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"issuer": issuer, "authorization_endpoint": issuer + "/authorize",
				"token_endpoint": issuer + "/token", "jwks_uri": issuer + "/keys",
				"id_token_signing_alg_values_supported": []string{"RS256"},
			})
		case "/keys":
			_, _ = w.Write(keys)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(idp.Close)
	cfg := configtypes.AdminOIDC{
		Enabled: true, DisplayName: "Analytics test login", Issuer: idp.URL,
		ClientID: clientID, RedirectURI: "http://localhost/ops/oidc",
		AccessCEL: "true", DefaultRole: "viewer",
		Roles: configtypes.AdminOIDCRoles{{Role: "admin", CEL: `claims.sub == "analytics-operator"`}},
	}
	signer, err := jwt.NewSignerRS(jwt.RS256, key)
	require.NoError(t, err)
	bearer := func(subject string) string {
		t.Helper()
		token, err := jwt.NewBuilder(signer, jwt.WithKeyID(keyID)).Build(jwt.RegisteredClaims{
			Issuer: idp.URL, Subject: subject, Audience: []string{clientID},
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
		})
		require.NoError(t, err)
		return "Bearer " + token.String()
	}
	return cfg, bearer("analytics-viewer"), bearer("analytics-operator")
}

func analyticsDashboardRequest(t *testing.T, client *http.Client, address, method, path, auth string, query *analytics.Query, status int) (*http.Response, []byte) {
	t.Helper()
	var body []byte
	if query != nil {
		var err error
		body, err = json.Marshal(query)
		require.NoError(t, err)
	}
	req, err := http.NewRequestWithContext(t.Context(), method, address+path, bytes.NewReader(body))
	require.NoError(t, err)
	req.Header.Set("Authorization", auth)
	if query != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := client.Do(req)
	require.NoError(t, err)
	defer func() { require.NoError(t, resp.Body.Close()) }()
	data, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.Equal(t, status, resp.StatusCode, "%s %s: %s", method, path, data)
	if strings.HasPrefix(path, analyticsDashboardPrefix) {
		require.Equal(t, "no-store", resp.Header.Get("Cache-Control"))
	}
	return resp, data
}

func TestAnalyticsAppDashboard(t *testing.T) {
	ctx, conn, address, db := newAnalyticsDeliveryDB(t)
	proxy, proxied := newAnalyticsNativeProxy(t, address)
	cfg := analyticsDeliveryConfig(proxied, db)
	cfg.Admin.Enabled = true
	cfg.Admin.HandlerPrefix = "/ops/"
	cfg.Admin.Audit.Log.Enabled = true
	oidc, viewer, operator := analyticsDashboardOIDC(t)
	cfg.Admin.OIDC = oidc
	cfg.ClickHouseAnalytics.FlightRecorder.Enabled = true
	cfg.ClickHouseAnalytics.Export.Connections.Enabled = true
	cfg.ClickHouseAnalytics.Export.Subscriptions.Enabled = true
	cfg.ClickHouseAnalytics.Export.Operations.Enabled = true
	cfg.ClickHouseAnalytics.Export.Publications.Enabled = true
	cfg.ClickHouseAnalytics.Export.Operations.TTL = "1 HOUR"

	logs := &logRecorder{}
	configJSON, err := json.Marshal(cfg)
	require.NoError(t, err)
	a, err := newTestApp(t, string(configJSON), logs)
	require.NoError(t, err)
	require.NoError(t, a.Start())
	endpoint := "http://" + httpAddr(t, a)
	httpClient := &http.Client{Timeout: 10 * time.Second}

	const user = "=fixture-analytics-user"
	const client = "console-client"
	now := time.Now().UTC().Truncate(time.Second)
	at := now.Add(-time.Minute)
	ops := db + ".operations"
	require.NoError(t, conn.Exec(ctx, "SYSTEM STOP MERGES "+ops))
	for _, row := range []struct {
		client, user, channel, op, region, scope string
		code                                     uint32
		at                                       time.Time
	}{
		{client, user, "chat:b", "publish", "north", "default", 0, at},
		{client, user, "chat:a", "publish", "north", "default", 0, at},
		{client, user, "chat:a", "subscribe", "south", "default", 109, at.Add(-time.Second)},
		{"second-client", user, "chat:a", "publish", "south", "default", 0, at.Add(-2 * time.Second)},
		{client, "wrong-scope-user", "chat:a", "publish", "north", "private-scope", 0, at},
		{client, user, "chat:expired", "publish", "north", "default", 0, now.Add(-2 * time.Hour)},
	} {
		require.NoError(t, conn.Exec(ctx, "INSERT INTO "+ops+
			" (time, client, user, channel, op, namespace, error, duration, labels, scope)"+
			" VALUES (?, ?, ?, ?, ?, 'chat', ?, 1000, map('region', ?), ?)",
			row.at, row.client, row.user, row.channel, row.op, row.code, row.region, row.scope))
	}
	require.NoError(t, conn.Exec(ctx, "INSERT INTO "+db+".connections"+
		" (time, connected_at, client, user, name, headers, labels) VALUES (?, ?, ?, ?, 'js', map('x-test',['fixture-hidden-header']),map('region','fixture-hidden-label'))",
		at, at.Add(-2*time.Second), client, user))
	require.NoError(t, conn.Exec(ctx, "INSERT INTO "+db+".subscriptions (time, client, user, channel, namespace) VALUES (?, ?, ?, 'chat:a', 'chat')", at, client, user))
	require.NoError(t, conn.Exec(ctx, "INSERT INTO "+db+".publications (time, uid, client, user, channel, namespace) VALUES (?, 'fixture-uid', ?, ?, 'chat:a', 'chat')", at, client, user))

	_, html := analyticsDashboardRequest(t, httpClient, endpoint, http.MethodGet, "/ops/", "", nil, http.StatusOK)
	require.Contains(t, string(html), "Cedrazeka Console")
	parts := strings.SplitN(string(html), `src="./`, 2)
	require.Len(t, parts, 2)
	asset, _, found := strings.Cut(parts[1], `"`)
	require.True(t, found)
	_, script := analyticsDashboardRequest(t, httpClient, endpoint, http.MethodGet, "/ops/"+asset, "", nil, http.StatusOK)
	require.NotEmpty(t, script)

	base := analytics.Query{From: now.Add(-5 * time.Minute), To: now}
	trend := base
	trend.Metric = "operations"
	userQuery := base
	userQuery.User = user
	channelQuery := base
	channelQuery.Channel = "chat:a"
	connectionQuery := base
	connectionQuery.Client = client
	ranks := base
	ranks.Metric, ranks.Order, ranks.Limit = "top_channels_activity", "total", 1
	ranks.Op, ranks.LabelKey, ranks.LabelValue = "publish", "region", "north"
	code := uint32(0)
	ranks.Code = &code

	var deniedExportID string
	for _, test := range []struct {
		view string
		q    *analytics.Query
	}{
		{"capabilities", nil}, {"trends", &trend}, {"leaderboard", &ranks}, {"user", &userQuery},
		{"channel", &channelQuery}, {"connection", &connectionQuery}, {"recorder", &connectionQuery},
		{"export", &connectionQuery},
	} {
		method := http.MethodPost
		if test.q == nil {
			method = http.MethodGet
		}
		analyticsDashboardRequest(t, httpClient, endpoint, method, analyticsDashboardPrefix+test.view, "", test.q, http.StatusUnauthorized)
		status := http.StatusOK
		if test.view == "export" {
			status = http.StatusForbidden
		}
		res, data := analyticsDashboardRequest(t, httpClient, endpoint, method, analyticsDashboardPrefix+test.view, viewer, test.q, status)
		require.NotContains(t, string(data), "wrong-scope-user")
		require.NotContains(t, string(data), "fixture-hidden-header")
		switch test.view {
		case "capabilities":
			require.JSONEq(t, `{"exports":["connections","subscriptions","operations","publications"],"flight_recorder":true}`, string(data))
		case "leaderboard":
			var result analytics.Result
			require.NoError(t, json.Unmarshal(data, &result))
			require.Len(t, result.Ranks, 1)
			require.Equal(t, "chat:a", result.Ranks[0].Name)
			require.EqualValues(t, 1, result.Ranks[0].Total)
			require.True(t, result.Truncated)
		case "export":
			deniedExportID = res.Header.Get("X-Request-ID")
		}
	}

	recorder := func(q analytics.Query) analytics.Result {
		t.Helper()
		_, data := analyticsDashboardRequest(t, httpClient, endpoint, http.MethodPost, analyticsDashboardPrefix+"recorder", viewer, &q, http.StatusOK)
		var result analytics.Result
		require.NoError(t, json.Unmarshal(data, &result))
		return result
	}
	timeline := recorder(connectionQuery)
	require.Len(t, timeline.Events, 3)
	require.Equal(t, timeline.Events, recorder(connectionQuery).Events)
	require.Len(t, recorder(userQuery).Events, 4)

	filtered := connectionQuery
	filtered.Noise = "errors"
	require.Len(t, recorder(filtered).Events, 1)
	require.EqualValues(t, 109, recorder(filtered).Events[0].Error)

	export := connectionQuery
	export.From = now.Add(-3 * time.Hour)
	export.Limit = 1
	res, data := analyticsDashboardRequest(t, httpClient, endpoint, http.MethodPost, analyticsDashboardPrefix+"export", operator, &export, http.StatusOK)
	require.Equal(t, "true", res.Header.Get("X-Analytics-Truncated"))
	require.Equal(t, "true", res.Header.Get("X-Analytics-Partial"))
	require.Equal(t, `attachment; filename="analytics-flight-recorder.csv"`, res.Header.Get("Content-Disposition"))
	rows, err := csv.NewReader(bytes.NewReader(data)).ReadAll()
	require.NoError(t, err)
	require.Len(t, rows, 2)
	require.Equal(t, "user", rows[0][2])
	require.Equal(t, "'"+user, rows[1][2])
	exportID := res.Header.Get("X-Request-ID")
	require.NotEmpty(t, exportID)
	require.NotEmpty(t, deniedExportID)
	require.Eventually(t, func() bool {
		results := map[string]string{}
		for line := range strings.SplitSeq(logs.String(), "\n") {
			var entry adminaudit.Event
			if json.Unmarshal([]byte(line), &entry) == nil && entry.Action == "analytics.export" {
				results[entry.RequestID] = entry.Result
			}
		}
		return results[exportID] == "partial" && results[deniedExportID] == "denied"
	}, time.Second, 10*time.Millisecond)
	require.NotContains(t, logs.String(), user)
	require.NotContains(t, logs.String(), "fixture-hidden-header")
	require.NotContains(t, logs.String(), operator)

	invalid := connectionQuery
	invalid.Limit = 1000000
	analyticsDashboardRequest(t, httpClient, endpoint, http.MethodPost, analyticsDashboardPrefix+"recorder", operator, &invalid, http.StatusBadRequest)
	proxy.setMode(analyticsRefuse)
	analyticsDashboardRequest(t, httpClient, endpoint, http.MethodPost, analyticsDashboardPrefix+"trends", viewer, &trend, http.StatusServiceUnavailable)
	proxy.setMode(analyticsForward)
	analyticsDashboardRequest(t, httpClient, endpoint, http.MethodPost, analyticsDashboardPrefix+"trends", viewer, &trend, http.StatusOK)

	a.Close()
	strictConfig := cfg
	strictConfig.ClickHouseAnalytics.SuppressFields = []string{"user", "labels", "headers"}
	strict := startAnalyticsDeliveryApp(t, strictConfig)
	strictEndpoint := "http://" + httpAddr(t, strict)
	_, data = analyticsDashboardRequest(t, httpClient, strictEndpoint, http.MethodPost, analyticsDashboardPrefix+"connection", operator, &connectionQuery, http.StatusOK)
	var strictResult analytics.Result
	require.NoError(t, json.Unmarshal(data, &strictResult))
	require.Len(t, strictResult.Profiles, 1)
	require.Empty(t, strictResult.Profiles[0].User)
	require.Empty(t, strictResult.Profiles[0].Labels)
	require.NotContains(t, string(data), "fixture-hidden-header")
	_, data = analyticsDashboardRequest(t, httpClient, strictEndpoint, http.MethodPost, analyticsDashboardPrefix+"export", operator, &connectionQuery, http.StatusOK)
	rows, err = csv.NewReader(bytes.NewReader(data)).ReadAll()
	require.NoError(t, err)
	require.Len(t, rows, 4)
	for _, row := range rows[1:] {
		require.Empty(t, row[2])
	}
	hidden := trend
	hidden.User = user
	analyticsDashboardRequest(t, httpClient, strictEndpoint, http.MethodPost, analyticsDashboardPrefix+"trends", operator, &hidden, http.StatusBadRequest)
	hidden.User, hidden.Metric, hidden.LabelKey = "", "connections_by_label", "region"
	analyticsDashboardRequest(t, httpClient, strictEndpoint, http.MethodPost, analyticsDashboardPrefix+"trends", operator, &hidden, http.StatusNotFound)
	strict.Close()

	cfg.ClickHouseAnalytics.FlightRecorder.Enabled = false
	cfg.ClickHouseAnalytics.Export.Connections.Enabled = false
	cfg.ClickHouseAnalytics.Export.Subscriptions.Enabled = false
	cfg.ClickHouseAnalytics.Export.Publications.Enabled = false
	disabled := startAnalyticsDeliveryApp(t, cfg)
	disabledEndpoint := "http://" + httpAddr(t, disabled)
	_, data = analyticsDashboardRequest(t, httpClient, disabledEndpoint, http.MethodPost, analyticsDashboardPrefix+"connection", operator, &connectionQuery, http.StatusOK)
	var drilldown analytics.Result
	require.NoError(t, json.Unmarshal(data, &drilldown))
	require.EqualValues(t, 3, drilldown.Summary["operations"])
	require.Len(t, drilldown.Events, 1)
	require.EqualValues(t, 109, drilldown.Events[0].Error)
	analyticsDashboardRequest(t, httpClient, disabledEndpoint, http.MethodPost, analyticsDashboardPrefix+"recorder", operator, &connectionQuery, http.StatusNotFound)
	analyticsDashboardRequest(t, httpClient, disabledEndpoint, http.MethodPost, analyticsDashboardPrefix+"export", operator, &connectionQuery, http.StatusNotFound)
	trend.Metric = "publications_by_source"
	analyticsDashboardRequest(t, httpClient, disabledEndpoint, http.MethodPost, analyticsDashboardPrefix+"trends", operator, &trend, http.StatusNotFound)
}
