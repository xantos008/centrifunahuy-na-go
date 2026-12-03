// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package admin

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/stretchr/testify/require"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
)

func TestOIDCClaimsPolicy(t *testing.T) {
	viewer := configtypes.AdminOIDCRole{Role: "viewer", CEL: "'read' in claims.groups"}
	admin := configtypes.AdminOIDCRole{Role: "admin", CEL: "'manage' in claims.groups"}
	for _, tt := range []struct {
		name        string
		claims      string
		rules       []configtypes.AdminOIDCRole
		defaultRole string
		want        role
	}{
		{name: "access required", claims: `{"allowed":false,"groups":["read","manage"]}`, rules: []configtypes.AdminOIDCRole{admin, viewer}},
		{name: "all roles apply", claims: `{"allowed":true,"groups":["read","manage"]}`, rules: []configtypes.AdminOIDCRole{admin, viewer}, want: roleAdmin},
		{name: "viewer match overrides admin fallback", claims: `{"allowed":true,"groups":["read"]}`, rules: []configtypes.AdminOIDCRole{admin, viewer}, defaultRole: "admin", want: roleViewer},
		{name: "implicit viewer fallback", claims: `{"allowed":true,"groups":[]}`, rules: []configtypes.AdminOIDCRole{admin}, want: roleViewer},
		{name: "explicit admin fallback", claims: `{"allowed":true,"groups":[]}`, rules: []configtypes.AdminOIDCRole{admin}, defaultRole: "admin", want: roleAdmin},
		{name: "no rules grants admin", claims: `{"allowed":true}`, want: roleAdmin},
		{name: "no rules still grants admin with explicit default", claims: `{"allowed":true}`, defaultRole: "viewer", want: roleAdmin},
		{name: "role runtime error denies access", claims: `{"allowed":true}`, rules: []configtypes.AdminOIDCRole{{Role: "admin", CEL: "true"}, viewer}, defaultRole: "admin"},
		{name: "role non-boolean result denies access", claims: `{"allowed":true,"groups":"read"}`, rules: []configtypes.AdminOIDCRole{{Role: "admin", CEL: "claims.groups"}}, defaultRole: "admin"},
		{name: "access non-boolean result denies access", claims: `{"allowed":"true"}`},
		{name: "access runtime error denies access", claims: `{}`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p, err := compileOIDCPolicy(configtypes.AdminOIDC{AccessCEL: "claims.allowed", DefaultRole: tt.defaultRole, Roles: tt.rules})
			require.NoError(t, err)
			require.Equal(t, tt.want, p.role(t.Context(), json.RawMessage(tt.claims)))
		})
	}
}

func TestCompileOIDCPolicy(t *testing.T) {
	for _, cfg := range []configtypes.AdminOIDC{
		{},
		{AccessCEL: "user == 'alice'"},
		{AccessCEL: "42"},
		{AccessCEL: "true", DefaultRole: "operator"},
		{AccessCEL: "true", Roles: []configtypes.AdminOIDCRole{{Role: "operator", CEL: "true"}}},
		{AccessCEL: "true", Roles: []configtypes.AdminOIDCRole{{Role: "viewer"}}},
		{AccessCEL: "true", Roles: []configtypes.AdminOIDCRole{{Role: "viewer", CEL: "meta.allowed"}}},
	} {
		p, err := compileOIDCPolicy(cfg)
		require.Error(t, err)
		require.Equal(t, roleAnonymous, p.role(t.Context(), json.RawMessage(`{}`)))
	}
}

func TestOIDCClaimsPolicyInput(t *testing.T) {
	p, err := compileOIDCPolicy(configtypes.AdminOIDC{AccessCEL: "claims.id == 9007199254740993 && claims.unsigned == 18446744073709551615u"})
	require.NoError(t, err)
	require.Equal(t, roleAdmin, p.role(t.Context(), json.RawMessage(`{"id":9007199254740993,"unsigned":18446744073709551615}`)))
	require.Equal(t, roleAnonymous, p.role(t.Context(), json.RawMessage(`{"id":9007199254740992,"unsigned":18446744073709551615}`)))

	p, err = compileOIDCPolicy(configtypes.AdminOIDC{AccessCEL: "true"})
	require.NoError(t, err)
	for _, raw := range []string{"", `[]`, `null`, `false`, `{`, `{} {}`, `{"id":18446744073709551616}`,
		"{}" + strings.Repeat(" ", 64<<10), `{"n":` + strings.Repeat("[", 64) + "null" + strings.Repeat("]", 64) + "}",
		"{\"x\":\"\xff\"}", `{"x":"\ud800"}`, `{"x":true,"x":false}`, `{"x":{"y":true,"\u0079":false}}`,
	} {
		require.Equal(t, roleAnonymous, p.role(t.Context(), json.RawMessage(raw)))
	}
}

func TestOIDCClaimsPolicyCost(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		rule := configtypes.AdminOIDCRole{Role: "admin", CEL: "claims.items.all(a, claims.items.all(b, a == b))"}
		claims := json.RawMessage(`{"items":[` + strings.Repeat("0,", 19) + `0]}`)
		cfg := configtypes.AdminOIDC{AccessCEL: "true", DefaultRole: "admin", Roles: []configtypes.AdminOIDCRole{rule}}
		p, err := compileOIDCPolicy(cfg)
		require.NoError(t, err)
		require.Equal(t, roleAdmin, p.role(t.Context(), claims))

		for range 16 {
			cfg.Roles = append(cfg.Roles, rule)
		}
		p, err = compileOIDCPolicy(cfg)
		require.NoError(t, err)
		require.Equal(t, roleAnonymous, p.role(t.Context(), claims))
	})
}

func FuzzOIDCClaimsPolicy(f *testing.F) {
	f.Add("true", []byte(`{}`))
	f.Add("claims.allowed", []byte(`{"allowed":true}`))
	f.Add("claims.allowed", []byte(`{"allowed":"true"}`))
	f.Add("true", []byte(`[]`))
	f.Add("claims.items.all(a, claims.items.all(b, a == b))", []byte(`{"items":[0,0]}`))
	f.Fuzz(func(t *testing.T, expression string, claims []byte) {
		p, err := compileOIDCPolicy(configtypes.AdminOIDC{AccessCEL: expression})
		if err != nil {
			return
		}
		if p.role(t.Context(), claims) != roleAnonymous {
			var object map[string]json.RawMessage
			require.NoError(t, json.Unmarshal(claims, &object))
			require.NotNil(t, object)
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		require.Equal(t, roleAnonymous, p.role(ctx, claims))
	})
}
