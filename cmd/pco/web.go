package main

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/rs/zerolog"
	"github.com/spf13/cobra"

	"github.com/anaryk/proxmox-cloudflared-operator/internal/store"
	"github.com/anaryk/proxmox-cloudflared-operator/internal/web"
	"github.com/anaryk/proxmox-cloudflared-operator/internal/web/auth"
	"github.com/anaryk/proxmox-cloudflared-operator/internal/web/gateway"
	"github.com/anaryk/proxmox-cloudflared-operator/internal/web/ui"
	"github.com/anaryk/proxmox-cloudflared-operator/internal/webcert"
)

// webFlags are the flags of pco web. What is not given comes from the
// environment of the unit.
type webFlags struct {
	listen, cert, key, hosts, logLevel string
	pin, pveURL, pveAPI                string
}

// defaultPVEURL is the API of the node's own pveproxy, which checks the
// tickets and tokens of sign-ins.
const defaultPVEURL = "https://127.0.0.1:8006/api2/json"

// pveTimeout bounds a check of a ticket or a token; loginTimeout a sign-in
// with a password, which Proxmox VE answers late when it is wrong.
const (
	pveTimeout   = 5 * time.Second
	loginTimeout = 10 * time.Second
)

func (a *app) webCmd() *cobra.Command {
	var f webFlags
	cmd := &cobra.Command{
		Use:   "web",
		Short: "Serve the web interface",
		Long: "Serve the web interface over HTTPS, as pco-web.service does. It runs until SIGINT or\n" +
			"SIGTERM. The calls of the page go to the daemon on --socket, as those of the other\n" +
			"commands do.\n\n" +
			"The flags win over the environment, which the unit reads from /etc/default/pco-web:\n" +
			"  PCO_WEB_LISTEN  the address to listen on (default " + web.DefaultListen + ")\n" +
			"  PCO_WEB_HOSTS   more host names the interface is reached by, comma separated\n" +
			"  PCO_WEB_HSTS    1 to send Strict-Transport-Security, which holds for every port of\n" +
			"                  the host name; off by default\n" +
			"Without --cert and --key the certificate and its key are tls.crt and tls.key in\n" +
			"$CREDENTIALS_DIRECTORY, where systemd puts the credentials of the unit, and without\n" +
			"--pin the certificate pveproxy serves, which its answers to sign-ins must present,\n" +
			"is pveproxy.crt there.\n\n" +
			"In the appliance users sign in with their user and password of Proxmox VE, at the node's\n" +
			"API as the appliance's daemon reaches it (--pve-api, default pve-api.json in\n" +
			"$CREDENTIALS_DIRECTORY, which the daemon writes). It listens on net0's IPv4 address only,\n" +
			"as " + webcert.Net0File + " says it, which the installer writes and the daemon keeps current,\n" +
			"port 8643 unless PCO_WEB_LISTEN names another, and refuses to start on any other address.\n" +
			"root@pam signs in with its password as on the page of Proxmox VE; PCO_WEB_ALLOW_ROOT=0\n" +
			"refuses it.\n\n" +
			"How users sign in, from the same file:\n" +
			"  PCO_WEB_SIGNIN            the ways that are on, comma separated, of ticket, password,\n" +
			"                            openid, oidc and token (default on a node ticket,token,openid,\n" +
			"                            in the appliance password,token,openid, and oidc once set up)\n" +
			"  PCO_WEB_READER_PRIVILEGE  the privilege on / of a reader (default Sys.Audit)\n" +
			"  PCO_WEB_ADMIN_PRIVILEGE   the privilege on / of an admin (default Sys.Modify)\n" +
			"  PCO_WEB_OIDC_ISSUER       pco's own OpenID Connect provider, with PCO_WEB_OIDC_CLIENT_ID,\n" +
			"                            PCO_WEB_OIDC_ADMIN_GROUPS and PCO_WEB_OIDC_READER_GROUPS; the\n" +
			"                            client secret is the credential oidc-client-secret of the unit,\n" +
			"                            or the file PCO_WEB_OIDC_CLIENT_SECRET_FILE names\n" +
			"An openid realm of Proxmox VE needs no setting: its button is there while the realm is.\n\n" +
			"pco-web.service runs it as the user pco-web, whom the daemon answers on its socket while\n" +
			"the unit is installed; by hand, run it as root.",
		Example: "  # By hand beside pco-web.service: on another port, with the files the unit reads\n" +
			"  pco web --listen 127.0.0.1:8644 --cert /etc/pco/web/tls.crt --key /etc/pco/web/tls.key --pin /etc/pco/web/pveproxy.crt\n\n" +
			"  # On an address of the node, also reached as pco.example.com, with more in the log\n" +
			"  pco web --listen 192.0.2.10:8644 --hosts pco.example.com --log-level debug " +
			"--cert /etc/pco/web/tls.crt --key /etc/pco/web/tls.key --pin /etc/pco/web/pveproxy.crt",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := a.noJSON(cmd); err != nil {
				return err
			}
			level, err := logLevel(f.logLevel)
			if err != nil {
				return err
			}
			cfg, err := a.webConfig(f)
			if err != nil {
				return err
			}
			profile, err := store.DetectProfile(a.profileFile)
			if err != nil {
				return err
			}
			webAuth := a.webAuth
			if profile == store.ProfileAppliance {
				if err := a.applianceListen(f, &cfg); err != nil {
					return err
				}
				webAuth = a.applianceAuth
			}
			cfg.Log = a.daemonLog(cmd.ErrOrStderr(), level)
			if !ui.Built {
				cfg.Log.Warn().Msg("this build of pco has no web interface; it serves a page that says so")
			}
			sessions, err := webAuth(f, cfg)
			if err != nil {
				return err
			}
			gw := gateway.New(a.socket, sessions, cfg.Log)
			cfg.Role = gw.Role
			srv, err := web.New(cfg, sessions, gw)
			if err != nil {
				return err
			}
			ctx, stop := signalContext(cmd.Context(), osSignals{}, os.Interrupt, syscall.SIGTERM)
			defer stop()
			return serveWeb(ctx, srv, gw)
		},
	}
	flags := cmd.Flags()
	flags.StringVar(&f.listen, "listen", "", "address to listen on (default $PCO_WEB_LISTEN, else "+web.DefaultListen+")")
	flags.StringVar(&f.cert, "cert", "", "certificate file, PEM (default $CREDENTIALS_DIRECTORY/tls.crt)")
	flags.StringVar(&f.key, "key", "", "key file of the certificate, PEM (default $CREDENTIALS_DIRECTORY/tls.key)")
	flags.StringVar(&f.hosts, "hosts", "", "more host names the interface is reached by, comma separated (default $PCO_WEB_HOSTS)")
	flags.StringVar(&f.logLevel, "log-level", "info", "log level: trace, debug, info, warn or error")
	flags.StringVar(&f.pin, "pin", "", "the certificate pveproxy serves, PEM (default $CREDENTIALS_DIRECTORY/pveproxy.crt)")
	flags.StringVar(&f.pveURL, "pve-url", defaultPVEURL, "the Proxmox VE API that checks sign-ins")
	flags.StringVar(&f.pveAPI, "pve-api", "", "in the appliance, the node's API as its daemon writes it (default $CREDENTIALS_DIRECTORY/"+webcert.APIName+")")
	cmd.AddCommand(a.webCertCmd())
	return cmd
}

// serveWeb serves the interface until ctx ends, and follows the daemon's
// stream for as long as it does: the subscription starts before the first
// request and ends after the last.
func serveWeb(ctx context.Context, srv *web.Server, gw *gateway.Gateway) error {
	follow, unfollow := context.WithCancel(ctx)
	var wg sync.WaitGroup
	wg.Go(func() { gw.Run(follow) })
	err := srv.Run(ctx)
	unfollow()
	wg.Wait()
	return err
}

// logLevel is the level a --log-level names.
func logLevel(name string) (zerolog.Level, error) {
	level, err := zerolog.ParseLevel(name)
	if err != nil || level == zerolog.NoLevel {
		return zerolog.NoLevel, fmt.Errorf("unknown log level %q: want trace, debug, info, warn or error", name)
	}
	return level, nil
}

// webAuth is the sign-in of pco web, checked by the node's pveproxy, which
// must present the certificate of the pin.
func (a *app) webAuth(f webFlags, cfg web.Config) (*auth.Auth, error) {
	file, err := a.webPinFile(f)
	if err != nil {
		return nil, err
	}
	pin, err := readCertificate(file)
	if err != nil {
		return nil, err
	}
	c, err := a.authConfig(cfg)
	if err != nil {
		return nil, err
	}
	c.Profile = store.ProfileHost
	// The sign-ins at the API of the node's own pveproxy, an openid realm's
	// or a password where it is turned on, present the same pin.
	c.Login = auth.NewLogin(f.pveURL, auth.Trust{Pin: pin}, loginTimeout)
	if err := a.signInConfig(&c, store.ProfileHost); err != nil {
		return nil, err
	}
	return auth.New(auth.NewPVE(f.pveURL, pin, pveTimeout), c), nil
}

// signInConfig reads the ways to sign in of PCO_WEB_SIGNIN, the privileges
// of the roles and pco's own OpenID Connect provider from the environment.
func (a *app) signInConfig(c *auth.Config, profile string) error {
	privs, err := a.webPrivileges()
	if err != nil {
		return err
	}
	c.Privileges = privs
	if c.OIDC, err = a.oidcConfig(); err != nil {
		return err
	}
	host := profile == store.ProfileHost
	methods := splitList(a.getenv("PCO_WEB_SIGNIN"))
	if len(methods) == 0 {
		if host {
			methods = []string{auth.MethodTicket, auth.MethodToken, auth.MethodOpenID}
		} else {
			methods = []string{auth.MethodPassword, auth.MethodToken, auth.MethodOpenID}
		}
		if c.OIDC != nil {
			methods = append(methods, auth.MethodOIDC)
		}
	}
	if err := auth.CheckMethods(methods, host, c.Login != nil, c.OIDC != nil); err != nil {
		return fmt.Errorf("PCO_WEB_SIGNIN: %w", err)
	}
	c.Methods = methods
	return nil
}

// privilegeForm is the name of a privilege of Proxmox VE, such as Sys.Audit.
var privilegeForm = regexp.MustCompile(`^[A-Z][A-Za-z]*\.[A-Za-z.]+$`)

// webPrivileges are the privileges at / of a reader and of an admin.
func (a *app) webPrivileges() (auth.Privileges, error) {
	p := auth.Privileges{
		Reader: firstOf(a.getenv("PCO_WEB_READER_PRIVILEGE"), auth.DefaultReaderPrivilege),
		Admin:  firstOf(a.getenv("PCO_WEB_ADMIN_PRIVILEGE"), auth.DefaultAdminPrivilege),
	}
	for name, v := range map[string]string{"PCO_WEB_READER_PRIVILEGE": p.Reader, "PCO_WEB_ADMIN_PRIVILEGE": p.Admin} {
		if !privilegeForm.MatchString(v) {
			return auth.Privileges{}, fmt.Errorf("%s is %q: want a privilege of Proxmox VE, such as Sys.Audit", name, v)
		}
	}
	if p.Reader == p.Admin {
		// every reader would be an admin
		return auth.Privileges{}, fmt.Errorf("PCO_WEB_ADMIN_PRIVILEGE and PCO_WEB_READER_PRIVILEGE are both %q: an admin needs a privilege a reader does not have", p.Admin)
	}
	return p, nil
}

// oidcSecretName is the credential of the unit that holds the secret of
// pco's client at the provider.
const oidcSecretName = "oidc-client-secret"

// oidcConfig is pco's own OpenID Connect provider, from PCO_WEB_OIDC_*; nil
// without PCO_WEB_OIDC_ISSUER. The client secret is read from a file, the
// unit's credential or PCO_WEB_OIDC_CLIENT_SECRET_FILE, never from the
// environment itself, which other processes of the user may read.
func (a *app) oidcConfig() (*auth.OIDCConfig, error) {
	issuer := a.getenv("PCO_WEB_OIDC_ISSUER")
	if issuer == "" {
		for _, name := range []string{"PCO_WEB_OIDC_CLIENT_ID", "PCO_WEB_OIDC_ADMIN_GROUPS", "PCO_WEB_OIDC_READER_GROUPS"} {
			if a.getenv(name) != "" {
				return nil, fmt.Errorf("%s is set without PCO_WEB_OIDC_ISSUER", name)
			}
		}
		return nil, nil
	}
	if a.getenv("PCO_WEB_OIDC_CLIENT_SECRET") != "" {
		return nil, errors.New("PCO_WEB_OIDC_CLIENT_SECRET is not read: put the secret in a file, the credential " +
			oidcSecretName + " of pco-web.service or PCO_WEB_OIDC_CLIENT_SECRET_FILE")
	}
	c := &auth.OIDCConfig{
		Issuer:       issuer,
		ClientID:     a.getenv("PCO_WEB_OIDC_CLIENT_ID"),
		RedirectURL:  a.getenv("PCO_WEB_OIDC_REDIRECT_URL"),
		Label:        a.getenv("PCO_WEB_OIDC_LABEL"),
		UserClaim:    a.getenv("PCO_WEB_OIDC_USER_CLAIM"),
		GroupsClaim:  a.getenv("PCO_WEB_OIDC_GROUPS_CLAIM"),
		AdminGroups:  splitList(a.getenv("PCO_WEB_OIDC_ADMIN_GROUPS")),
		ReaderGroups: splitList(a.getenv("PCO_WEB_OIDC_READER_GROUPS")),
		Scopes:       strings.Fields(strings.ReplaceAll(a.getenv("PCO_WEB_OIDC_SCOPES"), ",", " ")),
		MaxAge:       auth.DefaultOIDCMaxAge,
	}
	if len(c.Scopes) == 0 {
		c.Scopes = auth.DefaultOIDCScopes
	}
	for _, d := range splitList(a.getenv("PCO_WEB_OIDC_EMAIL_DOMAINS")) {
		c.EmailDomains = append(c.EmailDomains, strings.ToLower(strings.TrimPrefix(d, "@")))
	}
	if len(c.Label) > 40 {
		return nil, errors.New("PCO_WEB_OIDC_LABEL is longer than 40 characters")
	}
	if v := a.getenv("PCO_WEB_OIDC_MAX_AGE"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d < 5*time.Minute || d > 24*time.Hour {
			return nil, fmt.Errorf("PCO_WEB_OIDC_MAX_AGE is %q: want a duration from 5m to 24h, such as 8h", v)
		}
		c.MaxAge = d
	}
	secret, err := a.oidcSecret()
	if err != nil {
		return nil, err
	}
	c.ClientSecret = secret
	if file := a.getenv("PCO_WEB_OIDC_CA_FILE"); file != "" {
		roots, err := x509.SystemCertPool()
		if err != nil || roots == nil {
			roots = x509.NewCertPool()
		}
		data, err := os.ReadFile(file)
		if err != nil {
			return nil, fmt.Errorf("reading PCO_WEB_OIDC_CA_FILE: %w", err)
		}
		if !roots.AppendCertsFromPEM(data) {
			return nil, fmt.Errorf("PCO_WEB_OIDC_CA_FILE %s holds no certificate that can be read", file)
		}
		c.Roots = roots
	}
	if err := c.Check(); err != nil {
		return nil, err
	}
	return c, nil
}

// oidcSecret reads the client secret: the unit's credential, else the file
// PCO_WEB_OIDC_CLIENT_SECRET_FILE names; none is a public client.
func (a *app) oidcSecret() (string, error) {
	file := a.getenv("PCO_WEB_OIDC_CLIENT_SECRET_FILE")
	if creds := a.getenv("CREDENTIALS_DIRECTORY"); creds != "" {
		if p := filepath.Join(creds, oidcSecretName); fileExists(p) {
			file = p
		}
	}
	if file == "" {
		return "", nil
	}
	data, err := os.ReadFile(file)
	if err != nil {
		// The error names the file, not what it holds.
		return "", fmt.Errorf("reading the client secret of the OpenID Connect provider: %w", err)
	}
	secret := strings.TrimSpace(string(data))
	if secret == "" || strings.ContainsAny(secret, "\r\n") {
		return "", fmt.Errorf("the client secret in %s is empty or more than one line", file)
	}
	return secret, nil
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// authConfig is what the sessions are made with on a node and in the
// appliance alike: the Host headers of the machine's names, and its zone.
func (a *app) authConfig(cfg web.Config) (auth.Config, error) {
	hostname, err := os.Hostname()
	if err != nil {
		return auth.Config{}, fmt.Errorf("reading the host name: %w", err)
	}
	etcHosts, _ := os.ReadFile("/etc/hosts")
	node, fqdn := nodeNames(hostname, etcHosts)
	hosts := auth.AllowedHosts(cfg.Listen, append([]string{node, fqdn}, cfg.Hosts...)...)
	link, linkErr := os.Readlink("/etc/localtime")
	return auth.Config{
		Now:     a.now,
		Hosts:   func() []string { return hosts },
		Node:    node,
		Zone:    nodeZone(a.getenv("TZ"), link, linkErr),
		Version: a.version,
		Log:     cfg.Log,
	}, nil
}

// applianceListen holds the appliance's web interface to net0's address: the
// other cards are legs into the networks of guests, who would reach the
// sign-in page through them. Without an address given it listens there.
func (a *app) applianceListen(f webFlags, cfg *web.Config) error {
	net0, err := webcert.ReadNet0(a.net0File)
	if err != nil {
		return fmt.Errorf("%w, and its address is not known: %w", webcert.ErrNotNet0, err)
	}
	if f.listen == "" && a.getenv("PCO_WEB_LISTEN") == "" {
		cfg.Listen = net.JoinHostPort(net0.String(), webcert.Port)
	}
	return webcert.CheckListen(cfg.Listen, net0)
}

// applianceAuth is the sign-in of the appliance: the user and password of
// Proxmox VE, or a token, checked at the node's API as the appliance's daemon
// reaches it, verified under its server name against the system roots and
// the CA the installer pushed.
func (a *app) applianceAuth(f webFlags, cfg web.Config) (*auth.Auth, error) {
	file := f.pveAPI
	if file == "" {
		creds := a.getenv("CREDENTIALS_DIRECTORY")
		if creds == "" {
			return nil, errors.New("no API of the node to sign users in at: give --pve-api, or run pco web from pco-web.service, which passes it as a credential")
		}
		file = filepath.Join(creds, webcert.APIName)
	}
	api, err := webcert.ReadAPI(file)
	if err != nil {
		return nil, fmt.Errorf("reading the API of the node: %w", err)
	}
	roots, err := x509.SystemCertPool()
	if err != nil || roots == nil {
		cfg.Log.Warn().Err(err).Msg("the system roots cannot be read; the API is verified against its CA alone")
		roots = x509.NewCertPool()
	}
	if !roots.AppendCertsFromPEM([]byte(api.CA)) {
		return nil, fmt.Errorf("%s holds no CA that can be read", file)
	}
	allowRoot := true
	switch v := a.getenv("PCO_WEB_ALLOW_ROOT"); v {
	case "", "1":
	case "0":
		allowRoot = false
	default:
		return nil, fmt.Errorf("PCO_WEB_ALLOW_ROOT is %q: want 1 or 0", v)
	}
	c, err := a.authConfig(cfg)
	if err != nil {
		return nil, err
	}
	trust := auth.Trust{Roots: roots, ServerName: api.ServerName}
	c.Profile, c.Node = store.ProfileAppliance, api.Node
	c.Login, c.AllowRoot = auth.NewLogin(api.URL, trust, loginTimeout), allowRoot
	if err := a.signInConfig(&c, store.ProfileAppliance); err != nil {
		return nil, err
	}
	return auth.New(auth.NewTrustedPVE(api.URL, trust, pveTimeout), c), nil
}

// webPinFile is the certificate of pveproxy: never tls.crt, which is pco
// web's own.
func (a *app) webPinFile(f webFlags) (string, error) {
	switch creds := a.getenv("CREDENTIALS_DIRECTORY"); {
	case f.pin != "":
		return f.pin, nil
	case creds != "":
		return filepath.Join(creds, "pveproxy.crt"), nil
	}
	return "", errors.New("no certificate of pveproxy to check sign-ins against: give --pin, or run pco web from pco-web.service, which passes it as a credential")
}

// readCertificate reads the first certificate of a PEM file.
func readCertificate(file string) (*x509.Certificate, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, fmt.Errorf("reading the certificate of pveproxy: %w", err)
	}
	for {
		var block *pem.Block
		block, data = pem.Decode(data)
		switch {
		case block == nil:
			return nil, fmt.Errorf("%s holds no certificate", file)
		case block.Type == "CERTIFICATE":
			cert, err := x509.ParseCertificate(block.Bytes)
			if err != nil {
				return nil, fmt.Errorf("reading the certificate of pveproxy in %s: %w", file, err)
			}
			return cert, nil
		}
	}
}

// nodeNames are the node's short name and its FQDN, the second read as the
// leaf of the web interface reads it, so that the names it is made for and the
// Host headers pco web answers to are the same.
func nodeNames(hostname string, etcHosts []byte) (string, string) {
	return shortHostname(hostname), webcert.FQDN(hostname, etcHosts)
}

// nodeZone is the name of the node's time zone, as the page shows the node's
// times in: TZ when it is set, else what /etc/localtime links to. Without
// /etc/localtime the zone is UTC; a copy of a zone file has no name.
func nodeZone(tz, link string, linkErr error) string {
	if tz != "" {
		return strings.TrimPrefix(tz, ":")
	}
	if errors.Is(linkErr, fs.ErrNotExist) {
		return "UTC"
	}
	if _, zone, ok := strings.Cut(link, "zoneinfo/"); linkErr == nil && ok {
		return zone
	}
	return ""
}

// webConfig is what pco web serves, from the flags and the environment.
func (a *app) webConfig(f webFlags) (web.Config, error) {
	cfg := web.Config{
		Listen: firstOf(f.listen, a.getenv("PCO_WEB_LISTEN"), web.DefaultListen),
		Hosts:  splitList(firstOf(f.hosts, a.getenv("PCO_WEB_HOSTS"))),
		Assets: ui.Assets(),
		Now:    time.Now,
	}
	switch hsts := a.getenv("PCO_WEB_HSTS"); hsts {
	case "1":
		cfg.HSTS = true
	case "", "0":
	default:
		return web.Config{}, fmt.Errorf("PCO_WEB_HSTS is %q: want 1 or 0", hsts)
	}
	switch creds := a.getenv("CREDENTIALS_DIRECTORY"); {
	case (f.cert == "") != (f.key == ""):
		return web.Config{}, errors.New("--cert and --key go together")
	case f.cert != "":
		cfg.CertFile, cfg.KeyFile = f.cert, f.key
	case creds != "":
		cfg.CertFile, cfg.KeyFile = filepath.Join(creds, "tls.crt"), filepath.Join(creds, "tls.key")
	default:
		return web.Config{}, errors.New("no certificate: give --cert and --key, or run pco web from pco-web.service, which passes them as credentials")
	}
	return cfg, nil
}

func firstOf(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

// splitList splits a comma-separated list, leaving out empty items.
func splitList(s string) []string {
	var out []string
	for item := range strings.SplitSeq(s, ",") {
		if item = strings.TrimSpace(item); item != "" {
			out = append(out, item)
		}
	}
	return out
}
