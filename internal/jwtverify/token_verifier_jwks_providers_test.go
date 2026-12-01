// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package jwtverify

import (
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/cristalhq/jwt/v5"
	"github.com/stretchr/testify/require"

	"github.com/xantos008/centrifunahuy-na-go/internal/config"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
	"github.com/xantos008/centrifunahuy-na-go/internal/jwks"
)

type providerJWKSEndpoint struct {
	url      string
	tls      configtypes.TLSConfig
	keyset   atomic.Pointer[string]
	requests atomic.Int32
}

func newProviderJWKSEndpoint(t *testing.T, key string) *providerJWKSEndpoint {
	t.Helper()
	endpoint := &providerJWKSEndpoint{}
	endpoint.serveKey(key)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		endpoint.requests.Add(1)
		keyset := endpoint.keyset.Load()
		if keyset == nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(*keyset))
	}))
	t.Cleanup(server.Close)
	endpoint.url = server.URL
	endpoint.tls = configtypes.TLSConfig{
		Enabled:     true,
		ServerCAPem: configtypes.PEMData(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})),
	}
	return endpoint
}

func (e *providerJWKSEndpoint) serveKey(key string) {
	keyset := `{"keys":[` + key + `]}`
	e.keyset.Store(&keyset)
}

func (e *providerJWKSEndpoint) provider(name, issuer, audience string) configtypes.JWKSProvider {
	return configtypes.JWKSProvider{
		Name: name, Enabled: true, Issuer: issuer, Audience: audience, Endpoint: e.url, TLS: e.tls,
	}
}

func newProviderVerifier(t *testing.T, verifierConfig VerifierConfig) *VerifierJWT {
	t.Helper()
	cfg, err := config.NewContainer(config.DefaultConfig())
	require.NoError(t, err)
	v, err := NewTokenVerifierJWT(verifierConfig, cfg)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, v.Close()) })
	return v
}

func TestJWKSProvidersRouteConnectionTokens(t *testing.T) {
	const kid = "current"
	webKey, webPublic := testRSAKey(t, 0)
	mobileKey, mobilePublic := testRSAKey(t, 1)
	serviceKey, servicePublic := testRSAKey(t, 2)
	web := newProviderJWKSEndpoint(t, rsaJWK(kid, webPublic))
	mobile := newProviderJWKSEndpoint(t, rsaJWK(kid, mobilePublic))
	service := newProviderJWKSEndpoint(t, rsaJWK(kid, servicePublic))
	webProvider := web.provider("web", "accounts", "web")
	webProvider.MetaFromClaim = configtypes.StringKeyValues{{Key: "region", Value: "account.region"}}
	webProvider.LabelsFromClaim = configtypes.StringKeyValues{{Key: "tier", Value: "account.tier"}}
	mobileProvider := mobile.provider("mobile", "accounts", "mobile")
	mobileProvider.MetaFromClaim = configtypes.StringKeyValues{{Key: "region", Value: "device.region"}}
	mobileProvider.LabelsFromClaim = configtypes.StringKeyValues{{Key: "tier", Value: "device.tier"}}
	v := newProviderVerifier(t, VerifierConfig{
		MetaFromClaim:   configtypes.StringKeyValues{{Key: "global_meta", Value: "sub"}},
		LabelsFromClaim: configtypes.StringKeyValues{{Key: "global_label", Value: "sub"}},
		JWKS: configtypes.JWKSConfig{Enabled: true, Providers: []configtypes.JWKSProvider{
			webProvider,
			mobileProvider,
			service.provider("service", "services", ""),
		}},
	})

	const claims = `"sub":"user","meta":{"region":"direct","source":"claim"},"labels":{"tier":"direct","group":"engineering"},` +
		`"account":{"region":"west","tier":"standard"},"device":{"region":"east","tier":"premium"}`
	webToken := rsaTokenWithKID(t, webKey, kid, `{"iss":"accounts","aud":"web",`+claims+`}`)
	webResult, err := v.VerifyConnectToken(webToken, false)
	require.NoError(t, err)
	require.Equal(t, "user", webResult.UserID)
	require.JSONEq(t, `{"region":"direct","source":"claim"}`, string(webResult.Meta))
	require.JSONEq(t, `{"region":"west","source":"claim"}`, string(webResult.MappedMeta))
	require.Equal(t, map[string]string{"tier": "standard", "group": "engineering"}, webResult.Labels)
	require.EqualValues(t, 1, web.requests.Load())
	require.Zero(t, mobile.requests.Load())
	require.Zero(t, service.requests.Load())

	mobileToken := rsaTokenWithKID(t, mobileKey, kid, `{"iss":"accounts","aud":["notifications","mobile"],`+claims+`}`)
	mobileResult, err := v.VerifyConnectToken(mobileToken, false)
	require.NoError(t, err)
	require.Equal(t, "user", mobileResult.UserID)
	require.JSONEq(t, `{"region":"east","source":"claim"}`, string(mobileResult.MappedMeta))
	require.Equal(t, map[string]string{"tier": "premium", "group": "engineering"}, mobileResult.Labels)
	require.EqualValues(t, 1, web.requests.Load())
	require.EqualValues(t, 1, mobile.requests.Load())
	require.Zero(t, service.requests.Load())

	bothAudiences := rsaTokenWithKID(t, webKey, kid, `{"iss":"accounts","aud":["mobile","web"],`+claims+`}`)
	bothResult, err := v.VerifyConnectToken(bothAudiences, false)
	require.NoError(t, err)
	require.Equal(t, webResult, bothResult)

	serviceToken := rsaTokenWithKID(t, serviceKey, kid, `{"iss":"services",`+claims+`}`)
	serviceResult, err := v.VerifyConnectToken(serviceToken, false)
	require.NoError(t, err)
	require.Equal(t, "user", serviceResult.UserID)
	require.JSONEq(t, `{"region":"direct","source":"claim"}`, string(serviceResult.Meta))
	require.Empty(t, serviceResult.MappedMeta)
	require.Equal(t, map[string]string{"tier": "direct", "group": "engineering"}, serviceResult.Labels)
	require.EqualValues(t, 1, service.requests.Load())
}

func TestJWKSProvidersRejectUnroutedTokensAndIgnoreLocalKeys(t *testing.T) {
	const kid = "current"
	key, pub := testRSAKey(t, 0)
	active := newProviderJWKSEndpoint(t, rsaJWK(kid, pub))
	disabled := newProviderJWKSEndpoint(t, rsaJWK(kid, pub))
	cfg := VerifierConfig{
		HMACSecretKey: "secret",
		RSAPublicKey:  pub,
		JWKS: configtypes.JWKSConfig{Enabled: true, Providers: []configtypes.JWKSProvider{
			active.provider("active", "accounts", "web"),
			{Name: "disabled", Issuer: "legacy", Endpoint: disabled.url},
		}},
	}
	v := newProviderVerifier(t, cfg)
	for _, tt := range []struct {
		name   string
		claims string
	}{
		{name: "unknown issuer", claims: `{"sub":"user","iss":"other","aud":"web"}`},
		{name: "unknown audience", claims: `{"sub":"user","iss":"accounts","aud":"mobile"}`},
		{name: "missing audience", claims: `{"sub":"user","iss":"accounts"}`},
		{name: "disabled provider", claims: `{"sub":"user","iss":"legacy"}`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := v.VerifyConnectToken(rsaTokenWithKID(t, key, kid, tt.claims), false)
			require.ErrorIs(t, err, ErrInvalidToken)
		})
	}
	require.Zero(t, active.requests.Load())
	require.Zero(t, disabled.requests.Load())

	localToken, err := getRSATokenBuilder(nil, jwt.WithKeyID(kid)).Build(`{"sub":"user","iss":"accounts","aud":"web"}`)
	require.NoError(t, err)
	_, err = v.VerifyConnectToken(localToken.String(), false)
	require.ErrorIs(t, err, ErrInvalidToken)
	_, err = v.VerifyConnectToken(localToken.String(), true)
	require.ErrorIs(t, err, ErrInvalidToken)

	_, err = v.VerifyConnectToken(rsaTokenWithKID(t, key, "previous", `{"sub":"user","iss":"accounts","aud":"web"}`), false)
	require.ErrorIs(t, err, ErrTokenExpired)

	cfg.JWKS.Providers = nil
	empty := newProviderVerifier(t, cfg)
	_, err = empty.VerifyConnectToken(localToken.String(), false)
	require.ErrorIs(t, err, ErrInvalidToken)
}

func TestJWKSProvidersPrivateIPBlocking(t *testing.T) {
	const kid = "current"
	key, pub := testRSAKey(t, 0)
	jwk := rsaJWK(kid, pub)
	provider := newProviderJWKSEndpoint(t, jwk)
	var legacyRequests atomic.Int32
	legacyHandler := jwksHandler(`{"keys":[` + jwk + `]}`)
	legacy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		legacyRequests.Add(1)
		legacyHandler.ServeHTTP(w, r)
	}))
	t.Cleanup(legacy.Close)
	token := rsaTokenWithKID(t, key, kid, `{"sub":"user","iss":"accounts"}`)

	for _, tt := range []struct {
		name     string
		config   VerifierConfig
		requests *atomic.Int32
	}{
		{
			name: "provider",
			config: VerifierConfig{JWKS: configtypes.JWKSConfig{Enabled: true, Providers: configtypes.JWKSProviders{
				provider.provider("accounts", "accounts", ""),
			}}},
			requests: &provider.requests,
		},
		{
			name:     "legacy",
			config:   VerifierConfig{JWKSPublicEndpoint: legacy.URL},
			requests: &legacyRequests,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			blockedConfig := tt.config
			blockedConfig.JWKSBlockPrivateIPs = true
			blocked := newProviderVerifier(t, blockedConfig)
			_, err := blocked.VerifyConnectToken(token, false)
			require.ErrorIs(t, err, jwks.ErrUnavailable)
			require.Zero(t, tt.requests.Load())

			allowed := newProviderVerifier(t, tt.config)
			connection, err := allowed.VerifyConnectToken(token, false)
			require.NoError(t, err)
			require.Equal(t, "user", connection.UserID)
			require.EqualValues(t, 1, tt.requests.Load())
		})
	}
}

func TestJWKSProvidersKeepConnectionAndSubscriptionConfigSeparate(t *testing.T) {
	const kid = "current"
	connKey, connPublic := testRSAKey(t, 0)
	subKey, subPublic := testRSAKey(t, 1)
	connEndpoint := newProviderJWKSEndpoint(t, rsaJWK(kid, connPublic))
	subEndpoint := newProviderJWKSEndpoint(t, rsaJWK(kid, subPublic))
	conn := newProviderVerifier(t, VerifierConfig{JWKS: configtypes.JWKSConfig{Enabled: true, Providers: []configtypes.JWKSProvider{
		connEndpoint.provider("connection", "accounts", "connect"),
	}}})
	sub := newProviderVerifier(t, VerifierConfig{JWKS: configtypes.JWKSConfig{Enabled: true, Providers: []configtypes.JWKSProvider{
		subEndpoint.provider("subscription", "accounts", "subscribe"),
	}}})

	connToken := rsaTokenWithKID(t, connKey, kid, `{"sub":"user","iss":"accounts","aud":"connect"}`)
	subToken := rsaTokenWithKID(t, subKey, kid, `{"sub":"user","iss":"accounts","aud":"subscribe","channel":"updates"}`)
	_, err := conn.VerifyConnectToken(subToken, false)
	require.ErrorIs(t, err, ErrInvalidToken)
	_, err = sub.VerifySubscribeToken(connToken, false)
	require.ErrorIs(t, err, ErrInvalidToken)
	require.Zero(t, connEndpoint.requests.Load())
	require.Zero(t, subEndpoint.requests.Load())

	connection, err := conn.VerifyConnectToken(connToken, false)
	require.NoError(t, err)
	require.Equal(t, "user", connection.UserID)
	subscription, err := sub.VerifySubscribeToken(subToken, false)
	require.NoError(t, err)
	require.Equal(t, "user", subscription.UserID)
	require.Equal(t, "updates", subscription.Channel)
	require.EqualValues(t, 1, connEndpoint.requests.Load())
	require.EqualValues(t, 1, subEndpoint.requests.Load())
}

func TestJWKSProvidersReloadAndRotate(t *testing.T) {
	oldKey, oldPublic := testRSAKey(t, 0)
	newKey, newPublic := testRSAKey(t, 1)
	provider := newProviderJWKSEndpoint(t, rsaJWK("old", oldPublic))
	other := newProviderJWKSEndpoint(t, rsaJWK("new", newPublic))
	other.keyset.Store(nil)
	cfg := VerifierConfig{JWKS: configtypes.JWKSConfig{Enabled: true, Providers: []configtypes.JWKSProvider{
		provider.provider("primary", "accounts", ""),
		other.provider("other", "services", ""),
	}}}
	v := newProviderVerifier(t, cfg)

	const accountClaims = `{"sub":"user","iss":"accounts"}`
	oldToken := rsaTokenWithKID(t, oldKey, "old", accountClaims)
	newToken := rsaTokenWithKID(t, newKey, "new", accountClaims)
	serviceToken := rsaTokenWithKID(t, newKey, "new", `{"sub":"service-user","iss":"services"}`)
	_, err := v.VerifyConnectToken(oldToken, false)
	require.NoError(t, err)
	_, err = v.VerifyConnectToken(newToken, false)
	require.ErrorIs(t, err, ErrTokenExpired)
	require.Zero(t, other.requests.Load())

	_, err = v.VerifyConnectToken(serviceToken, false)
	require.ErrorIs(t, err, jwks.ErrUnavailable)
	_, err = v.VerifyConnectToken(oldToken, false)
	require.NoError(t, err)

	other.serveKey(rsaJWK("new", newPublic))
	_, err = v.VerifyConnectToken(serviceToken, false)
	require.NoError(t, err)

	provider.serveKey(rsaJWK("new", newPublic))
	require.NoError(t, v.Reload(cfg))
	_, err = v.VerifyConnectToken(newToken, false)
	require.NoError(t, err)
	_, err = v.VerifyConnectToken(oldToken, false)
	require.ErrorIs(t, err, ErrTokenExpired)
}

func TestJWKSProvidersConcurrentReload(t *testing.T) {
	const kid = "current"
	key, pub := testRSAKey(t, 0)
	first := newProviderJWKSEndpoint(t, rsaJWK(kid, pub))
	second := newProviderJWKSEndpoint(t, rsaJWK(kid, pub))
	providerConfig := func(endpoint *providerJWKSEndpoint) VerifierConfig {
		return VerifierConfig{JWKS: configtypes.JWKSConfig{Enabled: true, Providers: []configtypes.JWKSProvider{
			endpoint.provider("accounts", "accounts", ""),
		}}}
	}
	configs := []VerifierConfig{providerConfig(first), providerConfig(second)}
	v := newProviderVerifier(t, configs[0])
	token := rsaTokenWithKID(t, key, kid, `{"sub":"user","iss":"accounts"}`)

	var workers sync.WaitGroup
	errs := make(chan error, 3)
	workers.Go(func() {
		for i := range 30 {
			if err := v.Reload(configs[i%len(configs)]); err != nil {
				errs <- err
				return
			}
		}
	})
	for range 2 {
		workers.Go(func() {
			for range 50 {
				if _, err := v.VerifyConnectToken(token, false); err != nil {
					errs <- err
					return
				}
			}
		})
	}
	workers.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
}

func TestJWKSProvidersDiscardReloadAndClose(t *testing.T) {
	const kid = "current"
	key, pub := testRSAKey(t, 0)
	endpoint := newProviderJWKSEndpoint(t, rsaJWK(kid, pub))
	cfg := VerifierConfig{JWKS: configtypes.JWKSConfig{Enabled: true, Providers: configtypes.JWKSProviders{
		endpoint.provider("accounts", "accounts", ""),
	}}}
	v := newProviderVerifier(t, cfg)
	pending := VerifierConfig{JWKS: configtypes.JWKSConfig{Enabled: true, Providers: configtypes.JWKSProviders{
		endpoint.provider("services", "services", ""),
	}}}
	_, discard, err := v.PrepareReload(pending)
	require.NoError(t, err)
	discard()
	_, err = v.VerifyConnectToken(rsaTokenWithKID(t, key, kid, `{"sub":"user","iss":"accounts"}`), false)
	require.NoError(t, err)

	apply, _, err := v.PrepareReload(pending)
	require.NoError(t, err)
	require.NoError(t, v.Close())
	apply()
	require.Nil(t, v.providers.match(jwt.RegisteredClaims{Issuer: "services"}))
	require.NoError(t, v.Close())
	require.Error(t, v.Reload(pending))
}

func FuzzJWKSProviderRoutes(f *testing.F) {
	routes := providerRoutes{
		"accounts": {{audience: "web"}, {audience: "mobile"}},
		"services": {{}},
	}
	f.Add("accounts", "web")
	f.Add("accounts", "mobile,web")
	f.Add("accounts", "web,mobile")
	f.Add("accounts", "notifications,mobile")
	f.Add("accounts", "")
	f.Add("services", "")
	f.Add("other", "web")
	f.Fuzz(func(t *testing.T, issuer, audienceList string) {
		if len(issuer)+len(audienceList) > 1024 {
			t.Skip()
		}
		audiences := strings.Split(audienceList, ",")
		var want *jwksProvider
		switch {
		case issuer == "services":
			want = &routes["services"][0]
		case issuer == "accounts" && slices.Contains(audiences, "web"):
			want = &routes["accounts"][0]
		case issuer == "accounts" && slices.Contains(audiences, "mobile"):
			want = &routes["accounts"][1]
		}
		got := routes.match(jwt.RegisteredClaims{Issuer: issuer, Audience: audiences})
		if got != want {
			t.Errorf("match(%q, %q) = %v, want %v", issuer, audiences, got, want)
		}
	})
}
