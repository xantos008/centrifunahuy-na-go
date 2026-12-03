// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/xantos008/centrifunahuy-na-go/internal/brand"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
)

func TestConfigAdminOIDCFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	require.NoError(t, os.WriteFile(path, []byte(`{
  "admin": {
    "enabled": true,
    "handler_prefix": "/ops/",
    "secret": "development-only-32-character-key",
    "oidc": {
      "enabled": true,
      "display_name": "Development Identity",
      "issuer": "https://identity.test/realms/dev",
      "client_id": "admin-ui",
      "audience": "operations",
      "redirect_uri": "https://ops.test/ops/admin/oidc/callback",
      "client_secret": "local-dev-client-secret",
      "extra_scopes": ["groups", "profile"],
      "access_cel": "'staff' in claims.groups",
      "roles": [{"role":"admin","cel":"'operators' in claims.groups"}],
      "default_role": "viewer"
    }
  }
}`), 0o600))
	cfg, meta := getConfig(t, path)
	require.Empty(t, meta.UnknownKeys)
	require.Equal(t, configtypes.AdminOIDC{
		Enabled: true, DisplayName: "Development Identity", Issuer: "https://identity.test/realms/dev",
		ClientID: "admin-ui", Audience: "operations", RedirectURI: "https://ops.test/ops/admin/oidc/callback",
		ClientSecret: "local-dev-client-secret", ExtraScopes: []string{"groups", "profile"},
		AccessCEL: "'staff' in claims.groups", DefaultRole: "viewer",
		Roles: configtypes.AdminOIDCRoles{{Role: "admin", CEL: "'operators' in claims.groups"}},
	}, cfg.Admin.OIDC)
	require.NoError(t, cfg.Validate())
}

func TestConfigAdminOIDCEnv(t *testing.T) {
	for _, mode := range []brand.Mode{brand.ModeDefault, brand.ModeCentrifugo} {
		t.Run(string(mode), func(t *testing.T) {
			previous := brand.Current()
			brand.Set(mode)
			t.Cleanup(func() { brand.Set(previous) })
			for key, value := range map[string]string{
				"ENABLED": "true", "DISPLAY_NAME": "Development Identity",
				"ISSUER": "http://localhost:9000/realms/dev", "CLIENT_ID": "admin-ui",
				"REDIRECT_URI": "http://[::1]:8000", "EXTRA_SCOPES": "groups profile",
				"ACCESS_CEL": "'staff' in claims.groups", "DEFAULT_ROLE": "viewer",
				"ROLES": ` [ {"role":"admin","cel":"'operators' in claims.groups"} ] `,
			} {
				t.Setenv(brand.EnvVar("ADMIN_OIDC_"+key), value)
			}
			cfg, meta := getConfig(t, "")
			require.Empty(t, meta.UnknownEnvs)
			require.Equal(t, configtypes.AdminOIDCRoles{{Role: "admin", CEL: "'operators' in claims.groups"}}, cfg.Admin.OIDC.Roles)
			require.Equal(t, []string{"groups", "profile"}, cfg.Admin.OIDC.ExtraScopes)
			require.NoError(t, cfg.Validate())

			name := brand.EnvVar("ADMIN_OIDC_ROLES")
			t.Setenv(name, "invalid-private-policy")
			_, _, err := GetConfig(nil, "")
			require.ErrorContains(t, err, name)
			require.NotContains(t, err.Error(), "invalid-private-policy")
		})
	}
}

func TestConfigAdminOIDCValidation(t *testing.T) {
	base, _ := getConfig(t, "")
	base.Admin = configtypes.Admin{
		Enabled: true, Secret: strings.Repeat("x", 32), HandlerPrefix: "/ops/",
		OIDC: configtypes.AdminOIDC{
			Enabled: true, DisplayName: "Identity", Issuer: "https://identity.test/realm",
			ClientID: "admin-ui", RedirectURI: "https://ops.test/ops/admin/oidc/callback", AccessCEL: "true",
		},
	}
	require.NoError(t, base.Validate())

	cases := []struct {
		name   string
		change func(*configtypes.Admin)
		field  string
	}{
		{"disabled", func(a *configtypes.Admin) { a.OIDC.Enabled = false; a.OIDC.Issuer = ""; a.Insecure = true }, ""},
		{"insecure", func(a *configtypes.Admin) { a.Insecure = true }, "admin.insecure"},
		{"display name", func(a *configtypes.Admin) { a.OIDC.DisplayName = " " }, "admin.oidc.display_name"},
		{"missing issuer", func(a *configtypes.Admin) { a.OIDC.Issuer = "" }, "admin.oidc.issuer"},
		{"missing client", func(a *configtypes.Admin) { a.OIDC.ClientID = "" }, "admin.oidc.client_id"},
		{"missing redirect", func(a *configtypes.Admin) { a.OIDC.RedirectURI = "" }, "admin.oidc.redirect_uri"},
		{"missing access", func(a *configtypes.Admin) { a.OIDC.AccessCEL = "" }, "admin.oidc.access_cel"},
		{"query in issuer", func(a *configtypes.Admin) { a.OIDC.Issuer += "?" }, "admin.oidc.issuer"},
		{"issuer credentials", func(a *configtypes.Admin) { a.OIDC.Issuer = "https://dev:secret@identity.test" }, "admin.oidc.issuer"},
		{"remote HTTP issuer", func(a *configtypes.Admin) { a.OIDC.Issuer = "http://identity.test" }, "admin.oidc.issuer"},
		{"fragment in redirect", func(a *configtypes.Admin) { a.OIDC.RedirectURI += "#" }, "admin.oidc.redirect_uri"},
		{"remote HTTP redirect", func(a *configtypes.Admin) { a.OIDC.RedirectURI = "http://ops.test" }, "admin.oidc.redirect_uri"},
		{"server-side callback", func(a *configtypes.Admin) { a.OIDC.ClientSecret = "dev-client-secret" }, ""},
		{"loopback HTTP server-side redirect", func(a *configtypes.Admin) {
			a.OIDC.ClientSecret = "dev-client-secret"
			a.OIDC.RedirectURI = "http://127.0.0.1/ops/admin/oidc/callback"
		}, "admin.oidc.redirect_uri"},
		{"missing callback prefix", func(a *configtypes.Admin) {
			a.OIDC.ClientSecret = "dev-client-secret"
			a.OIDC.RedirectURI = "https://ops.test/admin/oidc/callback"
		}, "admin.handler_prefix"},
		{"escaped callback separator", func(a *configtypes.Admin) {
			a.OIDC.ClientSecret = "dev-client-secret"
			a.OIDC.RedirectURI = "https://ops.test/ops%2Fadmin/oidc/callback"
		}, "admin.oidc.redirect_uri"},
		{"short admin secret", func(a *configtypes.Admin) {
			a.OIDC.ClientSecret = "dev-client-secret"
			a.Secret = strings.Repeat("x", 31)
		}, "admin.secret"},
		{"invalid scope", func(a *configtypes.Admin) { a.OIDC.ExtraScopes = []string{"one two"} }, "admin.oidc.extra_scopes[0]"},
		{"too many scopes", func(a *configtypes.Admin) { a.OIDC.ExtraScopes = make([]string, 33) }, "admin.oidc.extra_scopes"},
		{"access output type", func(a *configtypes.Admin) { a.OIDC.AccessCEL = "42" }, "admin.oidc.access_cel"},
		{"invalid fallback", func(a *configtypes.Admin) { a.OIDC.DefaultRole = "owner" }, "admin.oidc.default_role"},
		{"too many rules", func(a *configtypes.Admin) { a.OIDC.Roles = make(configtypes.AdminOIDCRoles, 33) }, "admin.oidc.roles"},
		{"invalid role", func(a *configtypes.Admin) {
			a.OIDC.Roles = configtypes.AdminOIDCRoles{{Role: "owner", CEL: "true"}}
		}, "admin.oidc.roles[0].role"},
		{"missing role expression", func(a *configtypes.Admin) {
			a.OIDC.Roles = configtypes.AdminOIDCRoles{{Role: "viewer"}}
		}, "admin.oidc.roles[0].cel"},
		{"unknown CEL variable", func(a *configtypes.Admin) {
			a.OIDC.Roles = configtypes.AdminOIDCRoles{{Role: "viewer", CEL: "user == 'dev'"}}
		}, "admin.oidc.roles[0].cel"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cfg := base
			c.change(&cfg.Admin)
			err := cfg.Validate()
			if c.field == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, c.field)
			}
		})
	}
}
