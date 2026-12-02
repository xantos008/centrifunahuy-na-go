// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package admin

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

const (
	oidcLoginTTL   = 5 * time.Minute
	oidcSessionTTL = 8 * time.Hour
)

type oidcCookies struct {
	aead        cipher.AEAD
	flowName    string
	sessionName string
}

type loginAttempt struct {
	State    string
	Nonce    string
	Verifier string
	Expires  int64
}

type oidcSession struct {
	Token   string
	CSRF    string
	Expires int64
}

func newOIDCCookies(c Config) (*oidcCookies, error) {
	// Bind independently deployed admin prefixes and OIDC clients to distinct
	// cookies, even when operators reuse the same admin secret.
	scope := c.OIDC.Issuer + "\x00" + c.OIDC.ClientID + "\x00" + c.OIDC.RedirectURI
	key, err := hkdf.Key(sha256.New, []byte(c.Secret), nil, "cedrazeka/admin/oidc/v1/"+scope, 32)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256([]byte(scope))
	name := "__Host-cedrazeka-" + hex.EncodeToString(sum[:8])
	return &oidcCookies{aead, name + "-login", name + "-session"}, nil
}

func adminCookie(name, value string, expires time.Time, maxAge int) *http.Cookie {
	return &http.Cookie{Name: name, Value: value, Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode, Expires: expires, MaxAge: maxAge}
}

func (c *oidcCookies) set(w http.ResponseWriter, name string, value any, expires time.Time) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	encrypted := c.aead.Seal(nil, nil, raw, []byte(name)) //nolint:gosec // GCMWithRandomNonce generates the nonce internally.
	cookie := adminCookie(name, base64.RawURLEncoding.EncodeToString(encrypted), expires, 0)
	if len(cookie.String()) > 4096 {
		return errors.New("admin OIDC cookie exceeds browser size limit")
	}
	http.SetCookie(w, cookie)
	return nil
}

func (c *oidcCookies) read(r *http.Request, name string, dest any) bool {
	cookie, err := r.Cookie(name)
	if err != nil || len(cookie.Value) > 4096 {
		return false
	}
	raw, err := base64.RawURLEncoding.DecodeString(cookie.Value)
	if err != nil {
		return false
	}
	cleartext, err := c.aead.Open(nil, nil, raw, []byte(name))
	return err == nil && json.Unmarshal(cleartext, dest) == nil
}

func clearOIDCCookie(w http.ResponseWriter, name string) {
	http.SetCookie(w, adminCookie(name, "", time.Unix(1, 0), -1))
}

func (o *adminOIDC) login(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	p, err := o.provider.get(r.Context())
	if err != nil {
		o.audit.start(w, r).record(r, identity{auth: "oidc"}, "login", "error")
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	expiry := time.Now().Add(oidcLoginTTL)
	flow := loginAttempt{State: oauth2.GenerateVerifier(), Nonce: oauth2.GenerateVerifier(), Verifier: oauth2.GenerateVerifier(), Expires: expiry.Unix()}
	if err = o.cookies.set(w, o.cookies.flowName, flow, expiry); err != nil {
		o.audit.start(w, r).record(r, identity{auth: "oidc"}, "login", "error")
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	cfg := o.oauthConfig(p)
	http.Redirect(w, r, cfg.AuthCodeURL(flow.State, oidc.Nonce(flow.Nonce), oauth2.S256ChallengeOption(flow.Verifier)), http.StatusFound)
}

func (o *adminOIDC) callback(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	audit := o.audit.start(w, r)
	actor := identity{auth: "oidc"}
	result := "denied"
	defer func() { audit.record(r, actor, "login", result) }()
	var flow loginAttempt
	q := r.URL.Query()
	if !o.cookies.read(r, o.cookies.flowName, &flow) || time.Now().Unix() >= flow.Expires ||
		len(q["state"]) != 1 || subtle.ConstantTimeCompare([]byte(flow.State), []byte(q.Get("state"))) != 1 {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	clearOIDCCookie(w, o.cookies.flowName)
	if q.Has("error") || len(q["code"]) != 1 || q.Get("code") == "" || len(q.Get("code")) > 8192 {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	p, err := o.provider.get(r.Context())
	if err != nil {
		result = "error"
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	cfg := o.oauthConfig(p)
	tokens, err := cfg.Exchange(oidc.ClientContext(r.Context(), o.provider.client), q.Get("code"), oauth2.VerifierOption(flow.Verifier))
	if err != nil {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	raw, _ := tokens.Extra("id_token").(string)
	id, assigned, err := o.verify(r.Context(), p, raw)
	if err != nil || subtle.ConstantTimeCompare([]byte(id.Nonce), []byte(flow.Nonce)) != 1 ||
		(id.AccessTokenHash != "" && id.VerifyAccessToken(tokens.AccessToken) != nil) {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	actor.role, actor.actor = assigned, id.Subject
	if assigned == roleAnonymous {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	result = "error"
	expiry := time.Now().Add(oidcSessionTTL)
	if id.Expiry.Before(expiry) {
		expiry = id.Expiry
	}
	if err = o.cookies.set(w, o.cookies.sessionName, oidcSession{raw, oauth2.GenerateVerifier(), expiry.Unix()}, expiry); err != nil {
		http.Error(w, "identity token exceeds the admin session cookie limit", http.StatusBadRequest)
		return
	}
	result = "ok"
	home, _ := url.Parse(o.cfg.RedirectURI)
	home.Path = strings.TrimSuffix(home.Path, "/admin/oidc/callback") + "/"
	home.RawQuery = ""
	home.ForceQuery = false
	http.Redirect(w, r, home.String(), http.StatusSeeOther)
}

func (o *adminOIDC) logout(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	id := o.authenticate(r)
	audit := o.audit.start(w, r)
	if id.csrfDenied {
		audit.record(r, id, "logout", "denied")
		w.WriteHeader(http.StatusForbidden)
		return
	}
	switch id.role {
	case roleAnonymous:
		audit.record(r, id, "logout", "denied")
		w.WriteHeader(http.StatusUnauthorized)
	case roleAdmin, roleViewer:
		audit.record(r, id, "logout", "ok")
		clearOIDCCookie(w, o.cookies.flowName)
		clearOIDCCookie(w, o.cookies.sessionName)
		w.WriteHeader(http.StatusNoContent)
	default:
		w.WriteHeader(http.StatusForbidden)
	}
}
