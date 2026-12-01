// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package configtypes

import "errors"

// APIJWKSConfig configures bearer token authentication for a server API.
type APIJWKSConfig struct {
	Enabled         bool      `mapstructure:"enabled" json:"enabled" envconfig:"enabled" yaml:"enabled" toml:"enabled" doc:"Enables JWT authentication for the server API via an Authorization Bearer header."`
	Endpoint        string    `mapstructure:"endpoint" json:"endpoint" envconfig:"endpoint" yaml:"endpoint" toml:"endpoint" expose:"url" doc:"Fixed HTTPS JWKS endpoint URL used to fetch signing keys for the server API. Required when enabled."`
	Audience        string    `mapstructure:"audience" json:"audience" envconfig:"audience" yaml:"audience" toml:"audience" expose:"full" doc:"Optional required JWT audience claim (<<aud>>) for server API tokens."`
	Issuer          string    `mapstructure:"issuer" json:"issuer" envconfig:"issuer" yaml:"issuer" toml:"issuer" expose:"full" doc:"Optional required JWT issuer claim (<<iss>>) for server API tokens."`
	Scope           string    `mapstructure:"scope" json:"scope" envconfig:"scope" yaml:"scope" toml:"scope" expose:"full" doc:"Optional required JWT scope for server API tokens. Accepts a matching item in a space-delimited scope string or an array of strings."`
	TLS             TLSConfig `mapstructure:"tls" json:"tls" envconfig:"tls" yaml:"tls" toml:"tls" doc:"Custom TLS configuration for requests to the JWKS endpoint."`
	BlockPrivateIPs bool      `mapstructure:"block_private_ips" json:"block_private_ips" envconfig:"block_private_ips" yaml:"block_private_ips" toml:"block_private_ips" doc:"Blocks connections to private and other non-public IP addresses when fetching JWKS. Disabled by default to allow private identity providers."`
}

// Validate checks the fixed endpoint required when JWKS authentication is enabled.
func (c APIJWKSConfig) Validate() error {
	if !c.Enabled {
		return nil
	}
	if c.Endpoint == "" {
		return errors.New("endpoint is required when JWKS authentication is enabled")
	}
	if !validJWKSProviderEndpoint(c.Endpoint) {
		return errors.New("endpoint must be a fixed HTTPS URL without credentials or a fragment")
	}
	return nil
}
