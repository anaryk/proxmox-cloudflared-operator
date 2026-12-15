package auth

import (
	"errors"
	"net/url"
	"slices"

	"github.com/gin-gonic/gin"

	"github.com/anaryk/proxmox-cloudflared-operator/internal/web/wire"
)

// The sign-in through an openid realm of Proxmox VE. Proxmox VE is the
// client of the realm's provider: it makes the address to send the browser
// to, with its own state, nonce and PKCE, and trades the code the provider
// sends back for a ticket. pco adds the binding of the answer to the browser
// that asked, and then holds the ticket as it holds that of a password: the
// role comes from the privileges at /, and the ticket is renewed every 15
// minutes. Any provider the realm names works, as it does on Proxmox VE's own
// page: pco knows nothing of it.

// startOpenID sends the browser to the provider of the realm it asks for.
func (a *Auth) startOpenID(c *gin.Context) {
	if !a.admit(c) {
		return
	}
	if ok, _ := a.starts.allow(bucket(client(c.Request)), a.cfg.Now()); !ok {
		a.flowFailed(c, MethodOpenID, wire.SignInErrorLimited)
		return
	}
	realm := c.Query("realm")
	realms := a.realms.get(c.Request.Context(), a.cfg.Log)
	if !realmForm.MatchString(realm) || !slices.ContainsFunc(realms, func(r Realm) bool { return r.ID == realm && r.Type == RealmOpenID }) {
		a.flowFailed(c, MethodOpenID, wire.SignInErrorConfig)
		return
	}
	redirect := callbackURL(c.Request, MethodOpenID)
	to, err := a.login.OpenIDAuthURL(c.Request.Context(), realm, redirect)
	if err != nil {
		a.cfg.Log.Warn().Err(err).Str("realm", realm).Msg("asking Proxmox VE for the address of the provider")
		code := wire.SignInErrorUnreachable
		if errors.Is(err, ErrRefused) {
			code = wire.SignInErrorConfig
		}
		a.flowFailed(c, MethodOpenID, code)
		return
	}
	u, err := url.Parse(to)
	if err != nil || u.Scheme != "https" && u.Scheme != "http" || u.Host == "" || u.Query().Get("state") == "" {
		a.cfg.Log.Warn().Str("realm", realm).Msg("Proxmox VE gave an address of the provider without a state")
		a.flowFailed(c, MethodOpenID, wire.SignInErrorConfig)
		return
	}
	a.startFlow(c, &flow{
		method:   MethodOpenID,
		state:    u.Query().Get("state"),
		realm:    realm,
		redirect: redirect,
		returnTo: returnPath(c.Query("return")),
	}, u.String())
}

// callbackOpenID is where the provider sends the browser back: the code is
// traded for a ticket at Proxmox VE, which checks it with the state it kept.
func (a *Auth) callbackOpenID(c *gin.Context) {
	if !a.admit(c) {
		return
	}
	fl, ok := a.takeFlow(c, MethodOpenID)
	switch {
	case !ok:
		a.flowFailed(c, MethodOpenID, wire.SignInErrorState)
		return
	case c.Query("error") != "" || c.Query("code") == "":
		a.flowFailed(c, MethodOpenID, wire.SignInErrorDenied)
		return
	}
	ticket, err := a.login.OpenIDLogin(c.Request.Context(), fl.state, c.Query("code"), fl.redirect)
	switch {
	case errors.Is(err, ErrRefused), errors.Is(err, ErrUnknownChallenge):
		a.cfg.Log.Warn().Err(err).Str("realm", fl.realm).Msg("trading the code of the provider at Proxmox VE")
		a.flowFailed(c, MethodOpenID, wire.SignInErrorRefused)
		return
	case err != nil:
		a.cfg.Log.Warn().Err(err).Str("realm", fl.realm).Msg("trading the code of the provider at Proxmox VE")
		a.flowFailed(c, MethodOpenID, wire.SignInErrorUnreachable)
		return
	}
	user, ok := ticketUser(ticket)
	if !ok {
		a.flowFailed(c, MethodOpenID, wire.SignInErrorUnreachable)
		return
	}
	p := Principal{User: user, Method: MethodOpenID}
	privs, err := a.pve.Privileges(c.Request.Context(), LoginTicket(ticket), "/")
	switch {
	case errors.Is(err, ErrRefused):
		a.flowFailed(c, MethodOpenID, wire.SignInErrorRefused)
		return
	case err != nil:
		a.cfg.Log.Warn().Err(err).Msg("checking a sign-in with Proxmox VE")
		a.flowFailed(c, MethodOpenID, wire.SignInErrorUnreachable)
		return
	}
	p.Role = a.privs.role(privs)
	a.finishFlow(c, fl, p, func(s *Session) { s.ticket, s.renewed = ticket, a.cfg.Now() })
}

// finishFlow makes the session of a callback, or sends the browser back to
// the sign-in with why not.
func (a *Auth) finishFlow(c *gin.Context, fl *flow, p Principal, bind func(*Session)) {
	if why, _, _, ok := a.refusal(p); !ok {
		ev := a.cfg.Log.Warn()
		if p.User != "" {
			ev = ev.Str("user", p.User)
		}
		ev.Str("method", p.Method).Str("client", client(c.Request)).Str("result", "refused: "+why).Msg("sign-in")
		a.redirectSignIn(c, wire.SignInErrorForbidden)
		return
	}
	if _, err := a.makeSession(c, p, bind); err != nil {
		a.cfg.Log.Error().Err(err).Msg("making a session")
		a.flowFailed(c, p.Method, wire.SignInErrorConfig)
		return
	}
	flowDone(c, fl.returnTo)
}
