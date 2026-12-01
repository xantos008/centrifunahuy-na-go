// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package jwtverify

import (
	"encoding/json"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/require"

	"github.com/xantos008/centrifunahuy-na-go/internal/config"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
)

func TestConnectTokenLabelMappings(t *testing.T) {
	cfg, err := config.NewContainer(config.DefaultConfig())
	require.NoError(t, err)
	verifier, err := NewTokenVerifierJWT(VerifierConfig{
		HMACSecretKey: "secret",
		LabelsFromClaim: configtypes.StringKeyValues{
			{Key: "region", Value: "deployment.region"},
			{Key: "tier", Value: "subscription.tier"},
			{Key: "literal", Value: `custom.role\!\*`},
			{Key: "count", Value: "count"},
			{Key: "ratio", Value: "ratio"},
			{Key: "enabled", Value: "enabled"},
			{Key: "paused", Value: "paused"},
			{Key: "features", Value: "features"},
			{Key: "primary_feature", Value: "features.0"},
			{Key: "settings", Value: "settings"},
			{Key: "empty", Value: "empty"},
			{Key: "cleared", Value: "cleared"},
		},
	}, cfg)
	require.NoError(t, err)
	builder := getRSATokenBuilder(nil)

	tests := []struct {
		name    string
		payload string
		want    map[string]string
	}{
		{
			name: "overrides collisions and preserves other direct labels",
			payload: `{
				"sub": "user",
				"deployment": {"region": "east"},
				"labels": {"region": "west", "tier": "pro", "team": "platform"}
			}`,
			want: map[string]string{"region": "east", "tier": "pro", "team": "platform"},
		},
		{
			name: "converts matched values",
			payload: `{
				"sub": "user",
				"custom": {"role!candidate": "viewer", "role!*": "editor"},
				"count": 9007199254740993,
				"ratio": 1.25e-3,
				"enabled": true,
				"paused": false,
				"features": ["api", "dashboard"],
				"settings": {"level": 1},
				"empty": "",
				"cleared": null,
				"labels": {"empty": "fallback", "cleared": "fallback"}
			}`,
			want: map[string]string{
				"literal":         "editor",
				"count":           "9007199254740993",
				"ratio":           "0.00125",
				"enabled":         "true",
				"paused":          "false",
				"features":        `["api", "dashboard"]`,
				"primary_feature": "api",
				"settings":        `{"level": 1}`,
				"empty":           "",
				"cleared":         "",
			},
		},
		{
			name:    "missing mapped claims leave labels absent",
			payload: `{"sub":"user"}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			signed, err := builder.Build(tt.payload)
			require.NoError(t, err)
			token, err := verifier.VerifyConnectToken(signed.String(), false)
			require.NoError(t, err)
			require.Equal(t, "user", token.UserID)
			if tt.want == nil {
				require.Empty(t, token.Labels)
				return
			}
			require.Equal(t, tt.want, token.Labels)
		})
	}

	t.Run("mapping cannot replace a malformed direct label", func(t *testing.T) {
		signed, err := builder.Build(`{"sub":"user","deployment":{"region":"east"},"labels":{"region":12}}`)
		require.NoError(t, err)
		token, err := verifier.VerifyConnectToken(signed.String(), false)
		require.ErrorIs(t, err, ErrInvalidToken)
		require.Zero(t, token)
	})

	t.Run("invalid signature", func(t *testing.T) {
		otherVerifier, err := NewTokenVerifierJWT(VerifierConfig{
			HMACSecretKey:   "other-test-key",
			LabelsFromClaim: configtypes.StringKeyValues{{Key: "region", Value: "deployment.region"}},
		}, cfg)
		require.NoError(t, err)
		signed, err := builder.Build(`{"sub":"user","deployment":{"region":"east"}}`)
		require.NoError(t, err)
		token, err := otherVerifier.VerifyConnectToken(signed.String(), false)
		require.ErrorIs(t, err, ErrInvalidToken)
		require.Zero(t, token)
	})
}

func TestConnectTokenLabelMappingsReload(t *testing.T) {
	cfg, err := config.NewContainer(config.DefaultConfig())
	require.NoError(t, err)
	verifierConfig := VerifierConfig{HMACSecretKey: "secret"}
	verifier, err := NewTokenVerifierJWT(verifierConfig, cfg)
	require.NoError(t, err)
	signed, err := getRSATokenBuilder(nil).Build(`{
		"sub":"user",
		"deployment":{"region":"east"},
		"fallback":{"region":"central"},
		"labels":{"region":"west","team":"platform"}
	}`)
	require.NoError(t, err)

	verifyLabels := func(region string) {
		t.Helper()
		token, err := verifier.VerifyConnectToken(signed.String(), false)
		require.NoError(t, err)
		require.Equal(t, map[string]string{"region": region, "team": "platform"}, token.Labels)
	}

	verifyLabels("west")
	verifierConfig.LabelsFromClaim = configtypes.StringKeyValues{{Key: "region", Value: "deployment.region"}}
	require.NoError(t, verifier.Reload(verifierConfig))
	verifyLabels("east")

	verifierConfig.LabelsFromClaim = configtypes.StringKeyValues{{Key: "region", Value: "fallback.region"}}
	require.NoError(t, verifier.Reload(verifierConfig))
	verifyLabels("central")

	verifierConfig.LabelsFromClaim = nil
	require.NoError(t, verifier.Reload(verifierConfig))
	verifyLabels("west")
}

func FuzzConnectTokenLabelMappings(f *testing.F) {
	cfg, err := config.NewContainer(config.DefaultConfig())
	require.NoError(f, err)
	verifier, err := NewTokenVerifierJWT(VerifierConfig{
		HMACSecretKey:   "secret",
		LabelsFromClaim: configtypes.StringKeyValues{{Key: "region", Value: `deployment.region\?`}},
	}, cfg)
	require.NoError(f, err)
	builder := getRSATokenBuilder(nil)

	f.Add("west", "east", "platform", true)
	f.Add("west", "east", "platform", false)
	f.Add("", "", "", true)
	f.Add("🌱", "quote\"\\\n\u0000", "ops", true)
	f.Fuzz(func(t *testing.T, direct, mapped, unrelated string, present bool) {
		if !utf8.ValidString(direct) || !utf8.ValidString(mapped) || !utf8.ValidString(unrelated) {
			t.Skip()
		}
		labels := map[string]string{"region": direct, "team": unrelated}
		deployment := map[string]string{"region": "different claim path"}
		wantRegion := direct
		if present {
			deployment["region?"] = mapped
			wantRegion = mapped
		}
		payload, err := json.Marshal(struct {
			Labels     map[string]string `json:"labels"`
			Deployment map[string]string `json:"deployment"`
		}{Labels: labels, Deployment: deployment})
		require.NoError(t, err)
		signed, err := builder.Build(payload)
		require.NoError(t, err)
		token, err := verifier.VerifyConnectToken(signed.String(), false)
		require.NoError(t, err)
		require.Equal(t, map[string]string{"region": wantRegion, "team": unrelated}, token.Labels)
	})
}
