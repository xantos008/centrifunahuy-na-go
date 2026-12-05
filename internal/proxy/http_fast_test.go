// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package proxy

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/xantos008/centrifunahuy-na-go/internal/clientcontext"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
	"github.com/xantos008/centrifunahuy-na-go/internal/middleware"
	"github.com/xantos008/centrifunahuy-na-go/internal/proxyproto"
)

func requireProxyClientMode(t *testing.T, caller HTTPCaller, useFast bool) {
	t.Helper()
	concrete, ok := caller.(*httpCaller)
	require.True(t, ok)
	require.Equal(t, useFast, concrete.fastRequest != nil)
}

func TestFastHTTPProxyTLSAndHeaders(t *testing.T) {
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "HTTP/1.1", r.Proto)
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "q=%2F", r.URL.RawQuery)
		assert.Equal(t, "application/json", r.Header.Get("Content-Type"))
		assert.Equal(t, "configured", r.Header.Get("X-Static"))
		assert.Equal(t, []string{"a", "b"}, r.Header.Values("X-Forwarded"))
		assert.Equal(t, "emulated", r.Header.Get("X-Emulated"))
		assert.Empty(t, r.Header.Get("X-Transport-Only"))
		body, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		assert.JSONEq(t, `{"client":"test"}`, string(body))
		if r.URL.Path == "/connect" {
			http.Redirect(w, r, "/connect-next?q=%2F", http.StatusTemporaryRedirect)
			return
		}
		_, err = io.WriteString(w, `{"result":{"user":"42"}}`)
		assert.NoError(t, err)
	}))
	server.EnableHTTP2 = true
	server.StartTLS()
	t.Cleanup(server.Close)

	cfg := Config{Endpoint: server.URL + "/connect?q=%2F", Timeout: configtypes.Duration(time.Second)}
	cfg.HTTP.UseFastClient = true
	cfg.HTTP.StaticHeaders = map[string]string{"X-Static": "configured", "X-Forwarded": "static"}
	cfg.HttpHeaders = []string{"X-Forwarded", "X-Transport-Only"}
	cfg.EmulatedHeaders = []string{"X-Forwarded", "X-Emulated"}
	cfg.HTTP.TLS.Enabled = true
	ctx := clientcontext.SetEmulatedHeadersToContext(t.Context(), map[string]string{
		"X-Forwarded": "emulated fallback", "X-Emulated": "emulated", "X-Transport-Only": "dropped",
	})
	ctx = middleware.SetHeadersToContext(ctx, http.Header{"X-Forwarded": {"a", "b"}})
	unauthenticated, err := GetConnectProxy("default", cfg)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, unauthenticated.(io.Closer).Close()) })
	_, err = unauthenticated.ProxyConnect(ctx, &proxyproto.ConnectRequest{Client: "test"})
	require.ErrorContains(t, err, "certificate signed by unknown authority")

	cfg.HTTP.TLS.ServerCAPem = configtypes.PEMData(pem.EncodeToMemory(&pem.Block{
		Type: "CERTIFICATE", Bytes: server.Certificate().Raw,
	}))
	p, err := GetConnectProxy("default", cfg)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, p.(io.Closer).Close()) })
	transport := p.(*HTTPConnectProxy).httpCaller.(*httpCaller).HTTPClient.Transport.(*http.Transport)
	require.True(t, transport.Protocols.HTTP1())
	require.False(t, transport.Protocols.HTTP2())
	response, err := p.ProxyConnect(ctx, &proxyproto.ConnectRequest{Client: "test"})
	require.NoError(t, err)
	require.Equal(t, "42", response.Result.User)
}

func TestFastHTTPProxyResponseLimits(t *testing.T) {
	data := bytes.Repeat([]byte{'a'}, maxFastHTTPResponseSize)
	var compressed bytes.Buffer
	compressor := gzip.NewWriter(&compressed)
	_, err := compressor.Write(data)
	require.NoError(t, err)
	_, err = io.WriteString(compressor, "b")
	require.NoError(t, err)
	require.NoError(t, compressor.Close())

	for _, tt := range []struct {
		name        string
		fast        bool
		chunked     bool
		gzip        bool
		oversize    bool
		wantTooLong bool
	}{
		{name: "fast_at_limit", fast: true},
		{name: "fast_fixed_length", fast: true, oversize: true, wantTooLong: true},
		{name: "fast_chunked", fast: true, chunked: true, oversize: true, wantTooLong: true},
		{name: "fast_decoded_gzip", fast: true, gzip: true, oversize: true, wantTooLong: true},
		{name: "standard_oversize", oversize: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if tt.gzip {
					w.Header().Set("Content-Encoding", "gzip")
					_, _ = w.Write(compressed.Bytes()) // The client may close on an oversized response.
					return
				}
				size := len(data)
				if tt.oversize {
					size++
				}
				if tt.chunked {
					assert.NoError(t, http.NewResponseController(w).Flush())
				} else {
					w.Header().Set("Content-Length", strconv.Itoa(size))
				}
				_, _ = w.Write(data) // An early client close is expected when the limit is exceeded.
				if tt.oversize {
					_, _ = io.WriteString(w, "b")
				}
			}))
			t.Cleanup(server.Close)
			cfg := Config{Endpoint: server.URL, Timeout: configtypes.Duration(10 * time.Second)}
			cfg.HTTP.UseFastClient = tt.fast
			caller, err := newProxyHTTPCaller(cfg, "test")
			require.NoError(t, err)
			t.Cleanup(func() { assert.NoError(t, closeHTTPCaller(caller)) })
			response, err := caller.CallHTTP(t.Context(), cfg.Endpoint, nil, []byte(`{}`))
			if tt.wantTooLong {
				require.ErrorIs(t, err, errFastHTTPResponseTooLarge)
				require.Empty(t, response)
				return
			}
			require.NoError(t, err)
			size := len(data)
			if tt.oversize {
				size++
			}
			require.Len(t, response, size)
		})
	}
}

func TestFastHTTPProxyCancellationAndStatus(t *testing.T) {
	t.Run("cancel_in_flight", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			assert.NoError(t, http.NewResponseController(w).Flush())
			cancel()
			select {
			case <-r.Context().Done():
			case <-time.After(2 * time.Second):
				t.Error("proxy cancellation did not reach the backend connection")
			}
		}))
		t.Cleanup(server.Close)
		cfg := Config{Endpoint: server.URL, Timeout: configtypes.Duration(3 * time.Second)}
		cfg.HTTP.UseFastClient = true
		p, err := NewHTTPConnectProxy(cfg)
		require.NoError(t, err)
		t.Cleanup(func() { assert.NoError(t, p.Close()) })
		_, err = p.ProxyConnect(ctx, &proxyproto.ConnectRequest{Client: "test"})
		require.ErrorIs(t, err, context.Canceled)
	})
	testDeadline := func(t *testing.T, clientTimeout, callerTimeout time.Duration) {
		t.Helper()
		server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			select {
			case <-r.Context().Done():
			case <-time.After(2 * time.Second):
				t.Error("proxy deadline did not reach the backend connection")
			}
		}))
		t.Cleanup(server.Close)
		cfg := Config{Endpoint: server.URL, Timeout: configtypes.Duration(clientTimeout)}
		cfg.HTTP.UseFastClient = true
		p, err := NewHTTPConnectProxy(cfg)
		require.NoError(t, err)
		t.Cleanup(func() { assert.NoError(t, p.Close()) })
		ctx, cancel := context.WithTimeout(t.Context(), callerTimeout)
		defer cancel()
		start := time.Now()
		_, err = p.ProxyConnect(ctx, &proxyproto.ConnectRequest{Client: "test"})
		require.ErrorIs(t, err, context.DeadlineExceeded)
		require.Less(t, time.Since(start), max(clientTimeout, callerTimeout))
	}
	t.Run("configured_timeout", func(t *testing.T) {
		testDeadline(t, 100*time.Millisecond, time.Second)
	})
	t.Run("caller_deadline", func(t *testing.T) {
		testDeadline(t, time.Second, 100*time.Millisecond)
	})
	t.Run("status_transform", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusBadGateway)
		}))
		t.Cleanup(server.Close)
		cfg := Config{Endpoint: server.URL, Timeout: configtypes.Duration(time.Second)}
		cfg.HTTP.UseFastClient = true
		cfg.HTTP.StatusToCodeTransforms = configtypes.HttpStatusToCodeTransforms{
			{StatusCode: http.StatusBadGateway, ToError: configtypes.TransformError{Code: 471}},
		}
		p, err := NewHTTPConnectProxy(cfg)
		require.NoError(t, err)
		t.Cleanup(func() { assert.NoError(t, p.Close()) })
		response, err := p.ProxyConnect(t.Context(), &proxyproto.ConnectRequest{Client: "test"})
		require.NoError(t, err)
		require.EqualValues(t, 471, response.Error.Code)
	})
}

func BenchmarkHTTPConnectProxyClient(b *testing.B) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		_, _ = io.WriteString(w, `{"result":{"user":"42"}}`)
	}))
	b.Cleanup(server.Close)
	for _, mode := range []struct {
		name string
		fast bool
	}{
		{name: "standard"},
		{name: "fast", fast: true},
	} {
		b.Run(mode.name, func(b *testing.B) {
			cfg := Config{Endpoint: server.URL, Timeout: configtypes.Duration(time.Second)}
			cfg.HTTP.UseFastClient = mode.fast
			p, err := NewHTTPConnectProxy(cfg)
			require.NoError(b, err)
			b.Cleanup(func() { assert.NoError(b, p.Close()) })
			ctx := b.Context()
			req := &proxyproto.ConnectRequest{Client: "client", Transport: "websocket", Protocol: "json"}
			_, err = p.ProxyConnect(ctx, req)
			require.NoError(b, err)
			var latencies [8192]int64
			samples := 0
			b.ReportAllocs()
			for i := 0; b.Loop(); i++ {
				start := time.Now()
				response, err := p.ProxyConnect(ctx, req)
				if err != nil || response.Result.User != "42" {
					b.Fatalf("ProxyConnect returned %v, %v", response, err)
				}
				if i%8 == 0 {
					latencies[samples%len(latencies)] = time.Since(start).Nanoseconds()
					samples++
				}
			}
			recorded := latencies[:min(samples, len(latencies))]
			slices.Sort(recorded)
			b.ReportMetric(float64(recorded[(len(recorded)-1)*95/100]), "p95-ns")
			b.ReportMetric(float64(recorded[(len(recorded)-1)*99/100]), "p99-ns")
			b.ReportMetric(float64(b.N)/b.Elapsed().Seconds(), "calls/s")
		})
	}
}
