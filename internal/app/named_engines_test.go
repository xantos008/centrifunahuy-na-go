// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package app

import (
	"fmt"
	"net"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
)

func TestNamedEngineReload(t *testing.T) {
	const cfg = `{"map_brokers":[{"name":"first","enabled":true,"type":"memory"},{"name":"second","enabled":true,"type":"memory"}],
		"channel":{"patterns":true,"namespaces":[{"name":"room","pattern":"/rooms/:id","map":{"broker_name":%q}}%s]}}`
	a, err := newTestApp(t, fmt.Sprintf(cfg, "first", ""))
	require.NoError(t, err)
	broker, ok := a.nodeCfg.Map.GetMapBroker("/rooms/one")
	require.True(t, ok)
	require.Same(t, a.named.maps["first"], broker)
	_, ok = a.nodeCfg.Map.GetMapBroker("unrelated")
	require.False(t, ok)
	write := func(name, extra string) {
		t.Helper()
		require.NoError(t, os.WriteFile(a.configFile, fmt.Appendf(nil, cfg, name, extra), 0o600))
	}
	write("first", `,{"name":"unrelated"}`)
	require.NoError(t, a.reloadFromFile())
	write("second", "")
	require.ErrorContains(t, a.reloadFromFile(), "requires a restart")
	write("first", `,{"name":"shadow","pattern":"/rooms/one"}`)
	require.ErrorContains(t, a.reloadFromFile(), "requires a restart")
	current, ok := a.nodeCfg.Map.GetMapBroker("/rooms/one")
	require.True(t, ok)
	require.Same(t, broker, current)
}

func TestPostgresControllerReplicaReload(t *testing.T) {
	const cfg = `{"controller":{"enabled":true,"type":"postgres","postgres":{
		"dsn":"postgres://primary/control","replica_dsn":%q,"skip_schema_init":true
	}}}`
	a, err := newTestApp(t, fmt.Sprintf(cfg, ""))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(a.configFile, fmt.Appendf(nil, cfg, "postgres://replica/control"), 0o600))
	require.ErrorContains(t, a.reloadFromFile(), "controller configuration changed and requires a restart")
	require.Empty(t, a.container.ConfigRef().Controller.Postgres.ReplicaDSN)
}

func TestNamedBrokerStartupFailureReleasesResources(t *testing.T) {
	defer goleak.VerifyNone(t, leakOptions()...)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	unavailable := ln.Addr().String()
	require.NoError(t, ln.Close())
	cfg := fmt.Sprintf(`{"http_server":{"address":"127.0.0.1","port":"0"},
		"client":{"token":{"hmac_secret_key":"test-key"}},"usage_stats":{"disabled":true},
		"brokers":[{"name":"offline","type":"nats","enabled":true,"nats":{"url":%q,"dial_timeout":"200ms"}}]}`,
		"nats://"+unavailable)
	a, err := newTestApp(t, cfg)
	require.NoError(t, err)
	require.ErrorContains(t, a.Start(), "start broker offline")
	require.NotEmpty(t, a.Addrs())
	addr := a.Addrs()[0].String()
	a.Close()
	select {
	case <-a.node.NotifyShutdown():
	default:
		t.Fatal("node still running after failed broker startup")
	}
	rebound, err := net.Listen("tcp", addr)
	require.NoError(t, err)
	require.NoError(t, rebound.Close())
}
