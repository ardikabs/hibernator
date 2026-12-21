/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package auth

import (
	"fmt"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
)

func TestEnforcerGroupAndGlobMatching(t *testing.T) {
	policy := `
# Admin full access
p, role:admin, *, *, *, allow

# Dev role: dev-* namespaces and any staging-db
p, role:dev, plans, get, dev-*/*, allow
p, role:dev, plans, update, dev-*/*, allow
p, role:dev, plans, get, */staging-db, allow
p, role:dev, exceptions, *, dev-*/*, allow

# Transitive role hierarchy
p, role:readonly, statusboard, get, */*, allow
g, role:dev, role:readonly
g, group:devs, role:dev
g, alice, role:admin
`
	enf, err := NewEnforcer(policy, "")
	require.NoError(t, err)

	admin := &Principal{Subject: "alice"}
	dev := &Principal{Subject: "bob", Groups: []string{"group:devs"}}
	stranger := &Principal{Subject: "mallory", Groups: []string{"group:guests"}}

	assert.False(t, enf.Enforce(nil, "plans", "get", "dev-1/app"))

	// Admin wildcard * matches everything including nested objects
	assert.True(t, enf.Enforce(admin, "plans", "delete", "prod/critical-db"))
	assert.True(t, enf.Enforce(admin, "connectors", "get", "*/*"))

	// Dev glob rules
	assert.True(t, enf.Enforce(dev, "plans", "get", "dev-team/web"))
	assert.True(t, enf.Enforce(dev, "plans", "update", "dev-1/api"))
	assert.False(t, enf.Enforce(dev, "plans", "delete", "dev-1/api"))
	assert.False(t, enf.Enforce(dev, "plans", "get", "prod/api"))
	assert.True(t, enf.Enforce(dev, "plans", "get", "prod/staging-db"))
	assert.True(t, enf.Enforce(dev, "exceptions", "create", "dev-2/freeze"))

	// Transitive g -> role:readonly
	assert.True(t, enf.Enforce(dev, "statusboard", "get", "*/*"))

	// Unmatched user denied
	assert.False(t, enf.Enforce(stranger, "plans", "get", "dev-1/app"))
}

func TestEnforcerDenyOverrideAcrossIdentities(t *testing.T) {
	policy := `
p, role:dev, plans, update, */*, allow
p, role:readonly, plans, get, */*, allow
p, role:blocked, plans, update, prod/*, deny
p, user:alice, plans, update, staging/locked-plan, deny
p, group:contractors, plans, update, prod/*, deny
p, group:contractors, plans, get, secret/*, deny

g, group:devs, role:dev
g, group:auditors, role:blocked
`
	enf, err := NewEnforcer(policy, "role:readonly")
	require.NoError(t, err)

	// Subject-level explicit deny overrides group allow
	alice := &Principal{
		Subject: "user:alice",
		Groups:  []string{"group:devs"},
	}
	assert.True(t, enf.Enforce(alice, "plans", "update", "staging/app"))
	assert.False(t, enf.Enforce(alice, "plans", "update", "staging/locked-plan"))

	// Multi-group deny: group:contractors deny overrides group:devs allow
	contractorDev := &Principal{
		Subject: "user:bob",
		Groups:  []string{"group:devs", "group:contractors"},
	}
	assert.True(t, enf.Enforce(contractorDev, "plans", "update", "dev/app"))
	assert.False(t, enf.Enforce(contractorDev, "plans", "update", "prod/app"))

	// DefaultRole allow overridden by group explicit deny
	assert.True(t, enf.Enforce(contractorDev, "plans", "get", "prod/app"))
	assert.False(t, enf.Enforce(contractorDev, "plans", "get", "secret/app"))

	// Transitive role deny via g (group:auditors -> role:blocked) overrides group:devs allow
	auditorDev := &Principal{
		Subject: "user:carol",
		Groups:  []string{"group:devs", "group:auditors"},
	}
	assert.False(t, enf.Enforce(auditorDev, "plans", "update", "prod/app"))
	assert.True(t, enf.Enforce(auditorDev, "plans", "update", "dev/app"))
}

func TestEnforcerDefaultRoleFallback(t *testing.T) {
	policy := `
p, role:readonly, plans, get, */*, allow
p, role:readonly, statusboard, get, */*, allow
`
	enf, err := NewEnforcer(policy, "role:readonly")
	require.NoError(t, err)
	assert.Equal(t, "role:readonly", enf.DefaultRole())

	user := &Principal{Subject: "charlie"}
	assert.True(t, enf.Enforce(user, "plans", "get", "team-a/plan-1"))
	assert.False(t, enf.Enforce(user, "plans", "create", "team-a/plan-1"))

	// Unauthenticated nil principal never receives defaultRole permissions
	assert.False(t, enf.Enforce(nil, "plans", "get", "team-a/plan-1"))
}

func TestEnforcerIgnoresRoleClaimsFromToken(t *testing.T) {
	policy := `
p, role:admin, *, *, *, allow
p, role:viewer, plans, get, */*, allow
p, user:alice, plans, delete, team-a/*, allow
g, user:alice, role:admin
`
	enf, err := NewEnforcer(policy, "")
	require.NoError(t, err)

	// A token claiming a role directly as sub or group must not receive it.
	for _, p := range []*Principal{
		{Subject: "role:admin"},
		{Subject: "mallory", Groups: []string{"role:admin"}},
		{Subject: "mallory", Groups: []string{"  role:admin  "}},
		{Subject: "mallory", Groups: []string{"ROLE:admin"}},
		{Subject: "mallory", Groups: []string{"Role:viewer"}},
	} {
		assert.False(t, enf.Enforce(p, "plans", "get", "team-a/app"), "principal %+v", p)
		assert.False(t, enf.CanAccessAny(p, "plans", "get"), "principal %+v", p)
		assert.False(t, enf.CanAccessNamespace(p, "plans", "get", "team-a"), "principal %+v", p)
		assert.False(t, enf.CanAccessAll(p, "plans", "get"), "principal %+v", p)
	}

	// A role: claim alongside a legitimate identity is dropped, not fatal.
	alice := &Principal{Subject: "user:alice", Groups: []string{"role:viewer"}}
	assert.True(t, enf.Enforce(alice, "plans", "delete", "team-a/app"))

	// Policy-defined g mappings still grant roles.
	assert.True(t, enf.Enforce(alice, "connectors", "get", "prod/aws"))

	// The policy-defined default role is not a token claim and still applies.
	withDefault, err := NewEnforcer(policy, "role:viewer")
	require.NoError(t, err)
	assert.True(t, withDefault.Enforce(&Principal{Subject: "bob"}, "plans", "get", "team-a/app"))
	assert.False(t, withDefault.Enforce(&Principal{Subject: "bob", Groups: []string{"role:admin"}}, "plans", "delete", "team-a/app"))
}

// The guard against role claims is case-insensitive so that a policy which spells
// its roles "Role:..." or "ROLE:..." is protected too. That only shows up when the
// policy itself uses those spellings: against role:admin, a mixed-case claim
// would be denied for being a different string even without the guard.
func TestEnforcerIgnoresMixedCaseRoleClaimsForMixedCasePolicyRoles(t *testing.T) {
	policy := `
p, ROLE:admin, *, *, *, allow
p, Role:viewer, plans, get, */*, allow
g, user:alice, ROLE:admin
`
	enf, err := NewEnforcer(policy, "")
	require.NoError(t, err)

	for _, p := range []*Principal{
		{Subject: "ROLE:admin"},
		{Subject: "mallory", Groups: []string{"ROLE:admin"}},
		{Subject: "mallory", Groups: []string{"  Role:viewer  "}},
	} {
		assert.False(t, enf.Enforce(p, "plans", "get", "team-a/app"), "principal %+v", p)
		assert.False(t, enf.CanAccessAny(p, "plans", "get"), "principal %+v", p)
		assert.False(t, enf.CanAccessNamespace(p, "plans", "get", "team-a"), "principal %+v", p)
		assert.False(t, enf.CanAccessAll(p, "plans", "get"), "principal %+v", p)
	}

	assert.True(t, enf.Enforce(&Principal{Subject: "user:alice"}, "plans", "get", "team-a/app"),
		"a role granted through a g rule still applies")
}

func TestEnforcerCanAccessAll(t *testing.T) {
	policy := `
p, role:admin, *, *, *, allow
p, role:global-reader, plans, get, */*, allow
p, role:double-star, plans, get, **, allow
p, role:team-a, plans, get, team-a/*, allow
p, role:any-staging-db, plans, get, */staging-db, allow

p, user:no-prod, plans, get, prod/*, deny
p, user:no-delete, *, delete, *, deny

g, grp:admin, role:admin
g, grp:global-reader, role:global-reader
g, grp:double-star, role:double-star
g, grp:team-a, role:team-a
g, grp:staging, role:any-staging-db
`
	enf, err := NewEnforcer(policy, "")
	require.NoError(t, err)

	admin := &Principal{Subject: "u1", Groups: []string{"grp:admin"}}
	assert.True(t, enf.CanAccessAll(admin, "plans", "get"))
	assert.True(t, enf.CanAccessAll(admin, "connectors", "delete"))

	assert.True(t, enf.CanAccessAll(&Principal{Subject: "u2", Groups: []string{"grp:global-reader"}}, "plans", "get"))
	assert.True(t, enf.CanAccessAll(&Principal{Subject: "u3", Groups: []string{"grp:double-star"}}, "plans", "get"))

	// Namespace- or name-scoped grants are not global.
	assert.False(t, enf.CanAccessAll(&Principal{Subject: "u4", Groups: []string{"grp:team-a"}}, "plans", "get"))
	assert.False(t, enf.CanAccessAll(&Principal{Subject: "u5", Groups: []string{"grp:staging"}}, "plans", "get"))

	// Any deny that applies to the principal for (resource, action) makes the grant non-global,
	// even though the allow rule itself is a wildcard.
	noProd := &Principal{Subject: "user:no-prod", Groups: []string{"grp:admin"}}
	assert.False(t, enf.Enforce(noProd, "plans", "get", "prod/app"))
	assert.False(t, enf.CanAccessAll(noProd, "plans", "get"))
	assert.True(t, enf.CanAccessAll(noProd, "plans", "update"))

	noDelete := &Principal{Subject: "user:no-delete", Groups: []string{"grp:admin"}}
	assert.False(t, enf.CanAccessAll(noDelete, "plans", "delete"))
	assert.True(t, enf.CanAccessAll(noDelete, "plans", "get"))

	assert.False(t, enf.CanAccessAll(nil, "plans", "get"))
	var nilEnf *Enforcer
	assert.False(t, nilEnf.CanAccessAll(admin, "plans", "get"))
}

func TestEnforcerCanAccessAnyHonorsDenyOnDoubleStarAllow(t *testing.T) {
	// "**" and "*/*" both cover every <namespace>/<name> object, so a "*/*" deny
	// leaves a "**" allow with nothing Enforce would ever permit.
	policy := `
p, user:bob, plans, get, **, allow
p, user:bob, plans, get, */*, deny
p, user:carol, plans, get, *, allow
p, user:carol, plans, get, */*, deny
p, user:dave, plans, get, */*, allow
p, user:dave, plans, get, prod/*, deny
`
	enf, err := NewEnforcer(policy, "")
	require.NoError(t, err)

	bob := &Principal{Subject: "user:bob"}
	assert.False(t, enf.Enforce(bob, "plans", "get", "team-a/app"))
	assert.False(t, enf.CanAccessAny(bob, "plans", "get"))

	carol := &Principal{Subject: "user:carol"}
	assert.False(t, enf.CanAccessAny(carol, "plans", "get"))

	// A narrower deny leaves the wildcard allow usable elsewhere.
	dave := &Principal{Subject: "user:dave"}
	assert.True(t, enf.CanAccessAny(dave, "plans", "get"))
	assert.False(t, enf.CanAccessAll(dave, "plans", "get"))
}

func TestEnforcerLoadFromConfigMapHotReload(t *testing.T) {
	initialPolicy := `
p, role:readonly, plans, get, */*, allow
`
	enf, err := NewEnforcer(initialPolicy, "role:readonly")
	require.NoError(t, err)

	bob := &Principal{Subject: "bob", Groups: []string{"team-a"}}
	assert.True(t, enf.Enforce(bob, "plans", "get", "team-b/app"))
	assert.False(t, enf.Enforce(bob, "plans", "create", "team-a/app"))

	// Invalid ConfigMap update keeps existing policy intact
	badCM := &corev1.ConfigMap{
		Data: map[string]string{
			ConfigMapPolicyCSVKey:     "p, role:broken, plans, get, */*", // missing eft
			ConfigMapPolicyDefaultKey: "",
		},
	}
	err = enf.LoadFromConfigMap(badCM)
	require.Error(t, err)
	assert.Equal(t, "role:readonly", enf.DefaultRole())
	assert.True(t, enf.Enforce(bob, "plans", "get", "team-b/app"))

	// Nil ConfigMap also rejected without altering live state
	err = enf.LoadFromConfigMap(nil)
	require.Error(t, err)
	assert.True(t, enf.Enforce(bob, "plans", "get", "team-b/app"))

	// Invalid glob pattern or unsupported rule type rejected atomically
	require.Error(t, enf.Reload("p, role:x, plans, get, [unclosed, allow", ""))
	require.Error(t, enf.Reload("x, role:x, plans", ""))
	require.Error(t, enf.Reload("p, role:x, plans, get, */*, permit", ""))
	assert.True(t, enf.Enforce(bob, "plans", "get", "team-b/app"))

	// Valid ConfigMap hot-reload swaps policy and default role atomically
	newCM := &corev1.ConfigMap{
		Data: map[string]string{
			ConfigMapPolicyCSVKey: `
p, role:team-a, plans, *, team-a/*, allow
g, team-a, role:team-a
`,
			ConfigMapPolicyDefaultKey: "  ",
		},
	}
	require.NoError(t, enf.LoadFromConfigMap(newCM))
	assert.Equal(t, "", enf.DefaultRole())
	assert.True(t, enf.Enforce(bob, "plans", "create", "team-a/app"))
	assert.False(t, enf.Enforce(bob, "plans", "get", "team-b/app"))
}

func TestEnforcerNamespaceChecksAndFilterAuthorized(t *testing.T) {
	policy := `
p, role:team-a, plans, get, team-a/*, allow
p, role:team-a, plans, create, team-a/*, allow
p, role:db-viewer, plans, get, */staging-db, allow
p, user:restricted, plans, get, team-a/secret, deny
p, user:blocked-ns, plans, get, team-b/*, deny

g, grp:a, role:team-a
g, grp:db, role:db-viewer
`
	enf, err := NewEnforcer(policy, "")
	require.NoError(t, err)

	teamAUser := &Principal{Subject: "user:restricted", Groups: []string{"grp:a"}}
	assert.True(t, enf.CanAccessAny(teamAUser, "plans", "get"))
	assert.True(t, enf.CanAccessNamespace(teamAUser, "plans", "get", "team-a"))
	assert.False(t, enf.CanAccessNamespace(teamAUser, "plans", "get", "team-b"))
	assert.False(t, enf.CanAccessAny(teamAUser, "plans", "delete"))

	dbUser := &Principal{Subject: "user:blocked-ns", Groups: []string{"grp:db"}}
	assert.True(t, enf.CanAccessNamespace(dbUser, "plans", "get", "team-a"))
	assert.False(t, enf.CanAccessNamespace(dbUser, "plans", "get", "team-b"))

	type planItem struct {
		ns   string
		name string
	}
	items := []planItem{
		{ns: "team-a", name: "app"},
		{ns: "team-a", name: "secret"},
		{ns: "team-b", name: "other"},
	}

	got := FilterAuthorized(enf, teamAUser, "plans", "get", items, func(it planItem) string {
		return it.ns + "/" + it.name
	})
	assert.Equal(t, []planItem{{ns: "team-a", name: "app"}}, got)

	none := FilterAuthorized(enf, teamAUser, "plans", "delete", items, func(it planItem) string {
		return it.ns + "/" + it.name
	})
	assert.NotNil(t, none)
	assert.Empty(t, none)
}

func TestEnforcerConcurrentReadAndReload(t *testing.T) {
	policyA := `
p, role:dev, plans, get, dev/*, allow
p, role:dev, plans, get, dev/secret, deny
p, role:readonly, statusboard, get, */*, allow
g, role:dev, role:readonly
g, group:devs, role:dev
`
	policyB := `
p, role:ops, plans, get, prod/*, allow
p, role:ops, plans, get, prod/locked, deny
p, role:readonly, statusboard, get, */*, allow
g, role:ops, role:readonly
g, group:devs, role:ops
`
	enf, err := NewEnforcer(policyA, "role:dev")
	require.NoError(t, err)

	p := &Principal{Subject: "alice", Groups: []string{"group:devs"}}
	items := []string{"dev/app", "dev/secret", "prod/app", "prod/locked", "staging/app"}

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				_ = enf.Enforce(p, "plans", "get", "dev/app")
				_ = enf.Enforce(p, "plans", "get", "prod/app")
				_ = enf.CanAccessAny(p, "plans", "get")
				_ = enf.CanAccessAll(p, "statusboard", "get")
				_ = enf.CanAccessNamespace(p, "plans", "get", "dev")
				got := FilterAuthorized(enf, p, "plans", "get", items, func(s string) string { return s })
				// Every single FilterAuthorized call must observe a consistent snapshot:
				// either policyA's result (["dev/app"]) or policyB's result (["prod/app"]).
				if len(got) != 1 || (got[0] != "dev/app" && got[0] != "prod/app") {
					t.Errorf("FilterAuthorized observed mixed policy snapshot: %v", got)
				}
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for j := 0; j < 40; j++ {
			if j%2 == 0 {
				_ = enf.Reload(policyB, "role:ops")
			} else {
				_ = enf.Reload(policyA, "role:dev")
			}
		}
	}()
	wg.Wait()
}

func TestFilterAuthorizedAtomicSnapshotAndShortCircuit(t *testing.T) {
	policyA := `
p, role:viewer, plans, get, team-a/*, allow
p, role:viewer, plans, get, team-a/secret, deny
g, group:eng, role:viewer
`
	policyB := `
p, role:viewer, plans, get, team-b/*, allow
g, group:eng, role:viewer
`
	enf, err := NewEnforcer(policyA, "")
	require.NoError(t, err)

	p := &Principal{Subject: "alice", Groups: []string{"group:eng"}}
	items := []string{"team-a/app1", "team-a/secret", "team-b/app2", "team-a/app3"}

	// Trigger a Reload right after the first item is evaluated. Because FilterAuthorized
	// snapshots the policy once before iterating, every item in this call must be filtered
	// against policyA rather than splitting across policyA and policyB.
	reloaded := false
	gotFirst := FilterAuthorized(enf, p, "plans", "get", items, func(item string) string {
		if !reloaded {
			reloaded = true
			require.NoError(t, enf.Reload(policyB, ""))
		}
		return item
	})
	assert.Equal(t, []string{"team-a/app1", "team-a/app3"}, gotFirst)

	// The next call snapshots policyB cleanly.
	gotSecond := FilterAuthorized(enf, p, "plans", "get", items, func(item string) string { return item })
	assert.Equal(t, []string{"team-b/app2"}, gotSecond)

	// Short-circuit: when no allow rules apply, objFn must not be called at all.
	objCalls := 0
	denied := FilterAuthorized(enf, p, "plans", "delete", items, func(item string) string {
		objCalls++
		return item
	})
	assert.NotNil(t, denied)
	assert.Empty(t, denied)
	assert.Zero(t, objCalls, "objFn must not be called when principal has no applicable allow rules")
}

func BenchmarkFilterAuthorized(b *testing.B) {
	policy := `
p, role:admin, *, *, *, allow
p, role:dev, plans, get, team-*/*, allow
p, role:dev, plans, update, team-a/*, allow
p, role:dev, exceptions, get, team-*/*, allow
p, role:dev, connectors, get, team-*/*, allow
p, role:restricted, plans, get, team-a/secret-*, deny
p, role:readonly, statusboard, get, */*, allow
g, role:dev, role:readonly
g, group:devs, role:dev
g, group:restricted, role:restricted
`
	enf, err := NewEnforcer(policy, "")
	if err != nil {
		b.Fatal(err)
	}

	p := &Principal{
		Subject: "user:alice",
		Groups:  []string{"group:devs", "group:restricted"},
	}

	items := make([]string, 200)
	for i := range items {
		switch i % 4 {
		case 0:
			items[i] = fmt.Sprintf("team-a/plan-%d", i)
		case 1:
			items[i] = fmt.Sprintf("team-a/secret-%d", i)
		case 2:
			items[i] = fmt.Sprintf("team-b/plan-%d", i)
		default:
			items[i] = fmt.Sprintf("prod/plan-%d", i)
		}
	}
	objFn := func(s string) string { return s }

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = FilterAuthorized(enf, p, "plans", "get", items, objFn)
	}
}

// TestEnforceMatchesCasbinModel guards equivalence between the pure-Go Enforce evaluator and the
// Casbin RBACModel expression (with cross-identity deny override), so edits to RBACModel cannot
// silently diverge from runtime enforcement.
func TestEnforceMatchesCasbinModel(t *testing.T) {
	policy := `
p, role:readonly, plans, get, */*, allow
p, role:dev, plans, *, dev-*/*, allow
p, role:ops, plans, suspend, prod/*, allow
p, role:restricted, plans, *, */secret-*, deny
p, role:restricted, plans, delete, */*, deny
p, github:bob, exceptions, create, team-b/*, allow
g, role:dev, role:readonly
g, group:devs, role:dev
g, group:ops, role:ops
g, github:carol, role:restricted
`
	enf, err := NewEnforcer(policy, "role:readonly")
	if err != nil {
		t.Fatalf("NewEnforcer failed: %v", err)
	}

	principals := []*Principal{
		{Subject: "github:alice", Groups: []string{"group:devs"}},
		{Subject: "github:bob", Groups: []string{"group:ops"}},
		{Subject: "github:carol", Groups: []string{"group:devs", "group:ops"}},
		{Subject: "github:stranger"},
		{Subject: "role:ops", Groups: []string{"role:dev"}}, // role: spoofing must be stripped
	}
	resources := []string{"plans", "exceptions", "connectors"}
	actions := []string{"get", "create", "update", "delete", "suspend"}
	objects := []string{"dev-1/app", "dev-1/secret-db", "prod/app", "team-b/freeze"}

	// Reference evaluation using casbin.Enforcer directly (matching RBACModel + deny override across all identities).
	casbinReference := func(p *Principal, res, act, obj string) bool {
		scope, ok := enf.scopeFor(p)
		if !ok {
			return false
		}
		for _, r := range scope.state.denyRules {
			if globMatch(res, r.res) && globMatch(act, r.act) && globMatch(obj, r.obj) &&
				anySubjectMatches(scope.roles, scope.identities, r.sub) {
				return false
			}
		}
		for _, id := range scope.identities {
			allowed, err := scope.state.enforcer.Enforce(id, res, act, obj)
			if err == nil && allowed {
				return true
			}
		}
		return false
	}

	for _, p := range principals {
		for _, res := range resources {
			for _, act := range actions {
				for _, obj := range objects {
					got := enf.Enforce(p, res, act, obj)
					want := casbinReference(p, res, act, obj)
					if got != want {
						t.Fatalf("Enforce(%q, %v, %q, %q, %q) = %v, want %v (Casbin model mismatch)",
							p.Subject, p.Groups, res, act, obj, got, want)
					}
				}
			}
		}
	}
}

func TestEnforcerEffectiveRoles(t *testing.T) {
	policy := `
p, role:admin, *, *, */*, allow
p, role:dev, plans, *, dev-*/*, allow
p, role:readonly, plans, get, */*, allow

g, role:dev, role:readonly
g, role:ops, role:dev
g, group:devs, role:dev
g, group:ops, role:ops
g, github:alice, role:admin
g, role:cycle-a, role:cycle-b
g, role:cycle-b, role:cycle-a
g, group:cyclic, role:cycle-a
`
	enf, err := NewEnforcer(policy, "role:readonly")
	require.NoError(t, err)

	assert.Empty(t, enf.EffectiveRoles(nil))
	var nilEnf *Enforcer
	assert.Empty(t, nilEnf.EffectiveRoles(&Principal{Subject: "github:alice"}))

	// Direct subject role + defaultRole, sorted and deduplicated.
	assert.Equal(t,
		[]string{"role:admin", "role:readonly"},
		enf.EffectiveRoles(&Principal{Subject: "github:alice"}),
	)

	// Transitive group role chain deduplicated with defaultRole.
	assert.Equal(t,
		[]string{"role:dev", "role:ops", "role:readonly"},
		enf.EffectiveRoles(&Principal{Subject: "github:bob", Groups: []string{"group:ops"}}),
	)

	// Fallback to defaultRole only when no g rule matches.
	assert.Equal(t,
		[]string{"role:readonly"},
		enf.EffectiveRoles(&Principal{Subject: "github:stranger", Groups: []string{"group:unknown"}}),
	)

	// Spoofed role: claims never grant roles; only policy.default applies.
	assert.Equal(t,
		[]string{"role:readonly"},
		enf.EffectiveRoles(&Principal{Subject: "role:admin", Groups: []string{"ROLE:ops"}}),
	)

	// Cyclic g rules terminate cleanly.
	assert.Equal(t,
		[]string{"role:cycle-a", "role:cycle-b", "role:readonly"},
		enf.EffectiveRoles(&Principal{Subject: "github:carol", Groups: []string{"group:cyclic"}}),
	)

	// Without defaultRole, unmatched principals and spoofed role: claims get empty slice.
	noDefault, err := NewEnforcer(policy, "")
	require.NoError(t, err)
	assert.Empty(t, noDefault.EffectiveRoles(&Principal{Subject: "github:stranger"}))
	assert.Empty(t, noDefault.EffectiveRoles(&Principal{Subject: "role:admin", Groups: []string{"role:ops"}}))
}
