// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package admin

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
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
	h := &Handler{mux: http.NewServeMux(), authenticate: func(r *http.Request) identity {
		switch r.Header.Get("Authorization") {
		case "admin":
			return identity{role: roleAdmin}
		case "viewer":
			return identity{role: roleViewer}
		case "csrf":
			return identity{role: roleAdmin, csrfDenied: true}
		default:
			return identity{}
		}
	}}
	h.mountSnapshotRoutes("/ops", inspection{cluster: f, store: f, ttl: 24 * time.Hour}, true)
	const base = "/ops/admin/x/v1"
	request := func(method, path, who, body string, status int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, base+path, strings.NewReader(body))
		r.Header.Set("Authorization", who)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		require.Equal(t, status, w.Code)
		return w
	}
	const body = `{"kind":"connections","label_filter":{"key":"region","cmp":"eq","val":"eu"}}`
	request("POST", "/snapshots", "", body, 401)
	request("POST", "/snapshots", "viewer", body, 403)
	request("POST", "/snapshots", "csrf", body, 403)
	request("POST", "/snapshots", "admin", `{"kind":"all"}`, 400)
	request("POST", "/snapshots", "admin", `{"kind":"channels","unknown":true}`, 400)
	request("POST", "/snapshots", "admin", `{"kind":"connections","label_filter":{"op":"bad"}}`, 400)
	require.Zero(t, f.created)
	w := request("POST", "/snapshots", "admin", body, 201)
	var m adminsnapshot.Meta
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &m))
	require.True(t, m.Partial)
	require.Equal(t, 24*time.Hour, m.ExpiresAt.Sub(m.CreatedAt))
	require.Equal(t, 1, f.created)

	path := "/snapshots/" + m.ID
	request("GET", path, "viewer", "", 200)
	request("GET", path+"/rows", "viewer", "", 200)
	request("GET", path+"/export", "viewer", "", 403)
	request("GET", "/connections/export", "viewer", "", 403)
	request("GET", "/connections", "viewer", "", 200)
	request("GET", "/connections?label_filter=%7B%7D", "admin", "", 400)
	request("GET", "/snapshots/non-id", "admin", "", 400)
	request("GET", "/snapshots/00000000-0000-4000-8000-000000000000", "admin", "", 404)
	request("DELETE", path, "admin", "", 405)

	// List pagination must not skip captures that share their timestamp.
	list := request("GET", "/snapshots?limit=1", "viewer", "", 200)
	var listPage struct {
		Next string `json:"next_cursor"`
	}
	require.NoError(t, json.Unmarshal(list.Body.Bytes(), &listPage))
	require.NotEmpty(t, listPage.Next)
	request("GET", "/snapshots?limit=1&cursor="+listPage.Next, "viewer", "", 200)
	require.Equal(t, m.ID, f.beforeID)
	require.True(t, m.CreatedAt.Equal(f.before))

	for _, path := range []string{path + "/export", "/connections/export"} {
		first := request("GET", path+"?user=test&limit=1", "admin", "", 200)
		require.Contains(t, first.Header().Get("Content-Disposition"), "attachment")
		require.Equal(t, "no-store", first.Header().Get("Cache-Control"))
		var page inspectionPage
		require.NoError(t, json.Unmarshal(first.Body.Bytes(), &page))
		require.Len(t, page.Rows, 1)
		require.NotEmpty(t, page.Next)
		request("GET", path+"?user=test&limit=1&cursor="+url.QueryEscape(page.Next), "admin", "", 200)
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
