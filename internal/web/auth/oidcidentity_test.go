package auth

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func identityProvider(cfg OIDCConfig) *oidcProvider {
	cfg.Issuer, cfg.ClientID = "https://idp.example.com/realms/staff", "pco"
	cfg.AdminGroups = []string{"pco-admins"}
	return newOIDCProvider(cfg, time.Now)
}

func TestAProviderUserIsNeverAProxmoxUser(t *testing.T) {
	p := identityProvider(OIDCConfig{})
	user, key, role, why := p.admit(map[string]any{"sub": "u-1", "preferred_username": "root@pam", "groups": "pco-admins"})
	require.Empty(t, why)
	require.Equal(t, RoleAdmin, role)
	require.Equal(t, "root@pam@oidc:idp.example.com", user)
	require.Equal(t, "oidc:https://idp.example.com/realms/staff#u-1", key)
	require.True(t, actorForm.MatchString(Principal{User: user, Method: MethodOIDC}.Actor()))

	// Its sessions are counted apart: five of them do not evict root@pam's.
	st, now := newStore(), time.Now()
	root := &Session{ID: "pve", Principal: Principal{User: "root@pam", Method: MethodTicket, Role: RoleAdmin}, created: now, lastSeen: now}
	st.add(root, now)
	for i := range 6 {
		s := &Session{ID: "oidc" + strings.Repeat("x", i), Principal: Principal{User: user, Key: key, Method: MethodOIDC, Role: role},
			created: now.Add(time.Duration(i+1) * time.Second), lastSeen: now}
		for _, gone := range st.add(s, now) {
			require.NotEqual(t, "pve", gone.ID)
		}
	}
	require.Equal(t, 1, st.count("root@pam"))
	require.Equal(t, perUser, st.count(key))
}

func TestTheSubjectIsTheKeyAndTheNameOnlyShown(t *testing.T) {
	p := identityProvider(OIDCConfig{UserClaim: "name"})
	a, ka, _, _ := p.admit(map[string]any{"sub": "u-1", "name": "Alice", "groups": "pco-admins"})
	b, kb, _, _ := p.admit(map[string]any{"sub": "u-2", "name": "Alice", "groups": "pco-admins"})
	require.Equal(t, a, b, "two users may show the same name")
	require.NotEqual(t, ka, kb, "and are still two")

	_, _, role, why := p.admit(map[string]any{"preferred_username": "alice", "groups": "pco-admins"})
	require.Equal(t, RoleNone, role)
	require.Contains(t, why, "no subject")
}

func TestAnEmailNamesTheUserOnlyWhenVerified(t *testing.T) {
	p := identityProvider(OIDCConfig{})
	user, _, _, why := p.admit(map[string]any{"sub": "u-1", "email": "alice@example.com", "email_verified": false, "groups": "pco-admins"})
	require.Empty(t, why)
	require.Equal(t, "u-1@oidc:idp.example.com", user, "an unverified email is passed over")

	user, _, _, _ = p.admit(map[string]any{"sub": "u-1", "email": "alice@example.com", "email_verified": true, "groups": "pco-admins"})
	require.Equal(t, "alice@example.com@oidc:idp.example.com", user)

	byEmail := identityProvider(OIDCConfig{UserClaim: "email"})
	_, _, role, why := byEmail.admit(map[string]any{"sub": "u-1", "email": "alice@example.com", "groups": "pco-admins"})
	require.Equal(t, RoleNone, role)
	require.Contains(t, why, "not verified")
}

func TestFlowsRefuseWhenFullAndKeepOnePerBrowser(t *testing.T) {
	f, now := newFlows(2), time.Now()
	require.True(t, f.add(&flow{id: "a", method: MethodOIDC, state: "s", created: now}, "", now))
	require.True(t, f.add(&flow{id: "b", method: MethodOIDC, state: "s", created: now}, "a", now), "the browser's earlier flow makes room")
	_, ok := f.take("a", MethodOIDC, "s", now)
	require.False(t, ok, "a second start drops the first")
	require.True(t, f.add(&flow{id: "c", method: MethodOIDC, state: "s", created: now}, "", now))
	require.False(t, f.add(&flow{id: "d", method: MethodOIDC, state: "s", created: now}, "", now), "full: refused, nobody's flow evicted")
	_, ok = f.take("b", MethodOIDC, "s", now)
	require.True(t, ok)
	require.True(t, f.add(&flow{id: "e", method: MethodOIDC, state: "s", created: now.Add(flowLife)}, "", now.Add(flowLife)), "expired flows make room")
}
