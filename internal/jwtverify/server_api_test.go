// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package jwtverify

import (
	"crypto/sha256"
	"strings"
	"testing"
	"time"

	"github.com/cristalhq/jwt/v5"
	"github.com/stretchr/testify/require"

	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
	"github.com/xantos008/centrifunahuy-na-go/internal/jwks"
)

func newTestServerAPIVerifier(t *testing.T, endpoint *providerJWKSEndpoint, scope string) *ServerAPIVerifier {
	t.Helper()
	v, err := NewServerAPIVerifier(configtypes.APIJWKSConfig{
		Enabled: true, Endpoint: endpoint.url, TLS: endpoint.tls, Scope: scope,
	})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, v.Close()) })
	return v
}

func TestServerAPIVerifierCacheChecksTimeAndRevalidates(t *testing.T) {
	const kid = "current"
	key, pub := testRSAKey(t, 0)
	endpoint := newProviderJWKSEndpoint(t, rsaJWK(kid, pub))
	v := newTestServerAPIVerifier(t, endpoint, "")
	token := rsaTokenWithKID(t, key, kid, `{"sub":"service"}`)
	require.NoError(t, v.Verify(t.Context(), token))
	slot := sha256.Sum256([]byte(token))[0]
	entry := &v.cache[slot]
	require.NotNil(t, entry.key)
	firstCheck := entry.checked
	require.NoError(t, v.Verify(t.Context(), token))
	require.Equal(t, firstCheck, entry.checked)

	entry.checked = time.Now().Add(-time.Minute - time.Second)
	due := entry.checked
	require.NoError(t, v.Verify(t.Context(), token))
	require.True(t, entry.checked.After(due))
	require.EqualValues(t, 1, endpoint.requests.Load())

	entry.expires = jwt.NewNumericDate(time.Now().Add(-time.Minute))
	require.ErrorIs(t, v.Verify(t.Context(), token), ErrInvalidToken)
	entry.expires = nil
	entry.notBefore = jwt.NewNumericDate(time.Now().Add(time.Minute))
	require.ErrorIs(t, v.Verify(t.Context(), token), ErrInvalidToken)
}

func TestServerAPIVerifierCacheClockSkew(t *testing.T) {
	now := time.Unix(1780000000, 0)
	expires := apiTokenEntry{expires: jwt.NewNumericDate(now)}
	require.True(t, expires.validTime(now.Add(time.Second-time.Nanosecond)))
	require.False(t, expires.validTime(now.Add(time.Second)))
	notBefore := apiTokenEntry{notBefore: jwt.NewNumericDate(now)}
	require.True(t, notBefore.validTime(now.Add(-time.Second)))
	require.False(t, notBefore.validTime(now.Add(-time.Second-time.Nanosecond)))
}

func TestServerAPIVerifierCacheChecksKeyIdentity(t *testing.T) {
	const kid = "current"
	oldKey, oldPub := testRSAKey(t, 0)
	newKey, newPub := testRSAKey(t, 1)
	endpoint := newProviderJWKSEndpoint(t, rsaJWK(kid, oldPub))
	v := newTestServerAPIVerifier(t, endpoint, "")
	token := rsaTokenWithKID(t, oldKey, kid, `{"sub":"service"}`)
	require.NoError(t, v.Verify(t.Context(), token))

	// Reset only the key manager to model an already-refreshed key set while
	// keeping the previous successful token verification in the verifier cache.
	endpoint.serveKey(rsaJWK(kid, newPub))
	tc, err := endpoint.tls.ToGoTLSConfig("server API JWKS test")
	require.NoError(t, err)
	next, err := jwks.NewManager(endpoint.url, jwks.WithTLSConfig(tc))
	require.NoError(t, err)
	require.NoError(t, v.keys.Close())
	v.keys = next
	require.ErrorIs(t, v.Verify(t.Context(), token), ErrInvalidToken)
	rotated := rsaTokenWithKID(t, newKey, kid, `{"sub":"service"}`)
	require.NoError(t, v.Verify(t.Context(), rotated))
	require.EqualValues(t, 2, endpoint.requests.Load())
}

func TestServerAPIVerifierRequiresStringScope(t *testing.T) {
	const kid = "current"
	key, pub := testRSAKey(t, 0)
	endpoint := newProviderJWKSEndpoint(t, rsaJWK(kid, pub))
	v := newTestServerAPIVerifier(t, endpoint, "centrifugo:api")
	for _, scope := range []string{
		`null`,
		`0`,
		`["centrifugo:api",42]`,
		`[null,"centrifugo:api"]`,
		`["centrifugo:api",{"domain":"api"}]`,
	} {
		t.Run(scope, func(t *testing.T) {
			token := rsaTokenWithKID(t, key, kid, `{"sub":"service","scope":`+scope+`}`)
			require.ErrorIs(t, v.Verify(t.Context(), token), ErrInvalidToken)
		})
	}
	v = newTestServerAPIVerifier(t, endpoint, "")
	bare := rsaTokenWithKID(t, key, kid, `{"sub":"service"}`)
	require.NoError(t, v.Verify(t.Context(), bare))
}

func TestServerAPIVerifierRequiresSigningKeyUse(t *testing.T) {
	const kid = "current"
	key, pub := testRSAKey(t, 0)
	keyWithoutUse := strings.Replace(rsaJWK(kid, pub), `"use":"sig",`, "", 1)
	endpoint := newProviderJWKSEndpoint(t, keyWithoutUse)
	v := newTestServerAPIVerifier(t, endpoint, "")
	token := rsaTokenWithKID(t, key, kid, `{"sub":"service"}`)
	require.ErrorIs(t, v.Verify(t.Context(), token), jwks.ErrPublicKeyNotFound)
}
