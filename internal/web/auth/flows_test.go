package auth

import (
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/rs/zerolog"
	"github.com/stretchr/testify/require"

	"github.com/anaryk/proxmox-cloudflared-operator/internal/testutil"
	"github.com/anaryk/proxmox-cloudflared-operator/internal/web"
	"github.com/anaryk/proxmox-cloudflared-operator/internal/web/oidcfake"
	"github.com/anaryk/proxmox-cloudflared-operator/internal/web/pvefake"
	"github.com/anaryk/proxmox-cloudflared-operator/internal/web/wire"
)

const (
	oidcClientID     = "pco-test"
	oidcClientSecret = "oidc-secret-Pangolin-4410"
)

// flowUsers are the users of applianceUsers, olga of the openid realm sso,
// an admin, and paul of the openid realm idp, who has no privilege.
func flowUsers() pvefake.Users {
	u := applianceUsers()
	u.Users = append(u.Users,
		pvefake.User{ID: "olga@sso", Privileges: map[string][]string{"/": {"Sys.Audit", "Sys.Modify"}}, Guests: []string{"qemu/101"}},
		pvefake.User{ID: "paul@idp"},
	)
	u.Realms = []pvefake.Realm{
		{Realm: "sso", Type: "openid", Comment: "Company SSO", User: "olga@sso"},
		{Realm: "idp", Type: "openid", User: "paul@idp"},
		// a realm whose provider signs in a user of another realm, which Proxmox VE never does
		{Realm: "odd", Type: "openid", User: "olga@sso"},
	}
	return u
}

// flowHarness is pco web with a sign-in at the fake's API and, with an
// OIDC config, at the fake provider idp.
type flowHarness struct {
	*harness
	pveSrv *httptest.Server
	idp    *oidcfake.Provider
	idpSrv *httptest.Server
}

func newFlowHarness(t *testing.T, methods []string, oidcCfg func(*OIDCConfig)) *flowHarness {
	t.Helper()
	fake, srv := fakePVE(t, flowUsers())
	trust := Trust{Pin: srv.Certificate()}
	h := &harness{
		t: t, fake: fake, pve: &switchPVE{PVE: NewTrustedPVE(apiURL(srv), trust, 5*time.Second)},
		clock: newClock(), log: &testutil.SyncBuffer{}, reached: map[string]int{},
	}
	fh := &flowHarness{harness: h, pveSrv: srv}
	cfg := Config{
		Now:     h.clock.Now,
		Rand:    rand.Reader,
		Hosts:   func() []string { return AllowedHosts("192.0.2.10:8643", "pve1", "pve1.example.lan") },
		Profile: "host",
		Node:    "pve1",
		Version: "0.3.0",
		Log:     zerolog.New(h.log),
		Login:   NewLogin(apiURL(srv), trust, 5*time.Second),
		Methods: methods,
	}
	if oidcCfg != nil {
		fh.idpSrv = httptest.NewUnstartedServer(nil)
		fh.idpSrv.StartTLS()
		t.Cleanup(fh.idpSrv.Close)
		idp, err := oidcfake.New(fh.idpSrv.URL+"/idp", oidcClientID, oidcClientSecret, h.clock.Now)
		require.NoError(t, err)
		fh.idp = idp
		fh.idpSrv.Config.Handler = idp
		roots := x509.NewCertPool()
		roots.AddCert(fh.idpSrv.Certificate())
		oc := OIDCConfig{
			Issuer: idp.Issuer, ClientID: oidcClientID, ClientSecret: oidcClientSecret,
			AdminGroups: []string{"pco-admins"}, ReaderGroups: []string{"pco-readers"}, Roots: roots,
		}
		oidcCfg(&oc)
		cfg.OIDC = &oc
	}
	h.auth = New(h.pve, cfg)
	s, err := web.New(web.Config{
		Assets: fstest.MapFS{"index.html": {Data: []byte("<!doctype html><title>pco</title>")}},
		Now:    h.clock.Now,
		Log:    zerolog.New(h.log),
	}, h.auth, testRoutes{h})
	require.NoError(t, err)
	h.srv = s.Handler()
	return fh
}

// follow goes to a provider's address as the browser would, without its
// cookies, and returns where the provider sends it back.
func (fh *flowHarness) follow(to string) *url.URL {
	fh.t.Helper()
	client := fh.pveSrv.Client()
	if fh.idpSrv != nil && strings.HasPrefix(to, fh.idpSrv.URL) {
		client = fh.idpSrv.Client()
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Get(to)
	require.NoError(fh.t, err)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(fh.t, http.StatusFound, resp.StatusCode)
	back, err := url.Parse(resp.Header.Get("Location"))
	require.NoError(fh.t, err)
	return back
}

// start asks pco web to start a sign-in and returns the provider's address.
func (b *browser) start(path string) string {
	b.h.t.Helper()
	rec := b.do(http.MethodGet, path, "")
	require.Equal(b.h.t, http.StatusFound, rec.Code, rec.Body.String())
	require.NotEmpty(b.h.t, b.flow, "the sign-in is bound to the browser")
	return rec.Header().Get("Location")
}

// callback sends the browser back to pco web at the address the provider
// gave.
func (b *browser) callback(back *url.URL) *httptest.ResponseRecorder {
	b.h.t.Helper()
	require.Equal(b.h.t, testHost, back.Host)
	return b.do(http.MethodGet, back.RequestURI(), "")
}

func signInError(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
	loc, err := url.Parse(rec.Header().Get("Location"))
	require.NoError(t, err)
	require.Equal(t, "/signin", loc.Path)
	return loc.Query().Get("error")
}

func (b *browser) state() *httptest.ResponseRecorder {
	return b.do(http.MethodGet, "/api/v1/state", "")
}

func TestTheWaysToSignInThatAreOn(t *testing.T) {
	fh := newFlowHarness(t, []string{MethodTicket, MethodOpenID, MethodOIDC, MethodToken}, func(*OIDCConfig) {})
	b := fh.browser("")
	rec := b.do(http.MethodGet, "/api/session", "")
	require.Equal(t, http.StatusUnauthorized, rec.Code)
	var u wire.Unauthenticated
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &u))
	require.Equal(t, wire.Unauthenticated{
		Code:    wire.CodeUnauthenticated,
		Methods: []string{"ticket", "openid", "oidc", "token"},
		OpenID:  []wire.OpenIDRealm{{Realm: "sso", Label: "Company SSO"}, {Realm: "idp", Label: "idp"}, {Realm: "odd", Label: "odd"}},
		SSO:     &wire.SSO{Label: "SSO"},
	}, u)

	// What is off is not there at all.
	require.Equal(t, http.StatusNotFound, b.do(http.MethodPost, "/api/session/password", `{"user":"dora","realm":"pve","password":"x"}`).Code)

	// Without the local ways: the providers alone.
	fh = newFlowHarness(t, []string{MethodOIDC}, func(*OIDCConfig) {})
	b = fh.browser("")
	require.Equal(t, http.StatusNotFound, b.signInToken("dora@pve!pco="+tokenSecret).Code)
	require.Equal(t, http.StatusNotFound, b.do(http.MethodPost, "/api/session/ticket", "{}").Code)
	require.Equal(t, http.StatusNotFound, b.do(http.MethodGet, "/api/session/openid/start?realm=sso", "").Code)
}

func TestCheckMethods(t *testing.T) {
	require.NoError(t, CheckMethods([]string{"ticket", "token", "openid"}, true, true, false))
	require.NoError(t, CheckMethods([]string{"oidc"}, false, false, true))
	require.ErrorContains(t, CheckMethods(nil, true, true, true), "no way")
	require.ErrorContains(t, CheckMethods([]string{"ticket"}, false, true, false), "only on a node")
	require.ErrorContains(t, CheckMethods([]string{"oidc"}, true, true, false), "PCO_WEB_OIDC_ISSUER")
	require.ErrorContains(t, CheckMethods([]string{"saml"}, true, true, true), `"saml" is no way`)
}

func TestSignInThroughAnOpenIDRealm(t *testing.T) {
	fh := newFlowHarness(t, nil, nil)
	b := fh.browser("")
	to := b.start("/api/session/openid/start?realm=sso&return=/routes?state=held")
	back := fh.follow(to)
	require.Equal(t, "/api/session/openid/callback", back.Path)

	rec := b.callback(back)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), `content="0;url=/routes?state=held"`)
	require.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
	require.NotEmpty(t, b.session)

	rec = b.state()
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.JSONEq(t, `{"user":"olga@sso","role":"admin"}`, rec.Body.String())
	rec = b.do(http.MethodGet, "/api/session", "")
	var s wire.Session
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &s))
	require.Equal(t, "openid", s.Method)

	// The ticket is pco's own, renewed as a password's is.
	fh.clock.Add(16 * time.Minute)
	before := fh.fake.Calls("access/ticket")
	require.Equal(t, http.StatusOK, b.state().Code)
	require.Equal(t, before+1, fh.fake.Calls("access/ticket"))

	// A reader sees the guests Proxmox VE lists for the user.
	rec = b.do(http.MethodGet, "/api/v1/visible", "")
	require.Equal(t, http.StatusOK, rec.Code)
}

func TestAnOpenIDUserWithoutPrivilegesIsRefused(t *testing.T) {
	fh := newFlowHarness(t, nil, nil)
	b := fh.browser("")
	rec := b.callback(fh.follow(b.start("/api/session/openid/start?realm=idp")))
	require.Equal(t, wire.SignInErrorForbidden, signInError(t, rec))
	require.Empty(t, b.session)
}

func TestATicketOfAnotherRealmIsRefused(t *testing.T) {
	fh := newFlowHarness(t, nil, nil)
	b := fh.browser("")
	rec := b.callback(fh.follow(b.start("/api/session/openid/start?realm=odd")))
	require.Equal(t, wire.SignInErrorRefused, signInError(t, rec))
	require.Empty(t, b.session)
}

func TestTheCallbackOfAnOpenIDRealmIsBoundToTheBrowser(t *testing.T) {
	fh := newFlowHarness(t, nil, nil)
	victim, attacker := fh.browser(""), fh.browser("")

	// The attacker's answer, sent to the victim's browser, signs nobody in.
	back := fh.follow(attacker.start("/api/session/openid/start?realm=sso"))
	victim.start("/api/session/openid/start?realm=sso")
	require.Equal(t, wire.SignInErrorState, signInError(t, victim.callback(back)))
	require.Empty(t, victim.session)

	// Nor in a browser without the cookie.
	stranger := fh.browser("")
	require.Equal(t, wire.SignInErrorState, signInError(t, stranger.callback(back)))

	// The flow is taken once: a second callback finds nothing.
	ok := fh.browser("")
	back = fh.follow(ok.start("/api/session/openid/start?realm=sso"))
	flow := ok.flow
	require.Equal(t, http.StatusOK, ok.callback(back).Code)
	again := fh.browser("")
	again.flow = flow
	require.Equal(t, wire.SignInErrorState, signInError(t, again.callback(back)))

	// Five minutes later the step is over.
	late := fh.browser("")
	back = fh.follow(late.start("/api/session/openid/start?realm=sso"))
	fh.clock.Add(5 * time.Minute)
	require.Equal(t, wire.SignInErrorState, signInError(t, late.callback(back)))
}

func TestAnOpenIDStartForARealmThatIsNoOpenIDOne(t *testing.T) {
	fh := newFlowHarness(t, nil, nil)
	b := fh.browser("")
	for _, realm := range []string{"pve", "nope", "", "../x"} {
		rec := b.do(http.MethodGet, "/api/session/openid/start?realm="+url.QueryEscape(realm), "")
		require.Equal(t, wire.SignInErrorConfig, signInError(t, rec), realm)
	}
}

func TestTheFlowCookie(t *testing.T) {
	fh := newFlowHarness(t, nil, nil)
	b := fh.browser("")
	rec := b.do(http.MethodGet, "/api/session/openid/start?realm=sso", "")
	var c *http.Cookie
	for _, x := range rec.Result().Cookies() {
		if x.Name == flowCookieName {
			c = x
		}
	}
	require.NotNil(t, c)
	require.True(t, c.Secure)
	require.True(t, c.HttpOnly)
	require.Equal(t, http.SameSiteLaxMode, c.SameSite)
	require.Equal(t, "/", c.Path)
	require.Empty(t, c.Domain)
	require.Equal(t, 300, c.MaxAge)
}

func TestReturnPath(t *testing.T) {
	cases := map[string]string{
		"":                             "/",
		"/":                            "/",
		"/routes":                      "/routes",
		"/routes?state=held&x=1":       "/routes?state=held&x=1",
		"//evil.example":               "/",
		"/\\evil.example":              "/",
		"https://evil.example/":        "/",
		"evil.example":                 "/",
		"/a\"onload=x":                 "/",
		"/a b":                         "/",
		"/a\nb":                        "/",
		"/a<script>":                   "/",
		"javascript:alert(1)":          "/",
		"/" + strings.Repeat("a", 600): "/",
	}
	for in, want := range cases {
		require.Equal(t, want, returnPath(in), in)
	}
}

func TestAnUnsafeReturnGoesHome(t *testing.T) {
	fh := newFlowHarness(t, nil, nil)
	b := fh.browser("")
	rec := b.callback(fh.follow(b.start("/api/session/openid/start?realm=sso&return=" + url.QueryEscape("//evil.example/x"))))
	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), `content="0;url=/"`)
}

func oidcStart(t *testing.T, fh *flowHarness, b *browser) *httptest.ResponseRecorder {
	t.Helper()
	to := b.start("/api/session/oidc/start?return=/guests")
	u, err := url.Parse(to)
	require.NoError(t, err)
	q := u.Query()
	require.Equal(t, oidcClientID, q.Get("client_id"))
	require.Equal(t, "https://"+testHost+"/api/session/oidc/callback", q.Get("redirect_uri"))
	require.Equal(t, "S256", q.Get("code_challenge_method"))
	require.NotEmpty(t, q.Get("code_challenge"))
	require.NotEmpty(t, q.Get("state"))
	require.NotEmpty(t, q.Get("nonce"))
	require.Equal(t, "openid profile email", q.Get("scope"))
	return b.callback(fh.follow(to))
}

func TestSignInThroughTheProvider(t *testing.T) {
	fh := newFlowHarness(t, nil, func(*OIDCConfig) {})
	b := fh.browser("")
	rec := oidcStart(t, fh, b)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), `content="0;url=/guests"`)

	rec = b.state()
	require.Equal(t, http.StatusOK, rec.Code)
	require.JSONEq(t, `{"user":"alice@oidc:127.0.0.1","role":"admin"}`, rec.Body.String())
	var s wire.Session
	require.NoError(t, json.Unmarshal(b.do(http.MethodGet, "/api/session", "").Body.Bytes(), &s))
	require.Equal(t, "oidc", s.Method)
	require.Equal(t, t0.Add(DefaultOIDCMaxAge), s.ExpiresAt)

	// The role holds for the session's life, and the session ends with it.
	for elapsed := time.Duration(0); elapsed < DefaultOIDCMaxAge-20*time.Minute; elapsed += 20 * time.Minute {
		fh.clock.Add(20 * time.Minute)
		require.Equal(t, http.StatusOK, b.state().Code, elapsed)
	}
	fh.clock.Add(20 * time.Minute)
	require.Equal(t, http.StatusUnauthorized, b.state().Code)

	// A reader of the provider sees every guest.
	fh.idp.SetClaims(map[string]any{"sub": "u-2", "preferred_username": "rita", "groups": "pco-readers"})
	r := fh.browser("")
	require.Equal(t, http.StatusOK, oidcStart(t, fh, r).Code)
	require.JSONEq(t, `{"user":"rita@oidc:127.0.0.1","role":"reader"}`, r.state().Body.String())
	require.JSONEq(t, `{"vmids":[101,102,200,300],"hash":"all"}`, r.do(http.MethodGet, "/api/v1/visible", "").Body.String())
	require.Equal(t, http.StatusForbidden, r.do(http.MethodPost, "/api/v1/sync", "{}").Code)
}

func TestTheProviderRefusals(t *testing.T) {
	cases := []struct {
		name   string
		cfg    func(*OIDCConfig)
		claims map[string]any
		tamper func(map[string]any)
		want   string
	}{
		{"in no group", nil, map[string]any{"sub": "u", "preferred_username": "zed", "groups": []any{"staff"}}, nil, wire.SignInErrorForbidden},
		{"no groups at all", nil, map[string]any{"sub": "u", "preferred_username": "zed"}, nil, wire.SignInErrorForbidden},
		{"another nonce", nil, nil, func(c map[string]any) { c["nonce"] = "another" }, wire.SignInErrorRefused},
		{"no nonce", nil, nil, func(c map[string]any) { delete(c, "nonce") }, wire.SignInErrorRefused},
		{"another audience", nil, nil, func(c map[string]any) { c["aud"] = "someone-else" }, wire.SignInErrorRefused},
		{"another issuer", nil, nil, func(c map[string]any) { c["iss"] = "https://evil.example" }, wire.SignInErrorRefused},
		{"expired", nil, nil, func(c map[string]any) { c["exp"] = t0.Add(-time.Minute).Unix() }, wire.SignInErrorRefused},
		{"a user name pco does not record", nil, map[string]any{"sub": "u", "preferred_username": "a/b<c>", "groups": "pco-admins"}, nil, wire.SignInErrorForbidden},
		{"an email of another domain", func(c *OIDCConfig) { c.EmailDomains = []string{"example.org"} }, nil, nil, wire.SignInErrorForbidden},
		{"an email not verified", func(c *OIDCConfig) { c.EmailDomains = []string{"example.com"} },
			map[string]any{"sub": "u", "preferred_username": "alice", "email": "alice@example.com", "email_verified": false, "groups": "pco-admins"}, nil, wire.SignInErrorForbidden},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fh := newFlowHarness(t, nil, func(o *OIDCConfig) {
				if c.cfg != nil {
					c.cfg(o)
				}
			})
			if c.claims != nil {
				fh.idp.SetClaims(c.claims)
			}
			fh.idp.Tamper(c.tamper)
			b := fh.browser("")
			require.Equal(t, c.want, signInError(t, oidcStart(t, fh, b)))
			require.Empty(t, b.session)
		})
	}
}

func TestTheProviderLetsInByEmailDomainAndRolesClaim(t *testing.T) {
	const roles = "https://authgear.com/claims/user/roles"
	fh := newFlowHarness(t, nil, func(c *OIDCConfig) {
		c.EmailDomains = []string{"example.com"}
		c.GroupsClaim = roles
		c.UserClaim = "email"
		c.AdminGroups = []string{"pco_admin"}
	})
	fh.idp.SetClaims(map[string]any{"sub": "u", "email": "alice@example.com", "email_verified": true, roles: []any{"other", "pco_admin"}})
	b := fh.browser("")
	require.Equal(t, http.StatusOK, oidcStart(t, fh, b).Code)
	require.JSONEq(t, `{"user":"alice@example.com@oidc:127.0.0.1","role":"admin"}`, b.state().Body.String())
}

func TestTheProviderSaysNo(t *testing.T) {
	fh := newFlowHarness(t, nil, func(*OIDCConfig) {})
	fh.idp.Deny(true)
	b := fh.browser("")
	require.Equal(t, wire.SignInErrorDenied, signInError(t, oidcStart(t, fh, b)))
}

func TestTheCallbackOfTheProviderIsBoundToTheBrowser(t *testing.T) {
	fh := newFlowHarness(t, nil, func(*OIDCConfig) {})
	victim, attacker := fh.browser(""), fh.browser("")
	back := fh.follow(attacker.start("/api/session/oidc/start"))
	victim.start("/api/session/oidc/start")
	require.Equal(t, wire.SignInErrorState, signInError(t, victim.callback(back)))
	require.Empty(t, victim.session)

	// A callback of one method is not one of the other.
	b := fh.browser("")
	back = fh.follow(b.start("/api/session/oidc/start"))
	back.Path = "/api/session/openid/callback"
	require.Equal(t, wire.SignInErrorState, signInError(t, b.callback(back)))
}

func TestTheProviderOutOfReach(t *testing.T) {
	fh := newFlowHarness(t, nil, func(c *OIDCConfig) { c.Issuer = "https://127.0.0.1:1/nothing" })
	b := fh.browser("")
	rec := b.do(http.MethodGet, "/api/session/oidc/start", "")
	require.Equal(t, wire.SignInErrorUnreachable, signInError(t, rec))
}

func TestTheProviderNeedsTheRightCA(t *testing.T) {
	fh := newFlowHarness(t, nil, func(c *OIDCConfig) { c.Roots = x509.NewCertPool() })
	b := fh.browser("")
	require.Equal(t, wire.SignInErrorUnreachable, signInError(t, b.do(http.MethodGet, "/api/session/oidc/start", "")))
}

func TestTheStartsAreRateLimited(t *testing.T) {
	fh := newFlowHarness(t, nil, func(*OIDCConfig) {})
	b := fh.browser("")
	for range signInsPerMinute {
		require.Equal(t, http.StatusFound, b.do(http.MethodGet, "/api/session/oidc/start", "").Code)
	}
	require.Equal(t, wire.SignInErrorLimited, signInError(t, b.do(http.MethodGet, "/api/session/oidc/start", "")))
}

func TestTheFlowsLogNoSecret(t *testing.T) {
	fh := newFlowHarness(t, nil, func(*OIDCConfig) {})
	b := fh.browser("")
	to := b.start("/api/session/oidc/start")
	back := fh.follow(to)
	require.Equal(t, http.StatusOK, b.callback(back).Code)
	ob := fh.browser("")
	oback := fh.follow(ob.start("/api/session/openid/start?realm=sso"))
	require.Equal(t, http.StatusOK, ob.callback(oback).Code)
	fh.idp.Tamper(func(c map[string]any) { c["aud"] = "x" })
	bad := fh.browser("")
	_ = bad.callback(fh.follow(bad.start("/api/session/oidc/start")))

	log := fh.log.String()
	toURL, _ := url.Parse(to)
	for _, secret := range []string{
		oidcClientSecret, back.Query().Get("code"), back.Query().Get("state"), toURL.Query().Get("nonce"),
		oback.Query().Get("code"), oback.Query().Get("state"), b.session, b.flow, ob.session,
	} {
		if secret != "" {
			require.NotContains(t, log, secret)
		}
	}
	require.NotContains(t, log, "eyJ", "no token")
	require.NotContains(t, log, "PVE:olga@sso", "no ticket")
}

func TestOIDCConfigCheck(t *testing.T) {
	ok := OIDCConfig{Issuer: "https://id.example.com", ClientID: "pco", AdminGroups: []string{"a"}, Scopes: DefaultOIDCScopes}
	require.NoError(t, ok.Check())
	bad := []struct {
		name string
		fn   func(*OIDCConfig)
		want string
	}{
		{"no issuer", func(c *OIDCConfig) { c.Issuer = "" }, "PCO_WEB_OIDC_ISSUER"},
		{"http", func(c *OIDCConfig) { c.Issuer = "http://id.example.com" }, "https"},
		{"no groups", func(c *OIDCConfig) { c.AdminGroups = nil }, "name the groups"},
		{"no openid scope", func(c *OIDCConfig) { c.Scopes = []string{"email"} }, "openid"},
		{"a redirect elsewhere", func(c *OIDCConfig) { c.RedirectURL = "https://pco.example.com/cb" }, "/api/session/oidc/callback"},
	}
	for _, c := range bad {
		cfg := ok
		c.fn(&cfg)
		require.ErrorContains(t, cfg.Check(), c.want, c.name)
	}
}
