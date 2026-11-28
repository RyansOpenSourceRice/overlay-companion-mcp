package auth

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"golang.org/x/oauth2"
)

// OIDC relying party (social / enterprise login). Opt-in: disabled unless
// Config.OIDCIssuer is set. Any OIDC issuer works (Authentik, Zitadel,
// Keycloak); the provider account links to a local user row so RBAC and
// sessions stay uniform with password and passkey users.

// discovery is the subset of openid-configuration we need.
type discovery struct {
	AuthorizationEndpoint string `json:"authorization_endpoint"`
	TokenEndpoint         string `json:"token_endpoint"`
	JWKSURI               string `json:"jwks_uri"`
	Issuer                string `json:"issuer"`
}

var (
	oidcOnce sync.Once
	oidcDisc *discovery
	oidcErr  error
)

func (s *Service) discover(ctx context.Context) (*discovery, error) {
	oidcOnce.Do(func() {
		iss := strings.TrimSuffix(s.cfg.OIDCIssuer, "/")
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, iss+"/.well-known/openid-configuration", nil)
		if err != nil {
			oidcErr = err
			return
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			oidcErr = err
			return
		}
		defer resp.Body.Close()
		var d discovery
		if err := json.NewDecoder(resp.Body).Decode(&d); err != nil {
			oidcErr = err
			return
		}
		if d.Issuer == "" {
			d.Issuer = iss
		}
		oidcDisc = &d
	})
	return oidcDisc, oidcErr
}

// oauth2Config builds the client for this issuer.
func (s *Service) oauth2Config(ctx context.Context, redirectURL string) (*oauth2.Config, error) {
	d, err := s.discover(ctx)
	if err != nil {
		return nil, err
	}
	return &oauth2.Config{
		ClientID:    s.cfg.OIDCClientID,
		RedirectURL: redirectURL,
		Endpoint:    oauth2.Endpoint{AuthURL: d.AuthorizationEndpoint, TokenURL: d.TokenEndpoint},
		Scopes:      []string{"openid", "email", "profile"},
	}, nil
}

// BeginOIDCLogin returns the authorization URL for the login redirect.
// The caller must persist state+verifier (signed cookie) for FinishOIDCLogin.
func (s *Service) BeginOIDCLogin(ctx context.Context, redirectURL string) (authURL, state, verifier string, err error) {
	if s.cfg.OIDCIssuer == "" {
		return "", "", "", errors.New("OIDC login is not configured")
	}
	cfg, err := s.oauth2Config(ctx, redirectURL)
	if err != nil {
		return "", "", "", err
	}
	state, err = NewToken()
	if err != nil {
		return "", "", "", err
	}
	verifier, err = NewToken()
	if err != nil {
		return "", "", "", err
	}
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])
	return cfg.AuthCodeURL(state,
		oauth2.SetAuthURLParam("code_challenge", challenge),
		oauth2.SetAuthURLParam("code_challenge_method", "S256")), state, verifier, nil
}

// FinishOIDCLogin exchanges the code (PKCE), validates the ID token, and
// finds-or-creates the local user, then opens a session.
func (s *Service) FinishOIDCLogin(ctx context.Context, redirectURL, state, verifier, gotState, code, ip string) (*SessionWithToken, error) {
	if state == "" || subtleNE(state, gotState) {
		return nil, errors.New("invalid OIDC state")
	}
	cfg, err := s.oauth2Config(ctx, redirectURL)
	if err != nil {
		return nil, err
	}
	tok, err := cfg.Exchange(ctx, code, oauth2.SetAuthURLParam("code_verifier", verifier))
	if err != nil {
		return nil, fmt.Errorf("token exchange: %w", err)
	}
	rawID, ok := tok.Extra("id_token").(string)
	if !ok || rawID == "" {
		return nil, errors.New("no id_token in response")
	}
	sub, email, err := s.verifyIDToken(ctx, rawID)
	if err != nil {
		return nil, err
	}
	provider := providerHost(s.cfg.OIDCIssuer)
	u, err := s.store.FindUserByOAuth(provider, sub)
	if err != nil {
		return nil, err
	}
	if u == nil {
		email = strings.ToLower(strings.TrimSpace(email))
		if email == "" {
			email = sub + "@" + provider
		}
		u = &User{ID: newID(), Email: email, Username: email, Role: s.roleFor(email), CreatedAt: time.Now().UTC()}
		if err := s.store.CreateUser(u, ""); err != nil {
			// A racing second login may have created the link; retry lookup.
			u, err = s.store.FindUserByOAuth(provider, sub)
			if err != nil || u == nil {
				return nil, errors.New("could not provision OIDC user")
			}
		} else if err := s.store.LinkOAuthAccount(u.ID, provider, sub); err != nil {
			return nil, err
		}
	}
	return s.openSession(u, ip)
}

// subtleNE reports whether a != b without leaking comparison timing.
func subtleNE(a, b string) bool {
	if len(a) != len(b) {
		return true
	}
	var diff byte
	for i := range a {
		diff |= a[i] ^ b[i]
	}
	return diff != 0
}

func providerHost(iss string) string {
	iss = strings.TrimPrefix(strings.TrimSuffix(iss, "/"), "https://")
	return strings.TrimPrefix(iss, "http://")
}

// jwksCache holds issuer JWKS by key id (process-lifetime; rotation-tolerant
// via refetch on unknown kid).
type jwksCache struct {
	mu   sync.Mutex
	keys map[string]any
	uri  string
}

var jwks = &jwksCache{keys: map[string]any{}}

// verifyIDToken validates iss/aud/exp/signature against the issuer JWKS.
func (s *Service) verifyIDToken(ctx context.Context, raw string) (sub, email string, err error) {
	d, err := s.discover(ctx)
	if err != nil {
		return "", "", err
	}
	parser := jwt.NewParser(jwt.WithValidMethods([]string{"RS256", "ES256", "EdDSA"}))
	token, err := parser.Parse(raw, func(t *jwt.Token) (any, error) {
		kid, _ := t.Header["kid"].(string)
		return jwksKey(ctx, d.JWKSURI, kid)
	})
	if err != nil {
		return "", "", fmt.Errorf("id_token: %w", err)
	}
	claims, ok := token.Claims.(jwt.MapClaims)
	if !ok || !token.Valid {
		return "", "", errors.New("invalid id_token claims")
	}
	if iss, _ := claims["iss"].(string); iss != d.Issuer {
		return "", "", errors.New("id_token issuer mismatch")
	}
	audOK := false
	switch aud := claims["aud"].(type) {
	case string:
		audOK = aud == s.cfg.OIDCClientID
	case []any:
		for _, a := range aud {
			if a == s.cfg.OIDCClientID {
				audOK = true
			}
		}
	}
	if !audOK {
		return "", "", errors.New("id_token audience mismatch")
	}
	sub, _ = claims["sub"].(string)
	email, _ = claims["email"].(string)
	if sub == "" {
		return "", "", errors.New("id_token missing sub")
	}
	return sub, email, nil
}

// jwksKey fetches (and caches) the verification key for kid.
func jwksKey(ctx context.Context, uri, kid string) (any, error) {
	jwks.mu.Lock()
	defer jwks.mu.Unlock()
	if k, ok := jwks.keys[uri+"\x00"+kid]; ok {
		return k, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, uri, nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var set struct {
		Keys []json.RawMessage `json:"keys"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&set); err != nil {
		return nil, err
	}
	for _, raw := range set.Keys {
		var hdr struct {
			Kid string `json:"kid"`
		}
		if json.Unmarshal(raw, &hdr) != nil {
			continue
		}
		pub, err := jwt.ParseRSAPublicKeyFromPEM(mustJWKToPEM(raw))
		if err == nil {
			jwks.keys[uri+"\x00"+hdr.Kid] = pub
			continue
		}
		if ek, err := jwt.ParseECPublicKeyFromPEM(mustJWKToPEM(raw)); err == nil {
			jwks.keys[uri+"\x00"+hdr.Kid] = ek
			continue
		}
		if edk, err := jwt.ParseEdPublicKeyFromPEM(mustJWKToPEM(raw)); err == nil {
			jwks.keys[uri+"\x00"+hdr.Kid] = edk
		}
	}
	if k, ok := jwks.keys[uri+"\x00"+kid]; ok {
		return k, nil
	}
	return nil, fmt.Errorf("unknown key id %q", kid)
}

// mustJWKToPEM converts an RSA/EC JWK to PEM for the jwt parser. Only the
// key types IdPs commonly use (RSA, P-256/384/521, Ed25519) are supported.
func mustJWKToPEM(raw json.RawMessage) []byte {
	var jwk struct {
		Kty string `json:"kty"`
		N   string `json:"n"`
		E   string `json:"e"`
		Crv string `json:"crv"`
		X   string `json:"x"`
		Y   string `json:"y"`
	}
	if json.Unmarshal(raw, &jwk) != nil {
		return nil
	}
	return jwkToPEM(jwk.Kty, jwk.N, jwk.E, jwk.Crv, jwk.X, jwk.Y)
}
