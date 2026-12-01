// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package client

import (
	"context"
	"testing"
	"time"

	"github.com/centrifugal/centrifuge"
	"github.com/centrifugal/protocol"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
	"github.com/xantos008/centrifunahuy-na-go/internal/config"
	"github.com/xantos008/centrifunahuy-na-go/internal/jwtverify"
	"github.com/xantos008/centrifunahuy-na-go/internal/metrics"
	"github.com/xantos008/centrifunahuy-na-go/internal/pro/revocation"
	"github.com/xantos008/centrifunahuy-na-go/internal/tools"
)

// A full liveness queue must not let one busy node keep an invalidated session.
func TestRevocationReviewsMissedClients(t *testing.T) {
	require.NoError(t, metrics.Init(metrics.Config{Registerer: prometheus.NewRegistry()}))
	h := capabilityTestHandler(t, config.DefaultConfig(), &ProxyMap{})
	m := revocation.New(h.node, map[revocation.Kind]revocation.Store{revocation.Invalidate: nil}, h.ApplyAccessChange)
	h.node.OnSurvey(func(e centrifuge.SurveyEvent, cb centrifuge.SurveyCallback) { cb(m.Handle(e.Data)) })
	h.SetRevocation(m)
	h.reviewClients = make(chan *centrifuge.Client)
	require.NoError(t, h.Setup())
	for _, claims := range []string{`{"sub":"alice","iat":0}`, `{"sub":"alice"}`} {
		c, closeFn, err := centrifuge.NewClient(t.Context(), h.node, tools.NewTestTransport())
		require.NoError(t, err)
		t.Cleanup(func() { _ = closeFn() })
		require.True(t, c.HandleCommand(&protocol.Command{Id: 1, Connect: &protocol.ConnectRequest{Token: signedCapabilityToken(t, claims)}}, 0))
	}
	require.True(t, h.reviewOverflow.Load())
	require.NoError(t, m.Apply(t.Context(), revocation.Rule{Kind: revocation.Invalidate, Subject: "alice", Before: 42}, false))
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); h.ReviewAccess(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	require.Eventually(t, func() bool { return len(h.node.Hub().UserConnections("alice")) == 1 }, 10*time.Second, 30*time.Millisecond)
	for _, c := range h.node.Hub().UserConnections("alice") {
		st, release := c.AcquireStorage()
		id := st[identityStorageKey].(jwtverify.TokenIdentity)
		release(st)
		require.False(t, id.HasIssuedAt)
	}
}
