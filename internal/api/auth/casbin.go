/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package auth

import (
	"bufio"
	"encoding/csv"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"sync"

	"github.com/casbin/casbin/v2"
	"github.com/casbin/casbin/v2/model"
	"github.com/casbin/casbin/v2/rbac"
	corev1 "k8s.io/api/core/v1"
)

const (
	// ConfigMapPolicyCSVKey is the ConfigMap data key holding Casbin CSV policies.
	ConfigMapPolicyCSVKey = "policy.csv"

	// ConfigMapPolicyDefaultKey is the ConfigMap data key holding the default fallback role.
	ConfigMapPolicyDefaultKey = "policy.default"

	// RBACModel defines the embedded Casbin RBAC model.
	// Uses wildcardMatch (instead of Casbin's built-in globMatch, which AddFunction cannot override
	// due to LoadOrStore) so both "*" and "<ns>/<name>" glob patterns behave predictably.
	// Note: buildPolicyState uses casbin.Enforcer to validate rules and build the transitive
	// RoleManager graph, while Enforce, FilterAuthorized, and CanAccess* evaluate allowRules and
	// denyRules directly in Go against that RoleManager for single-snapshot atomicity and speed.
	// TestEnforceMatchesCasbinModel guards equivalence with this model expression.
	RBACModel = `[request_definition]
r = sub, res, act, obj

[policy_definition]
p = sub, res, act, obj, eft

[role_definition]
g = _, _

[policy_effect]
e = some(where (p.eft == allow)) && !some(where (p.eft == deny))

[matchers]
m = g(r.sub, p.sub) && wildcardMatch(r.res, p.res) && wildcardMatch(r.act, p.act) && wildcardMatch(r.obj, p.obj)
`
)

type policyRule struct {
	sub string
	res string
	act string
	obj string
	eft string
}

type policyState struct {
	enforcer    *casbin.Enforcer
	defaultRole string
	allowRules  []policyRule
	denyRules   []policyRule
}

// Enforcer evaluates Casbin RBAC policies with atomic ConfigMap hot-reloading.
type Enforcer struct {
	mu              sync.RWMutex
	state           *policyState
	lastConfigMapRV string
}

// NewEnforcer constructs an Enforcer from a policy.csv payload and optional default role.
func NewEnforcer(policyCSV, defaultRole string) (*Enforcer, error) {
	st, err := buildPolicyState(policyCSV, defaultRole)
	if err != nil {
		return nil, err
	}
	return &Enforcer{state: st}, nil
}

// Reload parses policyCSV and defaultRole and atomically swaps the active policy only if valid.
func (e *Enforcer) Reload(policyCSV, defaultRole string) error {
	st, err := buildPolicyState(policyCSV, defaultRole)
	if err != nil {
		return err
	}
	e.mu.Lock()
	e.state = st
	e.lastConfigMapRV = ""
	e.mu.Unlock()
	return nil
}

// HasSeenConfigMapVersion reports whether LoadFromConfigMap has already attempted rv (whether it
// succeeded or failed). Empty resource versions are never considered seen so synthetic test objects
// always reload. This prevents the informer initial list from double-reloading (and double-counting
// metrics/events for) the exact ConfigMap version just loaded at startup.
func (e *Enforcer) HasSeenConfigMapVersion(rv string) bool {
	if e == nil || rv == "" {
		return false
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.lastConfigMapRV == rv
}

// LoadFromConfigMap reloads RBAC policies from policy.csv and policy.default keys in cm.
// If cm is nil or parsing fails, the previous active policy remains unchanged.
func (e *Enforcer) LoadFromConfigMap(cm *corev1.ConfigMap) error {
	if cm == nil {
		return errors.New("rbac configmap is nil")
	}
	var policyCSV, defaultRole string
	if cm.Data != nil {
		policyCSV = cm.Data[ConfigMapPolicyCSVKey]
		defaultRole = cm.Data[ConfigMapPolicyDefaultKey]
	}
	st, err := buildPolicyState(policyCSV, defaultRole)
	e.mu.Lock()
	if cm.ResourceVersion != "" {
		e.lastConfigMapRV = cm.ResourceVersion
	}
	if err == nil {
		e.state = st
	}
	e.mu.Unlock()
	return err
}

// DefaultRole returns the currently configured fallback role (trimmed).
func (e *Enforcer) DefaultRole() string {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if e.state == nil {
		return ""
	}
	return e.state.defaultRole
}

// EffectiveRoles returns the deduplicated, sorted Casbin roles effective for p
// (direct and transitive g-rule roles reachable from p's subject and groups,
// plus policy.default and any roles it inherits). Spoofed role: claims in p are
// ignored via collectIdentities.
func (e *Enforcer) EffectiveRoles(p *Principal) []string {
	scope, ok := e.scopeFor(p)
	if !ok {
		return []string{}
	}

	roleSet := make(map[string]struct{})
	if scope.state.defaultRole != "" {
		roleSet[scope.state.defaultRole] = struct{}{}
	}

	if scope.roles != nil {
		visited := make(map[string]struct{}, len(scope.identities))
		queue := make([]string, 0, len(scope.identities))
		for _, id := range scope.identities {
			visited[id] = struct{}{}
			queue = append(queue, id)
		}
		for len(queue) > 0 {
			cur := queue[0]
			queue = queue[1:]
			direct, err := scope.roles.GetRoles(cur)
			if err != nil {
				continue
			}
			for _, role := range direct {
				role = strings.TrimSpace(role)
				if role == "" {
					continue
				}
				roleSet[role] = struct{}{}
				if _, seen := visited[role]; !seen {
					visited[role] = struct{}{}
					queue = append(queue, role)
				}
			}
		}
	}

	out := make([]string, 0, len(roleSet))
	for role := range roleSet {
		out = append(out, role)
	}
	slices.Sort(out)
	return out
}

// accessScope is a principal's identities and the policy they resolve against,
// snapshotted once so a concurrent reload cannot split a decision across two policies.
type accessScope struct {
	state      *policyState
	identities []string
	roles      rbac.RoleManager
}

// scopeFor resolves p against the current policy. It reports false when there is
// no principal, no loaded policy, or nothing to authorize as.
func (e *Enforcer) scopeFor(p *Principal) (accessScope, bool) {
	if e == nil || p == nil {
		return accessScope{}, false
	}

	e.mu.RLock()
	st := e.state
	e.mu.RUnlock()
	if st == nil || st.enforcer == nil {
		return accessScope{}, false
	}

	identities := collectIdentities(p, st.defaultRole)
	if len(identities) == 0 {
		return accessScope{}, false
	}

	return accessScope{state: st, identities: identities, roles: st.enforcer.GetRoleManager()}, true
}

// Enforce returns true if p (across Subject, all Groups, and defaultRole) is allowed
// (resource, action, object) and no identity of p matches an explicit deny rule.
func (e *Enforcer) Enforce(p *Principal, resource, action, object string) bool {
	scope, ok := e.scopeFor(p)
	if !ok {
		return false
	}
	st, identities, rm := scope.state, scope.identities, scope.roles

	// Deny-override across ALL identities (Subject, Groups, defaultRole).
	for _, rule := range st.denyRules {
		if !globMatch(resource, rule.res) || !globMatch(action, rule.act) || !globMatch(object, rule.obj) {
			continue
		}
		if anySubjectMatches(rm, identities, rule.sub) {
			return false
		}
	}

	for _, rule := range st.allowRules {
		if !globMatch(resource, rule.res) || !globMatch(action, rule.act) || !globMatch(object, rule.obj) {
			continue
		}
		if anySubjectMatches(rm, identities, rule.sub) {
			return true
		}
	}

	return false
}

// CanAccessAny reports whether p has an unshadowed allow permission for (resource, action)
// in at least one object scope. Useful for collection endpoints prior to FilterAuthorized.
func (e *Enforcer) CanAccessAny(p *Principal, resource, action string) bool {
	scope, ok := e.scopeFor(p)
	if !ok {
		return false
	}
	st, identities, rm := scope.state, scope.identities, scope.roles

	for _, rule := range st.allowRules {
		if !globMatch(resource, rule.res) || !globMatch(action, rule.act) {
			continue
		}
		if !anySubjectMatches(rm, identities, rule.sub) {
			continue
		}
		if !isPatternShadowedByDeny(st.denyRules, rm, identities, resource, action, rule.obj) {
			return true
		}
	}

	return false
}

// CanAccessAll reports whether p may perform (resource, action) on every object: an allow rule
// with a universal object pattern applies to p, and no deny rule for (resource, action) applies
// to p at all. Any applicable deny, however narrow, makes the grant non-global, so callers never
// advertise unrestricted access that Enforce would refuse for some object.
func (e *Enforcer) CanAccessAll(p *Principal, resource, action string) bool {
	scope, ok := e.scopeFor(p)
	if !ok {
		return false
	}
	st, identities, rm := scope.state, scope.identities, scope.roles

	for _, rule := range st.denyRules {
		if globMatch(resource, rule.res) && globMatch(action, rule.act) && anySubjectMatches(rm, identities, rule.sub) {
			return false
		}
	}

	for _, rule := range st.allowRules {
		if !isUniversalObjectPattern(rule.obj) {
			continue
		}
		if globMatch(resource, rule.res) && globMatch(action, rule.act) && anySubjectMatches(rm, identities, rule.sub) {
			return true
		}
	}

	return false
}

// CanAccessNamespace reports whether p has an unshadowed allow permission for (resource, action)
// that can match objects within namespace.
func (e *Enforcer) CanAccessNamespace(p *Principal, resource, action, namespace string) bool {
	if namespace == "" {
		return e.CanAccessAny(p, resource, action)
	}
	scope, ok := e.scopeFor(p)
	if !ok {
		return false
	}
	st, identities, rm := scope.state, scope.identities, scope.roles

	for _, rule := range st.allowRules {
		if !globMatch(resource, rule.res) || !globMatch(action, rule.act) {
			continue
		}
		if !anySubjectMatches(rm, identities, rule.sub) {
			continue
		}

		candidateObj, ok := candidateObjectForNamespace(rule.obj, namespace)
		if !ok {
			continue
		}
		if !isPatternShadowedByDeny(st.denyRules, rm, identities, resource, action, candidateObj) {
			return true
		}
	}

	return false
}

// FilterAuthorized returns the subset of items authorized for p on (resource, action),
// computing each item's Casbin object via objFn. It snapshots the active policy once and
// pre-filters applicable allow/deny object patterns so the entire slice is evaluated
// consistently against a single policy generation.
func FilterAuthorized[T any](e *Enforcer, p *Principal, resource, action string, items []T, objFn func(T) string) []T {
	if e == nil || p == nil || objFn == nil || len(items) == 0 {
		return []T{}
	}

	scope, ok := e.scopeFor(p)
	if !ok {
		return []T{}
	}
	st, identities, rm := scope.state, scope.identities, scope.roles

	var allowObjs []string
	for _, rule := range st.allowRules {
		if globMatch(resource, rule.res) && globMatch(action, rule.act) && anySubjectMatches(rm, identities, rule.sub) {
			allowObjs = append(allowObjs, rule.obj)
		}
	}
	if len(allowObjs) == 0 {
		return []T{}
	}

	var denyObjs []string
	for _, rule := range st.denyRules {
		if globMatch(resource, rule.res) && globMatch(action, rule.act) && anySubjectMatches(rm, identities, rule.sub) {
			denyObjs = append(denyObjs, rule.obj)
		}
	}

	out := make([]T, 0, len(items))
	for _, item := range items {
		obj := objFn(item)
		if matchesAnyGlob(obj, denyObjs) {
			continue
		}
		if matchesAnyGlob(obj, allowObjs) {
			out = append(out, item)
		}
	}
	return out
}

func matchesAnyGlob(val string, patterns []string) bool {
	for _, pat := range patterns {
		if globMatch(val, pat) {
			return true
		}
	}
	return false
}

func buildPolicyState(policyCSV, defaultRole string) (*policyState, error) {
	pRules, gRules, err := parsePolicyCSV(policyCSV)
	if err != nil {
		return nil, err
	}

	m, err := model.NewModelFromString(RBACModel)
	if err != nil {
		return nil, fmt.Errorf("load casbin rbac model: %w", err)
	}

	ce, err := casbin.NewEnforcer(m)
	if err != nil {
		return nil, fmt.Errorf("init casbin enforcer: %w", err)
	}
	ce.EnableLog(false)

	ce.AddFunction("wildcardMatch", globMatchCasbinFunc)

	var allowRules, denyRules []policyRule
	for _, r := range pRules {
		if _, err := ce.AddPolicy(r.sub, r.res, r.act, r.obj, r.eft); err != nil {
			return nil, fmt.Errorf("add policy %v: %w", r, err)
		}
		if r.eft == "deny" {
			denyRules = append(denyRules, r)
		} else {
			allowRules = append(allowRules, r)
		}
	}

	for _, g := range gRules {
		if _, err := ce.AddGroupingPolicy(g[0], g[1]); err != nil {
			return nil, fmt.Errorf("add grouping policy %v: %w", g, err)
		}
	}

	if err := ce.BuildRoleLinks(); err != nil {
		return nil, fmt.Errorf("build casbin role links: %w", err)
	}

	return &policyState{
		enforcer:    ce,
		defaultRole: strings.TrimSpace(defaultRole),
		allowRules:  allowRules,
		denyRules:   denyRules,
	}, nil
}

func parsePolicyCSV(policyCSV string) ([]policyRule, [][2]string, error) {
	var pRules []policyRule
	var gRules [][2]string

	scanner := bufio.NewScanner(strings.NewReader(policyCSV))
	lineNum := 0
	for scanner.Scan() {
		lineNum++
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		r := csv.NewReader(strings.NewReader(line))
		r.Comma = ','
		r.Comment = '#'
		r.TrimLeadingSpace = true

		tokens, err := r.Read()
		if err != nil {
			return nil, nil, fmt.Errorf("policy.csv line %d: %w", lineNum, err)
		}
		for i := range tokens {
			tokens[i] = strings.TrimSpace(tokens[i])
		}
		if len(tokens) == 0 {
			continue
		}

		switch tokens[0] {
		case "p":
			if len(tokens) != 6 {
				return nil, nil, fmt.Errorf("policy.csv line %d: expected 6 fields for p rule (p, sub, res, act, obj, eft), got %d", lineNum, len(tokens))
			}
			for idx, fieldName := range []string{"sub", "res", "act", "obj", "eft"} {
				if tokens[idx+1] == "" {
					return nil, nil, fmt.Errorf("policy.csv line %d: empty %s field", lineNum, fieldName)
				}
			}
			eft := tokens[5]
			if eft != "allow" && eft != "deny" {
				return nil, nil, fmt.Errorf("policy.csv line %d: invalid effect %q (must be allow or deny)", lineNum, eft)
			}
			for _, pat := range tokens[2:5] {
				if err := validateGlobPattern(pat); err != nil {
					return nil, nil, fmt.Errorf("policy.csv line %d: invalid pattern %q: %w", lineNum, pat, err)
				}
			}
			pRules = append(pRules, policyRule{
				sub: tokens[1],
				res: tokens[2],
				act: tokens[3],
				obj: tokens[4],
				eft: eft,
			})
		case "g":
			if len(tokens) != 3 {
				return nil, nil, fmt.Errorf("policy.csv line %d: expected 3 fields for g rule (g, sub, role), got %d", lineNum, len(tokens))
			}
			if tokens[1] == "" || tokens[2] == "" {
				return nil, nil, fmt.Errorf("policy.csv line %d: empty g rule subject or role", lineNum)
			}
			gRules = append(gRules, [2]string{tokens[1], tokens[2]})
		default:
			return nil, nil, fmt.Errorf("policy.csv line %d: unsupported rule type %q", lineNum, tokens[0])
		}
	}

	if err := scanner.Err(); err != nil {
		return nil, nil, fmt.Errorf("read policy.csv: %w", err)
	}

	return pRules, gRules, nil
}

func validateGlobPattern(pattern string) error {
	if pattern == "*" || pattern == "**" {
		return nil
	}
	_, err := path.Match(pattern, "")
	return err
}

func globMatchCasbinFunc(args ...any) (any, error) {
	if len(args) != 2 {
		return false, fmt.Errorf("globMatch expected 2 arguments, got %d", len(args))
	}
	val, ok1 := args[0].(string)
	pattern, ok2 := args[1].(string)
	if !ok1 || !ok2 {
		return false, errors.New("globMatch arguments must be strings")
	}
	return globMatch(val, pattern), nil
}

func globMatch(val, pattern string) bool {
	if pattern == "*" || pattern == "**" {
		return true
	}
	matched, err := path.Match(pattern, val)
	return err == nil && matched
}

// roleSubjectPrefix marks Casbin role subjects. Roles are granted only through policy g rules
// and policy.default, never asserted by a token claim.
const roleSubjectPrefix = "role:"

func collectIdentities(p *Principal, defaultRole string) []string {
	ids := make([]string, 0, 2+len(p.Groups))
	add := func(id string) {
		id = strings.TrimSpace(id)
		if id == "" || slices.Contains(ids, id) {
			return
		}
		ids = append(ids, id)
	}
	// A sub or group claim such as "role:admin" would otherwise match role:admin policy rules
	// directly, letting the token issuer (or an upstream IdP group name) bypass g mappings.
	// Casbin subjects are case-sensitive, so the check ignores case to also cover a policy
	// that spells a role "Role:..." or "ROLE:...".
	addClaim := func(id string) {
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(id)), roleSubjectPrefix) {
			return
		}
		add(id)
	}

	addClaim(p.Subject)
	for _, g := range p.Groups {
		addClaim(g)
	}
	add(defaultRole)
	return ids
}

func anySubjectMatches(rm rbac.RoleManager, identities []string, target string) bool {
	for _, id := range identities {
		if id == target {
			return true
		}
		if rm != nil {
			if ok, err := rm.HasLink(id, target); err == nil && ok {
				return true
			}
		}
	}
	return false
}

func isPatternShadowedByDeny(denyRules []policyRule, rm rbac.RoleManager, identities []string, resource, action, objPattern string) bool {
	// Objects are always <namespace>/<name>, so every universal pattern covers exactly what
	// "*/*" covers; normalizing lets a "*/*" deny shadow a "*" or "**" allow.
	if isUniversalObjectPattern(objPattern) {
		objPattern = "*/*"
	}
	for _, d := range denyRules {
		if !globMatch(resource, d.res) || !globMatch(action, d.act) {
			continue
		}
		if !anySubjectMatches(rm, identities, d.sub) {
			continue
		}
		if globMatch(objPattern, d.obj) {
			return true
		}
	}
	return false
}

// isUniversalObjectPattern reports whether pattern matches every <namespace>/<name> object.
// Only the spellings "*", "**" and "*/*" count. Equivalent forms such as "*/**" are not
// recognised, which is the safe direction: CanAccessAll then reports false for them, so a
// caller under-advertises global access rather than claiming access Enforce would refuse.
func isUniversalObjectPattern(pattern string) bool {
	return pattern == "*" || pattern == "**" || pattern == "*/*"
}

func candidateObjectForNamespace(objPattern, namespace string) (string, bool) {
	if objPattern == "*" || objPattern == "**" {
		return namespace + "/*", true
	}
	if nsPat, namePat, ok := strings.Cut(objPattern, "/"); ok {
		if !globMatch(namespace, nsPat) {
			return "", false
		}
		return namespace + "/" + namePat, true
	}
	if !globMatch(namespace, objPattern) {
		return "", false
	}
	return namespace + "/*", true
}
