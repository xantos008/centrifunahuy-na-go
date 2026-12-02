// Modified by the Cedrazeka authors, 2026. See NOTICE.

package admin

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/centrifugal/centrifuge"
	"github.com/stretchr/testify/require"
)

func TestPasswordLogin(t *testing.T) {
	node, executor := newAdminTestExecutor(t)
	cfg := Config{Password: "test-password", Secret: "test-secret"}
	handler, err := NewHandler(node, executor, cfg)
	require.NoError(t, err)

	token := postAdminPassword(t, handler, "/admin/auth", "test-password", http.StatusOK)
	reply := requestAdmin(t, handler, "/admin/api", "token "+token, `{"id":1,"method":"info"}`, http.StatusOK)
	require.Nil(t, reply.Error)
	require.NotEmpty(t, reply.Result)

	postAdminPassword(t, handler, "/admin/auth", "wrong-password", http.StatusBadRequest)
}

func TestPasswordLoginRequiresConfiguration(t *testing.T) {
	for _, cfg := range []Config{
		{Password: "test-password"},
		{Secret: "test-secret"},
		{},
	} {
		handler, err := NewHandler(&centrifuge.Node{}, nil, cfg)
		require.NoError(t, err)
		postAdminPassword(t, handler, "/admin/auth", "test-password", http.StatusBadRequest)
	}
}

func postAdminPassword(t *testing.T, handler http.Handler, path, password string, wantStatus int) string {
	t.Helper()
	form := url.Values{"password": {password}}
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp := httptest.NewRecorder()
	handler.ServeHTTP(resp, req)
	require.Equal(t, wantStatus, resp.Code)
	if resp.Code != http.StatusOK {
		return ""
	}

	var response struct {
		Token string `json:"token"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&response))
	require.NotEmpty(t, response.Token)
	return response.Token
}

// TestAuthHandler_Throttled ensures the /admin/auth route throttles repeated
// failed password attempts per client IP, without blocking a valid login from
// another IP while an attacker is brute-forcing.
func TestAuthHandler_Throttled(t *testing.T) {
	node := &centrifuge.Node{}
	cfg := Config{Password: "test-password", Secret: "test-secret"}
	handler, err := NewHandler(node, nil, cfg)
	require.NoError(t, err)

	post := func(ip, password string) int {
		form := url.Values{}
		form.Add("password", password)
		req := httptest.NewRequest("POST", "/admin/auth", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.RemoteAddr = "10.0.0.1:12345" // trusted local proxy peer, so X-Forwarded-For is honored.
		req.Header.Set("X-Forwarded-For", ip)
		resp := httptest.NewRecorder()
		handler.ServeHTTP(resp, req)
		return resp.Code
	}

	// The default limit is 10 failures per IP per window.
	for i := 0; i < 10; i++ {
		require.Equal(t, http.StatusBadRequest, post("6.6.6.6", "wrong"), "attempt %d", i)
	}
	require.Equal(t, http.StatusTooManyRequests, post("6.6.6.6", "wrong"))
	// The attacker cannot tell a correct guess from a throttled one.
	require.Equal(t, http.StatusTooManyRequests, post("6.6.6.6", "test-password"))

	// A valid login from a different IP still succeeds during the attack.
	require.Equal(t, http.StatusOK, post("7.7.7.7", "test-password"))
}

func TestLegacyAdminAuthentication(t *testing.T) {
	node, executor := newAdminTestExecutor(t)
	token, err := generateSecureAdminToken("test-secret")
	require.NoError(t, err)
	for _, tc := range []struct {
		name          string
		secret        string
		insecure      bool
		authorization string
		wantStatus    int
	}{
		{name: "insecure", insecure: true, wantStatus: http.StatusOK},
		{name: "valid token", secret: "test-secret", authorization: "Token " + token, wantStatus: http.StatusOK},
		{name: "missing token", secret: "test-secret", wantStatus: http.StatusUnauthorized},
		{name: "invalid token", secret: "test-secret", authorization: "token invalid-token", wantStatus: http.StatusUnauthorized},
		{name: "wrong scheme", secret: "test-secret", authorization: "Bearer " + token, wantStatus: http.StatusUnauthorized},
		{name: "missing secret", authorization: "token " + token, wantStatus: http.StatusUnauthorized},
	} {
		t.Run(tc.name, func(t *testing.T) {
			handler, err := NewHandler(node, executor, Config{Secret: tc.secret, Insecure: tc.insecure})
			require.NoError(t, err)
			checkAdminInit(t, handler, "/admin/init", tc.authorization, tc.insecure, tc.wantStatus == http.StatusOK)
			reply := requestAdmin(t, handler, "/admin/api", tc.authorization, `{"id":1,"method":"info"}`, tc.wantStatus)
			if tc.wantStatus == http.StatusOK {
				require.Nil(t, reply.Error)
				require.NotEmpty(t, reply.Result)
			}
		})
	}
}
