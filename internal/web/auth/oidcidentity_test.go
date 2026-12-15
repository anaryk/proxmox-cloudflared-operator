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

func TestAFloodFromOneAddressIsRefusedForItAlone(t *testing.T) {
	f, now := newFlows(50, 5), time.Now()
	add := func(id, bucket string) bool {
		return f.add(&flow{id: id, method: MethodOIDC, state: "s", bucket: bucket, created: now}, "", now)
	}
	require.True(t, add("alice", "192.0.2.7"))
	refused := 0
	for i := range 1000 {
		if !add(fmt.Sprintf("flood-%d", i), "198.51.100.66") {
			refused++
		}
	}
	require.Equal(t, 995, refused, "the flooding address keeps five and is refused the rest")
	require.True(t, add("bob", "203.0.113.9"), "another address still starts")
	_, ok := f.take("alice", MethodOIDC, "s", now)
	require.True(t, ok, "and nobody else's flow was pushed out")
}

func TestTwoUsersBehindOneAddressKeepTheirFlows(t *testing.T) {
	f, now := newFlows(50, 5), time.Now()
	require.True(t, f.add(&flow{id: "alice", method: MethodOIDC, state: "s", bucket: "192.0.2.7", created: now}, "", now))
	require.True(t, f.add(&flow{id: "bob", method: MethodOIDC, state: "s", bucket: "192.0.2.7", created: now}, "", now))
	for _, id := range []string{"alice", "bob"} {
		_, ok := f.take(id, MethodOIDC, "s", now)
		require.True(t, ok, id)
	}
}

func TestAtTheCapTheBusiestOverItsShareGivesWayElseTheOldest(t *testing.T) {
	now := time.Now()
	h := newFlows(4, 4)
	for i := range 3 {
		require.True(t, h.add(&flow{id: fmt.Sprintf("m-%d", i), bucket: "many", created: now.Add(time.Duration(i))}, "", now))
	}
	require.True(t, h.add(&flow{id: "x", bucket: "one", created: now.Add(-time.Minute)}, "", now))
	require.True(t, h.add(&flow{id: "y", bucket: "two", created: now}, "", now), "a start below its share is never refused")
	require.NotContains(t, h.byID, "m-0", "the address over its share gives way")
	require.Contains(t, h.byID, "x", "though x is older")

	g := newFlows(4, 4)
	for i, b := range []string{"one", "two", "three", "four"} {
		require.True(t, g.add(&flow{id: b, bucket: b, created: now.Add(time.Duration(i))}, "", now))
	}
	require.True(t, g.add(&flow{id: "five", bucket: "five", created: now}, "", now), "many addresses of one flow each: never refused")
	require.NotContains(t, g.byID, "one", "the oldest of all gives way")
	require.Len(t, g.byID, 4)
}

func TestFlowsAreCountedByTheEndSite(t *testing.T) {
	require.Equal(t, "192.0.2.7", flowBucket("192.0.2.7"))
	require.Equal(t, "192.0.2.7", flowBucket("::ffff:192.0.2.7"))
	require.Equal(t, "2001:db8:aa:bb00::/56", flowBucket("2001:db8:aa:bb12::1"))
	require.Equal(t, flowBucket("2001:db8:aa:bb00::1"), flowBucket("2001:db8:aa:bbff:ffff::9"), "one /56, one address")
	require.NotEqual(t, flowBucket("2001:db8:aa:bb00::1"), flowBucket("2001:db8:aa:bc00::1"))
}

func TestASecondStartReplacesTheFirst(t *testing.T) {
	f, now := newFlows(10, 1), time.Now()
	require.True(t, f.add(&flow{id: "a", method: MethodOIDC, state: "s", bucket: "b", created: now}, "", now))
	require.True(t, f.add(&flow{id: "b", method: MethodOIDC, state: "s", bucket: "b", created: now}, "a", now), "the browser's own flow makes room")
	_, ok := f.take("a", MethodOIDC, "s", now)
	require.False(t, ok)
	_, ok = f.take("b", MethodOIDC, "s", now)
	require.True(t, ok)
	require.True(t, f.add(&flow{id: "old", bucket: "b", created: now}, "", now))
	require.True(t, f.add(&flow{id: "new", bucket: "b", created: now.Add(flowLife)}, "", now.Add(flowLife)), "a flow lives five minutes")
	require.NotContains(t, f.byID, "old")
}
