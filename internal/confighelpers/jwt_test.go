// Modified by the Cedrazeka authors, 2026. See NOTICE.

package confighelpers

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"testing"

	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"

	"github.com/stretchr/testify/require"
)

func TestMakeVerifierConfigEd25519(t *testing.T) {
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	der, err := x509.MarshalPKIXPublicKey(pub)
	require.NoError(t, err)
	cfg, err := MakeVerifierConfig(configtypes.Token{
		Ed25519PublicKey: string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})),
	})
	require.NoError(t, err)
	require.True(t, pub.Equal(cfg.Ed25519PublicKey))

	_, err = MakeVerifierConfig(configtypes.Token{Ed25519PublicKey: "not a key"})
	require.ErrorContains(t, err, "Ed25519")
}

func TestMakeVerifierConfigMultiJWKS(t *testing.T) {
	token := configtypes.Token{
		JWKS: configtypes.JWKSConfig{Enabled: true, Providers: configtypes.JWKSProviders{{
			Name: "identity", Enabled: true, Endpoint: "https://identity.test/keys", Issuer: "issuer",
		}}},
		HMACSecretKey:                   "unused",
		HMACPreviousSecretKey:           "unused",
		HMACPreviousSecretKeyValidUntil: 100,
		RSAPublicKey:                    "invalid",
		ECDSAPublicKey:                  "invalid",
		Ed25519PublicKey:                "invalid",
		JWKSBlockPrivateIPs:             true,
		Audience:                        "required-audience",
		IssuerRegex:                     "^issuer$",
		UserIDClaim:                     "user_id",
	}
	cfg, err := MakeVerifierConfig(token)
	require.NoError(t, err)
	require.Equal(t, token.JWKS, cfg.JWKS)
	require.True(t, cfg.JWKSBlockPrivateIPs)
	require.Equal(t, token.Audience, cfg.Audience)
	require.Equal(t, token.IssuerRegex, cfg.IssuerRegex)
	require.Equal(t, token.UserIDClaim, cfg.UserIDClaim)
	require.Empty(t, cfg.HMACSecretKey)
	require.Empty(t, cfg.HMACPreviousSecretKey)
	require.Zero(t, cfg.HMACPreviousSecretKeyValidUntil)
	require.Nil(t, cfg.RSAPublicKey)
	require.Nil(t, cfg.ECDSAPublicKey)
	require.Nil(t, cfg.Ed25519PublicKey)

	token.JWKS.Enabled = false
	_, err = MakeVerifierConfig(token)
	require.ErrorContains(t, err, "RSA public key")

	cfg, err = MakeVerifierConfig(configtypes.Token{
		JWKSPublicEndpoint:  "https://identity.test/keys",
		JWKSBlockPrivateIPs: true,
	})
	require.NoError(t, err)
	require.True(t, cfg.JWKSBlockPrivateIPs)
}
