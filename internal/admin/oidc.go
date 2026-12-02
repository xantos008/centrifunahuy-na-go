// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package admin

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/centrifugal/centrifuge"
	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/xantos008/centrifunahuy-na-go/internal/api"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
	"github.com/xantos008/centrifunahuy-na-go/internal/middleware"
	"golang.org/x/oauth2"
)

type adminOIDC struct {
	cfg      configtypes.AdminOIDC
	policy   *oidcPolicy
	provider *adminProvider
	cookies  *oidcCookies
}

func newOIDCHandler(n *centrifuge.Node, exec *api.Executor, c Config, client *http.Client) (*Handler, error) {
	if err := c.ValidateOIDC(); err != nil {
		return nil, err
	}
	policy, err := compileOIDCPolicy(c.OIDC)
	if err != nil {
		return nil, err
	}
	o := &adminOIDC{
		cfg:      c.OIDC,
		policy:   policy,
		provider: newAdminProvider(c.OIDC.Issuer, client),
	}
	if c.OIDC.ClientSecret != "" {
		o.cookies, err = newOIDCCookies(c)
		if err != nil {
			return nil, err
		}
	}
	h, err := newHandler(n, exec, c, o.authenticate)
	if err != nil {
		return nil, err
	}
	prefix := strings.TrimRight(c.HandlerPrefix, "/")
	base := prefix + "/admin/x/v1/oidc"
	h.mux.Handle(base+"/session", middleware.Method(http.MethodGet, http.HandlerFunc(o.sessionInfo)))
	if o.cookies != nil {
		h.mux.Handle(base+"/login", middleware.Method(http.MethodGet, http.HandlerFunc(o.login)))
		h.mux.Handle(prefix+"/admin/oidc/callback", middleware.Method(http.MethodGet, http.HandlerFunc(o.callback)))
		h.mux.Handle(base+"/logout", middleware.Post(http.HandlerFunc(o.logout)))
	}
	return h, nil
}

type publicOIDCSettings struct {
	DisplayName string   `json:"display_name"`
	Issuer      string   `json:"issuer"`
	ClientID    string   `json:"client_id"`
	Audience    string   `json:"audience"`
	RedirectURI string   `json:"redirect_uri"`
	Scopes      []string `json:"scopes"`
	ServerSide  bool     `json:"server_side"`
}

func oidcLoginSettings(cfg configtypes.AdminOIDC) publicOIDCSettings {
	scopes := []string{oidc.ScopeOpenID}
	for _, scope := range cfg.ExtraScopes {
		if !slices.Contains(scopes, scope) {
			scopes = append(scopes, scope)
		}
	}
	audience := cfg.Audience
	if audience == "" {
		audience = cfg.ClientID
	}
	return publicOIDCSettings{
		DisplayName: cfg.DisplayName, Issuer: cfg.Issuer, ClientID: cfg.ClientID,
		Audience: audience, RedirectURI: cfg.RedirectURI, Scopes: scopes, ServerSide: cfg.ClientSecret != "",
	}
}

func (o *adminOIDC) oauthConfig(p *oidc.Provider) oauth2.Config {
	return oauth2.Config{ClientID: o.cfg.ClientID, ClientSecret: o.cfg.ClientSecret, RedirectURL: o.cfg.RedirectURI,
		Endpoint: p.Endpoint(), Scopes: oidcLoginSettings(o.cfg).Scopes}
}

type oidcIdentity struct {
	role role
	csrf string
}

func (o *adminOIDC) identity(r *http.Request) oidcIdentity {
	var raw, csrf string
	if o.cookies == nil {
		parts := strings.Fields(r.Header.Get("Authorization"))
		if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
			return oidcIdentity{}
		}
		raw = parts[1]
	} else {
		var session oidcSession
		if !o.cookies.read(r, o.cookies.sessionName, &session) || session.Expires <= time.Now().Unix() || session.CSRF == "" {
			return oidcIdentity{}
		}
		raw, csrf = session.Token, session.CSRF
	}
	if raw == "" || len(raw) > maxAdminJWTBytes {
		return oidcIdentity{}
	}
	p, err := o.provider.get(r.Context())
	if err != nil {
		return oidcIdentity{}
	}
	_, assigned, err := o.verify(r.Context(), p, raw)
	if err != nil {
		return oidcIdentity{}
	}
	return oidcIdentity{role: assigned, csrf: csrf}
}

const maxAdminJWTBytes = 64 << 10

var errOIDCIdentity = errors.New("invalid admin identity")

func (o *adminOIDC) verify(ctx context.Context, p *oidc.Provider, raw string) (*oidc.IDToken, role, error) {
	aud := o.cfg.ClientID
	if o.cookies == nil && o.cfg.Audience != "" {
		aud = o.cfg.Audience
	}
	if raw == "" || len(raw) > maxAdminJWTBytes {
		return nil, roleAnonymous, errOIDCIdentity
	}
	verification := oidc.Config{ClientID: aud}
	if o.cookies == nil {
		// Discovery advertises ID-token algorithms. An issuer can sign JWT
		// access tokens with a different asymmetric key and algorithm.
		verification.SupportedSigningAlgs = []string{
			oidc.RS256, oidc.RS384, oidc.RS512, oidc.PS256, oidc.PS384, oidc.PS512,
			oidc.ES256, oidc.ES384, oidc.ES512, oidc.EdDSA,
		}
	}
	token, err := p.Verifier(&verification).Verify(ctx, raw)
	if err != nil || token.Subject == "" {
		return nil, roleAnonymous, errOIDCIdentity
	}
	if o.cookies != nil {
		var claims struct {
			AuthorizedParty string `json:"azp"`
		}
		if token.Claims(&claims) != nil || (claims.AuthorizedParty != "" || len(token.Audience) > 1) && claims.AuthorizedParty != o.cfg.ClientID {
			return nil, roleAnonymous, errOIDCIdentity
		}
	}
	var claims json.RawMessage
	if err = token.Claims(&claims); err != nil {
		return nil, roleAnonymous, errOIDCIdentity
	}
	assigned := o.policy.role(ctx, claims)
	if assigned == roleAnonymous {
		return nil, roleAnonymous, errOIDCIdentity
	}
	return token, assigned, nil
}

func (o *adminOIDC) authenticate(r *http.Request) role {
	id := o.identity(r)
	if id.role != roleAnonymous && id.csrf != "" && r.Method != http.MethodGet && r.Method != http.MethodHead &&
		subtle.ConstantTimeCompare([]byte(id.csrf), []byte(r.Header.Get("X-CSRF-Token"))) != 1 {
		return roleForbidden
	}
	return id.role
}

func (o *adminOIDC) sessionInfo(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	id := o.identity(r)
	if id.role == roleAnonymous {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	name := "viewer"
	if id.role == roleAdmin {
		name = "admin"
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(struct {
		Role string `json:"role"`
		CSRF string `json:"csrf_token,omitempty"`
	}{name, id.csrf})
}
