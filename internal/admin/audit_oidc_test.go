// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package admin

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/xantos008/centrifunahuy-na-go/internal/adminaudit"
	"github.com/xantos008/centrifunahuy-na-go/internal/apiproto"
)

func TestMountedOIDCViewerAudit(t *testing.T) {
	processLog := captureAuditProcessLog(t, "error")
	provider := newTestOIDCProvider(t)
	cfg := provider.config()
	cfg.Audit.Log.Enabled = true
	node, executor := newAdminTestExecutor(t)
	handler, err := newOIDCHandler(node, executor, cfg, provider.server.Client(), nil)
	require.NoError(t, err)

	claims := provider.claims(testOIDCAudience)
	claims.Subject = "fixture-verified-viewer"
	claims.Groups = []string{"readers"}
	token := provider.accessToken(t, claims, provider.signer)
	auth := "Bearer " + token
	login := auditRequest(t, handler, http.MethodGet, testOIDCSession, auth, "")
	require.Equal(t, http.StatusOK, login.StatusCode)
	denied := auditRequest(t, handler, http.MethodPost, testOIDCAPI, auth, auditReadHistory+"\n"+auditPublish)
	require.Equal(t, http.StatusForbidden, denied.StatusCode)

	history := requestAdmin(t, handler, testOIDCAPI, auth, auditReadHistory, http.StatusOK)
	require.Nil(t, history.Error)
	var publications apiproto.HistoryResult
	require.NoError(t, json.Unmarshal(history.Result, &publications))
	require.Empty(t, publications.Publications)

	unverified := provider.claims("fixture-other-audience")
	unverified.Subject = "fixture-unverified-subject"
	unverifiedToken := provider.accessToken(t, unverified, provider.signer)
	rejected := auditRequest(t, handler, http.MethodGet, testOIDCSession, "Bearer "+unverifiedToken, "")
	require.Equal(t, http.StatusUnauthorized, rejected.StatusCode)

	transcript := processLog()
	require.NotContains(t, transcript, token)
	require.NotContains(t, transcript, unverifiedToken)
	require.NotContains(t, transcript, unverified.Subject)
	require.NotContains(t, transcript, auditPayload)
	records := readProcessAuditRecords(t, transcript)
	require.Len(t, records, 3)
	require.Equal(t, "login", records[0].Action)
	require.Equal(t, "ok", records[0].Result)
	require.Equal(t, "api.publish", records[1].Action)
	require.Equal(t, "denied", records[1].Result)
	require.Equal(t, "audit-channel", records[1].Channel)
	requestID := denied.Header.Get("X-Request-ID")
	require.NotEmpty(t, requestID)
	require.Equal(t, requestID, records[1].RequestID)
	for _, record := range records[:2] {
		require.Equal(t, claims.Subject, record.Actor)
		require.Equal(t, "oidc", record.Auth)
		require.Equal(t, "viewer", record.Role)
	}
	require.Equal(t, "login", records[2].Action)
	require.Equal(t, "denied", records[2].Result)
	require.Equal(t, "anonymous", records[2].Actor)
}

func TestAuditLoginDeniedByOIDCPolicy(t *testing.T) {
	processLog := captureAuditProcessLog(t, "error")
	provider := newTestOIDCProvider(t)
	cfg := provider.config()
	cfg.Audit.Log.Enabled = true
	h, err := newOIDCHandler(nil, nil, cfg, provider.server.Client(), nil)
	require.NoError(t, err)
	claims := provider.claims(testOIDCAudience)
	claims.Allowed = false
	token := provider.accessToken(t, claims, provider.signer)
	resp := auditRequest(t, h, http.MethodGet, testOIDCSession, "Bearer "+token, "")
	require.Equal(t, http.StatusUnauthorized, resp.StatusCode)
	events := readProcessAuditRecords(t, processLog())
	require.Len(t, events, 1)
	require.Equal(t, claims.Subject, events[0].Actor)
	require.Equal(t, "anonymous", events[0].Role)
	require.Equal(t, "denied", events[0].Result)
}

func TestMountedOIDCSessionAudit(t *testing.T) {
	processLog := captureAuditProcessLog(t, "error")
	provider := newTestOIDCProvider(t)
	cfg := provider.confidentialConfig()
	cfg.Audit.Log.Enabled = true
	node, executor := newAdminTestExecutor(t)
	handler, err := newOIDCHandler(node, executor, cfg, provider.server.Client(), nil)
	require.NoError(t, err)

	cookie := completeOIDCLogin(t, handler, provider)
	session := readOIDCSession(t, handler, cookie, "admin")
	resp := oidcRequest(t, handler, http.MethodPost, testOIDCAPI, auditPublish, session.CSRFToken, cookie)
	require.Nil(t, decodeOIDCCommandReply(t, resp).Error)

	transcript := processLog()
	for _, sensitive := range []string{provider.idToken(), cfg.OIDC.ClientSecret, session.CSRFToken, cookie.Value, auditPayload} {
		require.NotContains(t, transcript, sensitive)
	}
	records := readProcessAuditRecords(t, transcript)
	require.Len(t, records, 2)
	require.Equal(t, "login", records[0].Action)
	require.Equal(t, "api.publish", records[1].Action)
	require.Equal(t, "audit-channel", records[1].Channel)
	require.Equal(t, resp.Header.Get("X-Request-ID"), records[1].RequestID)
	for _, record := range records {
		require.Equal(t, "fixture-operator", record.Actor)
		require.Equal(t, "oidc", record.Auth)
		require.Equal(t, "admin", record.Role)
		require.Equal(t, "ok", record.Result)
	}
}

func TestMountedAuditExport(t *testing.T) {
	processLog := captureAuditProcessLog(t, "error")
	provider := newTestOIDCProvider(t)
	cfg := provider.config()
	cfg.Audit.Log.Enabled = true
	cfg.Audit.PostgreSQL.Enabled = true
	node, executor := newAdminTestExecutor(t)

	row := adminaudit.Row{
		ID: 42,
		Event: adminaudit.Event{
			Time: time.Date(2026, 12, 1, 21, 0, 0, 0, time.UTC), RequestID: "fixture-request",
			Action: "api.publish", Actor: "fixture-operator", Auth: "oidc", Role: "admin",
			IP: auditCallerIP, Channel: "audit-channel", Result: "ok",
		},
	}
	second := row
	second.ID++
	store := &auditTestStore{rows: []adminaudit.Row{row, second}, lastID: second.ID}
	handler, err := newOIDCHandler(node, executor, cfg, provider.server.Client(), store)
	require.NoError(t, err)

	claims := provider.claims(testOIDCAudience)
	admin := "Bearer " + provider.accessToken(t, claims, provider.signer)
	claims.Subject = "fixture-verified-viewer"
	claims.Groups = []string{"readers"}
	viewer := "Bearer " + provider.accessToken(t, claims, provider.signer)
	path := testOIDCPrefix + auditExport
	query := "?after=41&limit=1&actor=fixture-operator&action=api.publish"

	resp := auditRequest(t, handler, http.MethodGet, auditExport, admin, "")
	require.Equal(t, http.StatusNotFound, resp.StatusCode)
	resp = auditRequest(t, handler, http.MethodGet, path+query, "", "")
	require.Equal(t, http.StatusUnauthorized, resp.StatusCode)
	resp = auditRequest(t, handler, http.MethodGet, path+query, viewer, "")
	require.Equal(t, http.StatusForbidden, resp.StatusCode)
	resp = auditRequest(t, handler, http.MethodPost, path+query, admin, "")
	require.Equal(t, http.StatusMethodNotAllowed, resp.StatusCode)
	require.Empty(t, store.filters)

	for _, invalid := range []string{"?after=-1", "?limit=0", "?limit=501", "?after=invalid"} {
		resp = auditRequest(t, handler, http.MethodGet, path+invalid, admin, "")
		require.Equal(t, http.StatusBadRequest, resp.StatusCode)
	}
	require.Empty(t, store.filters)
	resp = auditRequest(t, handler, http.MethodGet, path+query, admin, "")
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Equal(t, "no-store", resp.Header.Get("Cache-Control"))
	require.Equal(t, []adminaudit.Filter{{After: 41, Through: 43, Limit: 1, Actor: "fixture-operator", Action: "api.publish"}}, store.filters)
	var page struct {
		Events    []adminaudit.Row `json:"events"`
		NextAfter int64            `json:"next_after"`
		Through   int64            `json:"through"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&page))
	require.Equal(t, []adminaudit.Row{row}, page.Events)
	require.Equal(t, row.ID, page.NextAfter)
	require.Equal(t, second.ID, page.Through)
	requestID := resp.Header.Get("X-Request-ID")
	require.NotEmpty(t, requestID)
	require.NotEmpty(t, store.events)
	event := store.events[len(store.events)-1]
	require.Equal(t, requestID, event.RequestID)
	require.Equal(t, "audit.export", event.Action)
	require.Equal(t, "ok", event.Result)
	require.Equal(t, "fixture-operator", event.Actor)

	// A later append is outside the export's original upper bound.
	later := second
	later.ID++
	store.rows = append(store.rows, later)
	store.lastID = later.ID
	resp = auditRequest(t, handler, http.MethodGet, path+"?after=42&through=43", admin, "")
	require.Equal(t, http.StatusOK, resp.StatusCode)
	page.Events, page.NextAfter = nil, 0
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&page))
	require.Equal(t, []adminaudit.Row{second}, page.Events)
	require.Zero(t, page.NextAfter)
	require.Equal(t, second.ID, page.Through)

	resp = auditRequest(t, handler, http.MethodGet, path+"?after=43&through=43", admin, "")
	require.Equal(t, http.StatusOK, resp.StatusCode)
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.JSONEq(t, `{"events":[],"through":43}`, string(body))
	require.Len(t, store.filters, 3)
	require.Equal(t, adminaudit.Filter{After: 42, Through: 43, Limit: 100}, store.filters[1])
	require.Equal(t, adminaudit.Filter{After: 43, Through: 43, Limit: 100}, store.filters[2])
	require.Equal(t, 1, store.lastIDCalls)

	const sensitive = "fixture-sensitive-postgres-read-error"
	store.listErr = errors.New(sensitive)
	resp = auditRequest(t, handler, http.MethodGet, path, admin, "")
	require.Equal(t, http.StatusServiceUnavailable, resp.StatusCode)
	body, err = io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.NotContains(t, string(body), sensitive)
	require.NotContains(t, processLog(), sensitive)
	event = store.events[len(store.events)-1]
	require.Equal(t, resp.Header.Get("X-Request-ID"), event.RequestID)
	require.Equal(t, "audit.export", event.Action)
	require.Equal(t, "error", event.Result)
}
