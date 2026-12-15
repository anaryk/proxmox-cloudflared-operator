package auth

import (
	"context"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/gin-gonic/gin"
	"golang.org/x/oauth2"

	"github.com/anaryk/proxmox-cloudflared-operator/internal/web/wire"
)

// The sign-in at an OpenID Connect provider of pco's own: pco is the
// client, with the authorization code flow, PKCE (S256), a state and a nonce.
// Any provider that publishes a discovery document works through its
// settings alone. The user is not a user of Proxmox VE, so nothing there
// gives the role: the provider's groups do, PCO_WEB_OIDC_ADMIN_GROUPS and
// PCO_WEB_OIDC_READER_GROUPS, at sign-in, and the session keeps that role
// for its life, PCO_WEB_OIDC_MAX_AGE. Nobody is let in by default: a user in
// neither list is refused.

// OIDCConfig is pco's own OpenID Connect provider and what it lets in.
type OIDCConfig struct {
	Issuer       string
	ClientID     string
	ClientSecret string // empty for a public client, which PKCE alone protects
	Scopes       []string
	// RedirectURL is the callback the provider knows; empty, it is
	// https://<the name the browser used>/api/session/oidc/callback.
	RedirectURL string
	Label       string // what the button says
	// UserClaim names the claim that is the user; empty, it is
	// preferred_username, then email, then sub.
	UserClaim string
	// GroupsClaim names the claim of the groups, top level, a string or a
	// list of strings; its name may hold / or :.
	GroupsClaim  string
	AdminGroups  []string
	ReaderGroups []string
	// EmailDomains, when given, let in only a verified email of one of them.
	EmailDomains []string
	// Roots verify the provider; the system's own without them.
	Roots  *x509.CertPool
	MaxAge time.Duration
	// Timeout bounds each call to the provider.
	Timeout time.Duration
}

// The defaults of the settings of the provider.
const (
	DefaultOIDCLabel       = "SSO"
	DefaultOIDCGroupsClaim = "groups"
	DefaultOIDCMaxAge      = 8 * time.Hour
	oidcTimeout            = 10 * time.Second
	discoveryRetry         = 30 * time.Second
)

// DefaultOIDCScopes are the scopes asked for without PCO_WEB_OIDC_SCOPES.
var DefaultOIDCScopes = []string{oidc.ScopeOpenID, "profile", "email"}

// Check says what is missing or wrong in c, as pco web starts.
func (c OIDCConfig) Check() error {
	switch {
	case c.Issuer == "" || c.ClientID == "":
		return errors.New("the provider needs PCO_WEB_OIDC_ISSUER and PCO_WEB_OIDC_CLIENT_ID")
	case !strings.HasPrefix(c.Issuer, "https://"):
		return errors.New("PCO_WEB_OIDC_ISSUER must be an https URL")
	case c.RedirectURL != "" && !strings.HasPrefix(c.RedirectURL, "https://"):
		return errors.New("PCO_WEB_OIDC_REDIRECT_URL must be an https URL")
	case c.RedirectURL != "" && !strings.HasSuffix(c.RedirectURL, "/api/session/oidc/callback"):
		return errors.New("PCO_WEB_OIDC_REDIRECT_URL must end in /api/session/oidc/callback, where pco web answers it")
	case len(c.AdminGroups) == 0 && len(c.ReaderGroups) == 0:
		return errors.New("name the groups that may sign in: PCO_WEB_OIDC_ADMIN_GROUPS, PCO_WEB_OIDC_READER_GROUPS or both")
	case !slices.Contains(c.Scopes, oidc.ScopeOpenID):
		return errors.New("PCO_WEB_OIDC_SCOPES must hold openid")
	}
	return nil
}

func (c OIDCConfig) withDefaults() OIDCConfig {
	if c.Label == "" {
		c.Label = DefaultOIDCLabel
	}
	if c.GroupsClaim == "" {
		c.GroupsClaim = DefaultOIDCGroupsClaim
	}
	if len(c.Scopes) == 0 {
		c.Scopes = DefaultOIDCScopes
	}
	if c.MaxAge <= 0 {
		c.MaxAge = DefaultOIDCMaxAge
	}
	if c.Timeout <= 0 {
		c.Timeout = oidcTimeout
	}
	return c
}

// oidcProvider is the provider as discovered: its endpoints and keys, read
// at the first sign-in and kept, and read again 30 s after a failure.
type oidcProvider struct {
	cfg OIDCConfig
	hc  *http.Client
	now func() time.Time

	mu       sync.Mutex
	provider *oidc.Provider
	failedAt time.Time
	failure  error
}

func newOIDCProvider(cfg OIDCConfig, now func() time.Time) *oidcProvider {
	cfg = cfg.withDefaults()
	tc := &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: cfg.Roots}
	return &oidcProvider{
		cfg: cfg,
		now: now,
		hc: &http.Client{
			Timeout: cfg.Timeout,
			// a redirect to plain HTTP would carry the code or the secret in the clear
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if req.URL.Scheme != "https" || len(via) >= 5 {
					return fmt.Errorf("the provider redirected to %s", req.URL.Redacted())
				}
				return nil
			},
			Transport: &http.Transport{
				Proxy:               http.ProxyFromEnvironment,
				TLSClientConfig:     tc,
				TLSHandshakeTimeout: cfg.Timeout,
				IdleConnTimeout:     90 * time.Second,
			},
		},
	}
}

func (p *oidcProvider) context(ctx context.Context) context.Context {
	return oidc.ClientContext(ctx, p.hc)
}

// get is the discovered provider.
func (p *oidcProvider) get(ctx context.Context) (*oidc.Provider, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.provider != nil {
		return p.provider, nil
	}
	if !p.failedAt.IsZero() && p.now().Sub(p.failedAt) < discoveryRetry {
		return nil, p.failure
	}
	// The discovery outlives the request that asked for it: its keys are
	// read later, as tokens need them.
	prov, err := oidc.NewProvider(p.context(context.WithoutCancel(ctx)), p.cfg.Issuer)
	if err == nil {
		err = httpsEndpoints(prov)
	}
	if err != nil {
		p.failedAt, p.failure = p.now(), fmt.Errorf("reading the discovery document of %s: %w", p.cfg.Issuer, err)
		return nil, p.failure
	}
	p.provider = prov
	return prov, nil
}

func (p *oidcProvider) oauth(prov *oidc.Provider, redirect string) *oauth2.Config {
	return &oauth2.Config{
		ClientID:     p.cfg.ClientID,
		ClientSecret: p.cfg.ClientSecret,
		Endpoint:     prov.Endpoint(),
		RedirectURL:  redirect,
		Scopes:       p.cfg.Scopes,
	}
}

// startOIDC sends the browser to the provider.
func (a *Auth) startOIDC(c *gin.Context) {
	if !a.admit(c) {
		return
	}
	if ok, _ := a.starts.allow(bucket(client(c.Request)), a.cfg.Now()); !ok {
		a.flowFailed(c, MethodOIDC, wire.SignInErrorLimited)
		return
	}
	prov, err := a.oidc.get(c.Request.Context())
	if err != nil {
		a.cfg.Log.Warn().Err(err).Msg("reaching the OpenID Connect provider")
		a.flowFailed(c, MethodOIDC, wire.SignInErrorUnreachable)
		return
	}
	state, err1 := secret(a.cfg.Rand)
	nonce, err2 := secret(a.cfg.Rand)
	if err := errors.Join(err1, err2); err != nil {
		a.cfg.Log.Error().Err(err).Msg("starting a sign-in at the provider")
		a.flowFailed(c, MethodOIDC, wire.SignInErrorConfig)
		return
	}
	verifier := oauth2.GenerateVerifier()
	redirect := a.oidc.cfg.RedirectURL
	if redirect == "" {
		redirect = callbackURL(c.Request, MethodOIDC)
	}
	to := a.oidc.oauth(prov, redirect).AuthCodeURL(state, oidc.Nonce(nonce), oauth2.S256ChallengeOption(verifier))
	a.startFlow(c, &flow{
		method:   MethodOIDC,
		state:    state,
		nonce:    nonce,
		verifier: verifier,
		redirect: redirect,
		returnTo: returnPath(c.Query("return")),
	}, to)
}

// callbackOIDC trades the code for the tokens, checks the ID token, and lets
// the user in with the role the groups give.
func (a *Auth) callbackOIDC(c *gin.Context) {
	if !a.admit(c) {
		return
	}
	fl, ok := a.takeFlow(c, MethodOIDC)
	switch {
	case !ok:
		a.flowFailed(c, MethodOIDC, wire.SignInErrorState)
		return
	case c.Query("error") != "" || c.Query("code") == "":
		a.flowFailed(c, MethodOIDC, wire.SignInErrorDenied)
		return
	}
	ctx := a.oidc.context(c.Request.Context())
	prov, err := a.oidc.get(ctx)
	if err != nil {
		a.cfg.Log.Warn().Err(err).Msg("reaching the OpenID Connect provider")
		a.flowFailed(c, MethodOIDC, wire.SignInErrorUnreachable)
		return
	}
	tok, err := a.oidc.oauth(prov, fl.redirect).Exchange(ctx, c.Query("code"), oauth2.VerifierOption(fl.verifier))
	if err != nil {
		code := wire.SignInErrorUnreachable
		var rerr *oauth2.RetrieveError
		if errors.As(err, &rerr) {
			code = wire.SignInErrorRefused
			// The error of oauth2 quotes the provider's answer; its code is
			// enough, and holds no token.
			status := 0
			if rerr.Response != nil {
				status = rerr.Response.StatusCode
			}
			err = fmt.Errorf("the provider answered %d %s", status, rerr.ErrorCode)
		}
		a.cfg.Log.Warn().Err(err).Msg("trading the code at the OpenID Connect provider")
		a.flowFailed(c, MethodOIDC, code)
		return
	}
	raw, _ := tok.Extra("id_token").(string)
	if raw == "" {
		a.cfg.Log.Warn().Msg("the OpenID Connect provider gave no ID token")
		a.flowFailed(c, MethodOIDC, wire.SignInErrorRefused)
		return
	}
	idt, err := prov.VerifierContext(ctx, &oidc.Config{ClientID: a.oidc.cfg.ClientID, Now: a.cfg.Now}).Verify(ctx, raw)
	if err != nil {
		a.cfg.Log.Warn().Err(err).Msg("checking the ID token of the OpenID Connect provider")
		a.flowFailed(c, MethodOIDC, wire.SignInErrorRefused)
		return
	}
	if subtle.ConstantTimeCompare([]byte(idt.Nonce), []byte(fl.nonce)) != 1 {
		a.cfg.Log.Warn().Msg("the ID token of the OpenID Connect provider is not for this sign-in: its nonce is another")
		a.flowFailed(c, MethodOIDC, wire.SignInErrorRefused)
		return
	}
	var claims map[string]any
	if err := idt.Claims(&claims); err != nil {
		a.flowFailed(c, MethodOIDC, wire.SignInErrorRefused)
		return
	}
	user, key, role, why := a.oidc.admit(claims)
	p := Principal{User: user, Key: key, Method: MethodOIDC, Role: role}
	if why != "" {
		ev := a.cfg.Log.Warn()
		if user != "" {
			ev = ev.Str("user", user)
		}
		ev.Str("method", MethodOIDC).Str("client", client(c.Request)).Str("result", "refused: "+why).Msg("sign-in")
		a.redirectSignIn(c, wire.SignInErrorForbidden)
		return
	}
	life := a.oidc.cfg.MaxAge
	a.finishFlow(c, fl, p, func(s *Session) { s.life = life })
}

// admit reads who the claims of an ID token are and their role, or says
// why the user may not sign in. The key is the issuer and the subject, which
// the provider never gives another user; the name shown and recorded with
// changes is a claim of the user's, under "@oidc:" and the issuer's host, so
// that a provider whose user calls itself root@pam is never Proxmox VE's
// root@pam. An email names the user only when the provider verified it.
func (p *oidcProvider) admit(claims map[string]any) (string, string, Role, string) {
	sub := claimString(claims, "sub")
	if sub == "" {
		return "", "", RoleNone, "the ID token has no subject"
	}
	key := "oidc:" + p.cfg.Issuer + "#" + sub
	verified, _ := claims["email_verified"].(bool)
	email := claimString(claims, "email")
	name := ""
	switch claim := p.cfg.UserClaim; {
	case claim == "email" && !verified:
		return "", key, RoleNone, "the email that PCO_WEB_OIDC_USER_CLAIM names is not verified by the provider"
	case claim != "":
		name = claimString(claims, claim)
	default:
		name = claimString(claims, "preferred_username")
		if name == "" && verified {
			name = email
		}
		if name == "" {
			name = sub
		}
	}
	if name == "" {
		return "", key, RoleNone, "the ID token has no " + p.cfg.UserClaim
	}
	user := name + "@oidc:" + p.issuerHost()
	if len(p.cfg.EmailDomains) > 0 {
		_, domain, _ := strings.Cut(strings.ToLower(email), "@")
		if !verified || domain == "" || !slices.Contains(p.cfg.EmailDomains, domain) {
			return user, key, RoleNone, "no verified email of a domain PCO_WEB_OIDC_EMAIL_DOMAINS lets in"
		}
	}
	groups := claimStrings(claims, p.cfg.GroupsClaim)
	in := func(list []string) bool {
		return slices.ContainsFunc(groups, func(g string) bool { return slices.Contains(list, g) })
	}
	switch {
	case in(p.cfg.AdminGroups):
		return user, key, RoleAdmin, ""
	case in(p.cfg.ReaderGroups):
		return user, key, RoleReader, ""
	}
	return user, key, RoleNone, "in no group of PCO_WEB_OIDC_ADMIN_GROUPS or PCO_WEB_OIDC_READER_GROUPS"
}

// httpsEndpoints refuses a discovery document that would send the code, the
// client secret or the keys over plain HTTP.
func httpsEndpoints(prov *oidc.Provider) error {
	var doc struct {
		JWKS string `json:"jwks_uri"`
	}
	if err := prov.Claims(&doc); err != nil {
		return err
	}
	e := prov.Endpoint()
	for name, u := range map[string]string{"authorization_endpoint": e.AuthURL, "token_endpoint": e.TokenURL, "jwks_uri": doc.JWKS} {
		if !strings.HasPrefix(strings.ToLower(u), "https://") {
			return fmt.Errorf("its %s %q is not https", name, u)
		}
	}
	return nil
}

// issuerHost is the host of the issuer, which names the provider in a user.
func (p *oidcProvider) issuerHost() string {
	if u, err := url.Parse(p.cfg.Issuer); err == nil && u.Hostname() != "" {
		return u.Hostname()
	}
	return "provider"
}

func claimString(claims map[string]any, name string) string {
	if name == "" {
		return ""
	}
	s, _ := claims[name].(string)
	return strings.TrimSpace(s)
}

// claimStrings reads a claim that is a string or a list of strings.
func claimStrings(claims map[string]any, name string) []string {
	switch v := claims[name].(type) {
	case string:
		return []string{v}
	case []any:
		var out []string
		for _, x := range v {
			if s, ok := x.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

// redirectSignIn sends the browser to the sign-in page with a reason.
func (a *Auth) redirectSignIn(c *gin.Context, code string) {
	c.Header("Cache-Control", "no-store")
	c.Redirect(http.StatusSeeOther, "/signin?error="+code)
	c.Abort()
}
