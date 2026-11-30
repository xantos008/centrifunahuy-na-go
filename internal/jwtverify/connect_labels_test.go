// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package jwtverify

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/xantos008/centrifunahuy-na-go/internal/config"
)

func TestConnectTokenLabels(t *testing.T) {
	cfg, err := config.NewContainer(config.DefaultConfig())
	require.NoError(t, err)
	verifier, err := NewTokenVerifierJWT(VerifierConfig{HMACSecretKey: "secret"}, cfg)
	require.NoError(t, err)
	builder := getRSATokenBuilder(nil)

	tests := []struct {
		name    string
		payload string
		want    map[string]string
		invalid bool
	}{
		{name: "absent", payload: `{"sub":"user"}`},
		{name: "null claim", payload: `{"sub":"user","labels":null}`},
		{name: "empty object", payload: `{"sub":"user","labels":{}}`},
		{name: "unrelated claims", payload: `{"sub":"user","LABELS":{"tenant":"east"},"Labels":true}`},
		{
			name:    "string values",
			payload: `{"sub":"user","labels":{"tenant":"east","display":"🌱","optional":""}}`,
			want:    map[string]string{"tenant": "east", "display": "🌱", "optional": ""},
		},
		{
			name:    "escaped claim name",
			payload: `{"sub":"user","\u006cabels":{"tenant":"east"},"LABELS":true}`,
			want:    map[string]string{"tenant": "east"},
		},
		{
			name:    "last exact claim wins",
			payload: `{"sub":"user","labels":{"old":"west"},"labels":{"tenant":"east"}}`,
			want:    map[string]string{"tenant": "east"},
		},
		{name: "array claim", payload: `{"sub":"user","labels":[]}`, invalid: true},
		{name: "string claim", payload: `{"sub":"user","labels":"east"}`, invalid: true},
		{name: "number value", payload: `{"sub":"user","labels":{"tenant":123}}`, invalid: true},
		{name: "boolean value", payload: `{"sub":"user","labels":{"tenant":true}}`, invalid: true},
		{name: "object value", payload: `{"sub":"user","labels":{"tenant":{}}}`, invalid: true},
		{name: "array value", payload: `{"sub":"user","labels":{"tenant":[]}}`, invalid: true},
		{name: "null value", payload: `{"sub":"user","labels":{"tenant":"east","other":null}}`, invalid: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			signed, err := builder.Build(tt.payload)
			require.NoError(t, err)
			token, err := verifier.VerifyConnectToken(signed.String(), false)
			if tt.invalid {
				require.ErrorIs(t, err, ErrInvalidToken)
				require.Zero(t, token)
				return
			}

			require.NoError(t, err)
			require.Equal(t, "user", token.UserID)
			if len(tt.want) == 0 {
				require.Empty(t, token.Labels)
				return
			}
			require.Equal(t, tt.want, token.Labels)
		})
	}

	t.Run("invalid signature", func(t *testing.T) {
		otherVerifier, err := NewTokenVerifierJWT(VerifierConfig{HMACSecretKey: "other-test-key"}, cfg)
		require.NoError(t, err)
		signed, err := builder.Build(`{"sub":"user","labels":{"tenant":"east"}}`)
		require.NoError(t, err)
		token, signatureErr := otherVerifier.VerifyConnectToken(signed.String(), false)
		require.ErrorIs(t, signatureErr, ErrInvalidToken)
		require.Zero(t, token)

		malformedLabels, err := builder.Build(`{"sub":"user","labels":{"tenant":null}}`)
		require.NoError(t, err)
		token, err = otherVerifier.VerifyConnectToken(malformedLabels.String(), false)
		require.EqualError(t, err, signatureErr.Error())
		require.Zero(t, token)
	})
}
