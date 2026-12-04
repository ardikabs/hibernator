/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package auth

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// tokenAuthenticator authenticates fixed bearer tokens, standing in for TokenReview.
type tokenAuthenticator map[string]*Principal

func (a tokenAuthenticator) Authenticate(_ context.Context, bearer string, _ http.Header) (*Principal, error) {
	if p, ok := a[bearer]; ok {
		return p, nil
	}
	return nil, errors.New("unknown token")
}

func TestNewMiddlewareValidation(t *testing.T) {
	enforcer, err := NewEnforcer("", "")
	require.NoError(t, err)

	_, err = NewMiddleware(MiddlewareConfig{Enforcer: enforcer})
	require.Error(t, err, "an authenticator is required")

	_, err = NewMiddleware(MiddlewareConfig{Authenticator: tokenAuthenticator{}})
	require.Error(t, err, "an enforcer is required")

	_, err = NewMiddleware(MiddlewareConfig{Authenticator: tokenAuthenticator{}, Enforcer: enforcer})
	require.NoError(t, err)
}

func TestMiddlewareAuthNAndAuthZ(t *testing.T) {
	policy := `
p, role:team-a-editor, plans, get, team-a/*, allow
p, role:team-a-editor, plans, create, team-a/*, allow
p, role:team-a-editor, plans, update, team-a/*, allow
p, role:team-a-editor, plans, delete, team-a/*, allow
p, role:team-a-editor, exceptions, *, team-a/*, allow
p, role:team-a-editor, logs, get, team-a/*, allow
p, role:team-a-editor, statusboard, get, team-a/*, allow
p, role:team-a-editor, timeline, get, team-a/*, allow
p, role:team-a-editor, connectors, get, team-a/*, allow

p, user:alice, plans, update, team-a/protected, deny
p, user:alice, plans, delete, team-a/protected, deny

g, grp:team-a, role:team-a-editor
`
	enforcer, err := NewEnforcer(policy, "")
	require.NoError(t, err)

	mw, err := NewMiddleware(MiddlewareConfig{
		Authenticator: tokenAuthenticator{
			"alice-token":  {Subject: "user:alice", Email: "user:alice@example.com", Groups: []string{"grp:team-a"}},
			"nobody-token": {Subject: "user:nobody"},
		},
		Enforcer: enforcer,
	})
	require.NoError(t, err)

	var seenPrincipal *Principal
	backend := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, _ := PrincipalFromContext(r.Context())
		seenPrincipal = p
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	handler := mw.Handler(backend)

	aliceToken := "alice-token"
	noRoleToken := "nobody-token"

	doReq := func(method, target, authHeader string) *httptest.ResponseRecorder {
		seenPrincipal = nil
		req := httptest.NewRequest(method, target, nil)
		if authHeader != "" {
			req.Header.Set("Authorization", authHeader)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	assertErrorJSON := func(t *testing.T, rec *httptest.ResponseRecorder, wantStatus int, wantCode string) {
		t.Helper()
		assert.Equal(t, wantStatus, rec.Code)
		assert.Contains(t, rec.Header().Get("Content-Type"), "application/json")
		var body ErrorResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		assert.Equal(t, wantCode, body.Code)
		assert.NotEmpty(t, body.Message)
	}

	t.Run("public healthz bypasses authn and authz", func(t *testing.T) {
		rec := doReq(http.MethodGet, "/api/v1/healthz", "")
		assert.Equal(t, http.StatusOK, rec.Code)
		assert.Nil(t, seenPrincipal)

		recHead := doReq(http.MethodHead, "/api/v1/healthz", "")
		assert.Equal(t, http.StatusOK, recHead.Code)

		// Traversal from healthz must not bypass authn
		recTrav := doReq(http.MethodGet, "/api/v1/healthz/../plans/team-a/app", "")
		assertErrorJSON(t, recTrav, http.StatusUnauthorized, "unauthorized")
	})

	t.Run("401 on missing, malformed, or unrecognized token", func(t *testing.T) {
		assertErrorJSON(t, doReq(http.MethodGet, "/api/v1/plans", ""), http.StatusUnauthorized, "unauthorized")
		assertErrorJSON(t, doReq(http.MethodGet, "/api/v1/plans", "Basic dXNlcjpwYXNz"), http.StatusUnauthorized, "unauthorized")
		assertErrorJSON(t, doReq(http.MethodGet, "/api/v1/plans", "Bearer "), http.StatusUnauthorized, "unauthorized")
		assertErrorJSON(t, doReq(http.MethodGet, "/api/v1/plans", "Bearer not-a-known-token"), http.StatusUnauthorized, "unauthorized")
	})

	t.Run("authenticated-only routes skip Casbin object check", func(t *testing.T) {
		rec := doReq(http.MethodGet, "/api/v1/me", "Bearer "+noRoleToken)
		assert.Equal(t, http.StatusOK, rec.Code)
		require.NotNil(t, seenPrincipal)
		assert.Equal(t, "user:nobody", seenPrincipal.Subject)
	})

	t.Run("the revoke endpoint no longer exists", func(t *testing.T) {
		assertErrorJSON(t, doReq(http.MethodPost, "/api/v1/auth/revoke", "Bearer "+noRoleToken), http.StatusForbidden, "forbidden")
	})

	t.Run("scoped plans, exceptions, and logs endpoints", func(t *testing.T) {
		// Allowed team-a resources
		assert.Equal(t, http.StatusOK, doReq(http.MethodGet, "/api/v1/plans/team-a/app", "Bearer "+aliceToken).Code)
		assert.Equal(t, http.StatusOK, doReq(http.MethodPut, "/api/v1/plans/team-a/app", "Bearer "+aliceToken).Code)
		assert.Equal(t, http.StatusOK, doReq(http.MethodDelete, "/api/v1/plans/team-a/app", "Bearer "+aliceToken).Code)
		assert.Equal(t, http.StatusOK, doReq(http.MethodGet, "/api/v1/exceptions/team-a/freeze", "Bearer "+aliceToken).Code)
		assert.Equal(t, http.StatusOK, doReq(http.MethodPut, "/api/v1/exceptions/team-a/freeze", "Bearer "+aliceToken).Code)
		assert.Equal(t, http.StatusOK, doReq(http.MethodDelete, "/api/v1/exceptions/team-a/freeze", "Bearer "+aliceToken).Code)
		assert.Equal(t, http.StatusOK, doReq(http.MethodGet, "/api/v1/stream/logs/team-a/app/exec-123", "Bearer "+aliceToken).Code)

		// Denied namespace -> 403
		assertErrorJSON(t, doReq(http.MethodGet, "/api/v1/plans/team-b/app", "Bearer "+aliceToken), http.StatusForbidden, "forbidden")
		assertErrorJSON(t, doReq(http.MethodPut, "/api/v1/exceptions/team-b/freeze", "Bearer "+aliceToken), http.StatusForbidden, "forbidden")
		assertErrorJSON(t, doReq(http.MethodGet, "/api/v1/stream/logs/team-b/app/exec-123", "Bearer "+aliceToken), http.StatusForbidden, "forbidden")

		// Explicit deny on team-a/protected -> 403 for update/delete, 200 for get
		assert.Equal(t, http.StatusOK, doReq(http.MethodGet, "/api/v1/plans/team-a/protected", "Bearer "+aliceToken).Code)
		assertErrorJSON(t, doReq(http.MethodPut, "/api/v1/plans/team-a/protected", "Bearer "+aliceToken), http.StatusForbidden, "forbidden")
		assertErrorJSON(t, doReq(http.MethodDelete, "/api/v1/plans/team-a/protected", "Bearer "+aliceToken), http.StatusForbidden, "forbidden")

		// Path traversal blocked even with valid token
		assertErrorJSON(t, doReq(http.MethodGet, "/api/v1/plans/team-b/../team-a/app", "Bearer "+aliceToken), http.StatusForbidden, "forbidden")
	})

	t.Run("collection routes with namespace-scoped roles", func(t *testing.T) {
		for _, path := range []string{
			"/api/v1/status-board",
			"/api/v1/timeline",
			"/api/v1/events/upcoming",
			"/api/v1/connectors",
			"/api/v1/plans",
			"/api/v1/exceptions",
			"/api/v1/stream/events",
		} {
			assert.Equal(t, http.StatusOK, doReq(http.MethodGet, path, "Bearer "+aliceToken).Code, "GET %s", path)
			assert.Equal(t, http.StatusOK, doReq(http.MethodGet, path+"?namespace=team-a", "Bearer "+aliceToken).Code, "GET %s?namespace=team-a", path)
			assertErrorJSON(t, doReq(http.MethodGet, path+"?namespace=team-b", "Bearer "+aliceToken), http.StatusForbidden, "forbidden")
			assertErrorJSON(t, doReq(http.MethodGet, path, "Bearer "+noRoleToken), http.StatusForbidden, "forbidden")
		}

		// POST collection routes
		assert.Equal(t, http.StatusOK, doReq(http.MethodPost, "/api/v1/plans", "Bearer "+aliceToken).Code)
		assert.Equal(t, http.StatusOK, doReq(http.MethodPost, "/api/v1/exceptions", "Bearer "+aliceToken).Code)
		assertErrorJSON(t, doReq(http.MethodPost, "/api/v1/plans?namespace=team-b", "Bearer "+aliceToken), http.StatusForbidden, "forbidden")
		assertErrorJSON(t, doReq(http.MethodPost, "/api/v1/plans", "Bearer "+noRoleToken), http.StatusForbidden, "forbidden")
	})

	t.Run("unrecognized routes fail closed with 403", func(t *testing.T) {
		assertErrorJSON(t, doReq(http.MethodGet, "/api/v1/unknown", "Bearer "+aliceToken), http.StatusForbidden, "forbidden")
		assertErrorJSON(t, doReq(http.MethodPost, "/api/v1/me", "Bearer "+aliceToken), http.StatusForbidden, "forbidden")
	})
}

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
