package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/anaryk/proxmox-cloudflared-operator/internal/store"
	"github.com/anaryk/proxmox-cloudflared-operator/internal/web/auth"
	"github.com/anaryk/proxmox-cloudflared-operator/internal/web/pvefake"
)

func TestTheWaysToSignInByDefault(t *testing.T) {
	c := auth.Config{Login: auth.NewLogin("https://127.0.0.1:8006/api2/json", auth.Trust{}, time.Second)}
	require.NoError(t, webApp(nil).signInConfig(&c, store.ProfileHost))
	require.Equal(t, []string{"ticket", "token", "openid"}, c.Methods)
	require.Equal(t, auth.Privileges{Reader: "Sys.Audit", Admin: "Sys.Modify"}, c.Privileges)
	require.Nil(t, c.OIDC)

	c = auth.Config{Login: c.Login}
	require.NoError(t, webApp(nil).signInConfig(&c, store.ProfileAppliance))
	require.Equal(t, []string{"password", "token", "openid"}, c.Methods)
}

func TestPCOWebSignIn(t *testing.T) {
	login := auth.NewLogin("https://127.0.0.1:8006/api2/json", auth.Trust{}, time.Second)
	c := auth.Config{Login: login}
	require.NoError(t, webApp(map[string]string{"PCO_WEB_SIGNIN": "openid, token"}).signInConfig(&c, store.ProfileHost))
	require.Equal(t, []string{"openid", "token"}, c.Methods)

	c = auth.Config{Login: login}
	err := webApp(map[string]string{"PCO_WEB_SIGNIN": "ticket"}).signInConfig(&c, store.ProfileAppliance)
	require.ErrorContains(t, err, "PCO_WEB_SIGNIN: ticket needs the session of Proxmox VE's own page")
	err = webApp(map[string]string{"PCO_WEB_SIGNIN": "oidc"}).signInConfig(&c, store.ProfileHost)
	require.ErrorContains(t, err, "PCO_WEB_SIGNIN: oidc needs PCO_WEB_OIDC_ISSUER")
	err = webApp(map[string]string{"PCO_WEB_SIGNIN": "local"}).signInConfig(&c, store.ProfileHost)
	require.ErrorContains(t, err, `"local" is no way to sign in`)
}

func TestThePrivilegesOfTheRoles(t *testing.T) {
	c := auth.Config{}
	env := map[string]string{"PCO_WEB_SIGNIN": "ticket", "PCO_WEB_READER_PRIVILEGE": "VM.Audit", "PCO_WEB_ADMIN_PRIVILEGE": "Sys.Console"}
	require.NoError(t, webApp(env).signInConfig(&c, store.ProfileHost))
	require.Equal(t, auth.Privileges{Reader: "VM.Audit", Admin: "Sys.Console"}, c.Privileges)
	env["PCO_WEB_ADMIN_PRIVILEGE"] = "root"
	require.ErrorContains(t, webApp(env).signInConfig(&c, store.ProfileHost), `PCO_WEB_ADMIN_PRIVILEGE is "root"`)
	env["PCO_WEB_ADMIN_PRIVILEGE"] = "VM.Audit"
	require.ErrorContains(t, webApp(env).signInConfig(&c, store.ProfileHost), "an admin needs a privilege a reader does not have")
}

func TestTheProviderOfPCOWeb(t *testing.T) {
	dir := t.TempDir()
	creds := filepath.Join(dir, "creds")
	require.NoError(t, os.MkdirAll(creds, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(creds, "oidc-client-secret"), []byte("s3cret-Tapir-2231\n"), 0o600))
	_, caPEM, err := pvefake.SelfSigned(time.Now(), "id.example.com")
	require.NoError(t, err)
	caFile := filepath.Join(dir, "ca.pem")
	require.NoError(t, os.WriteFile(caFile, caPEM, 0o644))
	env := map[string]string{
		"CREDENTIALS_DIRECTORY":      creds,
		"PCO_WEB_OIDC_ISSUER":        "https://id.example.com/",
		"PCO_WEB_OIDC_CLIENT_ID":     "pco",
		"PCO_WEB_OIDC_ADMIN_GROUPS":  "pco-admins",
		"PCO_WEB_OIDC_READER_GROUPS": "pco-readers, ops",
		"PCO_WEB_OIDC_EMAIL_DOMAINS": "@Example.com",
		"PCO_WEB_OIDC_GROUPS_CLAIM":  "https://authgear.com/claims/user/roles",
		"PCO_WEB_OIDC_LABEL":         "Company SSO",
		"PCO_WEB_OIDC_MAX_AGE":       "4h",
		"PCO_WEB_OIDC_CA_FILE":       caFile,
	}
	c := auth.Config{Login: auth.NewLogin("https://127.0.0.1:8006/api2/json", auth.Trust{}, time.Second)}
	require.NoError(t, webApp(env).signInConfig(&c, store.ProfileHost))
	require.Equal(t, []string{"ticket", "token", "openid", "oidc"}, c.Methods)
	o := c.OIDC
	require.NotNil(t, o)
	require.Equal(t, "https://id.example.com/", o.Issuer, "as configured: the discovery compares it to the letter")
	require.Equal(t, "s3cret-Tapir-2231", o.ClientSecret)
	require.Equal(t, []string{"pco-readers", "ops"}, o.ReaderGroups)
	require.Equal(t, []string{"example.com"}, o.EmailDomains)
	require.Equal(t, []string{"openid", "profile", "email"}, o.Scopes)
	require.Equal(t, 4*time.Hour, o.MaxAge)
	require.NotNil(t, o.Roots)

	// Only the identity provider's own sign-in.
	env["PCO_WEB_SIGNIN"] = "oidc"
	require.NoError(t, webApp(env).signInConfig(&c, store.ProfileHost))
	require.Equal(t, []string{"oidc"}, c.Methods)

	refusals := []struct{ key, value, want string }{
		{"PCO_WEB_OIDC_CLIENT_SECRET", "inline", "PCO_WEB_OIDC_CLIENT_SECRET is not read"},
		{"PCO_WEB_OIDC_MAX_AGE", "2d", `PCO_WEB_OIDC_MAX_AGE is "2d"`},
		{"PCO_WEB_OIDC_ISSUER", "http://id.example.com", "https URL"},
		{"PCO_WEB_OIDC_CA_FILE", filepath.Join(dir, "missing.pem"), "reading PCO_WEB_OIDC_CA_FILE"},
		{"PCO_WEB_OIDC_SCOPES", "email profile", "must hold openid"},
	}
	for _, r := range refusals {
		e := map[string]string{}
		for k, v := range env {
			e[k] = v
		}
		e[r.key] = r.value
		err := webApp(e).signInConfig(&auth.Config{Login: c.Login}, store.ProfileHost)
		require.ErrorContains(t, err, r.want, r.key)
		require.NotContains(t, err.Error(), "s3cret-Tapir-2231")
	}

	// Settings of a provider without one are a mistake, not ignored.
	err = webApp(map[string]string{"PCO_WEB_OIDC_CLIENT_ID": "pco"}).signInConfig(&auth.Config{}, store.ProfileHost)
	require.ErrorContains(t, err, "PCO_WEB_OIDC_CLIENT_ID is set without PCO_WEB_OIDC_ISSUER")

	// The file the setting names, outside the unit.
	file := filepath.Join(dir, "secret")
	require.NoError(t, os.WriteFile(file, []byte("other-Secret\n"), 0o600))
	delete(env, "CREDENTIALS_DIRECTORY")
	env["PCO_WEB_OIDC_CLIENT_SECRET_FILE"] = file
	c = auth.Config{Login: c.Login}
	require.NoError(t, webApp(env).signInConfig(&c, store.ProfileHost))
	require.Equal(t, "other-Secret", c.OIDC.ClientSecret)
}
