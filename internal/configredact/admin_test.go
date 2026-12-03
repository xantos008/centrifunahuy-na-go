// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package configredact

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/xantos008/centrifunahuy-na-go/internal/config"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
)

func TestBuildAdminRedactsOpaqueData(t *testing.T) {
	const secret = "credential-fixture"
	type cfg struct {
		Certificate configtypes.PEMData `json:"certificate" expose:"full"`
		Issuer      string              `json:"issuer" expose:"full"`
		Binary      []byte              `json:"bytes"`
		Opaque      interface{}         `json:"opaque"`
		Secret      map[string][]string `json:"map" expose:"full"`
		DSNs        []string            `json:"dsns" expose:"url"`
	}
	c := cfg{
		Certificate: configtypes.PEMData("bundle-with-" + secret), Issuer: "https://" + secret + "@issuer.example/tenant", Binary: []byte(secret),
		Opaque: []string{secret},
		Secret: map[string][]string{secret: {secret}},
		DSNs: []string{
			"postgres://db1:5432,db2:5432/database",
			"postgres://opaque%40" + secret + ":password@local:5432/" + secret + "?" + secret + "#" + secret,
			"redis://local:6379/?token=" + secret,
			"host=localhost user=" + secret + " password=" + secret,
			"postgres:///" + secret,
			"redis://local," + secret + "=bad",
		},
	}
	response := BuildAdmin(c, cfg{}, true)
	data, err := json.Marshal(response)
	require.NoError(t, err)
	require.NotContains(t, string(data), secret)
	for _, key := range []string{"bytes", "opaque", "map"} {
		n := find(response.Fields, key)
		require.NotNil(t, n)
		require.Equal(t, "secret", n.Kind)
		require.True(t, *n.Set)
		require.Empty(t, n.Children)
		require.Empty(t, n.Items)
	}
	n := find(response.Fields, "dsns")
	require.NotNil(t, n)
	require.Len(t, n.Items, 6)
	require.Equal(t, "postgres://db1:5432,db2:5432/•••", derefStr(&n.Items[0]))
	require.Equal(t, "postgres://•••@local:5432/•••?•••#•••", derefStr(&n.Items[1]))
	require.Equal(t, "redis://local:6379/?•••", derefStr(&n.Items[2]))
	for _, item := range n.Items[3:] {
		require.Equal(t, "secret", item.Kind)
		require.Nil(t, item.Display)
		require.True(t, *item.Set)
	}
}

func TestBuildAdminNonDefaultsRetainsArrayOverrides(t *testing.T) {
	type cfg struct {
		Addresses []string `json:"addresses" expose:"url"`
	}
	defaults := cfg{Addresses: []string{"redis://localhost:6379", "redis://localhost:6380"}}
	require.Empty(t, BuildAdmin(defaults, defaults, true).Fields)
	diff := BuildAdmin(cfg{Addresses: defaults.Addresses[:1]}, defaults, true)
	require.Len(t, diff.Fields, 1)
	require.True(t, diff.Fields[0].Overridden)
	require.Len(t, diff.Fields[0].Items, 1)
	require.False(t, diff.Fields[0].Items[0].Overridden)
	diff = BuildAdmin(cfg{}, defaults, true)
	require.Len(t, diff.Fields, 1)
	require.True(t, diff.Fields[0].Overridden)
	require.Empty(t, diff.Fields[0].Items)
}

func TestBuildAdminNonDefaultsOfDefaultConfig(t *testing.T) {
	defaults, err := config.ViewDefaults()
	require.NoError(t, err)
	container, err := config.NewContainer(config.DefaultConfig())
	require.NoError(t, err)
	response := BuildAdmin(container.ConfigRef(), defaults, true)
	data, err := json.Marshal(response)
	require.NoError(t, err)
	require.JSONEq(t, `{"fields":[]}`, string(data))
}

func FuzzMaskAdminURL(f *testing.F) {
	f.Add("user@name", "pass:word", "a/path", "one&two")
	f.Add("", "", "", "")
	f.Add("unicode ①", "password@", "https://example.com", "=")
	f.Fuzz(func(t *testing.T, name, password, path, query string) {
		u := url.URL{
			Scheme:   "https",
			Host:     "backend.local:9443",
			User:     url.UserPassword(name, password),
			Path:     "/pending/" + path,
			RawQuery: url.QueryEscape(query) + "=" + url.QueryEscape(password),
			Fragment: "fragment-" + name,
		}
		kind, display := maskAdminURL(u.String())
		if strings.Contains(u.Path, "://") {
			require.Equal(t, "secret", kind)
			require.Empty(t, display)
			return
		}
		require.Equal(t, "url", kind)
		require.Equal(t, "https://•••@backend.local:9443/•••?•••#•••", display)
	})
}
