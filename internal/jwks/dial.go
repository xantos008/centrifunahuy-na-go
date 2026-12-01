// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package jwks

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"syscall"
)

var sharedAddressSpace = netip.MustParsePrefix("100.64.0.0/10")

// ControlContext receives a numeric address after resolution, before the
// socket connects. Every resolved address is checked, including on retries.
func guardedDialer() *net.Dialer {
	return &net.Dialer{ControlContext: func(_ context.Context, _, address string, _ syscall.RawConn) error {
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			return err
		}
		ip, err := netip.ParseAddr(host)
		if err != nil {
			return err
		}
		ip = ip.Unmap()
		if !ip.IsGlobalUnicast() || ip.IsPrivate() || sharedAddressSpace.Contains(ip) {
			return errors.New("jwks: destination IP blocked by policy")
		}
		return nil
	}}
}
