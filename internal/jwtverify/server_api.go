// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package jwtverify

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/cristalhq/jwt/v5"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
	"github.com/xantos008/centrifunahuy-na-go/internal/jwks"
)

// ServerAPIVerifier verifies bearer credentials for a single server API transport.
type ServerAPIVerifier struct {
	keys                    *jwks.Manager
	issuer, audience, scope string
	mu                      sync.RWMutex
	// Direct-mapped entries bound memory. A collision requires a fresh signature check.
	cache [256]apiTokenEntry
}

type apiTokenEntry struct {
	digest             [sha256.Size]byte
	key                *jwks.JWK
	checked            time.Time
	expires, notBefore *jwt.NumericDate
}

func (e apiTokenEntry) validTime(now time.Time) bool {
	const skew = time.Second
	return (e.expires == nil || e.expires.After(now.Add(-skew))) &&
		(e.notBefore == nil || !e.notBefore.After(now.Add(skew)))
}

func NewServerAPIVerifier(cfg configtypes.APIJWKSConfig) (*ServerAPIVerifier, error) {
	if !cfg.Enabled {
		return nil, nil
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	tc, err := cfg.TLS.ToGoTLSConfig("server API JWKS")
	if err != nil {
		return nil, err
	}
	m, err := jwks.NewManager(cfg.Endpoint, jwks.WithTLSConfig(tc), jwks.WithPrivateIPBlock(cfg.BlockPrivateIPs))
	if err != nil {
		return nil, err
	}
	return &ServerAPIVerifier{keys: m, issuer: cfg.Issuer, audience: cfg.Audience, scope: cfg.Scope}, nil
}

func (v *ServerAPIVerifier) Close() error { return v.keys.Close() }

// Verify rechecks time and key identity on cache hits. Only a successful
// verification can populate a cache entry. The cache stores no bearer secrets.
func (v *ServerAPIVerifier) Verify(ctx context.Context, raw string) error {
	digest := sha256.Sum256([]byte(raw))
	slot := digest[0]
	v.mu.RLock()
	entry := v.cache[slot]
	v.mu.RUnlock()

	var key *jwks.JWK
	var err error
	if entry.key != nil && entry.digest == digest {
		key, err = v.keys.FetchKey(ctx, entry.key.Kid, nil)
		if err != nil {
			return err
		}
		now := time.Now()
		if !entry.validTime(now) {
			return ErrInvalidToken
		}
		if key == entry.key && now.Sub(entry.checked) < time.Minute {
			return nil
		}
	}

	token, err := jwt.ParseNoVerify([]byte(raw))
	if err != nil {
		return ErrInvalidToken
	}
	switch token.Header().Algorithm {
	case jwt.RS256, jwt.RS384, jwt.RS512, jwt.ES256, jwt.ES384, jwt.ES512, jwt.EdDSA:
	default:
		return ErrInvalidToken
	}
	if key == nil {
		key, err = v.keys.FetchKey(ctx, token.Header().KeyID, nil)
		if err != nil {
			return err
		}
	}
	if key.Alg != "" && key.Alg != string(token.Header().Algorithm) {
		return ErrInvalidToken
	}
	if err := verifyJWKSignature(token, key); err != nil {
		return ErrInvalidToken
	}
	claims, err := v.verifyClaims(token.Claims())
	if err != nil {
		return err
	}
	expires, err := apiNumericDate(claims["exp"])
	if err != nil {
		return err
	}
	notBefore, err := apiNumericDate(claims["nbf"])
	if err != nil {
		return err
	}
	now := time.Now()
	entry = apiTokenEntry{digest: digest, key: key, checked: now, expires: expires, notBefore: notBefore}
	if !entry.validTime(now) {
		return ErrInvalidToken
	}
	v.mu.Lock()
	v.cache[slot] = entry
	v.mu.Unlock()
	return nil
}

// Claim names are case-sensitive. Read only the fields used for authorization
// so unrelated identity-provider claims can have any JSON shape.
func (v *ServerAPIVerifier) verifyClaims(payload []byte) (map[string]json.RawMessage, error) {
	var claims map[string]json.RawMessage
	if err := json.Unmarshal(payload, &claims); err != nil || claims == nil {
		return nil, ErrInvalidToken
	}
	if v.issuer != "" {
		var got string
		if err := json.Unmarshal(claims["iss"], &got); err != nil || got != v.issuer {
			return nil, ErrInvalidToken
		}
	}
	if v.audience != "" {
		var got jwt.Audience
		if err := json.Unmarshal(claims["aud"], &got); err != nil || !slices.Contains(got, v.audience) {
			return nil, ErrInvalidToken
		}
	}
	if v.scope != "" && !hasAPIScope(claims["scope"], v.scope) {
		return nil, ErrInvalidToken
	}
	return claims, nil
}

func apiNumericDate(raw json.RawMessage) (*jwt.NumericDate, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	if raw[0] != '-' && (raw[0] < '0' || raw[0] > '9') {
		return nil, ErrInvalidToken
	}
	var date jwt.NumericDate
	if err := json.Unmarshal(raw, &date); err != nil {
		return nil, ErrInvalidToken
	}
	return &date, nil
}

func hasAPIScope(raw json.RawMessage, want string) bool {
	if len(raw) == 0 {
		return false
	}
	if raw[0] == '"' {
		var scope string
		return json.Unmarshal(raw, &scope) == nil && slices.Contains(strings.Split(scope, " "), want)
	}
	var scopes jwt.Audience
	return json.Unmarshal(raw, &scopes) == nil && slices.Contains(scopes, want)
}
