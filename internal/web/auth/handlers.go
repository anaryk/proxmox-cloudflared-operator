// Package auth signs users of the web interface in with what Proxmox VE
// already knows of them: on a node, the ticket of its own page, which the
// browser sends to every port of the node's name; in the appliance, whose
// address the browser has no ticket for, their user and password of Proxmox
// VE and its second factor; anywhere a pasted API token, and the OpenID
// Connect provider of an openid realm of Proxmox VE. The role comes from their
// privileges at /, and readers see the guests they may audit. An OpenID
// Connect provider of pco's own may sign users in too, with a role its groups
// give. Sessions live in the memory of the web process only.
package auth

import (
	"bytes"
	"cmp"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/rs/zerolog"

	"github.com/anaryk/proxmox-cloudflared-operator/internal/web/wire"
)

// Config is what the sessions are made with.
type Config struct {
	Now   func() time.Time
	Rand  io.Reader       // of session ids and CSRF tokens; crypto/rand without it
	Hosts func() []string // the accepted Host headers, name and port: AllowedHosts
	// Profile, Node, Zone (the node's time zone) and Version are told to the
	// page with the session.
	Profile string
	Node    string
	Zone    string
	Version string
	Log     zerolog.Logger
	// Login is the sign-in with a password, the appliance's; nil on a node,
	// whose browsers carry the ticket of Proxmox VE's own page instead.
	Login Login
	// AllowRoot lets root@pam sign in with a password; PCO_WEB_ALLOW_ROOT=0
	// turns it off.
	AllowRoot bool
	// Methods are the ways to sign in that are on, of ticket, token,
	// password, openid and oidc (PCO_WEB_SIGNIN). Without them: ticket and
	// token without Login, password, token and openid with it, and oidc
	// with OIDC.
	Methods []string
	// Privileges make a reader and an admin at /.
	Privileges Privileges
	// OIDC is pco's own OpenID Connect provider; nil without one.
	OIDC *OIDCConfig
}

// The ways to sign in, in the order the page offers them.
var allMethods = []string{MethodTicket, MethodPassword, MethodOpenID, MethodOIDC, MethodToken}

// CheckMethods checks a list of methods to sign in with, as PCO_WEB_SIGNIN
// gives them, against what the profile can do: login says whether there is
// a sign-in at the API, ticket whether the browser carries the ticket of
// Proxmox VE's page (a node), oidc whether a provider is configured.
func CheckMethods(methods []string, ticket, login, oidc bool) error {
	if len(methods) == 0 {
		return errors.New("no way to sign in is on")
	}
	for _, m := range methods {
		switch m {
		case MethodTicket:
			if !ticket {
				return errors.New("ticket needs the session of Proxmox VE's own page, which the browser has only on a node")
			}
		case MethodPassword, MethodOpenID:
			if !login {
				return fmt.Errorf("%s needs the API of Proxmox VE to sign in at", m)
			}
		case MethodOIDC:
			if !oidc {
				return errors.New("oidc needs PCO_WEB_OIDC_ISSUER and PCO_WEB_OIDC_CLIENT_ID")
			}
		case MethodToken:
		default:
			return fmt.Errorf("%q is no way to sign in: want ticket, token, password, openid or oidc", m)
		}
	}
	return nil
}

// enabled are the methods of cfg, in the order of allMethods.
func enabled(cfg Config) map[string]bool {
	list := cfg.Methods
	if list == nil {
		if cfg.Login == nil {
			list = []string{MethodTicket, MethodToken}
		} else {
			list = []string{MethodPassword, MethodToken, MethodOpenID}
		}
		if cfg.OIDC != nil {
			list = append(list, MethodOIDC)
		}
	}
	on := map[string]bool{}
	for _, m := range list {
		on[m] = true
	}
	return on
}

// Auth is the sign-in and the sessions of the web interface.
type Auth struct {
	pve         PVE
	login       Login
	cfg         Config
	sessions    *store
	tickets     *ticketChecks
	tokenChecks flight[string, Role]   // by session id
	renewals    flight[string, string] // by session id
	limit       *limiter
	starts      *limiter // the starts at a provider, counted apart from sign-ins
	lockout     *lockout
	pending     *pendingSteps
	realms      *realmList
	methods     map[string]bool
	privs       Privileges
	flows       *flows
	oidc        *oidcProvider

	endsMu sync.Mutex
	ends   []func(id string)
}

// New returns the sessions of the web process, checked with p.
func New(p PVE, cfg Config) *Auth {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Rand == nil {
		cfg.Rand = rand.Reader
	}
	privs := cfg.Privileges.withDefaults()
	a := &Auth{
		pve:      p,
		login:    cfg.Login,
		cfg:      cfg,
		sessions: newStore(),
		tickets:  newTicketChecks(p, cfg.Now, privs),
		limit:    newLimiter(maxLimitedPeers),
		starts:   newLimiter(maxLimitedPeers),
		methods:  enabled(cfg),
		privs:    privs,
		flows:    newFlows(maxFlows, maxClientFlows),
	}
	if a.login == nil {
		// Nothing to sign in at: only what the browser presents.
		delete(a.methods, MethodPassword)
		delete(a.methods, MethodOpenID)
	} else {
		a.lockout = newLockout()
		a.pending = newPendingSteps(maxPendingSteps)
		a.realms = &realmList{login: a.login, now: cfg.Now}
	}
	if cfg.OIDC != nil {
		a.oidc = newOIDCProvider(*cfg.OIDC, cfg.Now)
	} else {
		delete(a.methods, MethodOIDC)
	}
	return a
}

// Mount adds the routes of /api/session. None of their answers is ever
// compressed: they carry the CSRF token, and a compressed secret beside text
// an attacker chooses is what attacks on the length read. Only the routes of
// the ways to sign in that are on are there.
func (a *Auth) Mount(r gin.IRouter) {
	g := r.Group("/api/session")
	g.GET("", a.current)
	g.DELETE("", a.signOut)
	if a.methods[MethodTicket] {
		g.POST("/ticket", a.signInTicket)
	}
	if a.methods[MethodPassword] {
		g.POST("/password", a.signInPassword)
		g.POST("/second-factor", a.signInSecondFactor)
	}
	if a.methods[MethodOpenID] {
		g.GET("/openid/start", a.startOpenID)
		g.GET("/openid/callback", a.callbackOpenID)
	}
	if a.methods[MethodOIDC] {
		g.GET("/oidc/start", a.startOIDC)
		g.GET("/oidc/callback", a.callbackOIDC)
	}
	if a.methods[MethodToken] {
		g.POST("/token", a.signInToken)
	}
	g.POST("/touch", a.Require(RoleReader), a.touch)
}

func (a *Auth) current(c *gin.Context) {
	if !a.admit(c) {
		return
	}
	s, ok := a.session(c)
	if !ok {
		return
	}
	if s, ok = a.check(c, s); !ok {
		return
	}
	c.JSON(http.StatusOK, a.answer(a.seen(c, s)))
}

// touch is the activity of a user reading the page: it starts the idle timer
// again and does nothing else.
func (a *Auth) touch(c *gin.Context) {
	if _, err := a.sessions.touch(SessionOf(c).ID, a.cfg.Now()); err != nil {
		a.unauthenticated(c)
		return
	}
	c.Status(http.StatusNoContent)
}

// signOut ends the session. Proxmox VE is not asked: signing out works while
// it is out of reach.
func (a *Auth) signOut(c *gin.Context) {
	if !a.admit(c) {
		return
	}
	s, ok := a.lookup(c)
	if !ok {
		// The session is over already, as after half an hour without use;
		// the browser forgets the cookie all the same.
		http.SetCookie(c.Writer, clearedCookie())
		a.unauthenticated(c)
		return
	}
	if !csrfOK(c, s) {
		refuse(c, http.StatusForbidden, wire.Error{Error: "the request does not carry the token of this session", Code: wire.CodeForbidden})
		return
	}
	if _, ok := a.sessions.remove(s.ID); ok {
		a.signedOut(c, s, "signed out")
	}
	http.SetCookie(c.Writer, clearedCookie())
	c.Status(http.StatusNoContent)
}

func (a *Auth) signInTicket(c *gin.Context) {
	if !a.admit(c) || !readJSON(c, &struct{}{}) {
		return
	}
	ticket := cookieValue(c.Request, ticketCookieName)
	if ticket == "" {
		a.signInRefused(c, Principal{Method: MethodTicket}, "no ticket", http.StatusUnauthorized, wire.Error{
			Error: "this browser has no Proxmox VE session for this name; sign in to Proxmox VE at the same address first",
			Code:  wire.CodeTicketInvalid,
		})
		return
	}
	got, err := a.tickets.check(c.Request.Context(), ticket)
	p := Principal{User: got.user, Method: MethodTicket, Role: got.role}
	switch {
	case errors.Is(err, ErrRefused):
		a.signInRefused(c, p, "Proxmox VE did not accept the ticket", http.StatusUnauthorized, wire.Error{
			Error: "Proxmox VE did not accept the session of this browser; sign in to Proxmox VE again",
			Code:  wire.CodeTicketInvalid,
		})
		return
	case err != nil:
		a.signInUnreachable(c, p, err)
		return
	}
	a.start(c, p, nil)
}

// tokenForm is an API token as Proxmox VE makes them: user@realm!id=uuid.
var tokenForm = regexp.MustCompile(`^[A-Za-z0-9._-]+@[A-Za-z0-9._-]+![A-Za-z0-9._-]+=[0-9a-fA-F-]{36}$`)

func (a *Auth) signInToken(c *gin.Context) {
	if !a.admit(c) {
		return
	}
	p := Principal{Method: MethodToken}
	if !a.allowAttempt(c, p) {
		return
	}
	var body struct {
		Token string `json:"token"`
	}
	if !readJSON(c, &body) {
		return
	}
	if !tokenForm.MatchString(body.Token) {
		a.signInRefused(c, p, "malformed token", http.StatusBadRequest, wire.Error{
			Error: "this is not an API token of the form user@realm!id=secret",
			Code:  wire.CodeInvalid,
			Field: "token",
		})
		return
	}
	p.User, _, _ = strings.Cut(body.Token, "=")
	privs, err := a.pve.Privileges(c.Request.Context(), Credential{Token: body.Token}, "/")
	p.Role = a.privs.role(privs)
	switch {
	case errors.Is(err, ErrRefused):
		a.signInRefused(c, p, "Proxmox VE did not accept the token", http.StatusUnauthorized, wire.Error{
			Error: "Proxmox VE did not accept the token",
			Code:  wire.CodeTicketInvalid,
		})
		return
	case err != nil:
		a.signInUnreachable(c, p, err)
		return
	}
	now := a.cfg.Now()
	a.start(c, p, func(s *Session) { s.token, s.checked = body.Token, now })
}

// start makes a new session for p, whose role Proxmox VE just gave, unless
// that role is none or the user cannot be named as the actor of a change;
// bind, when given, adds what the method keeps.
func (a *Auth) start(c *gin.Context, p Principal, bind func(*Session)) {
	if why, status, body, ok := a.refusal(p); !ok {
		a.signInRefused(c, p, why, status, body)
		return
	}
	s, err := a.makeSession(c, p, bind)
	if err != nil {
		a.internal(c, err)
		return
	}
	c.JSON(http.StatusOK, a.answer(*s))
}

// refusal says why p may not have a session: no role, or a user that
// cannot be named as the actor of a change.
func (a *Auth) refusal(p Principal) (string, int, wire.Error, bool) {
	switch {
	case p.Role == RoleNone:
		return "no " + a.privs.Reader + " on /", http.StatusForbidden, wire.Error{
			Error:   "pco needs " + a.privs.Reader + " on / to show you anything, and " + a.privs.Admin + " on / to let you change it",
			Code:    wire.CodeForbidden,
			Missing: a.privs.Reader,
		}, false
	case !actorForm.MatchString(p.Actor()):
		return "the user name has characters pco does not record", http.StatusForbidden, wire.Error{
			Error: "pco cannot record changes under this user name: it allows letters, digits and . _ - @ ! only; sign in with another user or an API token",
			Code:  wire.CodeForbidden,
		}, false
	}
	return "", 0, wire.Error{}, true
}

// makeSession makes the session of p and gives the browser its cookie. The
// session the browser had is over: an id is never kept across a sign-in, so
// one an attacker planted is worth nothing.
func (a *Auth) makeSession(c *gin.Context, p Principal, bind func(*Session)) (*Session, error) {
	id, err := secret(a.cfg.Rand)
	if err != nil {
		return nil, err
	}
	csrf, err := secret(a.cfg.Rand)
	if err != nil {
		return nil, err
	}
	if old, ok := a.sessions.remove(cookieValue(c.Request, cookieName)); ok {
		a.signedOut(c, old, "replaced by a new sign-in")
	}
	now := a.cfg.Now()
	s := &Session{ID: id, CSRF: csrf, Principal: p, created: now, lastSeen: now}
	if bind != nil {
		bind(s)
	}
	for _, gone := range a.sessions.add(s, now) {
		a.signedOut(c, gone, "evicted")
	}
	a.cfg.Log.Info().Str("user", p.User).Str("method", p.Method).Str("client", client(c.Request)).
		Str("result", "ok").Str("role", p.Role.String()).Msg("sign-in")
	http.SetCookie(c.Writer, cookie(id))
	return s, nil
}

func (a *Auth) answer(s Session) wire.Session {
	return wire.Session{
		User:          s.Principal.User,
		Method:        s.Principal.Method,
		Role:          s.Principal.Role.String(),
		CSRF:          s.CSRF,
		IdleExpiresAt: s.idleExpiresAt().UTC(),
		ExpiresAt:     s.expiresAt().UTC(),
		Profile:       a.cfg.Profile,
		Node:          a.cfg.Node,
		NodeZone:      a.cfg.Zone,
		Version:       a.cfg.Version,
	}
}

const maxBody = 4 << 10

// readJSON decodes the body, a JSON object of exactly the fields of v, and
// answers 400 when it is not.
func readJSON(c *gin.Context, v any) bool {
	body, err := io.ReadAll(io.LimitReader(c.Request.Body, maxBody+1))
	if err == nil && len(body) <= maxBody && bytes.HasPrefix(bytes.TrimSpace(body), []byte("{")) {
		dec := json.NewDecoder(bytes.NewReader(body))
		dec.DisallowUnknownFields()
		if err = dec.Decode(v); err == nil && !dec.More() {
			if _, err = dec.Token(); errors.Is(err, io.EOF) {
				return true
			}
		}
	}
	refuse(c, http.StatusBadRequest, wire.Error{Error: "the request is not the JSON this call takes", Code: wire.CodeInvalid})
	return false
}

func refuse(c *gin.Context, status int, body wire.Error) {
	c.AbortWithStatusJSON(status, body)
}

// unauthenticated is the answer without a session: how to sign in.
func (a *Auth) unauthenticated(c *gin.Context) {
	c.AbortWithStatusJSON(http.StatusUnauthorized, a.howToSignIn(c))
}

// howToSignIn says how: the ways that are on, with the realms of the node,
// which Proxmox VE's own sign-in page lists to whoever reaches it too: those
// with a password for the form, the openid ones as buttons. openid is
// offered only while the node has such a realm.
func (a *Auth) howToSignIn(c *gin.Context) wire.Unauthenticated {
	u := wire.Unauthenticated{Code: wire.CodeUnauthenticated, Methods: []string{}}
	var realms []Realm
	if a.methods[MethodPassword] || a.methods[MethodOpenID] {
		realms = a.realms.get(c.Request.Context(), a.cfg.Log)
	}
	for _, m := range allMethods {
		if !a.methods[m] {
			continue
		}
		switch m {
		case MethodTicket:
			u.Ticket = cookieValue(c.Request, ticketCookieName) != ""
		case MethodPassword:
			u.Realms = passwordRealms(realms)
		case MethodOpenID:
			for _, r := range realms {
				if r.Type == RealmOpenID {
					u.OpenID = append(u.OpenID, wire.OpenIDRealm{Realm: r.ID, Label: cmp.Or(r.Comment, r.ID)})
				}
			}
			if len(u.OpenID) == 0 {
				continue
			}
		case MethodOIDC:
			u.SSO = &wire.SSO{Label: a.oidc.cfg.Label}
		}
		u.Methods = append(u.Methods, m)
	}
	return u
}

func (a *Auth) unreachable(c *gin.Context, err error) {
	a.cfg.Log.Warn().Err(err).Str("path", c.Request.URL.Path).Msg("checking a session with Proxmox VE")
	refuse(c, http.StatusServiceUnavailable, wire.Error{
		Error: "Proxmox VE on this node does not answer, or presents another certificate than the node's",
		Code:  wire.CodeProxmoxUnreachable,
	})
}

func (a *Auth) signInUnreachable(c *gin.Context, p Principal, err error) {
	a.cfg.Log.Warn().Err(err).Msg("checking a sign-in with Proxmox VE")
	a.signInRefused(c, p, "Proxmox VE cannot be reached", http.StatusServiceUnavailable, wire.Error{
		Error: "Proxmox VE on this node does not answer, or presents another certificate than the node's",
		Code:  wire.CodeProxmoxUnreachable,
	})
}

func (a *Auth) internal(c *gin.Context, err error) {
	a.cfg.Log.Error().Err(err).Msg("making a session")
	refuse(c, http.StatusInternalServerError, wire.Error{Error: "pco web could not make a session", Code: "internal"})
}

// signInRefused logs and answers a refused sign-in. The user is in the line
// only when Proxmox VE accepted the credential, or it is the id of a token.
func (a *Auth) signInRefused(c *gin.Context, p Principal, why string, status int, body wire.Error) {
	ev := a.cfg.Log.Warn()
	if p.User != "" {
		ev = ev.Str("user", p.User)
	}
	ev.Str("method", p.Method).Str("client", client(c.Request)).Str("result", "refused: "+why).Msg("sign-in")
	refuse(c, status, body)
}

// signedOut logs a session that ended, and tells whoever asked to know.
func (a *Auth) signedOut(c *gin.Context, s Session, result string) {
	a.cfg.Log.Info().Str("user", s.Principal.User).Str("method", s.Principal.Method).
		Str("client", client(c.Request)).Str("result", result).Msg("sign-out")
	a.ended(s.ID)
}
