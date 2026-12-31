/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	ctrlmetrics "sigs.k8s.io/controller-runtime/pkg/metrics"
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
	rbacPolicy := `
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
	enforcer, err := NewEnforcer(rbacPolicy, "")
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
	// The same wiring the server uses: authentication around the router, authorization around
	// every route the router serves.
	mux := http.NewServeMux()
	for key := range policy {
		mux.Handle(key, mw.Authorize(backend))
	}
	handler := mw.Handler(mux)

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
		assert.Equal(t, http.StatusNotFound, doReq(http.MethodPost, "/api/v1/auth/revoke", "Bearer "+noRoleToken).Code)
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

		// An encoded slash cannot smuggle a second path segment into the object being authorized
		assertErrorJSON(t, doReq(http.MethodGet, "/api/v1/plans/team-a/..%2Fteam-b%2Fapp", "Bearer "+aliceToken), http.StatusForbidden, "forbidden")
		assertErrorJSON(t, doReq(http.MethodGet, "/api/v1/plans/team-a%2Fx/app", "Bearer "+aliceToken), http.StatusForbidden, "forbidden")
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

	t.Run("a route the router does not serve never reaches the backend", func(t *testing.T) {
		// Authenticated callers get the router's answer. It is a non-2xx either way.
		assert.Equal(t, http.StatusNotFound, doReq(http.MethodGet, "/api/v1/unknown", "Bearer "+aliceToken).Code)
		assert.Equal(t, http.StatusMethodNotAllowed, doReq(http.MethodPost, "/api/v1/me", "Bearer "+aliceToken).Code)
		assert.Nil(t, seenPrincipal)

		// Unauthenticated callers learn nothing about which routes exist.
		assertErrorJSON(t, doReq(http.MethodGet, "/api/v1/unknown", ""), http.StatusUnauthorized, "unauthorized")
		assertErrorJSON(t, doReq(http.MethodPost, "/api/v1/me", ""), http.StatusUnauthorized, "unauthorized")
	})

	t.Run("HEAD is not served on GET routes", func(t *testing.T) {
		assertErrorJSON(t, doReq(http.MethodHead, "/api/v1/plans", "Bearer "+aliceToken), http.StatusForbidden, "forbidden")
		assertErrorJSON(t, doReq(http.MethodHead, "/api/v1/me", "Bearer "+aliceToken), http.StatusForbidden, "forbidden")
	})

	t.Run("a route registered without a policy row is denied", func(t *testing.T) {
		stray := http.NewServeMux()
		stray.Handle("GET /api/v1/stray", mw.Authorize(backend))
		strayHandler := mw.Handler(stray)

		req := httptest.NewRequest(http.MethodGet, "/api/v1/stray", nil)
		req.Header.Set("Authorization", "Bearer "+aliceToken)
		rec := httptest.NewRecorder()
		strayHandler.ServeHTTP(rec, req)
		assertErrorJSON(t, rec, http.StatusForbidden, "forbidden")
	})
}

type auditLogEntry struct {
	msg string
	kv  map[string]any
}

type captureInfoSink struct {
	mu      sync.Mutex
	entries []auditLogEntry
}

func (s *captureInfoSink) Init(logr.RuntimeInfo) {}
func (s *captureInfoSink) Enabled(int) bool      { return true }
func (s *captureInfoSink) Info(_ int, msg string, keysAndValues ...any) {
	kv := make(map[string]any, len(keysAndValues)/2)
	for i := 0; i+1 < len(keysAndValues); i += 2 {
		kv[fmt.Sprint(keysAndValues[i])] = keysAndValues[i+1]
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.entries = append(s.entries, auditLogEntry{msg: msg, kv: kv})
}
func (s *captureInfoSink) Error(error, string, ...any)        {}
func (s *captureInfoSink) WithValues(...any) logr.LogSink     { return s }
func (s *captureInfoSink) WithName(string) logr.LogSink       { return s }
func (s *captureInfoSink) reset()                             { s.mu.Lock(); s.entries = nil; s.mu.Unlock() }
func (s *captureInfoSink) snapshot() []auditLogEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]auditLogEntry(nil), s.entries...)
}

func TestMiddlewareAuditLoggingAndMetrics(t *testing.T) {
	rbacPolicy := `
p, role:editor, plans, get, team-a/*, allow
p, role:editor, plans, create, team-a/*, allow
p, role:editor, plans, update, team-a/*, allow
p, role:editor, plans, suspend, team-a/*, allow
p, user:alice, plans, update, team-a/protected, deny
g, grp:team-a, role:editor
`
	enforcer, err := NewEnforcer(rbacPolicy, "")
	require.NoError(t, err)

	sink := &captureInfoSink{}
	const secretToken = "super-secret-alice-token"
	const nobodyToken = "super-secret-nobody-token"
	mw, err := NewMiddleware(MiddlewareConfig{
		Authenticator: tokenAuthenticator{
			secretToken: {Subject: "user:alice", Groups: []string{"grp:team-a"}},
			nobodyToken: {Subject: "user:nobody"},
		},
		Enforcer: enforcer,
		Logger:   logr.New(sink),
	})
	require.NoError(t, err)

	okBackend := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mux := http.NewServeMux()
	for key := range policy {
		mux.Handle(key, mw.Authorize(okBackend))
	}
	mux.Handle("GET /api/v1/stray", mw.Authorize(okBackend))
	handler := mw.Handler(mux)

	doReqWithToken := func(method, target, tok string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, target, nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}
	doReq := func(method, target string) *httptest.ResponseRecorder {
		return doReqWithToken(method, target, secretToken)
	}

	counterVal := func(res, act, dec string) float64 {
		t.Helper()
		families, err := ctrlmetrics.Registry.Gather()
		require.NoError(t, err)
		want := map[string]string{"resource": res, "action": act, "decision": dec}
		for _, fam := range families {
			if fam.GetName() != "hibernator_api_authz_decisions_total" {
				continue
			}
			for _, m := range fam.GetMetric() {
				matched := 0
				for _, lp := range m.GetLabel() {
					if v, ok := want[lp.GetName()]; ok && v == lp.GetValue() {
						matched++
					}
				}
				if matched == len(want) && m.GetCounter() != nil {
					return m.GetCounter().GetValue()
				}
			}
		}
		return 0
	}

	t.Run("allowed reads increment allow counter without audit log", func(t *testing.T) {
		sink.reset()
		before := counterVal(ResourcePlans, ActionGet, "allow")

		assert.Equal(t, http.StatusOK, doReq(http.MethodGet, "/api/v1/plans/team-a/app").Code)
		assert.Equal(t, http.StatusOK, doReq(http.MethodGet, "/api/v1/plans?namespace=team-a").Code)

		assert.Equal(t, before+2, counterVal(ResourcePlans, ActionGet, "allow"))
		assert.Empty(t, sink.snapshot(), "read requests should not emit authz allowed audit logs")
	})

	t.Run("allowed scoped mutations emit audit log and increment allow counter", func(t *testing.T) {
		sink.reset()
		beforeUpdate := counterVal(ResourcePlans, ActionUpdate, "allow")

		assert.Equal(t, http.StatusOK, doReq(http.MethodPut, "/api/v1/plans/team-a/app").Code)

		assert.Equal(t, beforeUpdate+1, counterVal(ResourcePlans, ActionUpdate, "allow"))

		entries := sink.snapshot()
		require.Len(t, entries, 1)

		assert.Equal(t, "authz allowed", entries[0].msg)
		assert.Equal(t, "user:alice", entries[0].kv["subject"])
		assert.Equal(t, http.MethodPut, entries[0].kv["method"])
		assert.Equal(t, "PUT /api/v1/plans/{namespace}/{name}", entries[0].kv["pattern"])
		assert.Equal(t, ResourcePlans, entries[0].kv["resource"])
		assert.Equal(t, ActionUpdate, entries[0].kv["action"])
		assert.Equal(t, "team-a/app", entries[0].kv["object"])
	})

	t.Run("mutating collection routes defer allow recording to handler but audit denials", func(t *testing.T) {
		sink.reset()
		beforeCreateAllow := counterVal(ResourcePlans, ActionCreate, "allow")
		beforeCreateDeny := counterVal(ResourcePlans, ActionCreate, "deny")

		// Passing the coarse collection gate on POST must NOT prematurely log or count allow.
		assert.Equal(t, http.StatusOK, doReq(http.MethodPost, "/api/v1/plans").Code)
		assert.Equal(t, http.StatusOK, doReq(http.MethodPost, "/api/v1/plans?namespace=team-a").Code)
		assert.Equal(t, beforeCreateAllow, counterVal(ResourcePlans, ActionCreate, "allow"))
		assert.Empty(t, sink.snapshot(), "mutating collection allow must be deferred to the handler")

		// Denials at the coarse collection gate MUST still log and count deny.
		assert.Equal(t, http.StatusForbidden, doReq(http.MethodPost, "/api/v1/plans?namespace=team-b").Code)
		assert.Equal(t, http.StatusForbidden, doReqWithToken(http.MethodPost, "/api/v1/plans", nobodyToken).Code)
		assert.Equal(t, beforeCreateAllow, counterVal(ResourcePlans, ActionCreate, "allow"))
		assert.Equal(t, beforeCreateDeny+2, counterVal(ResourcePlans, ActionCreate, "deny"))

		entries := sink.snapshot()
		require.Len(t, entries, 2)

		assert.Equal(t, "authz denied", entries[0].msg)
		assert.Equal(t, "user:alice", entries[0].kv["subject"])
		assert.Equal(t, http.MethodPost, entries[0].kv["method"])
		assert.Equal(t, "POST /api/v1/plans", entries[0].kv["pattern"])
		assert.Equal(t, ResourcePlans, entries[0].kv["resource"])
		assert.Equal(t, ActionCreate, entries[0].kv["action"])
		assert.Equal(t, "team-b", entries[0].kv["namespace"])

		assert.Equal(t, "authz denied", entries[1].msg)
		assert.Equal(t, "user:nobody", entries[1].kv["subject"])
		assert.Equal(t, http.MethodPost, entries[1].kv["method"])
		assert.Equal(t, "POST /api/v1/plans", entries[1].kv["pattern"])
		assert.Equal(t, ResourcePlans, entries[1].kv["resource"])
		assert.Equal(t, ActionCreate, entries[1].kv["action"])
		assert.Equal(t, "", entries[1].kv["namespace"])
	})

	t.Run("denied scoped, collection, and unmatched routes emit audit logs and increment deny counter", func(t *testing.T) {
		sink.reset()
		beforeUpdateDeny := counterVal(ResourcePlans, ActionUpdate, "deny")
		beforeGetDeny := counterVal(ResourcePlans, ActionGet, "deny")
		beforeUnknownDeny := counterVal("unknown", "unknown", "deny")

		assert.Equal(t, http.StatusForbidden, doReq(http.MethodPut, "/api/v1/plans/team-a/protected").Code)
		assert.Equal(t, http.StatusForbidden, doReq(http.MethodGet, "/api/v1/plans?namespace=team-b").Code)
		assert.Equal(t, http.StatusForbidden, doReq(http.MethodGet, "/api/v1/stray").Code)

		assert.Equal(t, beforeUpdateDeny+1, counterVal(ResourcePlans, ActionUpdate, "deny"))
		assert.Equal(t, beforeGetDeny+1, counterVal(ResourcePlans, ActionGet, "deny"))
		assert.Equal(t, beforeUnknownDeny+1, counterVal("unknown", "unknown", "deny"))

		entries := sink.snapshot()
		require.Len(t, entries, 3)

		assert.Equal(t, "authz denied", entries[0].msg)
		assert.Equal(t, "user:alice", entries[0].kv["subject"])
		assert.Equal(t, http.MethodPut, entries[0].kv["method"])
		assert.Equal(t, "PUT /api/v1/plans/{namespace}/{name}", entries[0].kv["pattern"])
		assert.Equal(t, ResourcePlans, entries[0].kv["resource"])
		assert.Equal(t, ActionUpdate, entries[0].kv["action"])
		assert.Equal(t, "team-a/protected", entries[0].kv["object"])

		assert.Equal(t, "authz denied", entries[1].msg)
		assert.Equal(t, "user:alice", entries[1].kv["subject"])
		assert.Equal(t, http.MethodGet, entries[1].kv["method"])
		assert.Equal(t, "GET /api/v1/plans", entries[1].kv["pattern"])
		assert.Equal(t, ResourcePlans, entries[1].kv["resource"])
		assert.Equal(t, ActionGet, entries[1].kv["action"])
		assert.Equal(t, "team-b", entries[1].kv["namespace"])

		assert.Equal(t, "authz denied", entries[2].msg)
		assert.Equal(t, "user:alice", entries[2].kv["subject"])
		assert.Equal(t, http.MethodGet, entries[2].kv["method"])
		assert.Equal(t, "GET /api/v1/stray", entries[2].kv["pattern"])
		assert.Equal(t, "unknown", entries[2].kv["resource"])
		assert.Equal(t, "unknown", entries[2].kv["action"])

		// Never leak tokens into audit logs.
		for _, entry := range entries {
			for k, v := range entry.kv {
				assert.NotContains(t, fmt.Sprint(v), secretToken, "audit log key %q must not contain bearer token", k)
			}
		}
	})
}

func TestMiddlewareAuditRouteRBACAndDenialHook(t *testing.T) {
	rbacPolicy := `
p, role:readonly, statusboard, get, */*, allow
p, role:readonly, plans, get, */*, allow
p, role:auditor, audit, get, */*, allow
p, role:admin, *, *, */*, allow

g, user:reader, role:readonly
g, user:auditor, role:auditor
g, user:admin, role:admin
`
	enforcer, err := NewEnforcer(rbacPolicy, "")
	require.NoError(t, err)

	type denialCall struct {
		subject  string
		method   string
		path     string
		resource string
		action   string
		object   string
	}
	var denials []denialCall

	mw, err := NewMiddleware(MiddlewareConfig{
		Authenticator: tokenAuthenticator{
			"reader-tok":  {Subject: "user:reader"},
			"auditor-tok": {Subject: "user:auditor"},
			"admin-tok":   {Subject: "user:admin"},
		},
		Enforcer: enforcer,
		OnAuthzDenied: func(r *http.Request, p *Principal, resource, action, object string) {
			denials = append(denials, denialCall{
				subject:  p.Subject,
				method:   r.Method,
				path:     r.URL.Path,
				resource: resource,
				action:   action,
				object:   object,
			})
		},
	})
	require.NoError(t, err)
	assert.True(t, mw.HasDenialHook())

	okBackend := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mux := http.NewServeMux()
	for key := range policy {
		mux.Handle(key, mw.Authorize(okBackend))
	}
	handler := mw.Handler(mux)

	do := func(path, tok string) int {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec.Code
	}

	// role:readonly is denied 403 on both /audit and /audit/export, firing OnAuthzDenied once each.
	assert.Equal(t, http.StatusForbidden, do("/api/v1/audit", "reader-tok"))
	assert.Equal(t, http.StatusForbidden, do("/api/v1/audit/export", "reader-tok"))
	require.Len(t, denials, 2)
	assert.Equal(t, denialCall{
		subject: "user:reader", method: http.MethodGet, path: "/api/v1/audit",
		resource: ResourceAudit, action: ActionGet, object: "*/*",
	}, denials[0])
	assert.Equal(t, denialCall{
		subject: "user:reader", method: http.MethodGet, path: "/api/v1/audit/export",
		resource: ResourceAudit, action: ActionGet, object: "*/*",
	}, denials[1])

	// role:auditor and role:admin are allowed 200 without triggering OnAuthzDenied.
	assert.Equal(t, http.StatusOK, do("/api/v1/audit", "auditor-tok"))
	assert.Equal(t, http.StatusOK, do("/api/v1/audit/export", "auditor-tok"))
	assert.Equal(t, http.StatusOK, do("/api/v1/audit", "admin-tok"))
	assert.Equal(t, http.StatusOK, do("/api/v1/audit/export", "admin-tok"))
	assert.Len(t, denials, 2)
}
