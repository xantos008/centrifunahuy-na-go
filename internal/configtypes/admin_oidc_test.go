// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package configtypes

import (
	"net/netip"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func FuzzAdminOIDCURL(f *testing.F) {
	for _, raw := range []string{
		"https://identity.test/realm", "http://localhost:8080/realm", "http://[::1]",
		"http://127.0.0.1:8080", "http://identity.test", "//identity.test", "https://",
	} {
		for _, allowLoopback := range []bool{false, true} {
			f.Add(raw, allowLoopback)
		}
	}
	f.Fuzz(func(t *testing.T, raw string, allowLoopback bool) {
		u, valid := parseAdminOIDCURL(raw, allowLoopback)
		if !valid {
			return
		}
		require.NotEmpty(t, u.Hostname())
		require.Nil(t, u.User)
		require.NotContains(t, raw, "#")
		if u.Scheme == "https" {
			return
		}
		require.Equal(t, "http", u.Scheme)
		require.True(t, allowLoopback)
		if !strings.EqualFold(u.Hostname(), "localhost") {
			ip, err := netip.ParseAddr(u.Hostname())
			require.NoError(t, err)
			require.Empty(t, ip.Zone())
			require.True(t, ip.Unmap().IsLoopback())
		}
	})
}
