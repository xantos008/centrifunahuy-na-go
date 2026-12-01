// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package configtypes

import (
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

// JWKSConfig configures verification with multiple JWKS providers.
type JWKSConfig struct {
	Enabled   bool          `mapstructure:"enabled" json:"enabled" envconfig:"enabled" yaml:"enabled" toml:"enabled" doc:"Enables beta multi-provider JWKS verification. An empty provider list rejects all tokens in this mode. Mutually exclusive with <<jwks_public_endpoint>>."`
	Providers JWKSProviders `mapstructure:"providers" json:"providers" envconfig:"providers" envredact:"true" yaml:"providers" toml:"providers" default:"[]" doc:"JWKS providers and their issuer and audience routes. Set the environment variable for this field to a JSON array."`
}

// JWKSProvider defines an issuer and audience route and its verification settings.
type JWKSProvider struct {
	Name            string          `mapstructure:"name" json:"name" envconfig:"name" yaml:"name" toml:"name" expose:"full" doc:"Unique provider name of at least two ASCII letters, digits or underscores."`
	Enabled         bool            `mapstructure:"enabled" json:"enabled" envconfig:"enabled" yaml:"enabled" toml:"enabled" doc:"Activates this provider for JWT verification."`
	Endpoint        string          `mapstructure:"endpoint" json:"endpoint" envconfig:"endpoint" yaml:"endpoint" toml:"endpoint" expose:"url" doc:"Fixed HTTPS JWKS endpoint URL. Required for enabled providers."`
	Issuer          string          `mapstructure:"issuer" json:"issuer" envconfig:"issuer" yaml:"issuer" toml:"issuer" expose:"full" doc:"Expected JWT issuer claim (<<iss>>). Required for enabled providers."`
	Audience        string          `mapstructure:"audience" json:"audience" envconfig:"audience" yaml:"audience" toml:"audience" expose:"full" doc:"Expected JWT audience claim (<<aud>>). Required and distinct for each enabled provider sharing an issuer."`
	TLS             TLSConfig       `mapstructure:"tls" json:"tls" envconfig:"tls" yaml:"tls" toml:"tls" doc:"Custom TLS configuration for requests to this provider."`
	MetaFromClaim   StringKeyValues `mapstructure:"meta_from_claim" json:"meta_from_claim" envconfig:"meta_from_claim" yaml:"meta_from_claim" toml:"meta_from_claim" doc:"Maps verified JWT claims to connection metadata for this provider. Only valid under client.token.jwks."`
	LabelsFromClaim StringKeyValues `mapstructure:"labels_from_claim" json:"labels_from_claim" envconfig:"labels_from_claim" yaml:"labels_from_claim" toml:"labels_from_claim" doc:"Maps verified JWT claims to connection labels for this provider. Only valid under client.token.jwks."`
}

// JWKSProviders is the list of configured provider routes.
type JWKSProviders []JWKSProvider

// Decode parses the JSON array supplied as an environment variable.
func (p *JWKSProviders) Decode(value string) error {
	var providers JWKSProviders
	if err := json.Unmarshal([]byte(value), &providers); err != nil {
		return fmt.Errorf("cannot decode JWKS providers: %w", err)
	}
	for i := range providers {
		if err := providers[i].MetaFromClaim.expandValues(); err != nil {
			return fmt.Errorf("providers[%d].meta_from_claim: %w", i, err)
		}
		if err := providers[i].LabelsFromClaim.expandValues(); err != nil {
			return fmt.Errorf("providers[%d].labels_from_claim: %w", i, err)
		}
	}
	*p = providers
	return nil
}

var jwksProviderNameRe = regexp.MustCompile(`^[a-zA-Z0-9_]{2,}$`)

// Validate checks provider names, mappings and routing rules for the active mode.
func (c JWKSConfig) Validate() error {
	if !c.Enabled {
		return nil
	}
	names := make(map[string]struct{}, len(c.Providers))
	routes := make(map[string]map[string]struct{}, len(c.Providers))
	for i, provider := range c.Providers {
		path := fmt.Sprintf("providers[%d]", i)
		if !jwksProviderNameRe.MatchString(provider.Name) {
			return fmt.Errorf("%s.name must match %s", path, jwksProviderNameRe)
		}
		if _, ok := names[provider.Name]; ok {
			return fmt.Errorf("%s.name %q is already used", path, provider.Name)
		}
		names[provider.Name] = struct{}{}
		if err := provider.MetaFromClaim.ValidateClaimMapping(path + ".meta_from_claim"); err != nil {
			return err
		}
		if err := provider.LabelsFromClaim.ValidateClaimMapping(path + ".labels_from_claim"); err != nil {
			return err
		}
		if !provider.Enabled {
			continue
		}
		if !validJWKSProviderEndpoint(provider.Endpoint) {
			return fmt.Errorf("%s.endpoint must be a fixed HTTPS URL without credentials or a fragment", path)
		}
		if provider.Issuer == "" {
			return fmt.Errorf("%s.issuer is required for an enabled provider", path)
		}
		audiences, ok := routes[provider.Issuer]
		if !ok {
			audiences = make(map[string]struct{})
			routes[provider.Issuer] = audiences
		}
		if _, ok := audiences[provider.Audience]; ok {
			return fmt.Errorf("%s duplicates an enabled provider's issuer and audience", path)
		}
		if _, hasIssuerOnly := audiences[""]; len(audiences) > 0 && (hasIssuerOnly || provider.Audience == "") {
			return fmt.Errorf("%s.audience must be set on each enabled provider sharing an issuer", path)
		}
		audiences[provider.Audience] = struct{}{}
	}
	return nil
}

func validJWKSProviderEndpoint(endpoint string) bool {
	if strings.ContainsAny(endpoint, "{}#") {
		return false
	}
	u, err := url.Parse(endpoint)
	return err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil
}
