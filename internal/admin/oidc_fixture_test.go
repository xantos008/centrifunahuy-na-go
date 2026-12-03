// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package admin

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cristalhq/jwt/v5"
	"github.com/rakutentech/jwk-go/jwk"
	"github.com/stretchr/testify/require"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
)

const (
	testOIDCOrigin         = "https://admin.example.test"
	testOIDCPrefix         = "/ops"
	testOIDCAPI            = testOIDCPrefix + "/admin/api"
	testOIDCCallback       = testOIDCPrefix + "/admin/oidc/callback"
	testOIDCPublicCallback = testOIDCPrefix + "/sso"
	testOIDCLogin          = testOIDCPrefix + "/admin/x/v1/oidc/login"
	testOIDCSession        = testOIDCPrefix + "/admin/x/v1/oidc/session"
	testOIDCLogout         = testOIDCPrefix + "/admin/x/v1/oidc/logout"
	testOIDCClientID       = "operator-ui"
	testOIDCAudience       = "cedrazeka-admin"
	testOIDCClientSecret   = "local-fixture-client-secret"
	testOIDCKeyID          = "fixture-key"
)

type testOIDCClaims struct {
	jwt.RegisteredClaims
	Allowed  bool     `json:"allowed"`
	Groups   []string `json:"groups"`
	Nonce    string   `json:"nonce,omitempty"`
	idSigner jwt.Signer
}

type testOIDCCode struct {
	clientID  string
	redirect  string
	challenge string
	claims    testOIDCClaims
}

type testOIDCProvider struct {
	server       *httptest.Server
	signer       jwt.Signer
	key          *jwk.KeySpec
	confidential atomic.Bool
	discovery    atomic.Int32
	exchanges    atomic.Int32
	mu           sync.Mutex
	issued       int
	codes        map[string]testOIDCCode
	identity     func(*testOIDCClaims)
	lastIDToken  string
}

func newTestOIDCProvider(t *testing.T) *testOIDCProvider {
	t.Helper()
	privateKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	signer, err := jwt.NewSignerRS(jwt.RS256, privateKey)
	require.NoError(t, err)
	publicKey := jwk.NewSpecWithID(testOIDCKeyID, &privateKey.PublicKey)
	publicKey.Use = "sig"
	publicKey.Algorithm = "RS256"
	provider := &testOIDCProvider{signer: signer, key: publicKey, codes: make(map[string]testOIDCCode)}
	provider.server = httptest.NewTLSServer(http.HandlerFunc(provider.serveHTTP))
	t.Cleanup(provider.server.Close)
	return provider
}

func (p *testOIDCProvider) config() Config {
	return Config{
		HandlerPrefix: testOIDCPrefix + "/",
		Password:      "local-fixture-password",
		Secret:        "local-fixture-admin-secret-32-bytes",
		OIDC: configtypes.AdminOIDC{
			Enabled:     true,
			DisplayName: "Local login",
			Issuer:      p.server.URL,
			ClientID:    testOIDCClientID,
			Audience:    testOIDCAudience,
			RedirectURI: testOIDCOrigin + testOIDCPublicCallback,
			AccessCEL:   "claims.allowed == true",
			Roles: []configtypes.AdminOIDCRole{
				{Role: "admin", CEL: `claims.groups.exists(group, group == "operators")`},
				{Role: "viewer", CEL: `claims.groups.exists(group, group == "readers")`},
			},
		},
	}
}

func (p *testOIDCProvider) confidentialConfig() Config {
	p.confidential.Store(true)
	cfg := p.config()
	cfg.OIDC.ClientSecret = testOIDCClientSecret
	cfg.OIDC.RedirectURI = testOIDCOrigin + testOIDCCallback
	return cfg
}

func (p *testOIDCProvider) claims(audience string) testOIDCClaims {
	now := time.Now()
	return testOIDCClaims{
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    p.server.URL,
			Subject:   "fixture-operator",
			Audience:  []string{audience},
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(time.Hour)),
		},
		Allowed: true,
		Groups:  []string{"operators", "readers"},
	}
}

func (p *testOIDCProvider) accessToken(t *testing.T, claims testOIDCClaims, signer jwt.Signer) string {
	t.Helper()
	token, err := jwt.NewBuilder(signer, jwt.WithKeyID(testOIDCKeyID)).Build(claims)
	require.NoError(t, err)
	return token.String()
}

func (p *testOIDCProvider) setIdentity(change func(*testOIDCClaims)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.identity = change
}

func (p *testOIDCProvider) idToken() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.lastIDToken
}

func (p *testOIDCProvider) serveHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/.well-known/openid-configuration":
		p.discovery.Add(1)
		issuer := p.server.URL
		writeTestOIDCJSON(w, map[string]any{
			"issuer": issuer, "authorization_endpoint": issuer + "/authorize",
			"token_endpoint": issuer + "/token", "jwks_uri": issuer + "/keys",
			"response_types_supported": []string{"code"}, "subject_types_supported": []string{"public"},
			"id_token_signing_alg_values_supported": []string{"RS256"},
			"token_endpoint_auth_methods_supported": []string{"client_secret_basic", "client_secret_post", "none"},
			"code_challenge_methods_supported":      []string{"S256"},
		})
	case "/keys":
		writeTestOIDCJSON(w, jwk.KeySpecSet{Keys: []jwk.KeySpec{*p.key}})
	case "/authorize":
		p.authorize(w, r)
	case "/token":
		p.exchange(w, r)
	default:
		http.NotFound(w, r)
	}
}

func (p *testOIDCProvider) authorize(w http.ResponseWriter, r *http.Request) {
	params := r.URL.Query()
	challenge := params.Get("code_challenge")
	claims := p.claims(testOIDCClientID)
	claims.Nonce = params.Get("nonce")
	callback := testOIDCPublicCallback
	if p.confidential.Load() {
		callback = testOIDCCallback
	}
	if r.Method != http.MethodGet || params.Get("response_type") != "code" ||
		params.Get("code_challenge_method") != "S256" || len(challenge) != 43 ||
		params.Get("client_id") != testOIDCClientID || params.Get("state") == "" || claims.Nonce == "" ||
		params.Get("redirect_uri") != testOIDCOrigin+callback {
		http.Error(w, "invalid authorization request", http.StatusBadRequest)
		return
	}
	p.mu.Lock()
	if p.identity != nil {
		p.identity(&claims)
	}
	p.issued++
	code := strconv.Itoa(p.issued)
	p.codes[code] = testOIDCCode{clientID: testOIDCClientID, redirect: params.Get("redirect_uri"), challenge: challenge, claims: claims}
	p.mu.Unlock()
	redirect := params.Get("redirect_uri") + "?" + url.Values{"code": {code}, "state": {params.Get("state")}}.Encode()
	http.Redirect(w, r, redirect, http.StatusFound)
}

func (p *testOIDCProvider) exchange(w http.ResponseWriter, r *http.Request) {
	p.exchanges.Add(1)
	if r.Method != http.MethodPost || r.ParseForm() != nil {
		http.Error(w, "invalid token request", http.StatusBadRequest)
		return
	}
	clientID, secret, basicAuth := r.BasicAuth()
	if !basicAuth {
		clientID, secret = r.PostForm.Get("client_id"), r.PostForm.Get("client_secret")
	}
	expectedSecret := ""
	if p.confidential.Load() {
		expectedSecret = testOIDCClientSecret
	}
	code := r.PostForm.Get("code")
	verifier := r.PostForm.Get("code_verifier")
	challenge := sha256.Sum256([]byte(verifier))
	p.mu.Lock()
	issued, ok := p.codes[code]
	if !ok || r.PostForm.Get("grant_type") != "authorization_code" || issued.clientID != clientID ||
		issued.redirect != r.PostForm.Get("redirect_uri") || secret != expectedSecret ||
		len(verifier) < 43 || len(verifier) > 128 || issued.challenge != base64.RawURLEncoding.EncodeToString(challenge[:]) {
		p.mu.Unlock()
		http.Error(w, "invalid code exchange", http.StatusBadRequest)
		return
	}
	delete(p.codes, code)
	p.mu.Unlock()

	idSigner := p.signer
	if issued.claims.idSigner != nil {
		idSigner = issued.claims.idSigner
	}
	builder := jwt.NewBuilder(idSigner, jwt.WithKeyID(testOIDCKeyID))
	idToken, err := builder.Build(issued.claims)
	if err != nil {
		http.Error(w, "could not issue ID token", http.StatusInternalServerError)
		return
	}
	accessClaims := issued.claims
	accessClaims.Audience, accessClaims.Nonce = []string{testOIDCAudience}, ""
	accessToken, err := jwt.NewBuilder(p.signer, jwt.WithKeyID(testOIDCKeyID)).Build(accessClaims)
	if err != nil {
		http.Error(w, "could not issue access token", http.StatusInternalServerError)
		return
	}
	p.mu.Lock()
	p.lastIDToken = idToken.String()
	p.mu.Unlock()
	writeTestOIDCJSON(w, map[string]any{
		"access_token": accessToken.String(), "id_token": idToken.String(),
		"token_type": "Bearer", "expires_in": 3600,
	})
}

func writeTestOIDCJSON(w http.ResponseWriter, data any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(data)
}

func httptestAdminRequest(method, path, body string) *http.Request {
	return httptest.NewRequest(method, testOIDCOrigin+path, strings.NewReader(body))
}

func performAdminRequest(t *testing.T, handler http.Handler, req *http.Request) *http.Response {
	t.Helper()
	resp := httptest.NewRecorder()
	handler.ServeHTTP(resp, req)
	result := resp.Result()
	t.Cleanup(func() { _ = result.Body.Close() })
	return result
}

type testOIDCTransport struct {
	http.RoundTripper
	offline atomic.Bool
	refused atomic.Int32
}

func (t *testOIDCTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if t.offline.Load() {
		t.refused.Add(1)
		return nil, &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("fixture provider unavailable")}
	}
	return t.RoundTripper.RoundTrip(req)
}
