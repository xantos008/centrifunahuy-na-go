// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package configtypes

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/xantos008/centrifunahuy-na-go/internal/pro/channelcel"
)

// AdminOIDC configures OpenID Connect authentication for the admin UI.
type AdminOIDC struct {
	Enabled      bool           `mapstructure:"enabled" json:"enabled" envconfig:"enabled" yaml:"enabled" toml:"enabled" doc:"Enables OpenID Connect authentication for the admin UI."`
	DisplayName  string         `mapstructure:"display_name" json:"display_name" envconfig:"display_name" yaml:"display_name" toml:"display_name" expose:"full" doc:"Identity provider name shown on the login button. Required when enabled."`
	Issuer       string         `mapstructure:"issuer" json:"issuer" envconfig:"issuer" yaml:"issuer" toml:"issuer" expose:"url" doc:"Identity provider issuer URL used for discovery. Required when enabled."`
	ClientID     string         `mapstructure:"client_id" json:"client_id" envconfig:"client_id" yaml:"client_id" toml:"client_id" expose:"full" doc:"Registered OIDC client identifier. Required when enabled."`
	Audience     string         `mapstructure:"audience" json:"audience" envconfig:"audience" yaml:"audience" toml:"audience" expose:"full" doc:"Expected access token audience. Defaults to the client identifier. Server-side ID tokens always use the client identifier."`
	RedirectURI  string         `mapstructure:"redirect_uri" json:"redirect_uri" envconfig:"redirect_uri" yaml:"redirect_uri" toml:"redirect_uri" expose:"url" doc:"Registered admin redirect URI. Required when enabled. The server-side flow requires HTTPS and the /admin/oidc/callback path under the admin handler prefix."`
	ClientSecret string         `mapstructure:"client_secret" json:"client_secret" envconfig:"client_secret" yaml:"client_secret" toml:"client_secret" doc:"Registered OIDC client secret. Setting it enables the server-side flow and requires an admin secret of at least 32 characters."`
	ExtraScopes  []string       `mapstructure:"extra_scopes" json:"extra_scopes" envconfig:"extra_scopes" yaml:"extra_scopes" toml:"extra_scopes" expose:"full" doc:"Additional scopes requested from the identity provider. The openid scope is always requested."`
	AccessCEL    string         `mapstructure:"access_cel" json:"access_cel" envconfig:"access_cel" yaml:"access_cel" toml:"access_cel" doc:"CEL expression over token claims that allows admin login. Required when enabled."`
	Roles        AdminOIDCRoles `mapstructure:"roles" json:"roles" envconfig:"roles" yaml:"roles" toml:"roles" envredact:"true" doc:"Rules granting roles based on token claims. Provide an array of objects in a configuration file or as a JSON array in the corresponding environment variable."`
	DefaultRole  string         `mapstructure:"default_role" json:"default_role" envconfig:"default_role" yaml:"default_role" toml:"default_role" expose:"full" doc:"Fallback role for users matching none of the rules. Defaults to viewer when roles are configured. With no rules, every allowed user is an admin."`
}

// AdminOIDCRole gives the named role when CEL evaluates to true.
type AdminOIDCRole struct {
	Role string `mapstructure:"role" json:"role" envconfig:"role" yaml:"role" toml:"role" expose:"full" doc:"Role granted by this rule. Valid roles are admin and viewer."`
	CEL  string `mapstructure:"cel" json:"cel" envconfig:"cel" yaml:"cel" toml:"cel" doc:"CEL expression over token claims used to grant the role."`
}

// AdminOIDCRoles is the list of claim-based role rules.
type AdminOIDCRoles []AdminOIDCRole

// Decode loads OIDC role rules from a JSON array in the environment.
func (roles *AdminOIDCRoles) Decode(value string) error {
	var decoded AdminOIDCRoles
	if !strings.HasPrefix(strings.TrimSpace(value), "[") || json.Unmarshal([]byte(value), &decoded) != nil {
		return errors.New("OIDC role rules must be a JSON array of objects")
	}
	*roles = decoded
	return nil
}

const (
	maxAdminOIDCScopes = 32
	maxAdminOIDCRules  = 32
)

// OAuth 2.0 scope-token syntax (RFC 6749, section 3.3), bounded to 128 bytes.
var adminOIDCScope = regexp.MustCompile(`^[\x21\x23-\x5b\x5d-\x7e]{1,128}$`)

// ValidateOIDC checks the static OIDC configuration without contacting the provider.
func (admin Admin) ValidateOIDC() error {
	cfg := admin.OIDC
	if !cfg.Enabled {
		return nil
	}
	if admin.Insecure {
		return errors.New("admin.insecure and admin.oidc.enabled are mutually exclusive")
	}
	for _, field := range []struct{ name, value string }{
		{"display_name", cfg.DisplayName},
		{"issuer", cfg.Issuer},
		{"client_id", cfg.ClientID},
		{"redirect_uri", cfg.RedirectURI},
		{"access_cel", cfg.AccessCEL},
	} {
		if strings.TrimSpace(field.value) == "" {
			return fmt.Errorf("admin.oidc.%s is required", field.name)
		}
	}
	issuer, ok := parseAdminOIDCURL(cfg.Issuer, true)
	if !ok || issuer.RawQuery != "" || issuer.ForceQuery {
		return errors.New("admin.oidc.issuer must be an HTTPS URL or a loopback HTTP URL without credentials, a fragment or a query")
	}
	serverSide := cfg.ClientSecret != ""
	if serverSide && strings.TrimSpace(cfg.ClientSecret) == "" {
		return errors.New("admin.oidc.client_secret must not contain only whitespace")
	}
	redirect, ok := parseAdminOIDCURL(cfg.RedirectURI, !serverSide)
	if !ok {
		if serverSide {
			return errors.New("admin.oidc.redirect_uri must be an HTTPS URL without credentials or a fragment for server-side OIDC")
		}
		return errors.New("admin.oidc.redirect_uri must be an HTTPS URL or a loopback HTTP URL without credentials or a fragment")
	}
	if serverSide {
		if redirect.RawPath != "" || redirect.Path != strings.TrimRight(admin.HandlerPrefix, "/")+"/admin/oidc/callback" {
			return errors.New("admin.oidc.redirect_uri must point to /admin/oidc/callback under admin.handler_prefix")
		}
		if utf8.RuneCountInString(admin.Secret) < 32 || strings.TrimSpace(admin.Secret) == "" {
			return errors.New("admin.secret must contain at least 32 characters for server-side OIDC")
		}
	}
	if len(cfg.ExtraScopes) > maxAdminOIDCScopes {
		return fmt.Errorf("admin.oidc.extra_scopes allows at most %d entries", maxAdminOIDCScopes)
	}
	for i, scope := range cfg.ExtraScopes {
		if !adminOIDCScope.MatchString(scope) {
			return fmt.Errorf("admin.oidc.extra_scopes[%d] must be a valid OAuth scope token of 1–128 bytes", i)
		}
	}
	if len(cfg.Roles) > maxAdminOIDCRules {
		return fmt.Errorf("admin.oidc.roles allows at most %d entries", maxAdminOIDCRules)
	}
	if cfg.DefaultRole != "" && !validAdminOIDCRole(cfg.DefaultRole) {
		return errors.New("admin.oidc.default_role must be admin or viewer")
	}
	if _, err := channelcel.CompileClaims(cfg.AccessCEL); err != nil {
		return fmt.Errorf("admin.oidc.access_cel: %w", err)
	}
	for i, rule := range cfg.Roles {
		if !validAdminOIDCRole(rule.Role) {
			return fmt.Errorf("admin.oidc.roles[%d].role must be admin or viewer", i)
		}
		if strings.TrimSpace(rule.CEL) == "" {
			return fmt.Errorf("admin.oidc.roles[%d].cel is required", i)
		}
		if _, err := channelcel.CompileClaims(rule.CEL); err != nil {
			return fmt.Errorf("admin.oidc.roles[%d].cel: %w", i, err)
		}
	}
	return nil
}

func validAdminOIDCRole(role string) bool {
	return role == "admin" || role == "viewer"
}

func parseAdminOIDCURL(raw string, allowLoopbackHTTP bool) (*url.URL, bool) {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || strings.ContainsAny(raw, "# \\") {
		return nil, false
	}
	if u.Scheme == "https" {
		return u, true
	}
	if u.Scheme != "http" || !allowLoopbackHTTP {
		return nil, false
	}
	host := u.Hostname()
	ip, err := netip.ParseAddr(host)
	return u, strings.EqualFold(host, "localhost") || (err == nil && ip.Zone() == "" && ip.Unmap().IsLoopback())
}
