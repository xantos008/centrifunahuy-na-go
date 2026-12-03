// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package admin

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/cristalhq/jwt/v5"
	"github.com/stretchr/testify/require"
	"github.com/xantos008/centrifunahuy-na-go/internal/api"
	"github.com/xantos008/centrifunahuy-na-go/internal/apiproto"
	"golang.org/x/oauth2"
)

const (
	testOIDCRead    = `{"id":1,"method":"history","params":{"channel":"oidc-test","limit":-1}}`
	testOIDCPublish = `{"id":2,"method":"publish","params":{"channel":"oidc-test","data":{"n":1}}}`
)

func TestMountedOIDCPublicBearer(t *testing.T) {
	provider := newTestOIDCProvider(t)
	cfg := provider.config()
	node, executor := newAdminTestExecutor(t)
	handler, err := newOIDCHandler(node, executor, cfg, provider.server.Client(), nil)
	require.NoError(t, err)

	t.Run("browser exchanges an authorization code with PKCE", func(t *testing.T) {
		client := oauth2.Config{
			ClientID:    cfg.OIDC.ClientID,
			RedirectURL: cfg.OIDC.RedirectURI,
			Scopes:      []string{"openid"},
			Endpoint: oauth2.Endpoint{
				AuthURL:   provider.server.URL + "/authorize",
				TokenURL:  provider.server.URL + "/token",
				AuthStyle: oauth2.AuthStyleInParams,
			},
		}
		verifier := oauth2.GenerateVerifier()
		state := "browser-fixture-state"
		location, err := url.Parse(client.AuthCodeURL(state, oauth2.S256ChallengeOption(verifier), oauth2.SetAuthURLParam("nonce", "browser-fixture-nonce")))
		require.NoError(t, err)
		callback := authorizeOIDCLogin(t, provider, location)
		require.Equal(t, testOIDCPublicCallback, callback.Path)
		ctx := context.WithValue(t.Context(), oauth2.HTTPClient, provider.server.Client())
		code := callback.Query().Get("code")
		_, err = client.Exchange(ctx, code, oauth2.VerifierOption(oauth2.GenerateVerifier()))
		require.Error(t, err)
		token, err := client.Exchange(ctx, code, oauth2.VerifierOption(verifier))
		require.NoError(t, err)
		auth := token.Type() + " " + token.AccessToken
		require.Nil(t, requestAdmin(t, handler, testOIDCAPI, auth, testOIDCRead, http.StatusOK).Error)
	})

	for _, tc := range []struct {
		name        string
		change      func(*testOIDCClaims)
		writeStatus int
	}{
		{name: "union prefers admin", writeStatus: http.StatusOK},
		{name: "viewer", change: func(c *testOIDCClaims) { c.Groups = []string{"readers"} }, writeStatus: http.StatusForbidden},
		{name: "default viewer", change: func(c *testOIDCClaims) { c.Groups = []string{"unmapped"} }, writeStatus: http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			claims := provider.claims(testOIDCAudience)
			if tc.change != nil {
				tc.change(&claims)
			}
			auth := "Bearer " + provider.accessToken(t, claims, provider.signer)
			require.Nil(t, requestAdmin(t, handler, testOIDCAPI, auth, testOIDCRead, http.StatusOK).Error)
			reply := requestAdmin(t, handler, testOIDCAPI, auth, testOIDCPublish, tc.writeStatus)
			if tc.writeStatus == http.StatusOK {
				require.Nil(t, reply.Error)
			}
		})
	}

	for _, tc := range []struct {
		name   string
		change func(*testOIDCClaims)
	}{
		{name: "issuer", change: func(c *testOIDCClaims) { c.Issuer = "https://different.example.test" }},
		{name: "audience", change: func(c *testOIDCClaims) { c.Audience = []string{testOIDCClientID} }},
		{name: "expired", change: func(c *testOIDCClaims) { c.ExpiresAt = jwt.NewNumericDate(time.Now().Add(-time.Hour)) }},
		{name: "missing expiry", change: func(c *testOIDCClaims) { c.ExpiresAt = nil }},
		{name: "access policy", change: func(c *testOIDCClaims) { c.Allowed = false }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			claims := provider.claims(testOIDCAudience)
			tc.change(&claims)
			auth := "Bearer " + provider.accessToken(t, claims, provider.signer)
			requestAdmin(t, handler, testOIDCAPI, auth, testOIDCRead, http.StatusUnauthorized)
		})
	}

	t.Run("signature", func(t *testing.T) {
		token := provider.accessToken(t, provider.claims(testOIDCAudience), otherOIDCSigner(t))
		requestAdmin(t, handler, testOIDCAPI, "Bearer "+token, testOIDCRead, http.StatusUnauthorized)
	})

	t.Run("no role policies grants admin", func(t *testing.T) {
		withoutRoles := cfg
		withoutRoles.OIDC.Roles = nil
		handler, err := newOIDCHandler(node, executor, withoutRoles, provider.server.Client(), nil)
		require.NoError(t, err)
		claims := provider.claims(testOIDCAudience)
		claims.Groups = []string{"unmapped"}
		auth := "Bearer " + provider.accessToken(t, claims, provider.signer)
		require.Nil(t, requestAdmin(t, handler, testOIDCAPI, auth, testOIDCPublish, http.StatusOK).Error)
	})

	t.Run("explicit admin default", func(t *testing.T) {
		withDefault := cfg
		withDefault.OIDC.DefaultRole = "admin"
		handler, err := newOIDCHandler(node, executor, withDefault, provider.server.Client(), nil)
		require.NoError(t, err)
		claims := provider.claims(testOIDCAudience)
		claims.Groups = []string{"unmapped"}
		auth := "Bearer " + provider.accessToken(t, claims, provider.signer)
		require.Nil(t, requestAdmin(t, handler, testOIDCAPI, auth, testOIDCPublish, http.StatusOK).Error)
	})

	t.Run("OIDC only", func(t *testing.T) {
		requireLegacyCredentialsDenied(t, handler, cfg)
		requestAdmin(t, handler, "/admin/api", "", testOIDCRead, http.StatusNotFound)
	})

	t.Run("insecure mode conflicts with OIDC", func(t *testing.T) {
		insecure := cfg
		insecure.Insecure = true
		_, err := NewHandler(node, executor, insecure)
		require.Error(t, err)
	})
}

func TestMountedOIDCServerSessions(t *testing.T) {
	provider := newTestOIDCProvider(t)
	cfg := provider.confidentialConfig()
	node, executor := newAdminTestExecutor(t)
	handler, err := newOIDCHandler(node, executor, cfg, provider.server.Client(), nil)
	require.NoError(t, err)
	requireLegacyCredentialsDenied(t, handler, cfg)
	require.Equal(t, http.StatusUnauthorized, oidcRequest(t, handler, http.MethodGet, testOIDCSession, "", "").StatusCode)

	adminCookie := completeOIDCLogin(t, handler, provider)
	session := readOIDCSession(t, handler, adminCookie, "admin")
	for _, csrf := range []string{"", "wrong-csrf-token"} {
		resp := oidcRequest(t, handler, http.MethodPost, testOIDCAPI, testOIDCPublish, csrf, adminCookie)
		require.Equal(t, http.StatusForbidden, resp.StatusCode)
	}
	requireOIDCHistory(t, handler, session.CSRFToken, adminCookie, 0)
	resp := oidcRequest(t, handler, http.MethodPost, testOIDCAPI, testOIDCPublish, session.CSRFToken, adminCookie)
	require.Nil(t, decodeOIDCCommandReply(t, resp).Error)
	requireOIDCHistory(t, handler, session.CSRFToken, adminCookie, 1)

	provider.setIdentity(func(claims *testOIDCClaims) {
		claims.Groups = []string{"readers"}
	})
	viewerCookie := completeOIDCLogin(t, handler, provider)
	viewerSession := readOIDCSession(t, handler, viewerCookie, "viewer")
	require.NotEqual(t, adminCookie.Value, viewerCookie.Value)
	require.NotEqual(t, session.CSRFToken, viewerSession.CSRFToken)
	requireOIDCHistory(t, handler, viewerSession.CSRFToken, viewerCookie, 1)
	require.Equal(t, http.StatusForbidden, oidcRequest(t, handler, http.MethodPost, testOIDCAPI, testOIDCPublish, viewerSession.CSRFToken, viewerCookie).StatusCode)
	requireOIDCHistory(t, handler, viewerSession.CSRFToken, viewerCookie, 1)

	require.Equal(t, http.StatusUnauthorized, oidcRequest(t, handler, http.MethodPost, testOIDCLogout, "", "").StatusCode)
	require.Equal(t, http.StatusForbidden, oidcRequest(t, handler, http.MethodPost, testOIDCLogout, "", viewerSession.CSRFToken, adminCookie).StatusCode)
	readOIDCSession(t, handler, adminCookie, "admin")
	logout := oidcRequest(t, handler, http.MethodPost, testOIDCLogout, "", session.CSRFToken, adminCookie)
	require.Less(t, logout.StatusCode, http.StatusMultipleChoices)
	require.True(t, isOIDCDeletion(logout, adminCookie), "logout must expire the session cookie")
	browser, err := cookiejar.New(nil)
	require.NoError(t, err)
	logoutURL, err := url.Parse(testOIDCOrigin + testOIDCLogout)
	require.NoError(t, err)
	apiURL, err := url.Parse(testOIDCOrigin + testOIDCAPI)
	require.NoError(t, err)
	browser.SetCookies(logoutURL, []*http.Cookie{adminCookie})
	require.Len(t, browser.Cookies(apiURL), 1)
	browser.SetCookies(logoutURL, logout.Cookies())
	require.Empty(t, browser.Cookies(apiURL))
	require.Equal(t, http.StatusUnauthorized, oidcRequest(t, handler, http.MethodPost, testOIDCAPI, testOIDCRead, session.CSRFToken, browser.Cookies(apiURL)...).StatusCode)
	readOIDCSession(t, handler, viewerCookie, "viewer")
	viewerLogout := oidcRequest(t, handler, http.MethodPost, testOIDCLogout, "", viewerSession.CSRFToken, viewerCookie)
	require.Equal(t, http.StatusNoContent, viewerLogout.StatusCode)
	require.True(t, isOIDCDeletion(viewerLogout, viewerCookie), "viewer logout must expire the session cookie")
}

func TestMountedOIDCCallbackValidation(t *testing.T) {
	provider := newTestOIDCProvider(t)
	cfg := provider.confidentialConfig()
	node, executor := newAdminTestExecutor(t)
	handler, err := newOIDCHandler(node, executor, cfg, provider.server.Client(), nil)
	require.NoError(t, err)

	t.Run("state and browser binding", func(t *testing.T) {
		startURL, startCookie := startOIDCLogin(t, handler, provider)
		otherURL, otherCookie := startOIDCLogin(t, handler, provider)
		require.NotEqual(t, startURL.Query().Get("state"), otherURL.Query().Get("state"))
		require.NotEqual(t, startURL.Query().Get("nonce"), otherURL.Query().Get("nonce"))
		require.NotEqual(t, startURL.Query().Get("code_challenge"), otherURL.Query().Get("code_challenge"))
		callback := authorizeOIDCLogin(t, provider, startURL)
		wrongState := *callback
		params := wrongState.Query()
		params.Set("state", "unmatched-state")
		wrongState.RawQuery = params.Encode()

		exchanges := provider.exchanges.Load()
		requireOIDCCallbackDenied(t, handler, &wrongState, startCookie)
		requireOIDCCallbackDenied(t, handler, callback, otherCookie)
		requireOIDCCallbackDenied(t, handler, callback)
		require.Equal(t, exchanges, provider.exchanges.Load(), "callback must validate state and browser before asking the provider")
		session := oidcSessionCookie(t, handler, provider, callback, startCookie)
		readOIDCSession(t, handler, session, "admin")
	})

	wrongSigner := otherOIDCSigner(t)
	for _, tc := range []struct {
		name   string
		change func(*testOIDCClaims)
	}{
		{name: "nonce", change: func(c *testOIDCClaims) { c.Nonce = "unexpected-nonce" }},
		{name: "issuer", change: func(c *testOIDCClaims) { c.Issuer = "https://different.example.test" }},
		{name: "ID token audience", change: func(c *testOIDCClaims) { c.Audience = []string{testOIDCAudience} }},
		{name: "ID token signature", change: func(c *testOIDCClaims) { c.idSigner = wrongSigner }},
		{name: "expired ID token", change: func(c *testOIDCClaims) { c.ExpiresAt = jwt.NewNumericDate(time.Now().Add(-time.Hour)) }},
		{name: "access policy", change: func(c *testOIDCClaims) { c.Allowed = false }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			provider.setIdentity(tc.change)
			location, cookie := startOIDCLogin(t, handler, provider)
			callback := authorizeOIDCLogin(t, provider, location)
			exchanges := provider.exchanges.Load()
			requireOIDCCallbackDenied(t, handler, callback, cookie)
			require.Greater(t, provider.exchanges.Load(), exchanges, "fixture should return the ID token for validation")
		})
	}
}

func otherOIDCSigner(t *testing.T) jwt.Signer {
	t.Helper()
	privateKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	signer, err := jwt.NewSignerRS(jwt.RS256, privateKey)
	require.NoError(t, err)
	return signer
}

func TestMountedOIDCStartupOutageAndRecovery(t *testing.T) {
	provider := newTestOIDCProvider(t)
	cfg := provider.confidentialConfig()
	transport := &testOIDCTransport{RoundTripper: provider.server.Client().Transport}
	transport.offline.Store(true)
	client := &http.Client{Transport: transport, Timeout: 5 * time.Second}
	node, executor := newAdminTestExecutor(t)
	productionHandler, err := NewHandler(node, executor, cfg)
	require.NoError(t, err)
	requestAdmin(t, productionHandler, testOIDCAPI, "", testOIDCRead, http.StatusUnauthorized)
	handler, err := newOIDCHandler(node, executor, cfg, client, nil)
	require.NoError(t, err)
	require.Zero(t, transport.refused.Load(), "admin startup must leave discovery to the login request")
	offline := oidcRequest(t, handler, http.MethodGet, testOIDCLogin, "", "")
	require.Equal(t, http.StatusServiceUnavailable, offline.StatusCode)
	require.Positive(t, transport.refused.Load())
	require.Empty(t, offline.Cookies())
	requestAdmin(t, handler, testOIDCAPI, "", testOIDCRead, http.StatusUnauthorized)

	transport.offline.Store(false)
	session := completeOIDCLogin(t, handler, provider)
	require.Positive(t, provider.discovery.Load())
	readOIDCSession(t, handler, session, "admin")
}

func TestMountedOIDCAuthenticationExpiry(t *testing.T) {
	provider := newTestOIDCProvider(t)
	cfg := provider.confidentialConfig()
	node, executor := newAdminTestExecutor(t)
	handler, err := newOIDCHandler(node, executor, cfg, provider.server.Client(), nil)
	require.NoError(t, err)
	bearerHandler, err := newOIDCHandler(node, executor, provider.config(), provider.server.Client(), nil)
	require.NoError(t, err)

	expiry := time.Now().Truncate(time.Second).Add(3 * time.Second)
	provider.setIdentity(func(claims *testOIDCClaims) { claims.ExpiresAt = jwt.NewNumericDate(expiry) })
	cookie := completeOIDCLogin(t, handler, provider)
	session := readOIDCSession(t, handler, cookie, "admin")
	bearerClaims := provider.claims(testOIDCAudience)
	bearerClaims.ExpiresAt = jwt.NewNumericDate(expiry)
	authorization := "Bearer " + provider.accessToken(t, bearerClaims, provider.signer)
	require.Nil(t, requestAdmin(t, bearerHandler, testOIDCAPI, authorization, testOIDCRead, http.StatusOK).Error)
	time.Sleep(time.Until(expiry) + 10*time.Millisecond)

	// Send the cookie directly to verify that the server enforces expiry even
	// when a client ignores the cookie's Expires attribute.
	resp := oidcRequest(t, handler, http.MethodGet, testOIDCSession, "", "", cookie)
	require.Equal(t, http.StatusUnauthorized, resp.StatusCode)
	resp = oidcRequest(t, handler, http.MethodPost, testOIDCAPI, testOIDCPublish, session.CSRFToken, cookie)
	require.Equal(t, http.StatusUnauthorized, resp.StatusCode)
	requestAdmin(t, bearerHandler, testOIDCAPI, authorization, testOIDCRead, http.StatusUnauthorized)
}

type testOIDCSessionState struct {
	Role      string `json:"role"`
	CSRFToken string `json:"csrf_token"`
}

func requireLegacyCredentialsDenied(t *testing.T, handler http.Handler, cfg Config) {
	t.Helper()
	token, err := generateSecureAdminToken(cfg.Secret)
	require.NoError(t, err)
	for _, authorization := range []string{"", "token " + token, "Bearer " + token} {
		requestAdmin(t, handler, testOIDCAPI, authorization, testOIDCRead, http.StatusUnauthorized)
	}
	form := url.Values{"password": {cfg.Password}}
	req := httptestAdminRequest(http.MethodPost, testOIDCPrefix+"/admin/auth", form.Encode())
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp := performAdminRequest(t, handler, req)
	require.GreaterOrEqual(t, resp.StatusCode, http.StatusBadRequest)
	require.Less(t, resp.StatusCode, http.StatusInternalServerError)
}

func oidcRequest(t *testing.T, handler http.Handler, method, path, body, csrf string, cookies ...*http.Cookie) *http.Response {
	t.Helper()
	req := httptestAdminRequest(method, path, body)
	if csrf != "" {
		req.Header.Set("X-CSRF-Token", csrf)
	}
	for _, cookie := range cookies {
		req.AddCookie(cookie)
	}
	return performAdminRequest(t, handler, req)
}

func readOIDCSession(t *testing.T, handler http.Handler, cookie *http.Cookie, role string) testOIDCSessionState {
	t.Helper()
	resp := oidcRequest(t, handler, http.MethodGet, testOIDCSession, "", "", cookie)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var session testOIDCSessionState
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&session))
	require.Equal(t, role, session.Role)
	require.NotEmpty(t, session.CSRFToken)
	return session
}

func requireOIDCHistory(t *testing.T, handler http.Handler, csrf string, cookie *http.Cookie, count int) {
	t.Helper()
	resp := oidcRequest(t, handler, http.MethodPost, testOIDCAPI, testOIDCRead, csrf, cookie)
	reply := decodeOIDCCommandReply(t, resp)
	require.Nil(t, reply.Error)
	var history apiproto.HistoryResult
	require.NoError(t, json.Unmarshal(reply.Result, &history))
	require.Len(t, history.Publications, count)
}

func decodeOIDCCommandReply(t *testing.T, resp *http.Response) api.LegacyReply {
	t.Helper()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var reply api.LegacyReply
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&reply))
	return reply
}

func startOIDCLogin(t *testing.T, handler http.Handler, provider *testOIDCProvider) (*url.URL, *http.Cookie) {
	t.Helper()
	resp := oidcRequest(t, handler, http.MethodGet, testOIDCLogin, "", "")
	require.Contains(t, []int{http.StatusFound, http.StatusSeeOther}, resp.StatusCode)
	location, err := resp.Location()
	require.NoError(t, err)
	require.Equal(t, provider.server.URL+"/authorize", location.Scheme+"://"+location.Host+location.Path)
	require.Empty(t, location.Query().Get("client_secret"))
	require.Equal(t, testOIDCOrigin+testOIDCCallback, location.Query().Get("redirect_uri"))
	require.Contains(t, strings.Fields(location.Query().Get("scope")), "openid")
	cookie := activeOIDCCookie(t, resp)
	// Browsers must include this cookie in the cross-site callback navigation.
	require.Equal(t, http.SameSiteLaxMode, cookie.SameSite)
	require.NotEmpty(t, cookie.Path)
	require.True(t, cookie.Path == testOIDCCallback || strings.HasPrefix(testOIDCCallback, strings.TrimSuffix(cookie.Path, "/")+"/"))
	return location, cookie
}

func authorizeOIDCLogin(t *testing.T, provider *testOIDCProvider, location *url.URL) *url.URL {
	t.Helper()
	client := &http.Client{
		Transport: provider.server.Client().Transport,
		Timeout:   5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := client.Get(location.String())
	require.NoError(t, err)
	t.Cleanup(func() { _ = resp.Body.Close() })
	require.Equal(t, http.StatusFound, resp.StatusCode)
	callback, err := resp.Location()
	require.NoError(t, err)
	require.Equal(t, location.Query().Get("state"), callback.Query().Get("state"))
	require.NotEmpty(t, callback.Query().Get("code"))
	return callback
}

func completeOIDCLogin(t *testing.T, handler http.Handler, provider *testOIDCProvider) *http.Cookie {
	t.Helper()
	loginURL, browserCookie := startOIDCLogin(t, handler, provider)
	callback := authorizeOIDCLogin(t, provider, loginURL)
	return oidcSessionCookie(t, handler, provider, callback, browserCookie)
}

func oidcSessionCookie(t *testing.T, handler http.Handler, provider *testOIDCProvider, callback *url.URL, browserCookie *http.Cookie) *http.Cookie {
	t.Helper()
	resp := oidcRequest(t, handler, http.MethodGet, callback.RequestURI(), "", "", browserCookie)
	require.Contains(t, []int{http.StatusFound, http.StatusSeeOther}, resp.StatusCode)
	cookie := activeOIDCCookie(t, resp)
	require.NotEqual(t, browserCookie.Name, cookie.Name)
	require.True(t, isOIDCDeletion(resp, browserCookie), "callback must clear the login cookie")
	rawToken := provider.idToken()
	require.NotEmpty(t, rawToken)
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.NotContains(t, string(body), rawToken)
	require.NotContains(t, resp.Header.Get("Location"), rawToken)
	require.NotContains(t, cookie.Value, rawToken)
	return cookie
}

func activeOIDCCookie(t *testing.T, resp *http.Response) *http.Cookie {
	t.Helper()
	var active []*http.Cookie
	for _, cookie := range resp.Cookies() {
		if cookie.MaxAge >= 0 {
			active = append(active, cookie)
		}
	}
	require.Len(t, active, 1)
	cookie := active[0]
	require.True(t, cookie.HttpOnly)
	require.True(t, cookie.Secure)
	require.Contains(t, []http.SameSite{http.SameSiteLaxMode, http.SameSiteStrictMode}, cookie.SameSite)
	require.NotEmpty(t, cookie.Value)
	return cookie
}

func isOIDCDeletion(resp *http.Response, match *http.Cookie) bool {
	for _, cookie := range resp.Cookies() {
		if cookie.Name == match.Name && cookie.Path == match.Path && cookie.MaxAge < 0 {
			return true
		}
	}
	return false
}

func requireOIDCCallbackDenied(t *testing.T, handler http.Handler, callback *url.URL, cookies ...*http.Cookie) {
	t.Helper()
	resp := oidcRequest(t, handler, http.MethodGet, callback.RequestURI(), "", "", cookies...)
	require.GreaterOrEqual(t, resp.StatusCode, http.StatusBadRequest)
	require.Less(t, resp.StatusCode, http.StatusInternalServerError)
	for _, cookie := range resp.Cookies() {
		require.Negative(t, cookie.MaxAge, "a rejected callback may only clear cookies")
	}
}

func TestMountedOIDCLoginSettings(t *testing.T) {
	provider := newTestOIDCProvider(t)
	for _, cfg := range []Config{provider.config(), provider.confidentialConfig()} {
		cfg.OIDC.Audience = ""
		cfg.OIDC.ExtraScopes = []string{"groups", "openid", "groups"}
		handler, err := newOIDCHandler(nil, nil, cfg, provider.server.Client(), nil)
		require.NoError(t, err)
		res := oidcRequest(t, handler, http.MethodGet, testOIDCPrefix+"/admin/init", "", "")
		require.Equal(t, http.StatusOK, res.StatusCode)
		require.Equal(t, "no-store", res.Header.Get("Cache-Control"))
		body, err := io.ReadAll(res.Body)
		require.NoError(t, err)
		want := map[string]any{
			"authenticated": false, "edition": "oss", "insecure": false,
			"oidc": map[string]any{
				"issuer": provider.server.URL, "display_name": cfg.OIDC.DisplayName,
				"client_id": testOIDCClientID, "audience": testOIDCClientID,
				"redirect_uri": cfg.OIDC.RedirectURI, "scopes": []string{"openid", "groups"},
				"server_side": cfg.OIDC.ClientSecret != "",
			},
		}
		expected, err := json.Marshal(want)
		require.NoError(t, err)
		require.JSONEq(t, string(expected), string(body))
	}
	require.Zero(t, provider.discovery.Load())
}

func TestMountedOIDCSessionOnPeer(t *testing.T) {
	provider := newTestOIDCProvider(t)
	cfg := provider.confidentialConfig()
	handler, err := newOIDCHandler(nil, nil, cfg, provider.server.Client(), nil)
	require.NoError(t, err)
	cookie := completeOIDCLogin(t, handler, provider)
	// A receiving node applies its own policy to the signed ID token.
	cfg.OIDC.Roles = cfg.OIDC.Roles[1:]
	peer, err := newOIDCHandler(nil, nil, cfg, provider.server.Client(), nil)
	require.NoError(t, err)
	readOIDCSession(t, peer, cookie, "viewer")
	cfg.Secret = "rotated-local-fixture-admin-secret"
	rotated, err := newOIDCHandler(nil, nil, cfg, provider.server.Client(), nil)
	require.NoError(t, err)
	require.Equal(t, http.StatusUnauthorized, oidcRequest(t, rotated, http.MethodGet, testOIDCSession, "", "", cookie).StatusCode)
}
