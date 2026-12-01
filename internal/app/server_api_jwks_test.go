// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package app

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cristalhq/jwt/v5"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/xantos008/centrifunahuy-na-go/internal/apiproto"
)

const serverAPITestScope = "centrifugo:api"

type serverAPITestIssuer struct {
	url      string
	audience string
	config   string
	signer   *jwt.Builder
	ready    atomic.Bool
	requests atomic.Int32
}

func newServerAPITestIssuer(t *testing.T, name string) *serverAPITestIssuer {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	signer, err := jwt.NewSignerEdDSA(priv)
	require.NoError(t, err)
	const kid = "current"
	issuer := &serverAPITestIssuer{
		audience: name + "-audience",
		signer:   jwt.NewBuilder(signer, jwt.WithKeyID(kid)),
	}
	keys := fmt.Sprintf(`{"keys":[{"use":"sig","kty":"OKP","crv":"Ed25519","alg":"EdDSA","kid":%q,"x":%q}]}`,
		kid, base64.RawURLEncoding.EncodeToString(pub))
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		issuer.requests.Add(1)
		if !issuer.ready.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, keys)
	}))
	t.Cleanup(server.Close)
	issuer.url = server.URL
	cert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	issuer.config = fmt.Sprintf(`{"enabled":true,"endpoint":%q,"issuer":%q,"audience":%q,"scope":%q,"tls":{"enabled":true,"server_ca_pem":%q}}`,
		server.URL+"/.well-known/jwks.json", issuer.url, issuer.audience, serverAPITestScope, cert)
	return issuer
}

type serverAPITestClaims struct {
	jwt.RegisteredClaims
	Scope json.RawMessage `json:"scope"`
}

func (i *serverAPITestIssuer) token(t *testing.T, configure func(*serverAPITestClaims)) string {
	t.Helper()
	claims := serverAPITestClaims{
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   "service",
			Issuer:    i.url,
			Audience:  []string{i.audience},
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
		},
		Scope: json.RawMessage(`"openid centrifugo:api"`),
	}
	if configure != nil {
		configure(&claims)
	}
	token, err := i.signer.Build(&claims)
	require.NoError(t, err)
	return token.String()
}

type serverAPITestClients struct {
	httpURL string
	grpc    apiproto.CentrifugoApiClient
}

func newServerAPITestClients(t *testing.T, key string, httpIssuer, grpcIssuer *serverAPITestIssuer) serverAPITestClients {
	t.Helper()
	setGRPCPortsFree(t)
	cfg := fmt.Sprintf(`{
		"client":{"token":{"hmac_secret_key":"test-client-key"}},
		"http_api":{"key":%q,"jwks":%s},
		"grpc_api":{"enabled":true,"address":"127.0.0.1","key":%q,"jwks":%s},
		"usage_stats":{"disabled":true}
	}`, key, httpIssuer.config, key, grpcIssuer.config)
	a, err := newTestApp(t, cfg)
	require.NoError(t, err)
	require.NoError(t, a.Start())
	require.NotNil(t, a.grpcAPIServer)
	conn, err := grpc.NewClient(a.grpcAPIServer.ln.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, conn.Close()) })
	return serverAPITestClients{httpURL: "http://" + httpAddr(t, a) + "/api/info", grpc: apiproto.NewCentrifugoApiClient(conn)}
}

func (c serverAPITestClients) checkHTTP(t *testing.T, key, token string, want int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.httpURL, strings.NewReader(`{}`))
	require.NoError(t, err)
	if key != "" {
		req.Header.Set("X-API-Key", key)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, want, resp.StatusCode)
	if want == http.StatusOK {
		var reply struct {
			Error  json.RawMessage
			Result json.RawMessage
		}
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&reply))
		require.Empty(t, reply.Error)
		require.NotEmpty(t, reply.Result)
	}
}

func (c serverAPITestClients) checkGRPC(t *testing.T, key, token string, want codes.Code) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if key != "" {
		ctx = metadata.AppendToOutgoingContext(ctx, "authorization", "apikey "+key)
	}
	if token != "" {
		ctx = metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+token)
	}
	reply, err := c.grpc.Info(ctx, &apiproto.InfoRequest{})
	require.Equal(t, want, status.Code(err))
	if want == codes.OK {
		require.Nil(t, reply.GetError())
		require.NotNil(t, reply.GetResult())
	}
}

func TestAppServerAPIJWKS(t *testing.T) {
	t.Run("with API keys", func(t *testing.T) {
		const key = "test-api-key"
		httpIssuer := newServerAPITestIssuer(t, "http-api")
		grpcIssuer := newServerAPITestIssuer(t, "grpc-api")
		clients := newServerAPITestClients(t, key, httpIssuer, grpcIssuer)
		httpToken, grpcToken := httpIssuer.token(t, nil), grpcIssuer.token(t, nil)

		t.Run("API key only", func(t *testing.T) {
			clients.checkHTTP(t, key, "", http.StatusOK)
			clients.checkGRPC(t, key, "", codes.OK)
			require.Zero(t, httpIssuer.requests.Load())
			require.Zero(t, grpcIssuer.requests.Load())
		})
		t.Run("cold issuer outage", func(t *testing.T) {
			clients.checkHTTP(t, key, httpToken, http.StatusServiceUnavailable)
			clients.checkGRPC(t, key, grpcToken, codes.Unavailable)
			require.Positive(t, httpIssuer.requests.Load())
			require.Positive(t, grpcIssuer.requests.Load())
		})

		httpIssuer.ready.Store(true)
		grpcIssuer.ready.Store(true)
		t.Run("scope string", func(t *testing.T) {
			clients.checkHTTP(t, "", httpToken, http.StatusOK)
			clients.checkGRPC(t, "", grpcToken, codes.OK)
		})
		t.Run("scope array with wrong API key", func(t *testing.T) {
			configure := func(claims *serverAPITestClaims) {
				claims.Scope = json.RawMessage(`["openid","centrifugo:api"]`)
			}
			clients.checkHTTP(t, "other-key", httpIssuer.token(t, configure), http.StatusOK)
			clients.checkGRPC(t, "other-key", grpcIssuer.token(t, configure), codes.OK)
		})
		for _, tt := range []struct {
			name      string
			configure func(*serverAPITestClaims)
		}{
			{name: "wrong issuer", configure: func(claims *serverAPITestClaims) {
				claims.Issuer = "another-service"
			}},
			{name: "wrong audience", configure: func(claims *serverAPITestClaims) {
				claims.Audience = []string{"another-service"}
			}},
			{name: "wrong scope", configure: func(claims *serverAPITestClaims) {
				claims.Scope = json.RawMessage(`"openid centrifugo:api:read"`)
			}},
			{name: "expired token", configure: func(claims *serverAPITestClaims) {
				claims.ExpiresAt = jwt.NewNumericDate(time.Now().Add(-time.Minute))
			}},
		} {
			t.Run(tt.name, func(t *testing.T) {
				clients.checkHTTP(t, key, httpIssuer.token(t, tt.configure), http.StatusUnauthorized)
				clients.checkGRPC(t, key, grpcIssuer.token(t, tt.configure), codes.Unauthenticated)
			})
		}
		t.Run("separate issuers", func(t *testing.T) {
			clients.checkHTTP(t, "", grpcToken, http.StatusUnauthorized)
			clients.checkGRPC(t, "", httpToken, codes.Unauthenticated)
		})
	})

	t.Run("JWKS only", func(t *testing.T) {
		httpIssuer := newServerAPITestIssuer(t, "http-api")
		grpcIssuer := newServerAPITestIssuer(t, "grpc-api")
		httpIssuer.ready.Store(true)
		grpcIssuer.ready.Store(true)
		clients := newServerAPITestClients(t, "", httpIssuer, grpcIssuer)

		clients.checkHTTP(t, "", "", http.StatusUnauthorized)
		clients.checkGRPC(t, "", "", codes.Unauthenticated)
		clients.checkHTTP(t, "", httpIssuer.token(t, nil), http.StatusOK)
		clients.checkGRPC(t, "", grpcIssuer.token(t, nil), codes.OK)
	})
}
