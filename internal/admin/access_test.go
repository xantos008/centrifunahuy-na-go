// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package admin

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/centrifugal/centrifuge"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
	"github.com/xantos008/centrifunahuy-na-go/internal/api"
	"github.com/xantos008/centrifunahuy-na-go/internal/apiproto"
	"github.com/xantos008/centrifunahuy-na-go/internal/config"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
	"github.com/xantos008/centrifunahuy-na-go/internal/metrics"
	"github.com/xantos008/centrifunahuy-na-go/internal/survey"
)

func TestMain(m *testing.M) {
	if err := metrics.Init(metrics.Config{Registerer: prometheus.NewRegistry()}); err != nil {
		panic(err)
	}
	os.Exit(m.Run())
}

func newAdminTestExecutor(t *testing.T) (*centrifuge.Node, *api.Executor) {
	t.Helper()
	node, err := centrifuge.New(centrifuge.Config{Name: "admin-test"})
	require.NoError(t, err)
	caller := survey.NewCaller(node, false)
	require.NoError(t, node.Run())
	t.Cleanup(func() {
		require.NoError(t, node.Shutdown(context.Background()))
	})

	cfg := config.DefaultConfig()
	cfg.Channel.WithoutNamespace.HistorySize = 4
	cfg.Channel.WithoutNamespace.HistoryTTL = configtypes.Duration(time.Minute)
	container, err := config.NewContainer(cfg)
	require.NoError(t, err)
	return node, api.NewExecutor(node, container, caller, api.ExecutorConfig{Protocol: "admin-test"})
}

func checkAdminInit(t *testing.T, handler http.Handler, path, authorization string, insecure, authenticated bool) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set("Authorization", authorization)
	resp := httptest.NewRecorder()
	handler.ServeHTTP(resp, req)
	require.Equal(t, http.StatusOK, resp.Code)
	require.JSONEq(t, fmt.Sprintf(`{"edition":"oss","insecure":%t,"authenticated":%t}`, insecure, authenticated), resp.Body.String())
}

func requestAdmin(t *testing.T, handler http.Handler, path, authorization, body string, status int) api.LegacyReply {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Authorization", authorization)
	resp := httptest.NewRecorder()
	handler.ServeHTTP(resp, req)
	require.Equal(t, status, resp.Code, "command %s", body)
	var reply api.LegacyReply
	if status == http.StatusOK {
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&reply))
	}
	return reply
}

func TestMountedAdminRoutes(t *testing.T) {
	node, executor := newAdminTestExecutor(t)
	web := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(web, "index.html"), []byte("admin UI fixture"), 0o600))
	for _, prefix := range []string{"", "/ops/"} {
		t.Run("prefix="+prefix, func(t *testing.T) {
			path := strings.TrimRight(prefix, "/")
			cfg := Config{HandlerPrefix: prefix, WebPath: web, Password: "test-password", Secret: "test-secret"}
			for _, tc := range []struct {
				name          string
				role          role
				authenticated bool
				apiStatus     int
			}{
				{"anonymous", roleAnonymous, false, http.StatusUnauthorized},
				{"viewer", roleViewer, true, http.StatusOK},
				{"admin", roleAdmin, true, http.StatusOK},
				{"unrecognized role", role(99), false, http.StatusForbidden},
			} {
				t.Run(tc.name, func(t *testing.T) {
					handler, err := newHandler(node, executor, cfg, func(*http.Request) identity { return identity{role: tc.role} }, nil)
					require.NoError(t, err)
					checkAdminInit(t, handler, path+"/admin/init", "", false, tc.authenticated)
					postAdminPassword(t, handler, path+"/admin/auth", "test-password", http.StatusOK)

					req := httptest.NewRequest(http.MethodGet, path+"/", nil)
					resp := httptest.NewRecorder()
					handler.ServeHTTP(resp, req)
					require.Equal(t, http.StatusOK, resp.Code)
					require.Equal(t, "admin UI fixture", resp.Body.String())

					for _, endpoint := range []string{"/admin/auth", "/admin/api"} {
						req := httptest.NewRequest(http.MethodGet, path+endpoint, nil)
						resp := httptest.NewRecorder()
						handler.ServeHTTP(resp, req)
						require.Equal(t, http.StatusMethodNotAllowed, resp.Code)
					}
					reply := requestAdmin(t, handler, path+"/admin/api", "", `{"id":1,"method":"info"}`, tc.apiStatus)
					if tc.apiStatus == http.StatusOK {
						require.Nil(t, reply.Error)
						require.NotEmpty(t, reply.Result)
					}
					if path != "" {
						requestAdmin(t, handler, "/admin/api", "", `{"method":"info"}`, http.StatusNotFound)
					}
				})
			}
		})
	}
}

// Classify each legacy method explicitly so additions require an authorization review.
var viewerCommandAccess = map[api.CommandMethodType]bool{
	api.Command_PUBLISH:                false,
	api.Command_BROADCAST:              false,
	api.Command_UNSUBSCRIBE:            false,
	api.Command_DISCONNECT:             false,
	api.Command_PRESENCE:               true,
	api.Command_PRESENCE_STATS:         true,
	api.Command_HISTORY:                true,
	api.Command_HISTORY_REMOVE:         false,
	api.Command_CHANNELS:               true,
	api.Command_INFO:                   true,
	api.Command_RPC:                    false,
	api.Command_SUBSCRIBE:              false,
	api.Command_REFRESH:                false,
	api.Command_CONNECTIONS:            true,
	api.Command_UPDATE_USER_STATUS:     false,
	api.Command_GET_USER_STATUS:        true,
	api.Command_DELETE_USER_STATUS:     false,
	api.Command_BLOCK_USER:             false,
	api.Command_UNBLOCK_USER:           false,
	api.Command_REVOKE_TOKEN:           false,
	api.Command_INVALIDATE_USER_TOKENS: false,
	api.Command_DEVICE_REGISTER:        false,
	api.Command_DEVICE_UPDATE:          false,
	api.Command_DEVICE_REMOVE:          false,
	api.Command_DEVICE_LIST:            false,
	api.Command_DEVICE_TOPIC_LIST:      false,
	api.Command_DEVICE_TOPIC_UPDATE:    false,
	api.Command_USER_TOPIC_LIST:        false,
	api.Command_USER_TOPIC_UPDATE:      false,
	api.Command_SEND_PUSH_NOTIFICATION: false,
	api.Command_UPDATE_PUSH_STATUS:     false,
	api.Command_CANCEL_PUSH:            false,
	api.Command_MAP_PUBLISH:            false,
	api.Command_MAP_REMOVE:             false,
	api.Command_MAP_READ_STATE:         true,
	api.Command_MAP_READ_STREAM:        true,
	api.Command_MAP_STATS:              true,
	api.Command_MAP_CLEAR:              false,
	api.Command_SHARED_POLL_PUBLISH:    false,
}

func TestAdminCommandRoleInventory(t *testing.T) {
	node, executor := newAdminTestExecutor(t)
	handler, err := newHandler(node, executor, Config{}, func(r *http.Request) identity {
		switch r.Header.Get("Authorization") {
		case "viewer":
			return identity{role: roleViewer}
		case "admin":
			return identity{role: roleAdmin}
		default:
			return identity{}
		}
	}, nil)
	require.NoError(t, err)
	require.Len(t, viewerCommandAccess, len(api.Command_MethodType_value))
	require.Len(t, viewerCommandAccess, len(api.Command_MethodType_name))
	for name, method := range api.Command_MethodType_value {
		t.Run(name, func(t *testing.T) {
			allowed, reviewed := viewerCommandAccess[api.CommandMethodType(method)]
			require.True(t, reviewed, "classify the legacy method for viewer access")
			require.Equal(t, name, api.Command_MethodType_name[method])
			status := http.StatusForbidden
			if allowed {
				status = http.StatusOK
			}
			for _, encodedMethod := range []string{fmt.Sprint(method), fmt.Sprintf("%q", strings.ToLower(name))} {
				body := fmt.Sprintf(`{"id":1,"method":%s,"params":{"channel":"admin-policy"}}`, encodedMethod)
				requestAdmin(t, handler, "/admin/api", "", body, http.StatusUnauthorized)
				adminReply := requestAdmin(t, handler, "/admin/api", "admin", body, http.StatusOK)
				require.EqualValues(t, 1, adminReply.Id)
				reply := requestAdmin(t, handler, "/admin/api", "viewer", body, status)
				if allowed {
					require.EqualValues(t, 1, reply.Id)
				}
			}
		})
	}
}

func TestUnclassifiedAdminCommands(t *testing.T) {
	node, executor := newAdminTestExecutor(t)
	viewer, err := newHandler(node, executor, Config{}, func(*http.Request) identity { return identity{role: roleViewer} }, nil)
	require.NoError(t, err)
	admin, err := NewHandler(node, executor, Config{Insecure: true})
	require.NoError(t, err)
	for _, body := range []string{
		`{"method":13}`,
		`{"method":999}`,
		`{"method":"send_push_notification"}`,
	} {
		requestAdmin(t, viewer, "/admin/api", "", body, http.StatusForbidden)
		reply := requestAdmin(t, admin, "/admin/api", "", body, http.StatusOK)
		require.EqualValues(t, 104, reply.Error.GetCode())
	}
	for _, handler := range []http.Handler{viewer, admin} {
		requestAdmin(t, handler, "/admin/api", "", `{"method":"new_command"}`, http.StatusBadRequest)
	}
	// The zero method is the legacy publish command.
	requestAdmin(t, viewer, "/admin/api", "", `{"params":{"channel":"admin-policy","data":{"n":2}}}`, http.StatusForbidden)
}

func TestViewerCannotChangePublicationHistory(t *testing.T) {
	node, executor := newAdminTestExecutor(t)
	viewer, err := newHandler(node, executor, Config{}, func(*http.Request) identity { return identity{role: roleViewer} }, nil)
	require.NoError(t, err)
	admin, err := NewHandler(node, executor, Config{Insecure: true})
	require.NoError(t, err)

	const publish = `{"id":1,"method":"publish","params":{"channel":"admin-policy","data":{"n":1}}}`
	const history = `{"id":2,"method":"history","params":{"channel":"admin-policy","limit":-1}}`
	const remove = `{"id":3,"method":"history_remove","params":{"channel":"admin-policy"}}`
	const info = `{"id":4,"method":"info"}`

	checkHistory := func(reply api.LegacyReply, wantCount int) {
		t.Helper()
		require.Nil(t, reply.Error)
		var history apiproto.HistoryResult
		require.NoError(t, json.Unmarshal(reply.Result, &history))
		require.Len(t, history.Publications, wantCount)
	}

	requestAdmin(t, viewer, "/admin/api", "", publish, http.StatusForbidden)
	checkHistory(requestAdmin(t, viewer, "/admin/api", "", history, http.StatusOK), 0)

	// A legacy admin batch still executes in request order.
	req := httptest.NewRequest(http.MethodPost, "/admin/api", strings.NewReader(publish+"\n"+history))
	resp := httptest.NewRecorder()
	admin.ServeHTTP(resp, req)
	require.Equal(t, http.StatusOK, resp.Code)
	decoder := json.NewDecoder(resp.Body)
	var first, second api.LegacyReply
	require.NoError(t, decoder.Decode(&first))
	require.NoError(t, decoder.Decode(&second))
	require.ErrorIs(t, decoder.Decode(&api.LegacyReply{}), io.EOF)
	require.EqualValues(t, 1, first.Id)
	require.Nil(t, first.Error)
	require.EqualValues(t, 2, second.Id)
	checkHistory(second, 1)

	requestAdmin(t, viewer, "/admin/api", "", history+"\n"+remove+"\n"+info, http.StatusForbidden)
	checkHistory(requestAdmin(t, viewer, "/admin/api", "", history, http.StatusOK), 1)
	require.Nil(t, requestAdmin(t, admin, "/admin/api", "", remove, http.StatusOK).Error)
	checkHistory(requestAdmin(t, viewer, "/admin/api", "", history, http.StatusOK), 0)
}

func FuzzViewerCommandAccess(f *testing.F) {
	for method := range viewerCommandAccess {
		f.Add(int32(method))
	}
	f.Add(int32(-1))
	f.Add(int32(13))
	f.Add(int32(999))
	f.Fuzz(func(t *testing.T, method int32) {
		command := api.CommandMethodType(method)
		require.Equal(t, viewerCommandAccess[command], viewerMayRun(command), "viewer access for legacy method %d", method)
	})
}
