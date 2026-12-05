//go:build integration

// Copyright (c) 2026 The Cedrazeka Authors. See LICENSE.

package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/centrifugal/centrifuge"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestIntegrationIndependentController(t *testing.T) {
	redisAddress := os.Getenv("CEDRAZEKA_TEST_REDIS_ADDR")
	natsURL := os.Getenv("CEDRAZEKA_TEST_NATS_URL")
	if redisAddress == "" || natsURL == "" {
		t.Skip("run test/integration/run-namespace-engines.sh to provision Redis and NATS fixtures")
	}
	natsAddress, err := url.Parse(natsURL)
	require.NoError(t, err)

	for _, controllerType := range []string{"redis", "nats"} {
		t.Run(controllerType, func(t *testing.T) {
			redisProxy := newBackendProxy(t, redisAddress)
			natsProxy := newBackendProxy(t, natsAddress.Host)
			proxiedNATS := *natsAddress
			proxiedNATS.Host = natsProxy.listener.Addr().String()
			prefix := "controller" + uuid.NewString()[:8]
			redis := fmt.Sprintf(`"type":"redis","redis":{"address":%q,"prefix":%q,"io_timeout":"500ms"}`, redisProxy.listener.Addr().String(), prefix)
			nats := fmt.Sprintf(`"type":"nats","nats":{"url":%q,"prefix":%q}`, proxiedNATS.String(), prefix)
			dataProxy, controlProxy := natsProxy, redisProxy
			dataConfig, controlConfig := nats, redis
			if controllerType == "nats" {
				dataProxy, controlProxy = redisProxy, natsProxy
				dataConfig, controlConfig = redis, nats
			}
			cfg := integrationConfig(fmt.Sprintf(`"broker":{"enabled":true,%s},"controller":{"enabled":true,%s}`, dataConfig, controlConfig))

			a, err := newTestApp(t, cfg)
			require.NoError(t, err)
			b, err := newTestApp(t, cfg)
			require.NoError(t, err)
			var heartbeat atomic.Bool
			b.node.OnNodeInfoSend(func() centrifuge.NodeInfoSendReply {
				if heartbeat.Load() {
					return centrifuge.NodeInfoSendReply{Data: []byte("broker down")}
				}
				return centrifuge.NodeInfoSendReply{}
			})
			for _, node := range []*centrifuge.Node{a.node, b.node} {
				node.OnSurvey(func(event centrifuge.SurveyEvent, cb centrifuge.SurveyCallback) {
					cb(centrifuge.SurveyReply{Data: event.Data})
				})
			}
			require.NoError(t, a.Start())
			require.NoError(t, b.Start())

			peerInfo := func() (centrifuge.NodeInfo, bool) {
				info, err := a.node.Info()
				if err != nil {
					return centrifuge.NodeInfo{}, false
				}
				for _, node := range info.Nodes {
					if node.UID == b.node.ID() {
						return node, true
					}
				}
				return centrifuge.NodeInfo{}, false
			}
			survey := func() bool {
				ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
				defer cancel()
				result, err := a.node.Survey(ctx, "controller-isolation", []byte("targeted"), b.node.ID())
				return err == nil && len(result) == 1 && string(result[b.node.ID()].Data) == "targeted"
			}
			require.Eventually(t, func() bool { _, found := peerInfo(); return found }, 8*time.Second, 100*time.Millisecond)
			require.Eventually(t, survey, 6*time.Second, 100*time.Millisecond)

			stream := connectUniHTTPStream(t, httpAddr(t, b), "user", integrationChannel)
			t.Cleanup(func() { _ = stream.Close() })
			publications := make(chan string, 16)
			go func() {
				defer close(publications)
				for stream.scanner.Scan() {
					var push uniPush
					if json.Unmarshal(stream.scanner.Bytes(), &push) != nil || len(push.Pub.Data) == 0 {
						continue
					}
					select {
					case publications <- string(push.Pub.Data):
					case <-t.Context().Done():
						return
					}
				}
			}()
			requireDelivery := func(data string) {
				t.Helper()
				require.Eventually(t, func() bool {
					if _, err := a.node.Publish(integrationChannel, []byte(data)); err != nil {
						return false
					}
					select {
					case received := <-publications:
						return received == data
					case <-time.After(100 * time.Millisecond):
						return false
					}
				}, 8*time.Second, 100*time.Millisecond, "publication %s did not cross nodes", data)
			}
			requireDelivery(`"healthy"`)

			controlProxy.setDown(true)
			require.False(t, survey(), "targeted survey succeeded with the controller disconnected")
			requireDelivery(`"control-down"`)
			require.Eventually(t, func() bool { _, found := peerInfo(); return !found }, 18*time.Second, 100*time.Millisecond)
			controlProxy.setDown(false)
			require.Eventually(t, survey, 8*time.Second, 100*time.Millisecond)
			require.Eventually(t, func() bool { _, found := peerInfo(); return found }, 8*time.Second, 100*time.Millisecond)

			dataProxy.setDown(true)
			require.Eventually(t, func() bool {
				_, err := a.node.Publish(integrationChannel, []byte(`"broker-down"`))
				return err != nil
			}, 8*time.Second, 100*time.Millisecond)
			heartbeat.Store(true)
			require.Eventually(t, func() bool {
				info, found := peerInfo()
				return found && string(info.Data) == "broker down"
			}, 8*time.Second, 100*time.Millisecond)
			require.True(t, survey(), "targeted survey failed with the broker disconnected")
			dataProxy.setDown(false)
			requireDelivery(`"broker-restored"`)
		})
	}
}

// backendProxy lets a test independently sever all existing connections to a
// backend and refuse new ones until recovery. The backend is a local container.
type backendProxy struct {
	listener net.Listener
	mu       sync.Mutex
	down     bool
	clients  map[net.Conn]struct{}
}

func newBackendProxy(t *testing.T, target string) *backendProxy {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	p := &backendProxy{listener: listener, clients: make(map[net.Conn]struct{})}
	t.Cleanup(func() {
		p.setDown(true)
		_ = listener.Close()
	})
	go func() {
		for {
			client, err := listener.Accept()
			if err != nil {
				return
			}
			p.mu.Lock()
			if p.down {
				p.mu.Unlock()
				_ = client.Close()
				continue
			}
			p.clients[client] = struct{}{}
			p.mu.Unlock()
			go p.forward(client, target)
		}
	}()
	return p
}

func (p *backendProxy) forward(client net.Conn, target string) {
	defer func() {
		_ = client.Close()
		p.mu.Lock()
		delete(p.clients, client)
		p.mu.Unlock()
	}()
	upstream, err := net.DialTimeout("tcp", target, time.Second)
	if err != nil {
		return
	}
	defer func() { _ = upstream.Close() }()
	go func() {
		_, _ = io.Copy(upstream, client)
		_ = upstream.Close()
	}()
	_, _ = io.Copy(client, upstream)
}

func (p *backendProxy) setDown(down bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.down = down
	if down {
		for client := range p.clients {
			_ = client.Close()
		}
	}
}
