package auth

import (
	"crypto/subtle"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/anaryk/proxmox-cloudflared-operator/internal/web/wire"
)

// A sign-in at an OpenID Connect provider leaves pco's page and comes back:
// the browser goes to the provider, which sends it to the callback with a
// code and the state. What the callback needs to finish waits here, for five
// minutes, bound to the browser by a cookie of its own, and is taken once.
// The cookie is SameSite=Lax: it must come with the provider's redirect,
// which is a navigation from another site, and Strict would leave it out.
// Without it, or with a state that is not the step's, the callback refuses:
// an answer the browser did not ask for, as one an attacker sends a victim
// to sign the victim in as the attacker, is worth nothing.

const (
	flowCookieName = "__Host-pco-signin-flow"
	flowLife       = 5 * time.Minute
	maxFlows       = 20000 // of all clients
	maxClientFlows = 20    // of one client address (bucket); a NAT puts several users behind one
)

// flow is a sign-in at a provider that waits for its callback.
type flow struct {
	id       string
	method   string // MethodOpenID or MethodOIDC
	state    string
	realm    string // openid: the realm of Proxmox VE
	nonce    string // oidc
	verifier string // oidc: the PKCE verifier
	redirect string // the callback address the provider was given
	returnTo string // where the page goes once signed in
	bucket   string // the client address it started from, as the limiter counts it
	created  time.Time
}

// flows keep the sign-ins that wait, each for five minutes. A flow is
// never pushed out by another client's: a client address that has
// perClient flows waiting is refused another start, and that address only,
// as several users behind one NAT share it. Past max of all clients a start
// takes the place of the oldest flow of an address holding more than its
// fair share, max over the addresses waiting, and more than one; without
// such an address it is refused.
type flows struct {
	max, perClient int

	mu   sync.Mutex
	byID map[string]*flow
}

func newFlows(max, perClient int) *flows {
	return &flows{max: max, perClient: perClient, byID: map[string]*flow{}}
}

// add keeps fl in place of the browser's earlier flow, previous, and says
// false when it was refused.
func (f *flows) add(fl *flow, previous string, now time.Time) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if old, ok := f.byID[previous]; ok && old.bucket == fl.bucket {
		delete(f.byID, previous)
	}
	count := map[string]int{}
	for id, o := range f.byID {
		if now.Sub(o.created) >= flowLife {
			delete(f.byID, id)
			continue
		}
		count[o.bucket]++
	}
	if count[fl.bucket] >= f.perClient {
		return false
	}
	if len(f.byID) >= f.max {
		fair := f.max / max(len(count), 1)
		busiest := ""
		for b, n := range count {
			if n > fair && n > 1 && (busiest == "" || n > count[busiest]) {
				busiest = b
			}
		}
		if busiest == "" {
			return false
		}
		f.evictOldest(busiest)
	}
	f.byID[fl.id] = fl
	return true
}

func (f *flows) evictOldest(bucket string) {
	var oldest *flow
	for _, o := range f.byID {
		if o.bucket == bucket && (oldest == nil || o.created.Before(oldest.created)) {
			oldest = o
		}
	}
	if oldest != nil {
		delete(f.byID, oldest.id)
	}
}

// take removes the flow id of method and returns it, when it is there, not
// five minutes old, and its state is state. A flow is taken once, whatever
// the answer: a second callback with the same state finds nothing.
func (f *flows) take(id, method, state string, now time.Time) (*flow, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fl, ok := f.byID[id]
	if !ok {
		return nil, false
	}
	delete(f.byID, id)
	if fl.method != method || now.Sub(fl.created) >= flowLife || state == "" ||
		subtle.ConstantTimeCompare([]byte(fl.state), []byte(state)) != 1 {
		return nil, false
	}
	return fl, true
}

func flowCookie(id string) *http.Cookie {
	return &http.Cookie{
		Name: flowCookieName, Value: id, Path: "/", MaxAge: int(flowLife / time.Second),
		Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode,
	}
}

func clearedFlowCookie() *http.Cookie {
	c := flowCookie("")
	c.MaxAge = -1
	return c
}

// returnForm is a path of pco's page with its query: printable characters
// of a URL, no quote, no backslash, no space.
var returnForm = regexp.MustCompile(`^/[A-Za-z0-9\-._~!$&()*+,;=:@%/?]*$`)

// returnPath is where to go once signed in: the path the page asked for when
// it is one of pco's own, "/" for anything else. A second slash at the start
// would be another host to the browser.
func returnPath(s string) string {
	if len(s) > 512 || !returnForm.MatchString(s) || strings.HasPrefix(s, "//") {
		return "/"
	}
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "" || u.Host != "" || u.User != nil || u.Opaque != "" || !strings.HasPrefix(u.Path, "/") {
		return "/"
	}
	return s
}

// callbackURL is the address of a callback under the name the browser used,
// which admit checked is one of pco web's.
func callbackURL(r *http.Request, method string) string {
	return "https://" + strings.ToLower(r.Host) + "/api/session/" + method + "/callback"
}

// startFlow keeps fl for its callback and sends the browser to the provider.
func (a *Auth) startFlow(c *gin.Context, fl *flow, to string) {
	id, err := secret(a.cfg.Rand)
	if err != nil {
		a.cfg.Log.Error().Err(err).Msg("starting a sign-in at a provider")
		a.flowFailed(c, fl.method, wire.SignInErrorConfig)
		return
	}
	now := a.cfg.Now()
	fl.id, fl.created, fl.bucket = id, now, bucket(client(c.Request))
	if !a.flows.add(fl, cookieValue(c.Request, flowCookieName), now) {
		a.flowFailed(c, fl.method, wire.SignInErrorLimited)
		return
	}
	http.SetCookie(c.Writer, flowCookie(id))
	c.Header("Cache-Control", "no-store")
	c.Redirect(http.StatusFound, to)
	c.Abort()
}

// takeFlow finds the flow of a callback: the browser's cookie, and the state
// the provider sent back. The cookie is cleared either way.
func (a *Auth) takeFlow(c *gin.Context, method string) (*flow, bool) {
	http.SetCookie(c.Writer, clearedFlowCookie())
	return a.flows.take(cookieValue(c.Request, flowCookieName), method, c.Query("state"), a.cfg.Now())
}

// flowFailed sends the browser to the sign-in page with the reason, and
// nothing else of the callback: the code and the state leave the address.
func (a *Auth) flowFailed(c *gin.Context, method, code string) {
	a.cfg.Log.Warn().Str("method", method).Str("client", client(c.Request)).Str("result", "refused: "+code).Msg("sign-in")
	a.redirectSignIn(c, code)
}

// flowDone answers a callback that made a session with a page that moves
// on to returnTo. A redirect would carry on the navigation the provider
// started, from another site, and the browser would not send the session's
// cookie, which is SameSite=Strict, with it; a page of pco's own that moves
// on starts a navigation of pco's site. It runs no script: the policy of the
// page allows none inline.
func flowDone(c *gin.Context, returnTo string) {
	to := html.EscapeString(returnTo)
	c.Header("Cache-Control", "no-store")
	c.Data(http.StatusOK, "text/html; charset=utf-8", []byte(`<!DOCTYPE html>
<html lang="en"><head><meta charset="utf-8"><meta http-equiv="refresh" content="0;url=`+to+`">
<title>pco</title></head><body><p>Signed in. <a href="`+to+`">Continue to pco</a></p></body></html>
`))
}
