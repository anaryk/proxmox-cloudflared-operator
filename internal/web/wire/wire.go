// Package wire is the JSON of the web process's own answers and notices, those
// that do not come from the daemon. The interface's TypeScript types are
// generated from these, as from the daemon's.
package wire

import "time"

// Session is the answer of GET /api/session for a signed-in user.
type Session struct {
	User          string    `json:"user"`
	Method        string    `json:"method"` // "ticket", "token", "password", "openid", "oidc"
	Role          string    `json:"role"`   // "admin", "reader"
	CSRF          string    `json:"csrf"`
	IdleExpiresAt time.Time `json:"idleExpiresAt"`
	ExpiresAt     time.Time `json:"expiresAt"`
	Profile       string    `json:"profile"`
	Node          string    `json:"node"`
	NodeZone      string    `json:"nodeZone"` // the node's time zone, e.g. "Europe/Prague"
	Version       string    `json:"version"`
}

// Unauthenticated is the answer to a request without a session: how the user
// may sign in.
type Unauthenticated struct {
	Code string `json:"code"` // "unauthenticated"
	// Methods are the ways to sign in that are on, in the order to offer
	// them: "ticket", "password", "openid", "oidc", "token".
	Methods []string `json:"methods"`
	Ticket  bool     `json:"ticket"`           // a ticket cookie is present
	Realms  []string `json:"realms,omitempty"` // with password: the realms of /access/domains with a password
	// OpenID are the openid realms of Proxmox VE, with openid: a button
	// each, which starts at /api/session/openid/start?realm=<realm>.
	OpenID []OpenIDRealm `json:"openid,omitempty"`
	// SSO is pco's own OpenID Connect provider, with oidc: a button that
	// starts at /api/session/oidc/start.
	SSO *SSO `json:"sso,omitempty"`
}

// OpenIDRealm is an openid realm of Proxmox VE: its id and what its button
// says, the realm's comment or else its id.
type OpenIDRealm struct {
	Realm string `json:"realm"`
	Label string `json:"label"`
}

// SSO is pco's own OpenID Connect provider: what its button says,
// PCO_WEB_OIDC_LABEL.
type SSO struct {
	Label string `json:"label"`
}

// The reasons of a sign-in at a provider that failed, as the page at
// /signin?error=<code> reads them.
const (
	SignInErrorState       = "state"       // no sign-in of this browser waits for the answer, or it is too old
	SignInErrorDenied      = "denied"      // the provider did not sign the user in
	SignInErrorRefused     = "refused"     // Proxmox VE or the provider did not accept the answer
	SignInErrorForbidden   = "forbidden"   // signed in, but with no role in pco
	SignInErrorUnreachable = "unreachable" // Proxmox VE or the provider cannot be reached
	SignInErrorConfig      = "config"      // the realm or the provider is not set up for this
	SignInErrorLimited     = "limited"     // too many sign-ins from this address
)

// Error is the daemon's ErrorBody shape, with the web's own codes.
type Error struct {
	Error      string `json:"error"`
	Code       string `json:"code"`
	Field      string `json:"field,omitempty"`
	Missing    string `json:"missing,omitempty"`    // "Sys.Audit"
	RetryAfter int    `json:"retryAfter,omitempty"` // seconds, with 429
	// Kinds are the second factors Proxmox VE takes for the account, with
	// second_factor and second_factor_key: "totp", "recovery", "webauthn".
	Kinds []string `json:"kinds,omitempty"`
}

// DoctorCounts is what a reader gets of the doctor: how many checks ended in
// each verdict, and when they ran.
type DoctorCounts struct {
	OK   int       `json:"ok"`
	Warn int       `json:"warn"`
	Fail int       `json:"fail"`
	At   time.Time `json:"at"`
}

// Upstream says whether the web process reaches the daemon, and since when.
type Upstream struct {
	Up    bool      `json:"up"`
	Since time.Time `json:"since"`
}

// The codes of Error and Unauthenticated.
const (
	CodeUnauthenticated      = "unauthenticated"
	CodeTicketInvalid        = "ticket_invalid"
	CodeProxmoxUnreachable   = "proxmox_unreachable"
	CodeDaemonUnreachable    = "daemon_unreachable"
	CodeRateLimited          = "rate_limited"
	CodeForbidden            = "forbidden"
	CodeInvalid              = "invalid"
	CodeTooLarge             = "too_large"
	CodeUnsupportedMediaType = "unsupported_media_type"
	CodeSecondFactor         = "second_factor"     // appliance: Proxmox asks for a code
	CodeSecondFactorKey      = "second_factor_key" // appliance: a security key, which cannot work here
)
