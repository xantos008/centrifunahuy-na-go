// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package app

import (
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/xantos008/centrifunahuy-na-go/internal/config"
	"github.com/xantos008/centrifunahuy-na-go/internal/confighelpers"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
	"github.com/xantos008/centrifunahuy-na-go/internal/jwtverify"
	"github.com/xantos008/centrifunahuy-na-go/internal/proxyproto"
)

func TestReloadConfigRejectsFastHTTPProxyChanges(t *testing.T) {
	initTestMetrics(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "16777217")
		_, err := io.WriteString(w, `{"result":{}}`)
		assert.NoError(t, err)
	}))
	t.Cleanup(server.Close)

	cfg := config.DefaultConfig()
	cfg.Client.Token.HMACSecretKey = "test-key"
	cfg.Client.Proxy.Connect.Enabled = true
	cfg.Client.Proxy.Connect.Endpoint = server.URL
	cfg.RPC.WithoutNamespace = configtypes.RpcOptions{ProxyEnabled: true, ProxyName: "named"}
	cfg.Proxies = configtypes.NamedProxies{
		{Name: "named", Proxy: configtypes.Proxy{
			Endpoint: server.URL, Timeout: configtypes.Duration(time.Second),
			ProxyCommon: configtypes.ProxyCommon{HTTP: configtypes.ProxyCommonHTTP{UseFastClient: true}},
		}},
	}
	proxyMap, _, err := buildProxyMap(cfg)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, proxyMap.Close()) })
	container, err := config.NewContainer(cfg)
	require.NoError(t, err)
	verifierConfig, err := confighelpers.MakeVerifierConfig(cfg.Client.Token)
	require.NoError(t, err)
	verifier, err := jwtverify.NewTokenVerifierJWT(verifierConfig, container)
	require.NoError(t, err)

	for _, tt := range []struct {
		name   string
		change func(cfg *config.Config)
	}{
		{name: "default", change: func(cfg *config.Config) {
			cfg.Client.Proxy.Connect.HTTP.UseFastClient = true
		}},
		{name: "named", change: func(cfg *config.Config) {
			cfg.Proxies[0].HTTP.UseFastClient = false
		}},
		{name: "drop_named", change: func(cfg *config.Config) {
			cfg.Proxies = nil
			cfg.RPC.WithoutNamespace.ProxyEnabled = false
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			next := cfg
			next.Proxies = slices.Clone(cfg.Proxies)
			tt.change(&next)
			require.ErrorContains(t, reloadConfig(next, container, proxyMap, verifier, nil), "use_fast_client changes require a restart")
			require.False(t, container.Config().Client.Proxy.Connect.HTTP.UseFastClient)
			require.True(t, container.Config().Proxies[0].HTTP.UseFastClient)
			_, err := proxyMap.ConnectProxy.ProxyConnect(t.Context(), &proxyproto.ConnectRequest{Client: "test"})
			require.ErrorIs(t, err, io.ErrUnexpectedEOF)
			_, err = proxyMap.RpcProxies["named"].ProxyRPC(t.Context(), &proxyproto.RPCRequest{Client: "test"})
			require.ErrorContains(t, err, "HTTP proxy response exceeds 16 MiB")
		})
	}
	require.NoError(t, reloadConfig(cfg, container, proxyMap, verifier, nil))
}
