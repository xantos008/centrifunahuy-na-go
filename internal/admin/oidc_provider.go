// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package admin

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/sync/singleflight"
	"golang.org/x/time/rate"
)

type adminProvider struct {
	issuer  string
	client  *http.Client
	current atomic.Pointer[discoveredProvider]
	load    singleflight.Group
}

type discoveredProvider struct {
	provider *oidc.Provider
	expires  time.Time
}

func newAdminProvider(issuer string, base *http.Client) *adminProvider {
	transport := base.Transport
	if transport == nil {
		transport = http.DefaultTransport
	}
	client := &http.Client{
		Timeout:       5 * time.Second,
		Transport:     &oidcHTTPTransport{base: transport, fetches: rate.NewLimiter(rate.Limit(4), 8)},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return &adminProvider{issuer: issuer, client: client}
}

type oidcHTTPTransport struct {
	base http.RoundTripper
	// go-oidc may refetch keys after an unrecognized signature. Bound both
	// discovery retries and key refreshes across all requests to this issuer.
	fetches *rate.Limiter
}

func (t *oidcHTTPTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method == http.MethodGet && !t.fetches.Allow() {
		return nil, errors.New("admin OIDC provider fetch rate exceeded")
	}
	resp, err := t.base.RoundTrip(req)
	if err == nil {
		resp.Body = http.MaxBytesReader(nil, resp.Body, 1<<20)
	}
	return resp, err
}

func (p *adminProvider) get(ctx context.Context) (*oidc.Provider, error) {
	if current := p.current.Load(); current != nil && time.Now().Before(current.expires) {
		return current.provider, nil
	}
	result := p.load.DoChan("discovery", func() (any, error) {
		if current := p.current.Load(); current != nil && time.Now().Before(current.expires) {
			return current.provider, nil
		}
		provider, err := oidc.NewProvider(oidc.ClientContext(context.Background(), p.client), p.issuer)
		if err != nil {
			return nil, err
		}
		var meta struct {
			JWKS string `json:"jwks_uri"`
		}
		if err = provider.Claims(&meta); err != nil {
			return nil, err
		}
		for _, raw := range []string{meta.JWKS, provider.Endpoint().AuthURL, provider.Endpoint().TokenURL} {
			endpoint, err := url.Parse(raw)
			if err != nil || endpoint.Hostname() == "" || endpoint.User != nil || endpoint.Fragment != "" || strings.ContainsAny(raw, "# \\") {
				return nil, errors.New("invalid admin OIDC discovery endpoint")
			}
			if endpoint.Scheme != "https" {
				issuer, _ := url.Parse(p.issuer) // validated before handler construction
				if endpoint.Scheme != "http" || issuer.Scheme != "http" || !strings.EqualFold(endpoint.Host, issuer.Host) {
					return nil, errors.New("insecure admin OIDC discovery endpoint")
				}
			}
		}
		// Renew discovery and the associated signing-key cache together.
		p.current.Store(&discoveredProvider{provider, time.Now().Add(5 * time.Minute)})
		return provider, nil
	})
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case res := <-result:
		if res.Err != nil {
			return nil, res.Err
		}
		return res.Val.(*oidc.Provider), nil
	}
}
