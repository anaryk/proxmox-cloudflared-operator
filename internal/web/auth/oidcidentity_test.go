package auth

import (
	"fmt"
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

func TestOneClientFloodingFlowsDoesNotBlockAnother(t *testing.T) {
	f, now := newFlows(50, 5), time.Now()
	add := func(id, bucket string, at time.Time) {
		f.add(&flow{id: id, method: MethodOIDC, state: "s", bucket: bucket, created: at}, "", at)
	}
	add("alice", "192.0.2.7", now)
	for i := range 1000 {
		add(fmt.Sprintf("flood-%d", i), "198.51.100.66", now.Add(time.Duration(i)*time.Millisecond))
	}
	_, ok := f.take("alice", MethodOIDC, "s", now.Add(time.Minute))
	require.True(t, ok, "the flood pushed out only its own flows")
	require.Len(t, f.byID, 5)

	// Past the cap of all clients the busiest client loses its oldest.
	g := newFlows(6, 4)
	for i := range 4 {
		g.add(&flow{id: fmt.Sprintf("m-%d", i), bucket: "many", created: now.Add(time.Duration(i))}, "", now)
	}
	g.add(&flow{id: "x", bucket: "one", created: now}, "", now)
	g.add(&flow{id: "y", bucket: "two", created: now}, "", now)
	g.add(&flow{id: "z", bucket: "three", created: now}, "", now)
	require.Len(t, g.byID, 6)
	for _, id := range []string{"x", "y", "z"} {
		require.Contains(t, g.byID, id)
	}
	require.NotContains(t, g.byID, "m-0")
}

func TestASecondStartReplacesTheFirst(t *testing.T) {
	f, now := newFlows(10, 5), time.Now()
	f.add(&flow{id: "a", method: MethodOIDC, state: "s", bucket: "b", created: now}, "", now)
	f.add(&flow{id: "b", method: MethodOIDC, state: "s", bucket: "b", created: now}, "a", now)
	_, ok := f.take("a", MethodOIDC, "s", now)
	require.False(t, ok)
	_, ok = f.take("b", MethodOIDC, "s", now)
	require.True(t, ok)
	f.add(&flow{id: "old", bucket: "b", created: now}, "", now)
	f.add(&flow{id: "new", bucket: "b", created: now.Add(flowLife)}, "", now.Add(flowLife))
	require.NotContains(t, f.byID, "old", "a flow lives five minutes")
}
