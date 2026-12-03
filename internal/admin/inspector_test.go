// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/centrifugal/centrifuge"
	"github.com/centrifugal/protocol"
	"github.com/cristalhq/jwt/v5"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/xantos008/centrifunahuy-na-go/internal/adminsnapshot"
	"github.com/xantos008/centrifunahuy-na-go/internal/api"
	"github.com/xantos008/centrifunahuy-na-go/internal/client"
	"github.com/xantos008/centrifunahuy-na-go/internal/config"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
	"github.com/xantos008/centrifunahuy-na-go/internal/jwtverify"
	"github.com/xantos008/centrifunahuy-na-go/internal/pro/revocation"
	"github.com/xantos008/centrifunahuy-na-go/internal/pro/userstatus"
	"github.com/xantos008/centrifunahuy-na-go/internal/survey"
	"github.com/xantos008/centrifunahuy-na-go/internal/tools"
)

type inspectorStatusStore struct {
	api.UserStatusStore
}

func (s inspectorStatusStore) Get(_ context.Context, users []string) ([]userstatus.Status, error) {
	return []userstatus.Status{{User: users[0], Active: 120, Online: 180, State: "inspector-private-status"}}, nil
}

func TestMountedInspector(t *testing.T) {
	const (
		route   = "/ops/admin/x/v1/inspect"
		command = "/ops/admin/api"
		channel = "/rooms/blue+green"
		mapName = "settings:blue"
		user    = "ella+qa&team"
		secret  = "inspector-admin-secret"
		private = "inspector-private-"
	)
	cfg := config.DefaultConfig()
	cfg.Admin.HandlerPrefix = "/ops/"
	cfg.Admin.Secret = secret
	cfg.Admin.Audit.Log.Enabled = true
	cfg.Admin.Audit.PostgreSQL.Enabled = true
	cfg.Database.Enabled = true
	cfg.Database.PostgreSQL.DSN = "postgres://localhost:5432/inspector"
	cfg.Connections.Enabled = true
	cfg.UserBlock.Enabled = true
	cfg.UserTokensInvalidate.Enabled = true
	cfg.UserStatus.Enabled = true
	cfg.Channel.Patterns = true
	cfg.Channel.Namespaces = configtypes.ChannelNamespaces{
		{Name: "rooms", ChannelOptions: configtypes.ChannelOptions{
			Pattern: "/rooms/:id", Presence: true, HistorySize: 10, HistoryTTL: configtypes.Duration(time.Minute),
			SubscribeCEL: `user == "inspector-private-expression"`,
		}},
		{Name: "settings", ChannelOptions: configtypes.ChannelOptions{
			SubscriptionType: "map", Map: configtypes.MapConfig{Mode: "ephemeral", KeyTTL: configtypes.Duration(time.Minute)},
		}},
	}
	container, err := config.NewContainer(cfg)
	require.NoError(t, err)
	nodeConfig := centrifuge.Config{Name: "admin-inspector"}
	nodeConfig.Map.GetMapChannelOptions = func(string) centrifuge.MapChannelOptions {
		return centrifuge.MapChannelOptions{Mode: centrifuge.MapModeEphemeral, KeyTTL: time.Minute}
	}
	node, err := centrifuge.New(nodeConfig)
	require.NoError(t, err)
	presence, err := centrifuge.NewMemoryPresenceManager(node, centrifuge.MemoryPresenceManagerConfig{})
	require.NoError(t, err)
	node.SetPresenceManager(presence)
	mapBroker, err := centrifuge.NewMemoryMapBroker(node, centrifuge.MemoryMapBrokerConfig{})
	require.NoError(t, err)
	node.SetMapBroker(mapBroker)
	caller := survey.NewCaller(node, true)
	gatherer := adminsnapshot.NewGatherer(node, caller, nil, true)
	manager := revocation.New(node, map[revocation.Kind]revocation.Store{revocation.Block: nil, revocation.Invalidate: nil}, nil)
	caller.Register(revocation.Op, func(_ *centrifuge.Node, data []byte) centrifuge.SurveyReply { return manager.Handle(data) })
	node.OnConnecting(func(_ context.Context, e centrifuge.ConnectEvent) (centrifuge.ConnectReply, error) {
		return centrifuge.ConnectReply{
			Credentials: &centrifuge.Credentials{UserID: e.Name, Info: []byte(`{"sensitive":"inspector-private-info"}`)},
			Labels:      map[string]string{"secret": private + "label"},
			Subscriptions: map[string]centrifuge.SubscribeOptions{
				channel: {EmitPresence: true, ChannelInfo: []byte(`{"sensitive":"inspector-private-subscription"}`)},
			},
		}, nil
	})
	require.NoError(t, node.Run())
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		require.NoError(t, gatherer.Close(ctx))
		require.NoError(t, node.Shutdown(ctx))
	})
	conn, closeConn, err := centrifuge.NewClient(t.Context(), node, tools.NewTestTransport())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, closeConn()) })
	frame, err := protocol.NewJSONCommandEncoder().Encode(&protocol.Command{Id: 1, Connect: &protocol.ConnectRequest{Name: user}})
	require.NoError(t, err)
	require.True(t, centrifuge.HandleReadFrame(conn, bytes.NewReader(frame), 1<<20))
	_, err = node.Publish(channel, []byte(`{"sensitive":"inspector-private-publication"}`), centrifuge.WithHistory(10, time.Minute, 0))
	require.NoError(t, err)
	_, err = node.MapPublish(t.Context(), mapName, private+"map-key", centrifuge.MapPublishOptions{Data: []byte(`{"sensitive":"inspector-private-map-value"}`)})
	require.NoError(t, err)

	executor := api.NewExecutor(node, container, caller, api.ExecutorConfig{Protocol: "admin-test"})
	executor.SetRevocation(manager)
	executor.SetUserStatusStore(inspectorStatusStore{})
	logs := captureAuditProcessLog(t, "error")
	store := &auditTestStore{}
	const viewer = "Bearer inspector-viewer"
	h, err := newHandler(node, executor, cfg.Admin, func(r *http.Request) identity {
		if r.Header.Get("Authorization") == viewer {
			return identity{role: roleViewer, actor: "oidc-viewer", auth: "oidc"}
		}
		return legacyIdentity(cfg.Admin, r)
	}, store)
	require.NoError(t, err)
	require.NoError(t, h.MountInspector(container, gatherer, executor, manager, caller))
	token, err := generateSecureAdminToken(secret)
	require.NoError(t, err)
	admin := "token " + token
	request := func(method, path, auth string, status int) inspectorResponse {
		t.Helper()
		r := httptest.NewRequest(method, path, nil)
		r.Header.Set("Authorization", auth)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		require.Equal(t, status, w.Code, "%s %s", method, path)
		if strings.HasPrefix(path, route+"?") {
			require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
			require.NotEmpty(t, w.Header().Get("X-Request-ID"))
		}
		if status == http.StatusMethodNotAllowed {
			require.Equal(t, http.MethodGet, w.Header().Get("Allow"))
		}
		require.NotContains(t, w.Body.String(), private)
		require.NotContains(t, w.Body.String(), secret)
		if status != http.StatusOK {
			return inspectorResponse{}
		}
		var result inspectorResponse
		require.Equal(t, "application/json", w.Header().Get("Content-Type"))
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
		return result
	}
	userPath := route + "?type=user&entity=" + url.QueryEscape(user)
	request(http.MethodGet, userPath, "", http.StatusUnauthorized)
	request(http.MethodGet, route+"/connection-token", admin, http.StatusNotFound)
	request(http.MethodGet, "/admin/x/v1/inspect?type=user&entity="+url.QueryEscape(user), admin, http.StatusNotFound)
	request(http.MethodPost, userPath, viewer, http.StatusMethodNotAllowed)
	for _, query := range []string{"type=user&entity=", "type=users&entity=ella", "type=user&entity=%FF", "type=user&entity=%0A", "type=user&entity=%XX", "type=user&entity=ella&entity=other", "type=channel&entity=" + strings.Repeat("a", cfg.Channel.MaxLength+1)} {
		request(http.MethodGet, route+"?"+query, viewer, http.StatusBadRequest)
	}
	request(http.MethodGet, route+"?type=channel&entity=rooms%3Ablue", viewer, http.StatusNotFound)
	request(http.MethodGet, route+"?type=channel&entity=%2Funknown", viewer, http.StatusNotFound)

	result := request(http.MethodGet, userPath, viewer, http.StatusOK)
	require.False(t, result.Partial)
	require.Equal(t, user, result.Entity)
	require.Equal(t, &inspectorStatus{Active: 120, Online: 180}, result.User.Status)
	require.Equal(t, "memory", result.User.Block.Storage)
	require.Equal(t, "memory", result.User.InvalidateTokensStorage)
	require.NotNil(t, result.User.Block.Blocked)
	require.False(t, *result.User.Block.Blocked)
	require.Equal(t, []string{node.ID()}, result.User.Connections.NodesKnown)
	require.Equal(t, []string{node.ID()}, result.User.Connections.NodesResponded)
	require.Len(t, result.User.Connections.Rows, 1)
	require.Equal(t, conn.ID(), result.User.Connections.Rows[0].Key)

	block := `{"method":"block_user","params":{"user":"` + user + `"}}`
	requestAdmin(t, h, command, viewer, block, http.StatusForbidden)
	require.Nil(t, requestAdmin(t, h, command, admin, block, http.StatusOK).Error)
	result = request(http.MethodGet, userPath, viewer, http.StatusOK)
	require.True(t, *result.User.Block.Blocked)
	require.Nil(t, requestAdmin(t, h, command, admin, strings.Replace(block, "block_user", "unblock_user", 1), http.StatusOK).Error)
	result = request(http.MethodGet, userPath, admin, http.StatusOK)
	require.False(t, *result.User.Block.Blocked)
	invalidate := `{"method":"invalidate_user_tokens","params":{"user":"` + user + `"}}`
	requestAdmin(t, h, command, viewer, invalidate, http.StatusForbidden)
	require.Nil(t, requestAdmin(t, h, command, admin, invalidate, http.StatusOK).Error)
	revoked, err := manager.Revoked(user, "", "", time.Now().Add(-time.Minute).Unix(), true)
	require.NoError(t, err)
	require.True(t, revoked)

	channelPath := route + "?type=channel&entity=" + url.QueryEscape(channel)
	result = request(http.MethodGet, channelPath, viewer, http.StatusOK)
	require.False(t, result.Partial)
	require.Equal(t, channel, result.Entity)
	require.Equal(t, "rooms", result.Channel.Namespace)
	require.Equal(t, "/rooms/:id", result.Channel.Pattern)
	require.Equal(t, "secret", viewField(t, result.Channel.Options.Fields, "subscribe_cel").Kind)
	require.Equal(t, &inspectorPresence{NumClients: 1, NumUsers: 1}, result.Channel.Presence)
	require.EqualValues(t, 1, result.Channel.History.Offset)
	require.NotEmpty(t, result.Channel.History.Epoch)
	result = request(http.MethodGet, route+"?type=channel&entity="+url.QueryEscape(mapName), admin, http.StatusOK)
	require.False(t, result.Partial)
	require.Equal(t, &inspectorMap{NumKeys: 1}, result.Channel.Map)
	require.Nil(t, result.Channel.Presence)
	require.Nil(t, result.Channel.History)

	cfg.Channel.Namespaces = slices.Clone(cfg.Channel.Namespaces)
	cfg.Channel.Namespaces[0].Presence = false
	require.NoError(t, container.Reload(cfg))
	result = request(http.MethodGet, channelPath, viewer, http.StatusOK)
	require.Nil(t, result.Channel.Presence)
	require.EqualValues(t, 1, result.Channel.History.Offset)
	require.Equal(t, "inspector.view", store.events[0].Action)
	require.Equal(t, "denied", store.events[0].Result)
	last := store.events[len(store.events)-1]
	require.Equal(t, "inspector.view", last.Action)
	require.Equal(t, "viewer", last.Role)
	require.Equal(t, channel, last.Channel)
	require.Equal(t, "ok", last.Result)

	require.NoError(t, gatherer.Close(t.Context()))
	result = request(http.MethodGet, userPath, viewer, http.StatusOK)
	require.True(t, result.Partial)
	require.Equal(t, []string{"connections"}, result.Errors)
	require.Empty(t, result.User.Connections.Rows)
	require.NotNil(t, result.User.Status)
	require.Equal(t, "partial", store.events[len(store.events)-1].Result)
	require.NotContains(t, logs(), private)
	require.NotContains(t, logs(), secret)
}

func TestInspectorConnectionToken(t *testing.T) {
	const (
		user    = "qa+operator"
		secret  = "inspector-token-test-signing-secret"
		uid     = "inspector-token-test-session-id"
		viewer  = "Bearer view-token"
		admin   = "Bearer admin-token"
		inspect = "/ops/admin/x/v1/inspect"
		lookup  = inspect + "/connection-token?"
	)
	cfg := config.DefaultConfig()
	cfg.Admin.HandlerPrefix = "/ops/"
	cfg.Admin.Audit.Log.Enabled = true
	cfg.Admin.Audit.PostgreSQL.Enabled = true
	cfg.Database.Enabled = true
	cfg.Database.PostgreSQL.DSN = "postgres://localhost:5432/inspector"
	cfg.Connections.Enabled = true
	cfg.TokenRevoke.Enabled = true
	container, err := config.NewContainer(cfg)
	require.NoError(t, err)
	node, err := centrifuge.New(centrifuge.Config{Name: "admin-inspector-token"})
	require.NoError(t, err)
	caller := survey.NewCaller(node, true)
	gatherer := adminsnapshot.NewGatherer(node, caller, nil, true)
	manager := revocation.New(node, map[revocation.Kind]revocation.Store{revocation.Token: nil}, nil)
	caller.Register(revocation.Op, func(_ *centrifuge.Node, data []byte) centrifuge.SurveyReply { return manager.Handle(data) })
	verifier, err := jwtverify.NewTokenVerifierJWT(jwtverify.VerifierConfig{HMACSecretKey: secret}, container)
	require.NoError(t, err)
	clients := client.NewHandler(node, container, verifier, nil, &client.ProxyMap{})
	clients.SetRevocation(manager)
	require.NoError(t, clients.Setup())
	require.NoError(t, node.Run())
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		require.NoError(t, gatherer.Close(ctx))
		require.NoError(t, node.Shutdown(ctx))
	})
	sign := func(key, id string) string {
		t.Helper()
		signer, err := jwt.NewSignerHS(jwt.HS256, []byte(key))
		require.NoError(t, err)
		token, err := jwt.NewBuilder(signer).Build(jwt.RegisteredClaims{Subject: user, ID: id})
		require.NoError(t, err)
		return token.String()
	}
	connect := func(token string) string {
		t.Helper()
		conn, closeConn, err := centrifuge.NewClient(t.Context(), node, tools.NewTestTransport())
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, closeConn()) })
		frame, err := protocol.NewJSONCommandEncoder().Encode(&protocol.Command{Id: 1, Connect: &protocol.ConnectRequest{Token: token}})
		require.NoError(t, err)
		require.True(t, centrifuge.HandleReadFrame(conn, bytes.NewReader(frame), 1<<20))
		require.Contains(t, node.Hub().UserConnections(user), conn.ID())
		return conn.ID()
	}
	verified := sign(secret, uid)
	verifiedID := connect(verified)
	noUID := connect(sign(secret, ""))
	cfg.Client.InsecureSkipTokenSignatureVerify = true
	require.NoError(t, container.Reload(cfg))
	unverifiedID := connect(sign(secret+"-wrong", "unverified-id"))

	executor := api.NewExecutor(node, container, caller, api.ExecutorConfig{Protocol: "admin-test"})
	executor.SetRevocation(manager)
	logs := captureAuditProcessLog(t, "error")
	store := &auditTestStore{}
	h, err := newHandler(node, executor, cfg.Admin, func(r *http.Request) identity {
		switch r.Header.Get("Authorization") {
		case viewer:
			return identity{role: roleViewer, actor: "view", auth: "oidc"}
		case admin:
			return identity{role: roleAdmin, actor: "operator", auth: "oidc"}
		default:
			return identity{}
		}
	}, store)
	require.NoError(t, err)
	require.NoError(t, h.MountInspector(container, gatherer, executor, manager, caller))
	request := func(method, path, auth string, status int) string {
		t.Helper()
		r := httptest.NewRequest(method, path, nil)
		r.Header.Set("Authorization", auth)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		require.Equal(t, status, w.Code, "%s %s", method, path)
		require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
		require.NotContains(t, w.Body.String(), verified)
		return w.Body.String()
	}
	query := func(subject, id string) string {
		return url.Values{"user": {subject}, "node": {node.ID()}, "client": {id}}.Encode()
	}
	viewerSummary := request(http.MethodGet, inspect+"?type=user&entity="+url.QueryEscape(user), viewer, http.StatusOK)
	require.NotContains(t, viewerSummary, "revoke_token_storage")
	require.NotContains(t, viewerSummary, uid)
	adminSummary := request(http.MethodGet, inspect+"?type=user&entity="+url.QueryEscape(user), admin, http.StatusOK)
	require.Contains(t, adminSummary, `"revoke_token_storage":"memory"`)
	require.NotContains(t, adminSummary, uid)
	path := lookup + query(user, verifiedID)
	require.Empty(t, request(http.MethodGet, path, "", http.StatusUnauthorized))
	require.Empty(t, request(http.MethodGet, path, viewer, http.StatusForbidden))
	require.Empty(t, request(http.MethodPost, path, admin, http.StatusMethodNotAllowed))
	require.Empty(t, request(http.MethodGet, path+"&client=another", admin, http.StatusBadRequest))
	require.Empty(t, request(http.MethodGet, lookup+query(user, "wrong-client-shape"), admin, http.StatusBadRequest))
	require.Empty(t, request(http.MethodGet, lookup+query("another-user", verifiedID), admin, http.StatusNotFound))
	require.Empty(t, request(http.MethodGet, lookup+query(user, uuid.NewString()), admin, http.StatusNotFound))
	require.Empty(t, request(http.MethodGet, lookup+query(user, noUID), admin, http.StatusNotFound))
	require.Empty(t, request(http.MethodGet, lookup+query(user, unverifiedID), admin, http.StatusNotFound))
	require.JSONEq(t, `{"uid":"`+uid+`"}`, request(http.MethodGet, path, admin, http.StatusOK))
	lookupEvent := store.events[len(store.events)-1]
	require.Equal(t, "inspector.connection_token", lookupEvent.Action)
	require.Equal(t, user, lookupEvent.User)
	require.Equal(t, verifiedID, lookupEvent.Client)
	require.Equal(t, "ok", lookupEvent.Result)
	command := `{"method":"revoke_token","params":{"uid":"` + uid + `"}}`
	requestAdmin(t, h, "/ops/admin/api", viewer, command, http.StatusForbidden)
	require.Nil(t, requestAdmin(t, h, "/ops/admin/api", admin, command, http.StatusOK).Error)
	blocked, err := manager.Revoked(user, "", uid, 0, false)
	require.NoError(t, err)
	require.True(t, blocked)
	events, err := json.Marshal(store.events)
	require.NoError(t, err)
	require.NotContains(t, string(events), uid)
	require.NotContains(t, logs(), uid)
}

func FuzzInspectorQuery(f *testing.F) {
	for _, seed := range []string{"", "type=user&entity=ella", "type=channel&entity=%2Frooms%2Fgreen", "entity=ella&type=user", "type=channel&entity=%", "type=user&entity=a&entity=b", "type=user&entity=%FF", "type=user&type=channel", "type=user&entity="} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		kind, entity, err := parseInspectorQuery(raw)
		if err != nil {
			require.Empty(t, kind)
			require.Empty(t, entity)
			return
		}
		require.Contains(t, []string{"user", "channel"}, kind)
		require.NotEmpty(t, entity)
		require.LessOrEqual(t, len(entity), userstatus.MaxUserBytes)
		reencoded := url.Values{"type": {kind}, "entity": {entity}}.Encode()
		normalKind, normalEntity, err := parseInspectorQuery(reencoded)
		require.NoError(t, err)
		require.Equal(t, kind, normalKind)
		require.Equal(t, entity, normalEntity)
	})
}

func FuzzInspectorConnectionTokenQuery(f *testing.F) {
	const node = "23a46e94-399f-4019-81f9-15b2d62f8f2d"
	const clientID = "c90d3423-46e7-4011-8d8a-f5d3387a2123"
	for _, seed := range []string{
		"", "user=qa%2Btest&node=" + node + "&client=" + clientID,
		"user=qa&node=" + node + "&client=" + clientID + "&extra=1",
		"user=%ff&node=" + node + "&client=" + clientID,
		"user=qa&node=%ff&client=" + clientID,
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		user, node, clientID, err := parseInspectorConnectionTokenQuery(raw)
		if err != nil {
			return
		}
		require.True(t, validInspectorEntity(user))
		require.True(t, canonicalID(node))
		require.True(t, canonicalID(clientID))
		reencoded := url.Values{"user": {user}, "node": {node}, "client": {clientID}}.Encode()
		gotUser, gotNode, gotClient, err := parseInspectorConnectionTokenQuery(reencoded)
		require.NoError(t, err)
		require.Equal(t, user, gotUser)
		require.Equal(t, node, gotNode)
		require.Equal(t, clientID, gotClient)
	})
}
