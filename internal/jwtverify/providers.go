// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package jwtverify

import (
	"fmt"
	"slices"

	"github.com/cristalhq/jwt/v5"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
	"github.com/xantos008/centrifunahuy-na-go/internal/jwks"
)

type jwksProvider struct {
	audience     string
	keys         *jwksManager
	meta, labels configtypes.StringKeyValues
}

// A nil table selects the legacy verifier. An enabled but empty table rejects all tokens.
type providerRoutes map[string][]jwksProvider

func newProviderRoutes(config configtypes.JWKSConfig, blockPrivateIPs bool) (providerRoutes, error) {
	routes := make(providerRoutes)
	for _, provider := range config.Providers {
		if !provider.Enabled {
			continue
		}
		tlsConfig, err := provider.TLS.ToGoTLSConfig("JWKS provider " + provider.Name)
		if err != nil {
			routes.close()
			return nil, fmt.Errorf("JWKS provider %s: %w", provider.Name, err)
		}
		manager, err := jwks.NewManager(provider.Endpoint, jwks.WithTLSConfig(tlsConfig), jwks.WithPrivateIPBlock(blockPrivateIPs))
		if err != nil {
			routes.close()
			return nil, fmt.Errorf("JWKS provider %s: %w", provider.Name, err)
		}
		routes[provider.Issuer] = append(routes[provider.Issuer], jwksProvider{
			audience: provider.Audience, keys: &jwksManager{manager},
			meta: slices.Clone(provider.MetaFromClaim), labels: slices.Clone(provider.LabelsFromClaim),
		})
	}
	return routes, nil
}

func (routes providerRoutes) match(claims jwt.RegisteredClaims) *jwksProvider {
	providers := routes[claims.Issuer]
	for i := range providers {
		p := &providers[i]
		// Startup validation permits an issuer-only route only for a unique issuer.
		if p.audience == "" || claims.IsForAudience(p.audience) {
			return p
		}
	}
	return nil
}

func (routes providerRoutes) close() {
	for _, providers := range routes {
		for _, p := range providers {
			_ = p.keys.Close()
		}
	}
}
