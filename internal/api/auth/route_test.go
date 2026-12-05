/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package auth

import (
	"os"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/yaml"
)

func TestClassifyConnectorRoutes(t *testing.T) {
	cases := []struct {
		method, path string
		want         routeDecision
	}{
		{"GET", "/api/v1/connectors", routeDecision{mode: routeModeCollection, resource: ResourceConnectors, action: ActionGet}},
		{"POST", "/api/v1/connectors", routeDecision{mode: routeModeCollection, resource: ResourceConnectors, action: ActionCreate}},
		{"GET", "/api/v1/connectors/CloudProvider/team-a/aws", routeDecision{mode: routeModeScoped, resource: ResourceConnectors, action: ActionGet, object: "team-a/aws"}},
		{"PUT", "/api/v1/connectors/K8SCluster/team-a/eks", routeDecision{mode: routeModeScoped, resource: ResourceConnectors, action: ActionUpdate, object: "team-a/eks"}},
		{"DELETE", "/api/v1/connectors/K8SCluster/team-a/eks", routeDecision{mode: routeModeScoped, resource: ResourceConnectors, action: ActionDelete, object: "team-a/eks"}},
		{"GET", "/api/v1/connectors/Database/team-a/x", routeDecision{mode: routeModeDeny}},
		{"POST", "/api/v1/connectors/CloudProvider/team-a/aws", routeDecision{mode: routeModeDeny}},
		{"GET", "/api/v1/plans/CloudProvider/team-a/aws", routeDecision{mode: routeModeDeny}},
		{"DELETE", "/api/v1/connectors", routeDecision{mode: routeModeDeny}},
	}
	for _, tc := range cases {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			assert.Equal(t, tc.want, classifyRoute(tc.method, tc.path))
		})
	}
}

// The executor catalog and parameter validation expose no cluster data, so any signed-in user
// may use them, like /me.
func TestClassifyExecutorRoutes(t *testing.T) {
	cases := []struct {
		method, path string
		want         routeDecision
	}{
		{"GET", "/api/v1/executors", routeDecision{mode: routeModeAuthenticatedOnly}},
		{"POST", "/api/v1/executors/rds/validate", routeDecision{mode: routeModeAuthenticatedOnly}},
		{"POST", "/api/v1/executors", routeDecision{mode: routeModeDeny}},
		{"GET", "/api/v1/executors/rds/validate", routeDecision{mode: routeModeDeny}},
		{"POST", "/api/v1/executors/rds/other", routeDecision{mode: routeModeDeny}},
		{"DELETE", "/api/v1/executors/rds", routeDecision{mode: routeModeDeny}},
	}
	for _, tc := range cases {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			assert.Equal(t, tc.want, classifyRoute(tc.method, tc.path))
		})
	}
}

// Restore data is a plan sub-resource with its own Casbin resource, like runner logs, so a
// policy can show plans without exposing the resource state saved at hibernation.
func TestClassifyPlanRestoreRoutes(t *testing.T) {
	cases := []struct {
		method, path string
		want         routeDecision
	}{
		{"GET", "/api/v1/plans/team-a/app/restore", routeDecision{mode: routeModeScoped, resource: ResourceRestore, action: ActionGet, object: "team-a/app"}},
		{"PUT", "/api/v1/plans/team-a/app/restore", routeDecision{mode: routeModeDeny}},
		{"DELETE", "/api/v1/plans/team-a/app/restore", routeDecision{mode: routeModeDeny}},
		{"GET", "/api/v1/plans/team-a/app/other", routeDecision{mode: routeModeDeny}},
		{"GET", "/api/v1/exceptions/team-a/app/restore", routeDecision{mode: routeModeDeny}},
		{"POST", "/api/v1/plans/team-a/app/restore/changes", routeDecision{mode: routeModeScoped, resource: ResourceRestore, action: ActionUpdate, object: "team-a/app"}},
		{"GET", "/api/v1/plans/team-a/app/restore/changes", routeDecision{mode: routeModeDeny}},
		{"PUT", "/api/v1/plans/team-a/app/restore/changes", routeDecision{mode: routeModeDeny}},
		{"GET", "/api/v1/plans/team-a/app/restore/export", routeDecision{mode: routeModeScoped, resource: ResourceRestore, action: ActionGet, object: "team-a/app"}},
		{"POST", "/api/v1/plans/team-a/app/restore/export", routeDecision{mode: routeModeDeny}},
		{"GET", "/api/v1/plans/team-a/app/restore/other", routeDecision{mode: routeModeDeny}},
	}
	for _, tc := range cases {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			assert.Equal(t, tc.want, classifyRoute(tc.method, tc.path))
		})
	}
}

// Each plan action is its own Casbin action on the plans resource, so a policy can grant
// "suspend and resume" without "update" (spec edits), or the other way round.
func TestClassifyPlanActionRoutes(t *testing.T) {
	scoped := func(act string) routeDecision {
		return routeDecision{mode: routeModeScoped, resource: ResourcePlans, action: act, object: "team-a/app"}
	}
	cases := []struct {
		method, path string
		want         routeDecision
	}{
		{"POST", "/api/v1/plans/team-a/app/actions/suspend", scoped(ActionSuspend)},
		{"POST", "/api/v1/plans/team-a/app/actions/resume", scoped(ActionResume)},
		{"POST", "/api/v1/plans/team-a/app/actions/override", scoped(ActionOverride)},
		{"POST", "/api/v1/plans/team-a/app/actions/cancel-override", scoped(ActionOverride)},
		{"POST", "/api/v1/plans/team-a/app/actions/restart", scoped(ActionRestart)},
		{"POST", "/api/v1/plans/team-a/app/actions/retry", scoped(ActionRetry)},
		{"POST", "/api/v1/plans/team-a/app/actions/revert", scoped(ActionRevert)},
		{"POST", "/api/v1/plans/team-a/app/actions/delete", routeDecision{mode: routeModeDeny}},
		{"POST", "/api/v1/plans/team-a/app/actions/update", routeDecision{mode: routeModeDeny}},
		{"GET", "/api/v1/plans/team-a/app/actions/suspend", routeDecision{mode: routeModeDeny}},
		{"PUT", "/api/v1/plans/team-a/app/actions/suspend", routeDecision{mode: routeModeDeny}},
		{"POST", "/api/v1/exceptions/team-a/app/actions/suspend", routeDecision{mode: routeModeDeny}},
		{"POST", "/api/v1/plans/team-a/app/other/suspend", routeDecision{mode: routeModeDeny}},
	}
	for _, tc := range cases {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			assert.Equal(t, tc.want, classifyRoute(tc.method, tc.path))
		})
	}
}

func TestPlanActionsListsEveryCasbinAction(t *testing.T) {
	assert.Equal(t, []string{ActionSuspend, ActionResume, ActionOverride, ActionRestart, ActionRetry, ActionRevert}, PlanActions())
}

func TestParsePattern(t *testing.T) {
	assert.Equal(t, "/plans/{namespace}/{name}", parsePattern("/plans/{namespace}/{name}").String())

	for _, raw := range []string{"", "plans", "/plans//x", "/plans/{}", "/plans/{ns", "/plans/{a}/{a}"} {
		assert.Panics(t, func() { parsePattern(raw) }, raw)
	}
}

func TestPatternMatch(t *testing.T) {
	p := parsePattern("/plans/{namespace}/{name}")

	got, ok := p.match([]string{"plans", "team-a", "app"})
	assert.True(t, ok)
	assert.Equal(t, params{"namespace": "team-a", "name": "app"}, got)

	for _, parts := range [][]string{
		{"plans", "team-a"},
		{"plans", "team-a", "app", "x"},
		{"Plans", "team-a", "app"},
		{"plans", "", "app"},
	} {
		_, ok := p.match(parts)
		assert.False(t, ok, parts)
	}
}

func TestDeciders(t *testing.T) {
	deny := routeDecision{mode: routeModeDeny}
	nsName := params{"namespace": "team-a", "name": "app"}

	t.Run("authenticatedOnly", func(t *testing.T) {
		assert.Equal(t, routeDecision{mode: routeModeAuthenticatedOnly}, authenticatedOnly().Decide(nil))
	})

	t.Run("collection", func(t *testing.T) {
		assert.Equal(t,
			routeDecision{mode: routeModeCollection, resource: ResourcePlans, action: ActionGet},
			collection(ResourcePlans, ActionGet).Decide(nil))
	})

	t.Run("scoped defaults to namespace/name", func(t *testing.T) {
		assert.Equal(t,
			routeDecision{mode: routeModeScoped, resource: ResourcePlans, action: ActionGet, object: "team-a/app"},
			scoped(ResourcePlans, ActionGet).Decide(nsName))
	})

	t.Run("scoped with named params", func(t *testing.T) {
		assert.Equal(t,
			routeDecision{mode: routeModeScoped, resource: ResourceLogs, action: ActionGet, object: "team-a/app"},
			scoped(ResourceLogs, ActionGet, "namespace", "plan").Decide(params{"namespace": "team-a", "plan": "app"}))
	})

	t.Run("scoped denies on a missing param", func(t *testing.T) {
		assert.Equal(t, deny, scoped(ResourceLogs, ActionGet, "namespace", "plan").Decide(nsName))
	})

	t.Run("withGuard", func(t *testing.T) {
		inner := scoped(ResourceConnectors, ActionGet)
		d := withGuard("kind", func(v string) bool { return v == "CloudProvider" }, inner)

		assert.Equal(t, deny, d.Decide(params{"kind": "Database", "namespace": "team-a", "name": "x"}))

		acceptAll := withGuard("kind", func(string) bool { return true }, inner)
		assert.Equal(t, deny, acceptAll.Decide(nsName), "missing param must deny even when the predicate accepts empty")
		assert.Equal(t,
			routeDecision{mode: routeModeScoped, resource: ResourceConnectors, action: ActionGet, object: "team-a/x"},
			d.Decide(params{"kind": "CloudProvider", "namespace": "team-a", "name": "x"}))
	})

	t.Run("withActionMap", func(t *testing.T) {
		mapAction := func(v string) (string, bool) {
			if v == "cancel-override" {
				return ActionOverride, true
			}
			return "", false
		}
		d := withActionMap("action", mapAction, scoped(ResourcePlans, ActionGet))

		mapped := params{"namespace": "team-a", "name": "app", "action": "cancel-override"}
		assert.Equal(t,
			routeDecision{mode: routeModeScoped, resource: ResourcePlans, action: ActionOverride, object: "team-a/app"},
			d.Decide(mapped))

		assert.Equal(t, deny, d.Decide(params{"namespace": "team-a", "name": "app", "action": "delete"}))

		acceptEmpty := withActionMap("action", func(string) (string, bool) { return ActionGet, true }, scoped(ResourcePlans, ActionGet))
		assert.Equal(t, deny, acceptEmpty.Decide(nsName), "missing param must deny even when the mapper accepts empty")

		denyingInner := withActionMap("action", mapAction, scoped(ResourcePlans, ActionGet, "missing"))
		assert.Equal(t, deny, denyingInner.Decide(mapped))
	})
}

func TestRouteTableStructure(t *testing.T) {
	seen := map[string]bool{}
	for _, r := range routeTable {
		key := r.method + " " + r.pattern.String()
		assert.False(t, seen[key], "duplicate rule %s", key)
		seen[key] = true

		parts := make([]string, len(r.pattern.segments))
		for i, seg := range r.pattern.segments {
			if seg.param != "" {
				parts[i] = "sample"
			} else {
				parts[i] = seg.literal
			}
		}
		var first *rule
		for i := range routeTable {
			c := &routeTable[i]
			if c.method != r.method {
				continue
			}
			if _, ok := c.pattern.match(parts); ok {
				first = c
				break
			}
		}
		if assert.NotNil(t, first, "no rule matches its own sample %s /%s", r.method, strings.Join(parts, "/")) {
			assert.Equal(t, r.pattern.String(), first.pattern.String(),
				"%s is shadowed by %s", key, first.pattern.String())
		}
	}
	assert.Len(t, routeTable, 27)
}

func TestClassifyRouteEdgeCases(t *testing.T) {
	deny := routeDecision{mode: routeModeDeny}
	for _, tc := range []struct{ method, path string }{
		{"GET", "/api/v1/plans//x"},
		{"GET", "/api/v1/plans/"},
		{"GET", "/api/v1/"},
		{"GET", "/api/v1"},
		{"GET", "/api/v2/plans"},
		{"GET", "/plans"},
		{"GET", "/api/v1/Plans"},
		{"get", "/api/v1/plans"},
		{"HEAD", "/api/v1/plans"},
		{"PATCH", "/api/v1/plans/team-a/app"},
		{"OPTIONS", "/api/v1/connectors"},
		{"GET", "/api/v1/plans/a/b/c/d/e/f"},
	} {
		assert.Equal(t, deny, classifyRoute(tc.method, tc.path), "%s %s", tc.method, tc.path)
	}

	assert.Equal(t,
		routeDecision{mode: routeModeScoped, resource: ResourcePlans, action: ActionGet, object: "team-a/*"},
		classifyRoute("GET", "/api/v1/plans/team-a/*"))
}

// routeTable and the OpenAPI spec must list the same operations, so a route added to one and
// forgotten in the other fails here. The healthz probe is the one exception: Middleware.Handler
// answers it before authentication, so it has no row.
func TestRouteTableMatchesOpenAPISpec(t *testing.T) {
	raw, err := os.ReadFile("../../../api/openapi/v1/openapi.yaml")
	require.NoError(t, err)

	var doc struct {
		Paths map[string]map[string]any `json:"paths"`
	}
	require.NoError(t, yaml.Unmarshal(raw, &doc))
	require.NotEmpty(t, doc.Paths)

	// Table patterns keep the leading slash that apiV1Prefix consumes.
	prefix := strings.TrimSuffix(apiV1Prefix, "/")
	httpMethods := map[string]bool{
		"get": true, "put": true, "post": true, "delete": true,
		"patch": true, "head": true, "options": true,
	}
	spec := map[string]bool{}
	for path, item := range doc.Paths {
		for key := range item {
			if httpMethods[key] {
				spec[strings.ToUpper(key)+" "+strings.TrimPrefix(path, prefix)] = true
			}
		}
	}

	healthz := "GET " + strings.TrimPrefix(healthzPath, prefix)
	require.True(t, spec[healthz], "spec must declare %s", healthz)
	delete(spec, healthz)

	table := map[string]bool{}
	for _, r := range routeTable {
		table[r.method+" "+r.pattern.String()] = true
	}

	var missingFromTable, missingFromSpec []string
	for op := range spec {
		if !table[op] {
			missingFromTable = append(missingFromTable, op)
		}
	}
	for op := range table {
		if !spec[op] {
			missingFromSpec = append(missingFromSpec, op)
		}
	}
	sort.Strings(missingFromTable)
	sort.Strings(missingFromSpec)

	assert.Empty(t, missingFromTable, "operations in the OpenAPI spec but missing from routeTable")
	assert.Empty(t, missingFromSpec, "routeTable rows missing from the OpenAPI spec")
}
