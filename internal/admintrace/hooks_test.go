// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package admintrace

import (
	"context"
	"testing"

	"github.com/centrifugal/centrifuge"
	"github.com/centrifugal/protocol"
	"github.com/stretchr/testify/require"
	"github.com/xantos008/centrifunahuy-na-go/internal/tools"
)

// Use the same authenticated client and Send command in all three modes.
// The baseline does not install either frame hook, as on a node with admin off.
func BenchmarkTraceCommand(b *testing.B) {
	for _, mode := range []string{"off", "idle", "active"} {
		b.Run(mode, func(b *testing.B) {
			n, err := centrifuge.New(centrifuge.Config{})
			require.NoError(b, err)
			h := New()
			defer h.Close()
			if mode != "off" {
				h.Attach(n, nil)
			}
			if mode == "active" {
				s, err := h.Subscribe("user", "bench", "")
				require.NoError(b, err)
				go func() {
					for range s.Events {
					}
				}()
			}
			n.OnConnecting(func(context.Context, centrifuge.ConnectEvent) (centrifuge.ConnectReply, error) {
				return centrifuge.ConnectReply{Credentials: &centrifuge.Credentials{UserID: "bench"}}, nil
			})
			n.OnConnect(func(c *centrifuge.Client) { c.OnMessage(func(centrifuge.MessageEvent) {}) })
			require.NoError(b, n.Run())
			defer func() { _ = n.Shutdown(context.Background()) }()
			client, closeClient, err := centrifuge.NewClient(context.Background(), n, tools.NewTestTransport())
			require.NoError(b, err)
			defer func() { _ = closeClient() }()
			require.True(b, client.HandleCommand(&protocol.Command{Id: 1, Connect: &protocol.ConnectRequest{}}, 16))
			cmd := &protocol.Command{Send: &protocol.SendRequest{Data: []byte("{}")}}
			b.ReportAllocs()
			for b.Loop() {
				if !client.HandleCommand(cmd, 16) {
					b.Fatal("client disconnected")
				}
			}
		})
	}
}
