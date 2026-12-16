// Package pvefake is a Proxmox VE API with the few calls the sign-in of the web
// interface makes: the privileges and the guests of whoever presents a ticket
// or an API token, the realms, and the tickets of access/ticket for a user
// and password, a second factor, or a ticket to renew. The tests of the web
// process serve it over TLS, and hack/fakepve serves it to a browser.
package pvefake

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"maps"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/anaryk/proxmox-cloudflared-operator/internal/model"
)

// Users is the content of users.json.
type Users struct {
	Users []User `json:"users"`
	// Realms are realms of more types, beside pam, pve and the ldap realm
	// each user of another realm makes.
	Realms []Realm `json:"realms,omitempty"`
}

// Realm is a realm of access/domains. An openid one signs its User in at
// once through a provider of the fake's own, at /openid/authorize on the
// fake's host, as soon as the browser comes.
type Realm struct {
	Realm   string `json:"realm"`
	Type    string `json:"type"`
	Comment string `json:"comment,omitempty"`
	User    string `json:"user,omitempty"` // openid: who signs in
}

// User is a Proxmox VE user, with what it may do and the credentials it signs
// in with.
type User struct {
	ID string `json:"user"` // "alice@pve"
	// Privileges are the effective privileges by path, as access/permissions
	// answers them; a path not listed has those of the nearest one above it.
	Privileges map[string][]string `json:"privileges"`
	// Guests are what cluster/resources lists for the user, as "qemu/101".
	Guests []string `json:"guests"`
	// Tickets are the PVEAuthCookie values accepted for the user, each
	// PVE:<user>:<anything>::<signature>.
	Tickets []string `json:"tickets"`
	Tokens  []Token  `json:"tokens"`
	// Password signs the user in through access/ticket; empty, it cannot.
	Password string `json:"password,omitempty"`
	// TOTP is the code of the user's authenticator app, which never changes
	// here; Recovery are its recovery codes, each good once; WebAuthn gives
	// it a security key. Any of them makes a sign-in with the password a
	// challenge.
	TOTP     string   `json:"totp,omitempty"`
	Recovery []string `json:"recovery,omitempty"`
	WebAuthn bool     `json:"webauthn,omitempty"`
}

// Token is an API token of a user, presented as <user>!<id>=<secret>.
type Token struct {
	ID     string `json:"id"` // "pco" of "alice@pve!pco"
	Secret string `json:"secret"`
	// Privsep is Proxmox VE's privilege separation: the token has what it is
	// given here and the user has too, not all the user has.
	Privsep    bool                `json:"privsep"`
	Privileges map[string][]string `json:"privileges"`
	Guests     []string            `json:"guests"`
}

// Fake answers as pveproxy would. It is safe for concurrent use.
type Fake struct {
	node string

	mu       sync.Mutex
	users    map[string]*User
	calls    map[string]int
	partials map[string]string // the partial tickets of challenges, to their user
	issued   int
	realms   []Realm
	openid   map[string]*openidState // the sign-ins at openid realms, by state
}

// openidState is a sign-in at an openid realm, as Proxmox VE keeps it
// between auth-url and login.
type openidState struct {
	realm, redirect, code string
}

// New returns a fake for users on the node named node.
func New(node string, users Users) (*Fake, error) {
	f := &Fake{node: node, users: map[string]*User{}, calls: map[string]int{}, partials: map[string]string{}, openid: map[string]*openidState{}}
	for _, r := range users.Realms {
		if r.Realm == "" || r.Type == "" {
			return nil, fmt.Errorf("realm %q needs a name and a type", r.Realm)
		}
		if r.Type == "openid" && r.User == "" {
			return nil, fmt.Errorf("openid realm %s needs the user it signs in", r.Realm)
		}
	}
	f.realms = users.Realms
	for i := range users.Users {
		u := users.Users[i]
		if err := check(u); err != nil {
			return nil, err
		}
		if _, dup := f.users[u.ID]; dup {
			return nil, fmt.Errorf("user %s is listed twice", u.ID)
		}
		f.users[u.ID] = &u
	}
	return f, nil
}

// Load reads users.json.
func Load(file, node string) (*Fake, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	var users Users
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&users); err != nil {
		return nil, fmt.Errorf("reading %s: %w", file, err)
	}
	return New(node, users)
}

func check(u User) error {
	if name, realm, ok := strings.Cut(u.ID, "@"); !ok || name == "" || realm == "" {
		return fmt.Errorf("user %q is not user@realm", u.ID)
	}
	for _, t := range u.Tickets {
		if user, ok := ticketUser(t); !ok || user != u.ID {
			return fmt.Errorf("ticket %q of %s is not PVE:%s:<anything>::<signature>", t, u.ID, u.ID)
		}
	}
	guests := slices.Clone(u.Guests)
	for _, t := range u.Tokens {
		if t.ID == "" || t.Secret == "" || strings.ContainsAny(t.ID+t.Secret, "!=") {
			return fmt.Errorf("token %q of %s needs an id and a secret without ! or =", t.ID, u.ID)
		}
		guests = append(guests, t.Guests...)
	}
	for _, g := range guests {
		if _, err := model.ParseGuestRef(g); err != nil {
			return fmt.Errorf("guest of %s: %w", u.ID, err)
		}
	}
	return nil
}

// ticketUser is the user a ticket names, when it has the form of one.
func ticketUser(ticket string) (string, bool) {
	parts := strings.Split(ticket, ":")
	if len(parts) != 5 || parts[0] != "PVE" || parts[1] == "" || parts[3] != "" || parts[4] == "" {
		return "", false
	}
	return parts[1], true
}

// SetPrivileges gives user exactly privs at path, as a change of its ACL would.
func (f *Fake) SetPrivileges(user, path string, privs ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if u, ok := f.users[user]; ok {
		u.Privileges = maps.Clone(u.Privileges)
		if u.Privileges == nil {
			u.Privileges = map[string][]string{}
		}
		u.Privileges[path] = privs
	}
}

// AddTicket accepts ticket for user from now on: Proxmox VE renewed it.
func (f *Fake) AddTicket(user, ticket string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if u, ok := f.users[user]; ok {
		u.Tickets = append(slices.Clone(u.Tickets), ticket)
	}
}

// RemoveTicket refuses ticket from now on, as Proxmox VE does once it expired.
func (f *Fake) RemoveTicket(ticket string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, u := range f.users {
		u.Tickets = slices.DeleteFunc(slices.Clone(u.Tickets), func(t string) bool { return t == ticket })
	}
}

// RemoveToken revokes the token user@realm!id.
func (f *Fake) RemoveToken(tokenID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	user, id, _ := strings.Cut(tokenID, "!")
	if u, ok := f.users[user]; ok {
		u.Tokens = slices.DeleteFunc(slices.Clone(u.Tokens), func(t Token) bool { return t.ID == id })
	}
}

// Tickets are the tickets accepted for user now.
func (f *Fake) Tickets(user string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if u, ok := f.users[user]; ok {
		return slices.Clone(u.Tickets)
	}
	return nil
}

// Calls says how often endpoint, such as "access/permissions", was asked.
func (f *Fake) Calls(endpoint string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[endpoint]
}

const apiPrefix = "/api2/json/"

// ServeHTTP answers the calls of the API under /api2/json, and the provider
// of the openid realms at /openid/authorize.
func (f *Fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/openid/authorize" {
		f.authorize(w, r)
		return
	}
	endpoint, ok := strings.CutPrefix(r.URL.Path, apiPrefix)
	posts := endpoint == "access/ticket" || endpoint == "access/openid/auth-url" || endpoint == "access/openid/login"
	if !ok || (r.Method != http.MethodGet && (r.Method != http.MethodPost || !posts)) {
		answer(w, http.StatusNotImplemented, nil)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls[endpoint]++
	if r.Method == http.MethodPost {
		switch endpoint {
		case "access/openid/auth-url":
			f.authURL(w, r)
		case "access/openid/login":
			f.openidLogin(w, r)
		default:
			f.ticket(w, r)
		}
		return
	}
	if endpoint == "access/domains" {
		answer(w, http.StatusOK, f.domains())
		return
	}
	privs, guests, ok := f.principal(r)
	switch {
	case endpoint != "access/permissions" && endpoint != "cluster/resources":
		answer(w, http.StatusNotImplemented, nil)
	case !ok:
		answer(w, http.StatusUnauthorized, nil)
	case endpoint == "access/permissions":
		answer(w, http.StatusOK, permissions(privs, r.URL.Query().Get("path")))
	default:
		answer(w, http.StatusOK, f.resources(guests, r.URL.Query().Get("type")))
	}
}

// principal is what the request's ticket or token may do and see.
func (f *Fake) principal(r *http.Request) (map[string][]string, []string, bool) {
	if auth, ok := strings.CutPrefix(r.Header.Get("Authorization"), "PVEAPIToken="); ok {
		return f.token(auth)
	}
	c, err := r.Cookie("PVEAuthCookie")
	if err != nil {
		return nil, nil, false
	}
	// pveproxy unescapes the cookie, which Proxmox VE's page sets escaped.
	ticket, err := url.PathUnescape(c.Value)
	if err != nil {
		return nil, nil, false
	}
	user, ok := ticketUser(ticket)
	if !ok {
		return nil, nil, false
	}
	u, ok := f.users[user]
	if !ok || !slices.Contains(u.Tickets, ticket) {
		return nil, nil, false
	}
	return u.Privileges, u.Guests, true
}

func (f *Fake) token(value string) (map[string][]string, []string, bool) {
	tokenID, secret, ok := strings.Cut(value, "=")
	if !ok {
		return nil, nil, false
	}
	user, id, ok := strings.Cut(tokenID, "!")
	if !ok {
		return nil, nil, false
	}
	u, ok := f.users[user]
	if !ok {
		return nil, nil, false
	}
	i := slices.IndexFunc(u.Tokens, func(t Token) bool { return t.ID == id && t.Secret == secret })
	if i < 0 {
		return nil, nil, false
	}
	t := u.Tokens[i]
	if !t.Privsep {
		return u.Privileges, u.Guests, true
	}
	privs := map[string][]string{}
	for p, given := range t.Privileges {
		held := privilegesAt(u.Privileges, p)
		privs[p] = slices.DeleteFunc(slices.Clone(given), func(priv string) bool { return !slices.Contains(held, priv) })
	}
	guests := slices.DeleteFunc(slices.Clone(t.Guests), func(g string) bool { return !slices.Contains(u.Guests, g) })
	return privs, guests, true
}

// privilegesAt are the privileges at p: those listed for it, or for the
// nearest path above it.
func privilegesAt(privs map[string][]string, p string) []string {
	for {
		if list, ok := privs[p]; ok {
			return list
		}
		if p == "/" {
			return nil
		}
		p = path.Dir(p)
	}
}

// permissions is the answer of access/permissions: every path, or the one
// asked for. Proxmox VE gives each privilege its propagate flag.
func permissions(privs map[string][]string, at string) map[string]map[string]int {
	out := map[string]map[string]int{}
	add := func(p string, list []string) {
		m := map[string]int{}
		for _, priv := range list {
			m[priv] = 1
		}
		out[p] = m
	}
	if at != "" {
		add(at, privilegesAt(privs, at))
		return out
	}
	for p, list := range privs {
		add(p, list)
	}
	return out
}

type resource struct {
	ID     string `json:"id"`
	Type   string `json:"type"`
	VMID   int    `json:"vmid"`
	Name   string `json:"name"`
	Node   string `json:"node"`
	Status string `json:"status"`
}

// resources lists guests as cluster/resources does, for any type or "vm".
func (f *Fake) resources(guests []string, kind string) []resource {
	out := []resource{}
	if kind != "" && kind != "vm" {
		return out
	}
	for _, g := range guests {
		ref, _ := model.ParseGuestRef(g)
		out = append(out, resource{
			ID:     g,
			Type:   string(ref.Kind),
			VMID:   ref.VMID,
			Name:   fmt.Sprintf("guest-%d", ref.VMID),
			Node:   f.node,
			Status: "running",
		})
	}
	return out
}

// ticket answers access/ticket as Proxmox VE does: a password, or a ticket
// of the user in its place to renew it, gets a new ticket; a password of a
// user with a second factor gets a partial ticket with the challenge, which
// tfa-challenge and "totp:<code>" or "recovery:<code>" as the password
// complete. Anything else is 401.
func (f *Fake) ticket(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		answer(w, http.StatusBadRequest, nil)
		return
	}
	name, password := r.PostForm.Get("username"), r.PostForm.Get("password")
	if realm := r.PostForm.Get("realm"); realm != "" && !strings.Contains(name, "@") {
		name += "@" + realm
	}
	u, ok := f.users[name]
	if !ok {
		answer(w, http.StatusUnauthorized, nil)
		return
	}
	if partial := r.PostForm.Get("tfa-challenge"); partial != "" {
		kind, code, _ := strings.Cut(password, ":")
		switch {
		case f.partials[partial] != u.ID:
		case kind == "totp" && u.TOTP != "" && code == u.TOTP:
			f.issue(w, u)
			return
		case kind == "recovery" && slices.Contains(u.Recovery, code):
			u.Recovery = slices.DeleteFunc(slices.Clone(u.Recovery), func(c string) bool { return c == code })
			f.issue(w, u)
			return
		}
		answer(w, http.StatusUnauthorized, nil)
		return
	}
	switch {
	case slices.Contains(u.Tickets, password):
		f.issue(w, u)
	case u.Password == "" || password != u.Password:
		answer(w, http.StatusUnauthorized, nil)
	case u.TOTP != "" || len(u.Recovery) > 0 || u.WebAuthn:
		f.challenge(w, u)
	default:
		f.issue(w, u)
	}
}

// issue makes a new ticket of u and accepts it from now on.
func (f *Fake) issue(w http.ResponseWriter, u *User) {
	f.issued++
	t := fmt.Sprintf("PVE:%s:%08X::%s", u.ID, 0x66F20000+f.issued, base64.StdEncoding.EncodeToString(fmt.Appendf(nil, "pvefake/%d", f.issued)))
	u.Tickets = append(slices.Clone(u.Tickets), t)
	answer(w, http.StatusOK, map[string]any{"username": u.ID, "ticket": t, "CSRFPreventionToken": "pvefake"})
}

// challenge answers a password of a user with a second factor: a partial
// ticket that carries the challenge, escaped, as Proxmox VE makes it.
func (f *Fake) challenge(w http.ResponseWriter, u *User) {
	c := map[string]any{}
	if u.TOTP != "" {
		c["totp"] = true
	}
	if len(u.Recovery) > 0 {
		c["recovery"] = "available"
	}
	if u.WebAuthn {
		c["webauthn"] = map[string]any{"publicKey": map[string]any{"challenge": "cGNvLWZha2U", "rpId": f.node}}
	}
	data, _ := json.Marshal(c)
	f.issued++
	t := fmt.Sprintf("PVE:!tfa!%s:%08X::%s", url.QueryEscape(string(data)), 0x66F20000+f.issued, base64.StdEncoding.EncodeToString(fmt.Appendf(nil, "pvefake/%d", f.issued)))
	f.partials[t] = u.ID
	answer(w, http.StatusOK, map[string]any{"username": u.ID, "ticket": t, "CSRFPreventionToken": "pvefake", "NeedTFA": 1})
}

type domain struct {
	Realm   string `json:"realm"`
	Type    string `json:"type"`
	Comment string `json:"comment,omitempty"`
}

// domains are the realms: pam and pve, which every cluster has, and those of
// the users.
func (f *Fake) domains() []domain {
	out := []domain{
		{Realm: "pam", Type: "pam", Comment: "Linux PAM standard authentication"},
		{Realm: "pve", Type: "pve", Comment: "Proxmox VE authentication server"},
	}
	var more []string
	for id := range f.users {
		_, realm, _ := strings.Cut(id, "@")
		if realm != "pam" && realm != "pve" && !slices.Contains(more, realm) {
			more = append(more, realm)
		}
	}
	for _, r := range f.realms {
		more = slices.DeleteFunc(more, func(m string) bool { return m == r.Realm })
		out = append(out, domain{Realm: r.Realm, Type: r.Type, Comment: r.Comment})
	}
	slices.Sort(more)
	for _, realm := range more {
		out = append(out, domain{Realm: realm, Type: "ldap"})
	}
	return out
}

// authURL answers access/openid/auth-url: the address of the realm's
// provider, the fake's own /openid/authorize, with a state Proxmox VE keeps.
func (f *Fake) authURL(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		answer(w, http.StatusBadRequest, nil)
		return
	}
	realm, redirect := r.PostForm.Get("realm"), r.PostForm.Get("redirect-url")
	i := slices.IndexFunc(f.realms, func(x Realm) bool { return x.Realm == realm && x.Type == "openid" })
	if i < 0 || redirect == "" {
		answer(w, http.StatusBadRequest, nil)
		return
	}
	f.issued++
	state := fmt.Sprintf("%s!pvefake%d", realm, f.issued)
	f.openid[state] = &openidState{realm: realm, redirect: redirect}
	q := url.Values{"state": {state}, "redirect_uri": {redirect}, "client_id": {"pve"}, "response_type": {"code"}}
	answer(w, http.StatusOK, "https://"+r.Host+"/openid/authorize?"+q.Encode())
}

// authorize is the realm's provider: it signs the realm's user in at once
// and sends the browser back with a code.
func (f *Fake) authorize(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	state := r.URL.Query().Get("state")
	st, ok := f.openid[state]
	if !ok {
		http.Error(w, "unknown state", http.StatusBadRequest)
		return
	}
	f.issued++
	st.code = fmt.Sprintf("code%d", f.issued)
	back, err := url.Parse(st.redirect)
	if err != nil {
		http.Error(w, "bad redirect", http.StatusBadRequest)
		return
	}
	q := back.Query()
	q.Set("state", state)
	q.Set("code", st.code)
	back.RawQuery = q.Encode()
	http.Redirect(w, r, back.String(), http.StatusFound)
}

// openidLogin answers access/openid/login: the code of the state, with the
// redirect of auth-url, gets a ticket of the realm's user, once.
func (f *Fake) openidLogin(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		answer(w, http.StatusBadRequest, nil)
		return
	}
	state := r.PostForm.Get("state")
	st, ok := f.openid[state]
	delete(f.openid, state)
	if !ok || st.code == "" || r.PostForm.Get("code") != st.code || r.PostForm.Get("redirect-url") != st.redirect {
		answer(w, http.StatusUnauthorized, nil)
		return
	}
	i := slices.IndexFunc(f.realms, func(x Realm) bool { return x.Realm == st.realm })
	u, ok := f.users[f.realms[i].User]
	if !ok {
		answer(w, http.StatusUnauthorized, nil)
		return
	}
	f.issue(w, u)
}

func answer(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json;charset=UTF-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
}

// SelfSigned makes an ECDSA P-256 key and a self-signed certificate for names
// (DNS names or addresses), valid a year from now. It returns the pair for a
// server and the certificate as PEM, which a client pins.
func SelfSigned(now time.Time, names ...string) (tls.Certificate, []byte, error) {
	if len(names) == 0 {
		return tls.Certificate{}, nil, errors.New("a certificate needs a name")
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: "pvefake"},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.Add(365 * 24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	for _, n := range names {
		if ip := net.ParseIP(n); ip != nil {
			tmpl.IPAddresses = append(tmpl.IPAddresses, ip)
		} else {
			tmpl.DNSNames = append(tmpl.DNSNames, n)
		}
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	pair := tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}
	return pair, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), nil
}
