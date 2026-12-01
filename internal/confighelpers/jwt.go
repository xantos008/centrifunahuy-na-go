// Modified by the Cedrazeka authors, 2026. See NOTICE.

package confighelpers

import (
	"fmt"

	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
	"github.com/xantos008/centrifunahuy-na-go/internal/jwtutils"
	"github.com/xantos008/centrifunahuy-na-go/internal/jwtverify"
)

func MakeVerifierConfig(tokenConf configtypes.Token) (jwtverify.VerifierConfig, error) {
	cfg := jwtverify.VerifierConfig{
		JWKS:                                tokenConf.JWKS,
		JWKSPublicEndpoint:                  tokenConf.JWKSPublicEndpoint,
		JWKSBlockPrivateIPs:                 tokenConf.JWKSBlockPrivateIPs,
		Audience:                            tokenConf.Audience,
		AudienceRegex:                       tokenConf.AudienceRegex,
		LabelsFromClaim:                     tokenConf.LabelsFromClaim,
		MetaFromClaim:                       tokenConf.MetaFromClaim,
		Issuer:                              tokenConf.Issuer,
		IssuerRegex:                         tokenConf.IssuerRegex,
		InsecureSkipJWKSEndpointSafetyCheck: tokenConf.InsecureSkipJWKSEndpointSafetyCheck,
		UserIDClaim:                         tokenConf.UserIDClaim,
	}
	if tokenConf.JWKS.Enabled {
		return cfg, nil
	}

	cfg.HMACSecretKey = tokenConf.HMACSecretKey
	cfg.HMACPreviousSecretKey = tokenConf.HMACPreviousSecretKey
	cfg.HMACPreviousSecretKeyValidUntil = tokenConf.HMACPreviousSecretKeyValidUntil

	rsaPublicKey := tokenConf.RSAPublicKey
	if rsaPublicKey != "" {
		pubKey, err := jwtutils.ParseRSAPublicKeyFromPEM([]byte(rsaPublicKey))
		if err != nil {
			return jwtverify.VerifierConfig{}, fmt.Errorf("error parsing RSA public key: %w", err)
		}
		cfg.RSAPublicKey = pubKey
	}

	ecdsaPublicKey := tokenConf.ECDSAPublicKey
	if ecdsaPublicKey != "" {
		pubKey, err := jwtutils.ParseECDSAPublicKeyFromPEM([]byte(ecdsaPublicKey))
		if err != nil {
			return jwtverify.VerifierConfig{}, fmt.Errorf("error parsing ECDSA public key: %w", err)
		}
		cfg.ECDSAPublicKey = pubKey
	}

	ed25519PublicKey := tokenConf.Ed25519PublicKey
	if ed25519PublicKey != "" {
		pubKey, err := jwtutils.ParseEd25519PublicKeyFromPEM([]byte(ed25519PublicKey))
		if err != nil {
			return jwtverify.VerifierConfig{}, fmt.Errorf("error parsing Ed25519 public key: %w", err)
		}
		cfg.Ed25519PublicKey = pubKey
	}

	return cfg, nil
}
