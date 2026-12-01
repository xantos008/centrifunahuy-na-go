// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package jwks

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestManagerUsesProviderTLSConfig(t *testing.T) {
	_, publicKey, err := randomKeys(0)
	require.NoError(t, err)
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/keys", http.StatusFound)
	})
	mux.Handle("/keys", jwksHandler(testKey{"kid", publicKey}))
	server := httptest.NewTLSServer(mux)
	t.Cleanup(server.Close)

	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	tlsConfig := &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
	manager, err := NewManager(server.URL+"/issuer/", WithTLSConfig(tlsConfig))
	require.NoError(t, err)
	t.Cleanup(func() { _ = manager.Close() })
	require.NotSame(t, tlsConfig, manager.transport.TLSClientConfig)
	require.Equal(t, _defaultTimeout, manager.client.Timeout)
	require.Equal(t, _defaultMaxIdleConnPerHost, manager.transport.MaxIdleConnsPerHost)
	require.Same(t, &manager.transport, manager.client.Transport)

	key, err := manager.FetchKey(context.Background(), "kid", nil)
	require.NoError(t, err)
	require.Equal(t, publicKey.N, parseRSA(t, key).N)
}

func TestCheckRedirectOrigin(t *testing.T) {
	original, err := url.Parse("https://keys.example/start")
	require.NoError(t, err)
	via := []*http.Request{{URL: original}}
	for _, tc := range []struct {
		location string
		want     error
	}{
		{"/next", nil},
		{"https://KEYS.example:443/next", nil},
		{"https://other.example/next", errRedirectOrigin},
		{"https://keys.example:8443/next", errRedirectOrigin},
		{"http://keys.example:443/next", errRedirectOrigin},
		{"https://user@keys.example/next", errRedirectOrigin},
	} {
		t.Run(tc.location, func(t *testing.T) {
			location, err := original.Parse(tc.location)
			require.NoError(t, err)
			require.ErrorIs(t, checkRedirect(&http.Request{URL: location}, via), tc.want)
		})
	}
}

func FuzzCheckRedirectOrigin(f *testing.F) {
	for _, location := range []string{
		"/next",
		"https://KEYS.example:443/next",
		"https://other.example/next",
		"https://keys.example:8443/next",
		"http://keys.example:443/next",
		"https://user@keys.example/next",
	} {
		f.Add(location)
	}
	f.Fuzz(func(t *testing.T, location string) {
		original := &url.URL{Scheme: "https", Host: "keys.example", Path: "/start"}
		target, err := original.Parse(location)
		if err != nil {
			return
		}
		err = checkRedirect(&http.Request{URL: target}, []*http.Request{{URL: original}})
		if err != nil {
			require.ErrorIs(t, err, errRedirectOrigin)
			return
		}
		require.Nil(t, target.User)
		require.Empty(t, target.Opaque)
		require.Equal(t, "https", target.Scheme)
		require.Equal(t, "keys.example", strings.ToLower(target.Hostname()))
		if port := target.Port(); port != "" {
			value, err := strconv.ParseUint(port, 10, 16)
			require.NoError(t, err)
			require.EqualValues(t, 443, value)
		}
	})
}

func TestManagerLimitsRedirects(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		http.Redirect(w, r, "/keys", http.StatusFound)
	}))
	t.Cleanup(server.Close)

	manager, err := NewManager(server.URL, WithMaxRetries(1))
	require.NoError(t, err)
	t.Cleanup(func() { _ = manager.Close() })
	_, err = manager.FetchKey(context.Background(), "kid", nil)
	require.ErrorIs(t, err, ErrUnavailable)
	require.ErrorIs(t, err, errRedirectLimit)
	require.EqualValues(t, _maxRedirects, requests.Load())
}

func TestManagerPreservesCustomRedirectCheck(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/keys", http.StatusFound)
	}))
	t.Cleanup(server.Close)
	customErr := errors.New("custom redirect rejected")
	client := &http.Client{CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return customErr }}
	manager, err := NewManager(server.URL, WithHTTPClient(client), WithMaxRetries(1))
	require.NoError(t, err)
	t.Cleanup(func() { _ = manager.Close() })
	require.NotSame(t, client, manager.client)
	_, err = manager.FetchKey(context.Background(), "kid", nil)
	require.ErrorIs(t, err, ErrUnavailable)
	require.ErrorIs(t, err, customErr)
}

func TestManagerLimitsDecodedResponseSize(t *testing.T) {
	_, publicKey, err := randomKeys(0)
	require.NoError(t, err)
	recorder := httptest.NewRecorder()
	jwksHandler(testKey{"kid", publicKey}).ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/keys", nil))
	keySet := recorder.Body.Bytes()

	for _, tc := range []struct {
		name  string
		size  int
		gzip  bool
		chunk bool
		want  error
	}{
		{name: "exact limit", size: _maxResponseBytes},
		{name: "content length over limit", size: _maxResponseBytes + 1, want: errResponseTooLarge},
		{name: "chunked over limit", size: _maxResponseBytes + 1, chunk: true, want: errResponseTooLarge},
		{name: "gzip decoded over limit", size: _maxResponseBytes + 1, gzip: true, want: errResponseTooLarge},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := append(bytes.Repeat([]byte(" "), tc.size-len(keySet)), keySet...)
			if tc.gzip {
				var compressed bytes.Buffer
				writer := gzip.NewWriter(&compressed)
				_, err := writer.Write(body)
				require.NoError(t, err)
				require.NoError(t, writer.Close())
				body = compressed.Bytes()
				require.Less(t, len(body), _maxResponseBytes)
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if tc.gzip {
					w.Header().Set("Content-Encoding", "gzip")
				}
				if tc.chunk {
					_ = http.NewResponseController(w).Flush()
				} else {
					w.Header().Set("Content-Length", strconv.Itoa(len(body)))
				}
				_, _ = w.Write(body)
			}))
			t.Cleanup(server.Close)
			manager, err := NewManager(server.URL, WithMaxRetries(1))
			require.NoError(t, err)
			t.Cleanup(func() { _ = manager.Close() })

			key, err := manager.FetchKey(context.Background(), "kid", nil)
			if tc.want != nil {
				require.ErrorIs(t, err, tc.want)
				require.ErrorIs(t, err, ErrUnavailable)
				require.False(t, manager.fetchedRecently(server.URL))
				_, err = manager.cache.Get(cacheKey(server.URL, "kid"))
				require.ErrorIs(t, err, ErrCacheNotFound)
				return
			}
			require.NoError(t, err)
			require.Equal(t, publicKey.N, parseRSA(t, key).N)
		})
	}
}
