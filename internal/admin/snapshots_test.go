// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package admin

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/xantos008/centrifunahuy-na-go/internal/adminsnapshot"
)

type snapshotFixture struct {
	meta     adminsnapshot.Meta
	created  int
	before   time.Time
	beforeID string
	page     adminsnapshot.Page
}

func (f *snapshotFixture) Gather(_ context.Context, _ adminsnapshot.Meta, _ adminsnapshot.Request) ([]string, []string, error) {
	f.created++
	return []string{"a", "b"}, []string{"a"}, nil
}
func (f *snapshotFixture) Save(_ context.Context, m adminsnapshot.Meta) error { f.meta = m; return nil }
func (f *snapshotFixture) Get(_ context.Context, id string) (adminsnapshot.Meta, error) {
	if id != f.meta.ID {
		return adminsnapshot.Meta{}, adminsnapshot.ErrNotFound
	}
	return f.meta, nil
}
func (f *snapshotFixture) List(_ context.Context, before time.Time, id string, limit int) ([]adminsnapshot.Meta, error) {
	f.before, f.beforeID = before, id
	if !before.IsZero() {
		return nil, nil
	}
	earlier := f.meta
	earlier.ID = "00000000-0000-4000-8000-000000000001"
	return []adminsnapshot.Meta{f.meta, earlier}, nil
}
func (f *snapshotFixture) Rows(_ context.Context, _ adminsnapshot.Meta, p adminsnapshot.Page) ([]adminsnapshot.Row, error) {
	f.page = p
	if p.AfterKey != "" {
		return []adminsnapshot.Row{{Key: "second", Node: "a"}}, nil
	}
	return []adminsnapshot.Row{{Key: "first", Node: "a"}, {Key: "second", Node: "a"}}, nil
}
func (f *snapshotFixture) Live(ctx context.Context, _ adminsnapshot.Request, p adminsnapshot.Page) ([]adminsnapshot.Row, []string, []string, error) {
	rows, _ := f.Rows(ctx, f.meta, p)
	return rows, []string{"a", "b"}, []string{"a"}, nil
}

func TestInspectionRoutes(t *testing.T) {
	f := &snapshotFixture{}
	provider := newTestOIDCProvider(t)
	node, executor := newAdminTestExecutor(t)
	h, err := newOIDCHandler(node, executor, provider.confidentialConfig(), provider.server.Client(), nil)
	require.NoError(t, err)
	h.mountSnapshotRoutes(testOIDCPrefix, inspection{cluster: f, store: f, ttl: 24 * time.Hour}, true)
	admin := completeOIDCLogin(t, h, provider)
	adminSession := readOIDCSession(t, h, admin, "admin")
	provider.setIdentity(func(claims *testOIDCClaims) { claims.Groups = []string{"readers"} })
	viewer := completeOIDCLogin(t, h, provider)
	viewerSession := readOIDCSession(t, h, viewer, "viewer")
	credentials := map[string]struct {
		cookie []*http.Cookie
		csrf   string
	}{
		"anonymous": {},
		"viewer":    {[]*http.Cookie{viewer}, viewerSession.CSRFToken},
		"admin":     {[]*http.Cookie{admin}, adminSession.CSRFToken},
		"no CSRF":   {[]*http.Cookie{admin}, ""},
	}
	request := func(t *testing.T, method, path, who, body string, status int) *http.Response {
		t.Helper()
		credential, known := credentials[who]
		require.True(t, known, "unknown test identity %q", who)
		resp := oidcRequest(t, h, method, testOIDCPrefix+"/admin/x/v1"+path, body, credential.csrf, credential.cookie...)
		require.Equal(t, status, resp.StatusCode, "%s %s as %s", method, path, who)
		return resp
	}
	const body = `{"kind":"connections","label_filter":{"key":"region","cmp":"eq","val":"eu"}}`
	request(t, "POST", "/snapshots", "anonymous", body, 401)
	request(t, "POST", "/snapshots", "viewer", body, 403)
	request(t, "POST", "/snapshots", "no CSRF", body, 403)
	request(t, "POST", "/snapshots", "admin", `{"kind":"all"}`, 400)
	request(t, "POST", "/snapshots", "admin", `{"kind":"channels","unknown":true}`, 400)
	request(t, "POST", "/snapshots", "admin", `{"kind":"connections","label_filter":{"op":"bad"}}`, 400)
	require.Zero(t, f.created)
	resp := request(t, "POST", "/snapshots", "admin", body, 201)
	var m adminsnapshot.Meta
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&m))
	require.True(t, m.Partial)
	require.Equal(t, 24*time.Hour, m.ExpiresAt.Sub(m.CreatedAt))
	require.Equal(t, 1, f.created)

	path := "/snapshots/" + m.ID
	for _, route := range []struct {
		name         string
		path         string
		viewerStatus int
	}{
		{"snapshot list", "/snapshots?limit=1", http.StatusOK},
		{"snapshot metadata", path, http.StatusOK},
		{"snapshot rows", path + "/rows?limit=1", http.StatusOK},
		{"snapshot export", path + "/export?limit=1", http.StatusForbidden},
		{"live connections", "/connections?limit=1", http.StatusOK},
		{"live connections export", "/connections/export?limit=1", http.StatusForbidden},
	} {
		t.Run(route.name, func(t *testing.T) {
			for _, actor := range []struct {
				role   string
				status int
			}{
				{"anonymous", http.StatusUnauthorized},
				{"viewer", route.viewerStatus},
				{"admin", http.StatusOK},
			} {
				response := request(t, "GET", route.path, actor.role, "", actor.status)
				require.Equal(t, "no-store", response.Header.Get("Cache-Control"))
			}
		})
	}
	request(t, "GET", "/connections?label_filter=%7B%7D", "admin", "", 400)
	request(t, "GET", "/snapshots/non-id", "admin", "", 400)
	request(t, "GET", "/snapshots/00000000-0000-4000-8000-000000000000", "admin", "", 404)
	request(t, "DELETE", path, "admin", "", 405)

	// List pagination must not skip captures that share their timestamp.
	list := request(t, "GET", "/snapshots?limit=1", "viewer", "", 200)
	var listPage struct {
		Next string `json:"next_cursor"`
	}
	require.NoError(t, json.NewDecoder(list.Body).Decode(&listPage))
	require.NotEmpty(t, listPage.Next)
	request(t, "GET", "/snapshots?limit=1&cursor="+url.QueryEscape(listPage.Next), "viewer", "", 200)
	require.Equal(t, m.ID, f.beforeID)
	require.True(t, m.CreatedAt.Equal(f.before))

	for _, route := range []struct {
		path   string
		role   string
		export bool
	}{
		{path + "/rows", "viewer", false},
		{"/connections", "viewer", false},
		{path + "/export", "admin", true},
		{"/connections/export", "admin", true},
	} {
		first := request(t, "GET", route.path+"?user=test&limit=1", route.role, "", 200)
		if route.export {
			require.Contains(t, first.Header.Get("Content-Disposition"), "attachment")
		}
		require.Equal(t, "no-store", first.Header.Get("Cache-Control"))
		var page inspectionPage
		require.NoError(t, json.NewDecoder(first.Body).Decode(&page))
		require.Len(t, page.Rows, 1)
		require.NotEmpty(t, page.Next)
		next := route.path + "?user=test&limit=1&cursor=" + url.QueryEscape(page.Next)
		if route.export {
			request(t, "GET", next, "viewer", "", 403)
		}
		request(t, "GET", next, route.role, "", 200)
		require.Equal(t, adminsnapshot.Page{AfterNode: "a", AfterKey: "first", User: "test", Limit: 2}, f.page)
	}
}

func FuzzInspectionPage(f *testing.F) {
	for _, s := range []string{"", "cursor=" + rowCursor("node", "namespace:room"), "limit=0", "limit=500&limit=1", "label_filter=%00", "user=%zz"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, q string) {
		p, err := parseInspectionQuery(q, false, true)
		if err != nil {
			return
		}
		require.GreaterOrEqual(t, p.page.Limit, 1)
		require.LessOrEqual(t, p.page.Limit, 500)
		require.Equal(t, p.page.AfterNode == "", p.page.AfterKey == "")
	})
}
