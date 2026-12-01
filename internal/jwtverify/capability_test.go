// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package jwtverify

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
	"github.com/xantos008/centrifunahuy-na-go/internal/pro/capability"
)

func TestVerifiedJWTCaps(t *testing.T) {
	v := newProviderVerifier(t, VerifierConfig{HMACSecretKey: "secret"})
	for _, tt := range []struct {
		name    string
		payload string
		invalid bool
		want    bool
	}{
		{name: "absent", payload: `{"sub":"user"}`},
		{name: "null", payload: `{"sub":"user","caps":null}`},
		{name: "exact claim name only", payload: `{"sub":"user","CAPS":[{"channels":["news"],"allow":["sub"]}]}`},
		{name: "last exact name wins", payload: `{"sub":"user","caps":true,"\u0063aps":[{"channels":["news"],"allow":["sub"]}]}`, want: true},
		{name: "capitalized channels ignored", payload: `{"sub":"user","caps":[{"Channels":["news"],"allow":["sub"]}]}`},
		{name: "capitalized allow ignored", payload: `{"sub":"user","caps":[{"channels":["news"],"ALLOW":["sub"]}]}`},
		{name: "capitalized match ignored", payload: `{"sub":"user","caps":[{"channels":["news"],"allow":["sub"],"MATCH":"regex"}]}`, want: true},
		{name: "unrecognized rule fields ignored", payload: `{"sub":"user","caps":[{"channels":["news"],"allow":["sub"],"Allow":["pub"],"future":{"value":true}}]}`, want: true},
		{name: "last exact nested name wins", payload: `{"sub":"user","caps":[{"channels":true,"\u0063hannels":["news"],"allow":["pub"],"allow":["sub"]}]}`, want: true},
		{name: "malformed claim", payload: `{"sub":"user","caps":{"channels":["news"],"allow":["sub"]}}`, invalid: true},
		{name: "malformed rule", payload: `{"sub":"user","caps":[{"channels":"news","allow":["sub"]}]}`, invalid: true},
		{name: "null rule", payload: `{"sub":"user","caps":[null]}`, invalid: true},
		{name: "null channels", payload: `{"sub":"user","caps":[{"channels":null,"allow":["sub"]}]}`, invalid: true},
		{name: "null channel item", payload: `{"sub":"user","caps":[{"channels":["news",null],"allow":["sub"]}]}`, invalid: true},
		{name: "null allow", payload: `{"sub":"user","caps":[{"channels":["news"],"allow":null}]}`, invalid: true},
		{name: "null allow item", payload: `{"sub":"user","caps":[{"channels":["news"],"allow":["sub",null]}]}`, invalid: true},
		{name: "null match", payload: `{"sub":"user","caps":[{"channels":["news"],"allow":["sub"],"match":null}]}`, invalid: true},
		{name: "malformed regex", payload: `{"sub":"user","caps":[{"channels":["[private channel"],"match":"regex","allow":["sub"]}]}`, invalid: true},
		{name: "subscription token", payload: `{"sub":"user","channel":"news","caps":[{"channels":["news"],"allow":["sub"]}]}`, invalid: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			token, err := v.VerifyConnectToken(buildHMACToken(t, tt.payload), false)
			if tt.invalid {
				require.ErrorIs(t, err, ErrInvalidToken)
				require.Zero(t, token)
				return
			}
			require.NoError(t, err)
			require.Equal(t, "user", token.UserID)
			if tt.want {
				require.NotNil(t, token.Caps)
				require.True(t, token.Caps.Allows("news", capability.Sub))
				require.False(t, token.Caps.Allows("news", capability.Pub))
				require.False(t, token.Caps.Allows("news_extra", capability.Sub))
				require.False(t, token.Caps.Allows("other", capability.Sub))
			} else {
				require.Nil(t, token.Caps)
			}
		})
	}

	t.Run("capability errors omit claim contents", func(t *testing.T) {
		for _, rawCaps := range []string{`{"private channel":1}`, `[{"channels":["[private channel"],"match":"regex","allow":["sub"]}]`} {
			token, err := v.VerifyConnectToken(buildHMACToken(t, `{"sub":"user","caps":`+rawCaps+`}`), false)
			require.EqualError(t, err, ErrInvalidToken.Error())
			require.Zero(t, token)
		}
	})
}

func TestVerifiedJWTAllow(t *testing.T) {
	v := newProviderVerifier(t, VerifierConfig{HMACSecretKey: "secret"})
	for _, tt := range []struct {
		name    string
		payload string
		want    capability.Mask
		invalid bool
	}{
		{name: "absent", payload: `{"sub":"user","channel":"news"}`},
		{name: "null", payload: `{"sub":"user","channel":"news","allow":null}`},
		{name: "exact claim name only", payload: `{"sub":"user","channel":"news","ALLOW":["pub"]}`},
		{name: "last exact name wins", payload: `{"sub":"user","channel":"news","allow":["sub"],"allow":["pub","hst","prs","unknown"]}`, want: capability.Pub | capability.Hst | capability.Prs},
		{name: "malformed", payload: `{"sub":"user","channel":"news","allow":[42]}`, invalid: true},
		{name: "null grant", payload: `{"sub":"user","channel":"news","allow":[null]}`, invalid: true},
		{name: "connection token", payload: `{"sub":"user","allow":["pub"]}`, invalid: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			token, err := v.VerifySubscribeToken(buildHMACToken(t, tt.payload), false)
			if tt.invalid {
				require.ErrorIs(t, err, ErrInvalidToken)
				require.Zero(t, token)
				return
			}
			require.NoError(t, err)
			require.Equal(t, "user", token.UserID)
			require.Equal(t, "news", token.Channel)
			require.Equal(t, tt.want, token.Allow)
		})
	}
}

func TestJWTCapsRequireAuthenticatedSignature(t *testing.T) {
	v := newProviderVerifier(t, VerifierConfig{HMACSecretKey: "other-test-key"})
	connect := buildHMACToken(t, `{"sub":"user","caps":[{"channels":["news"],"allow":["sub"]}]}`)
	subscribe := buildHMACToken(t, `{"sub":"user","channel":"news","allow":["pub"]}`)
	badCaps := buildHMACToken(t, `{"sub":"user","caps":true}`)
	badAllow := buildHMACToken(t, `{"sub":"user","channel":"news","allow":true}`)

	for _, token := range []string{connect, badCaps} {
		conn, err := v.VerifyConnectToken(token, false)
		require.ErrorIs(t, err, ErrInvalidToken)
		require.Zero(t, conn)
		conn, err = v.VerifyConnectToken(token, true)
		require.NoError(t, err)
		require.Nil(t, conn.Caps)
	}
	for _, token := range []string{subscribe, badAllow} {
		sub, err := v.VerifySubscribeToken(token, false)
		require.ErrorIs(t, err, ErrInvalidToken)
		require.Zero(t, sub)
		sub, err = v.VerifySubscribeToken(token, true)
		require.NoError(t, err)
		require.Zero(t, sub.Allow)
	}

	require.NoError(t, v.Reload(VerifierConfig{HMACSecretKey: "secret"}))
	conn, err := v.VerifyConnectToken(connect, false)
	require.NoError(t, err)
	require.NotNil(t, conn.Caps)
	require.True(t, conn.Caps.Allows("news", capability.Sub))
	sub, err := v.VerifySubscribeToken(subscribe, false)
	require.NoError(t, err)
	require.Equal(t, capability.Pub, sub.Allow)

	require.NoError(t, v.Reload(VerifierConfig{HMACSecretKey: "other-test-key"}))
	conn, err = v.VerifyConnectToken(connect, false)
	require.ErrorIs(t, err, ErrInvalidToken)
	require.Zero(t, conn)
	sub, err = v.VerifySubscribeToken(subscribe, false)
	require.ErrorIs(t, err, ErrInvalidToken)
	require.Zero(t, sub)
}

func TestJWTCapsRequireValidRegisteredClaims(t *testing.T) {
	v := newProviderVerifier(t, VerifierConfig{HMACSecretKey: "secret"})
	conn, err := v.VerifyConnectToken(buildHMACToken(t, `{"sub":"user","exp":1,"caps":true}`), false)
	require.ErrorIs(t, err, ErrTokenExpired)
	require.Zero(t, conn)
	sub, err := v.VerifySubscribeToken(buildHMACToken(t, `{"sub":"user","exp":1,"channel":"news","allow":true}`), false)
	require.ErrorIs(t, err, ErrTokenExpired)
	require.Zero(t, sub)
}

func TestJWTCapsWithProviderSignatureVerification(t *testing.T) {
	const kid = "current"
	key, public := testRSAKey(t, 0)
	other, _ := testRSAKey(t, 1)
	endpoint := newProviderJWKSEndpoint(t, rsaJWK(kid, public))
	v := newProviderVerifier(t, VerifierConfig{JWKS: configtypes.JWKSConfig{
		Enabled: true,
		Providers: configtypes.JWKSProviders{
			endpoint.provider("web", "accounts", "web"),
		},
	}})
	const connect = `{"iss":"accounts","aud":"web","sub":"user","caps":[{"channels":["news"],"allow":["sub"]}]}`
	const subscribe = `{"iss":"accounts","aud":"web","sub":"user","channel":"news","allow":["pub"]}`

	conn, err := v.VerifyConnectToken(rsaTokenWithKID(t, key, kid, connect), true)
	require.NoError(t, err)
	require.NotNil(t, conn.Caps)
	require.True(t, conn.Caps.Allows("news", capability.Sub))
	sub, err := v.VerifySubscribeToken(rsaTokenWithKID(t, key, kid, subscribe), true)
	require.NoError(t, err)
	require.Equal(t, capability.Pub, sub.Allow)

	conn, err = v.VerifyConnectToken(rsaTokenWithKID(t, other, kid, connect), true)
	require.ErrorIs(t, err, ErrInvalidToken)
	require.Zero(t, conn)
	sub, err = v.VerifySubscribeToken(rsaTokenWithKID(t, other, kid, subscribe), true)
	require.ErrorIs(t, err, ErrInvalidToken)
	require.Zero(t, sub)
}

func FuzzCapabilityJWTClaims(f *testing.F) {
	for _, seed := range []string{
		`{"caps":[{"channels":["news"],"allow":["sub"]}],"allow":["pub","hst"]}`,
		`{"caps":[{"channels":["news"],"allow":["sub"],"MATCH":"regex","future":{}}],"ALLOW":["pub"]}`,
		`{"caps":null,"allow":null}`,
		`{"caps":[null],"allow":[null]}`,
		`{"caps":[{"channels":["news"],"allow":["sub"]},{"channels":["sports",null],"allow":["sub"]}],"allow":["pub",42]}`,
		`{"caps":[{"channels":["["],"allow":["sub"],"match":"regex"}],"allow":{}}`,
	} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, payload []byte) {
		// The claims decoder rejects invalid JSON before either capability parser runs.
		if !json.Valid(payload) {
			return
		}
		_, _, claim := directConnectionClaims(payload)
		caps, err := connectionCapabilities(claim)
		if err != nil {
			require.ErrorIs(t, err, ErrInvalidToken)
			require.Nil(t, caps)
		}
		allow, err := subscriptionCapabilities(payload)
		if err != nil {
			require.ErrorIs(t, err, ErrInvalidToken)
			require.Zero(t, allow)
		}
	})
}
