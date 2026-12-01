// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package api

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/centrifugal/centrifuge"
	"github.com/stretchr/testify/require"
	"github.com/xantos008/centrifunahuy-na-go/internal/apiproto"
	"github.com/xantos008/centrifunahuy-na-go/internal/config"
	"github.com/xantos008/centrifunahuy-na-go/internal/pro/revocation"
	"github.com/xantos008/centrifunahuy-na-go/internal/survey"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
)

type testRevocationManager struct {
	lastRule revocation.Rule
	remove   bool
	err      error
}

func (m *testRevocationManager) Apply(_ context.Context, rule revocation.Rule, remove bool) error {
	m.lastRule = rule
	m.remove = remove
	return m.err
}

func TestRevocationToolsDisabled(t *testing.T) {
	cfg := config.DefaultConfig()
	// Enabling a different mechanism must not activate these methods.
	cfg.TokenRevoke.Enabled = true
	container, err := config.NewContainer(cfg)
	require.NoError(t, err)
	executor := NewExecutor(nil, container, nil, ExecutorConfig{})
	executor.SetRevocation(&testRevocationManager{})
	handler := NewHandler(nil, executor, Config{})
	require.NotContains(t, handler.Routes(), "/block_user")
	require.NotContains(t, handler.Routes(), "/unblock_user")
	require.NotContains(t, handler.Routes(), "/invalidate_user_tokens")
	require.Contains(t, handler.Routes(), "/revoke_token")

	service := grpcAPIService{api: executor}
	_, err = service.BlockUser(t.Context(), &apiproto.BlockUserRequest{User: "alice"})
	require.Equal(t, codes.Unimplemented, status.Code(err))
	batch := executor.Batch(t.Context(), &apiproto.BatchRequest{Commands: []*apiproto.Command{
		{BlockUser: &apiproto.BlockUserRequest{User: "alice"}},
	}})
	require.Same(t, apiproto.ErrorNotFound, batch.GetReplies()[0].GetError())
	legacy, err := handler.handleAPICommand(t.Context(), &LegacyCommand{
		Method: Command_BLOCK_USER, Params: apiproto.Raw(`{"user":"alice"}`),
	})
	require.NoError(t, err)
	require.Same(t, apiproto.ErrorNotFound, legacy.Error)
}

func TestRevocationDispatch(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.UserBlock.Enabled = true
	cfg.TokenRevoke.Enabled = true
	cfg.UserTokensInvalidate.Enabled = true
	container, err := config.NewContainer(cfg)
	require.NoError(t, err)
	executor := NewExecutor(nil, container, nil, ExecutorConfig{})
	manager := &testRevocationManager{}
	executor.SetRevocation(manager)
	handler := NewHandler(nil, executor, Config{})

	response := httptest.NewRecorder()
	handler.Routes()["/block_user"](response, httptest.NewRequest(http.MethodPost, "/api/block_user", strings.NewReader(`{"user":"alice","expire_at":2000000000}`)))
	require.Equal(t, http.StatusOK, response.Code)
	require.JSONEq(t, `{"result":{}}`, response.Body.String())
	require.Equal(t, revocation.Rule{Kind: revocation.Block, Subject: "alice", Expires: 2000000000}, manager.lastRule)
	require.False(t, manager.remove)

	legacy, err := handler.handleAPICommand(t.Context(), &LegacyCommand{
		Method: Command_UNBLOCK_USER, Params: apiproto.Raw(`{"user":"alice"}`),
	})
	require.NoError(t, err)
	require.Nil(t, legacy.Error)
	require.JSONEq(t, "{}", string(legacy.Result))
	require.Equal(t, revocation.Rule{Kind: revocation.Block, Subject: "alice"}, manager.lastRule)
	require.True(t, manager.remove)

	batch := executor.Batch(t.Context(), &apiproto.BatchRequest{Commands: []*apiproto.Command{
		{RevokeToken: &apiproto.RevokeTokenRequest{Uid: "individual", ExpireAt: 2000000000}},
	}})
	require.Nil(t, batch.GetReplies()[0].GetError())
	require.NotNil(t, batch.GetReplies()[0].GetRevokeToken())
	require.Equal(t, revocation.Rule{Kind: revocation.Token, Subject: "individual", Expires: 2000000000}, manager.lastRule)
	require.False(t, manager.remove)

	service := grpcAPIService{api: executor}
	request := &apiproto.InvalidateUserTokensRequest{User: "alice", Channel: "private"}
	before := time.Now().Unix()
	reply, err := service.InvalidateUserTokens(t.Context(), request)
	require.NoError(t, err)
	require.Nil(t, reply.GetError())
	require.NotNil(t, reply.GetResult())
	require.Equal(t, revocation.Invalidate, manager.lastRule.Kind)
	require.Equal(t, "alice", manager.lastRule.Subject)
	require.Equal(t, "private", manager.lastRule.Channel)
	require.GreaterOrEqual(t, manager.lastRule.Before, before)
	require.LessOrEqual(t, manager.lastRule.Before, time.Now().Unix())
	require.False(t, manager.remove)

	manager.err = revocation.ErrCapacity
	require.Same(t, apiproto.ErrorTooManyRequests, executor.RevokeToken(t.Context(), &apiproto.RevokeTokenRequest{Uid: "individual"}).GetError())
}

func TestInvalidateUserTokensRequiresSubject(t *testing.T) {
	node, err := centrifuge.New(centrifuge.Config{})
	require.NoError(t, err)
	manager := revocation.New(node, map[revocation.Kind]revocation.Store{revocation.Invalidate: nil}, nil)
	caller := survey.NewCaller(node, false)
	caller.Register(revocation.Op, func(_ *centrifuge.Node, data []byte) centrifuge.SurveyReply {
		return manager.Handle(data)
	})
	require.NoError(t, node.Run())
	t.Cleanup(func() { require.NoError(t, node.Shutdown(context.Background())) })

	cfg := config.DefaultConfig()
	cfg.UserTokensInvalidate.Enabled = true
	container, err := config.NewContainer(cfg)
	require.NoError(t, err)
	executor := NewExecutor(node, container, caller, ExecutorConfig{})
	executor.SetRevocation(manager)
	handler := NewHandler(node, executor, Config{})
	routes := handler.Routes()
	mux := http.NewServeMux()
	mux.Handle("/api", handler.OldRoute())
	mux.Handle("/api/invalidate_user_tokens", routes["/invalidate_user_tokens"])
	mux.Handle("/api/batch", routes["/batch"])
	client := revocationGRPCClient(t, executor)

	require.NoError(t, manager.Apply(t.Context(), revocation.Rule{
		Kind: revocation.Invalidate, Subject: "alice", Before: 2,
	}, false))
	revoked, err := manager.Revoked("alice", "", "alice-token", 1, true)
	require.NoError(t, err)
	require.True(t, revoked)

	requireAnonymousAllowed := func(t *testing.T) {
		t.Helper()
		for _, channel := range []string{"", "private"} {
			revoked, err := manager.Revoked("", channel, "anonymous-token", 1, true)
			require.NoError(t, err)
			require.False(t, revoked, "anonymous token for channel %q", channel)
		}
	}
	requireAnonymousAllowed(t)

	const connectionParams = `{"issued_before":2}`
	const subscriptionParams = `{"user":"","channel":"private","issued_before":2}`
	const badRequest = `{"error":{"code":107,"message":"bad request"}}`
	for _, tc := range []struct {
		name, path, body, response string
	}{
		{"modern omitted", "/api/invalidate_user_tokens", connectionParams, badRequest},
		{"modern empty", "/api/invalidate_user_tokens", subscriptionParams, badRequest},
		{"legacy omitted", "/api", `{"id":1,"method":"invalidate_user_tokens","params":` + connectionParams + `}`, `{"id":1,"error":{"code":107,"message":"bad request"}}`},
		{"legacy empty", "/api", `{"id":2,"method":"invalidate_user_tokens","params":` + subscriptionParams + `}`, `{"id":2,"error":{"code":107,"message":"bad request"}}`},
		{"batch serial", "/api/batch", invalidationBatchJSON(false, connectionParams, subscriptionParams), `{"replies":[` + badRequest + `,` + badRequest + `]}`},
		{"batch parallel", "/api/batch", invalidationBatchJSON(true, connectionParams, subscriptionParams), `{"replies":[` + badRequest + `,` + badRequest + `]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, tc.path, strings.NewReader(tc.body))
			mux.ServeHTTP(recorder, request)
			require.Equal(t, http.StatusOK, recorder.Code)
			require.JSONEq(t, tc.response, recorder.Body.String())
			requireAnonymousAllowed(t)
		})
	}

	t.Run("native gRPC", func(t *testing.T) {
		// In protobuf, an omitted user and an empty user both decode to "".
		requests := []*apiproto.InvalidateUserTokensRequest{
			{IssuedBefore: 2},
			{User: "", Channel: "private", IssuedBefore: 2},
		}
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		for _, req := range requests {
			reply, err := client.InvalidateUserTokens(ctx, req)
			require.NoError(t, err)
			require.Equal(t, apiproto.ErrorBadRequest.GetCode(), reply.GetError().GetCode())
			require.Nil(t, reply.GetResult())
		}
		for _, parallel := range []bool{false, true} {
			batch, err := client.Batch(ctx, &apiproto.BatchRequest{Parallel: parallel, Commands: []*apiproto.Command{
				{InvalidateUserTokens: requests[0]}, {InvalidateUserTokens: requests[1]},
			}})
			require.NoError(t, err)
			require.Len(t, batch.GetReplies(), len(requests))
			for _, reply := range batch.GetReplies() {
				require.Equal(t, apiproto.ErrorBadRequest.GetCode(), reply.GetError().GetCode())
				require.Nil(t, reply.GetInvalidateUserTokens())
			}
		}
		requireAnonymousAllowed(t)
	})
}

func invalidationBatchJSON(parallel bool, first, second string) string {
	return fmt.Sprintf(`{"parallel":%t,"commands":[{"invalidate_user_tokens":%s},{"invalidate_user_tokens":%s}]}`, parallel, first, second)
}

func revocationGRPCClient(t *testing.T, executor *Executor) apiproto.CentrifugoApiClient {
	t.Helper()
	listener := bufconn.Listen(1 << 20)
	server := grpc.NewServer()
	apiproto.RegisterCentrifugoApiServer(server, &grpcAPIService{api: executor})
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)
	conn, err := grpc.NewClient("passthrough:///revocation-test",
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			return listener.DialContext(ctx)
		}),
	)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, conn.Close()) })
	return apiproto.NewCentrifugoApiClient(conn)
}
