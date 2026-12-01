// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package jwks

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestGuardedDialerAddressPolicy(t *testing.T) {
	check := guardedDialer().ControlContext
	for _, tc := range []struct {
		name    string
		address string
		allowed bool
	}{
		{name: "global IPv4", address: "192.0.2.1:443", allowed: true},
		{name: "global IPv6", address: "[2001:db8::1]:443", allowed: true},
		{name: "global mapped IPv4", address: "[::ffff:192.0.2.1]:443", allowed: true},
		{name: "IPv4 private 10", address: "10.0.0.1:443"},
		{name: "IPv4 private 172", address: "172.16.0.1:443"},
		{name: "IPv4 private 192", address: "192.168.0.1:443"},
		{name: "IPv6 unique local", address: "[fd00::1]:443"},
		{name: "IPv4 loopback", address: "127.0.0.1:443"},
		{name: "IPv6 loopback", address: "[::1]:443"},
		{name: "mapped IPv4 loopback", address: "[::ffff:127.0.0.1]:443"},
		{name: "IPv4 unspecified", address: "0.0.0.0:443"},
		{name: "IPv6 unspecified", address: "[::]:443"},
		{name: "IPv4 link-local", address: "169.254.1.1:443"},
		{name: "IPv6 link-local with zone", address: "[fe80::1%test]:443"},
		{name: "IPv4 multicast", address: "224.0.0.1:443"},
		{name: "IPv6 multicast", address: "[ff02::1]:443"},
		{name: "IPv4 shared first", address: "100.64.0.0:443"},
		{name: "IPv4 shared last", address: "100.127.255.255:443"},
		{name: "mapped IPv4 shared", address: "[::ffff:100.64.0.1]:443"},
		{name: "unresolved hostname", address: "keys.example:443"},
		{name: "missing port", address: "192.0.2.1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Check the pre-connect hook directly without opening a socket.
			err := check(context.Background(), "tcp", tc.address, nil)
			if tc.allowed {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
		})
	}
}
