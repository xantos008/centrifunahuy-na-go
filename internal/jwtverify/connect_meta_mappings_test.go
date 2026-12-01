// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package jwtverify

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/xantos008/centrifunahuy-na-go/internal/config"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
)

func TestConnectTokenMetaMappings(t *testing.T) {
	cfg, err := config.NewContainer(config.DefaultConfig())
	require.NoError(t, err)
	verifier, err := NewTokenVerifierJWT(VerifierConfig{
		HMACSecretKey: "secret",
		MetaFromClaim: configtypes.StringKeyValues{
			{Key: "region", Value: "deployment.region"},
			{Key: "tier", Value: "missing.tier"},
			{Key: "literal", Value: `custom.role\.name`},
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
		want    string
	}{
		{
			name: "overrides present values and preserves other direct metadata",
			payload: `{
				"sub": "user",
				"deployment": {"region": "east"},
				"custom": {"role.name": "editor"},
				"count": 9007199254740993,
				"ratio": 1.25e-3,
				"enabled": true,
				"paused": false,
				"features": ["api", {"dashboard": true}],
				"settings": {"level": 1},
				"empty": "",
				"cleared": null,
				"meta": {
					"region": "west",
					"tier": "pro",
					"team": {"id": 9007199254740995},
					"settings": {"level": 2, "obsolete": true},
					"empty": "fallback",
					"cleared": "fallback"
				}
			}`,
			want: `{
				"region": "east",
				"tier": "pro",
				"team": {"id": 9007199254740995},
				"literal": "editor",
				"count": 9007199254740993,
				"ratio": 1.25e-3,
				"enabled": true,
				"paused": false,
				"features": ["api", {"dashboard": true}],
				"primary_feature": "api",
				"settings": {"level": 1},
				"empty": "",
				"cleared": null
			}`,
		},
		{
			name:    "configured mappings use an empty object as the baseline for an array",
			payload: `{"sub":"user","meta":[1,2],"deployment":{"region":"east"}}`,
			want:    `{"region":"east"}`,
		},
		{
			name:    "configured mappings use an empty object as the baseline for a scalar",
			payload: `{"sub":"user","meta":"west","deployment":{"region":"east"}}`,
			want:    `{"region":"east"}`,
		},
		{
			name:    "configured mappings use an empty object as the baseline for null",
			payload: `{"sub":"user","meta":null,"deployment":{"region":"east"}}`,
			want:    `{"region":"east"}`,
		},
		{
			name:    "configured mappings with no matches and no direct metadata yield an empty object",
			payload: `{"sub":"user"}`,
			want:    `{}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			signed, err := builder.Build(tt.payload)
			require.NoError(t, err)
			token, err := verifier.VerifyConnectToken(signed.String(), false)
			require.NoError(t, err)
			require.Equal(t, "user", token.UserID)
			require.Equal(t, decodeConnectionMeta(t, []byte(tt.want)), decodeConnectionMeta(t, token.MappedMeta))
		})
	}
}

func TestConnectTokenMetaWithoutMappings(t *testing.T) {
	cfg, err := config.NewContainer(config.DefaultConfig())
	require.NoError(t, err)
	verifier, err := NewTokenVerifierJWT(VerifierConfig{HMACSecretKey: "secret"}, cfg)
	require.NoError(t, err)
	builder := getRSATokenBuilder(nil)

	for _, meta := range []string{`{"x": 1}`, `[1, 2]`, `"west"`, `9007199254740993`, `true`, `null`} {
		t.Run(meta, func(t *testing.T) {
			signed, err := builder.Build(`{"sub":"user","meta":` + meta + `}`)
			require.NoError(t, err)
			token, err := verifier.VerifyConnectToken(signed.String(), false)
			require.NoError(t, err)
			require.Equal(t, meta, string(token.Meta))
			require.Nil(t, token.MappedMeta)
		})
	}

	signed, err := builder.Build(`{"sub":"user"}`)
	require.NoError(t, err)
	token, err := verifier.VerifyConnectToken(signed.String(), false)
	require.NoError(t, err)
	require.Nil(t, token.Meta)
	require.Nil(t, token.MappedMeta)
}

func TestConnectTokenMetaMappingsReload(t *testing.T) {
	cfg, err := config.NewContainer(config.DefaultConfig())
	require.NoError(t, err)
	verifierConfig := VerifierConfig{HMACSecretKey: "secret"}
	verifier, err := NewTokenVerifierJWT(verifierConfig, cfg)
	require.NoError(t, err)
	signed, err := getRSATokenBuilder(nil).Build(`{
		"sub": "user",
		"deployment": {"region":"east"},
		"fallback": {"region":"central"},
		"meta": {"region":"west","team":"platform"}
	}`)
	require.NoError(t, err)

	verifyMeta := func(mappedRegion string) {
		t.Helper()
		token, err := verifier.VerifyConnectToken(signed.String(), false)
		require.NoError(t, err)
		require.Equal(t, map[string]any{"region": "west", "team": "platform"}, decodeConnectionMeta(t, token.Meta))
		if mappedRegion == "" {
			require.Nil(t, token.MappedMeta)
			return
		}
		require.Equal(t, map[string]any{"region": mappedRegion, "team": "platform"}, decodeConnectionMeta(t, token.MappedMeta))
	}

	verifyMeta("")
	verifierConfig.MetaFromClaim = configtypes.StringKeyValues{{Key: "region", Value: "deployment.region"}}
	require.NoError(t, verifier.Reload(verifierConfig))
	verifyMeta("east")

	verifierConfig.MetaFromClaim[0].Value = "fallback.region"
	verifyMeta("east")
	require.NoError(t, verifier.Reload(verifierConfig))
	verifyMeta("central")

	verifierConfig.MetaFromClaim = nil
	require.NoError(t, verifier.Reload(verifierConfig))
	verifyMeta("")
}

func TestConnectTokenMetaMappingsRequireValidToken(t *testing.T) {
	cfg, err := config.NewContainer(config.DefaultConfig())
	require.NoError(t, err)
	signed, err := getRSATokenBuilder(nil).Build(`{"sub":"user","aud":"apple","deployment":{"region":"east"}}`)
	require.NoError(t, err)

	for _, tt := range []struct {
		name     string
		secret   string
		audience string
	}{
		{name: "invalid signature", secret: "other-test-key", audience: "apple"},
		{name: "invalid audience", secret: "secret", audience: "orange"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			verifier, err := NewTokenVerifierJWT(VerifierConfig{
				HMACSecretKey: tt.secret,
				Audience:      tt.audience,
				MetaFromClaim: configtypes.StringKeyValues{{Key: "region", Value: "deployment.region"}},
			}, cfg)
			require.NoError(t, err)
			token, err := verifier.VerifyConnectToken(signed.String(), false)
			require.ErrorIs(t, err, ErrInvalidToken)
			require.Zero(t, token)
		})
	}
}

func FuzzConnectTokenMetaMappings(f *testing.F) {
	cfg, err := config.NewContainer(config.DefaultConfig())
	require.NoError(f, err)
	verifier, err := NewTokenVerifierJWT(VerifierConfig{
		HMACSecretKey: "secret",
		MetaFromClaim: configtypes.StringKeyValues{{Key: "value", Value: `custom.literal\.key`}},
	}, cfg)
	require.NoError(f, err)
	builder := getRSATokenBuilder(nil)

	f.Add([]byte(`null`), true)
	f.Add([]byte(`null`), false)
	f.Add([]byte(`{"number":9007199254740993,"flag":false}`), true)
	f.Add([]byte(`["\u0000",true,1.25e-3]`), true)
	f.Fuzz(func(t *testing.T, value []byte, present bool) {
		if len(value) > 1024 || !json.Valid(value) {
			t.Skip()
		}
		claim := json.RawMessage(value)
		meta := map[string]json.RawMessage{"value": json.RawMessage(`"default"`), "other": claim}
		custom := map[string]json.RawMessage{"literal": json.RawMessage(`{"key":"different claim path"}`)}
		if present {
			custom["literal.key"] = claim
		}
		payload, err := json.Marshal(map[string]map[string]json.RawMessage{"meta": meta, "custom": custom})
		require.NoError(t, err)
		signed, err := builder.Build(payload)
		require.NoError(t, err)
		token, err := verifier.VerifyConnectToken(signed.String(), false)
		require.NoError(t, err)

		if present {
			meta["value"] = claim
		}
		want, err := json.Marshal(meta)
		require.NoError(t, err)
		require.Equal(t, decodeConnectionMeta(t, want), decodeConnectionMeta(t, token.MappedMeta))
	})
}

func decodeConnectionMeta(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	require.True(t, json.Valid(raw))
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var meta map[string]any
	require.NoError(t, decoder.Decode(&meta))
	return meta
}
