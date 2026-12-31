/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package auth

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/go-logr/logr"

	"github.com/ardikabs/hibernator/internal/metrics"
)

const (
	// ResourcePlans is the Casbin resource name for HibernatePlan operations.
	ResourcePlans = "plans"
	// ResourceExceptions is the Casbin resource name for ScheduleException operations.
	ResourceExceptions = "exceptions"
	// ResourceConnectors is the Casbin resource name for CloudProvider/K8SCluster operations.
	ResourceConnectors = "connectors"
	// ResourceLogs is the Casbin resource name for runner log streaming.
	ResourceLogs = "logs"
	// ResourceTimeline is the Casbin resource name for timeline and upcoming event feeds.
	ResourceTimeline = "timeline"
	// ResourceStatusBoard is the Casbin resource name for status-board and fleet event streams.
	ResourceStatusBoard = "statusboard"
	// ResourceRestore is the Casbin resource name for a plan's saved restore data.
	ResourceRestore = "restore"
	// ResourceAudit is the Casbin resource name for the cluster-wide Audit Trail.
	ResourceAudit = "audit"

	// ActionGet represents read access.
	ActionGet = "get"
	// ActionCreate represents creation access.
	ActionCreate = "create"
	// ActionUpdate represents modification access.
	ActionUpdate = "update"
	// ActionDelete represents deletion access.
	ActionDelete = "delete"

	// Plan actions (POST /api/v1/plans/{namespace}/{name}/actions/{action}). Each is its
	// own Casbin action on ResourcePlans, separate from ActionUpdate: they write control
	// annotations only, so a policy can grant them to on-call users who may not edit spec.

	// ActionSuspend allows suspending a plan until a deadline.
	ActionSuspend = "suspend"
	// ActionResume allows ending an annotation-driven suspension early.
	ActionResume = "resume"
	// ActionOverride allows starting and cancelling a manual phase override.
	ActionOverride = "override"
	// ActionRestart allows re-running the last executor operation.
	ActionRestart = "restart"
	// ActionRetry allows retrying a plan in Error.
	ActionRetry = "retry"
	// ActionRevert allows reverting a plan in Error.
	ActionRevert = "revert"

	apiV1Prefix = "/api/v1/"
	healthzPath = "/api/v1/healthz"
)

// ErrorResponse is the JSON error payload returned by the auth middleware.
type ErrorResponse struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// MiddlewareConfig configures authentication and Casbin RBAC authorization.
type MiddlewareConfig struct {
	Authenticator Authenticator
	Enforcer      *Enforcer
	Logger        logr.Logger
	// OnAuthzDenied is invoked once on every 403 Forbidden authorization denial
	// so callers (such as hibernator-api) can persist denials to the Audit Trail.
	OnAuthzDenied func(r *http.Request, principal *Principal, resource, action, object string)
}

// Middleware wraps an http.Handler with AuthN and AuthZ enforcement for /api/v1/... endpoints.
type Middleware struct {
	authenticator Authenticator
	enforcer      *Enforcer
	logger        logr.Logger
	onAuthzDenied func(r *http.Request, principal *Principal, resource, action, object string)
}

// NewMiddleware validates cfg and returns an HTTP authentication/authorization middleware.
func NewMiddleware(cfg MiddlewareConfig) (*Middleware, error) {
	if cfg.Authenticator == nil {
		return nil, errors.New("auth middleware requires a non-nil Authenticator")
	}
	if cfg.Enforcer == nil {
		return nil, errors.New("auth middleware requires a non-nil Casbin Enforcer")
	}

	logger := cfg.Logger
	if logger.GetSink() == nil {
		logger = logr.Discard()
	}

	return &Middleware{
		authenticator: cfg.Authenticator,
		enforcer:      cfg.Enforcer,
		logger:        logger,
		onAuthzDenied: cfg.OnAuthzDenied,
	}, nil
}

// HasDenialHook reports whether OnAuthzDenied was configured on this middleware.
func (m *Middleware) HasDenialHook() bool {
	return m != nil && m.onAuthzDenied != nil
}

// NotifyAuthzDenied invokes the configured OnAuthzDenied hook, if any.
// Handler-level authorization checks call this on 403 denials so middleware
// and handler denials share a single callback without double-firing.
func (m *Middleware) NotifyAuthzDenied(r *http.Request, principal *Principal, resource, action, object string) {
	if m != nil && m.onAuthzDenied != nil {
		m.onAuthzDenied(r, principal, resource, action, object)
	}
}

// Handler wraps next with authentication: it admits the public healthz probe, validates the
// bearer token, attaches the Principal, and rejects path traversal. It does not authorize.
// Wrap each route with Authorize for that, and register both so no route is served unchecked.
// Its signature matches func(http.Handler) http.Handler for net/http.
func (m *Middleware) Handler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if (r.Method == http.MethodGet || r.Method == http.MethodHead) && r.URL.Path == healthzPath {
			next.ServeHTTP(w, r)
			return
		}

		tokenString, ok := extractBearerToken(r.Header.Get("Authorization"))
		if !ok {
			writeJSONError(w, http.StatusUnauthorized, "unauthorized", "missing or invalid authorization header")
			return
		}

		principal, err := m.authenticator.Authenticate(r.Context(), tokenString, r.Header)
		// Identity headers are inputs to authentication only. Whatever the authenticator
		// decided, nothing downstream may read them as if they were trustworthy.
		stripIdentityHeaders(r.Header)
		if err != nil {
			if errors.Is(err, ErrAuthUnavailable) {
				m.logger.Error(err, "authentication backend unavailable")
				writeJSONError(w, http.StatusServiceUnavailable, "service_unavailable", "authentication is temporarily unavailable")
				return
			}
			writeJSONError(w, http.StatusUnauthorized, "unauthorized", "invalid or expired token")
			return
		}

		ctx := ContextWithPrincipal(r.Context(), principal)
		r = r.WithContext(ctx)

		if hasPathTraversal(r.URL.Path) || hasPathTraversal(r.URL.RawPath) {
			m.NotifyAuthzDenied(r, principal, "unknown", "unknown", r.URL.Path)
			writeJSONError(w, http.StatusForbidden, "forbidden", "access denied")
			return
		}

		next.ServeHTTP(w, r)
	})
}

// Authorize wraps a route with its Casbin check. It must run after the router has matched the
// request (http.Request.Pattern) and after Handler has authenticated it, so install it as the
// router's per-route middleware. A route with no policy row is denied.
// Its signature matches v1.MiddlewareFunc.
func (m *Middleware) Authorize(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		decision := decisionFor(r)
		if decision.mode == routeModePublic {
			next.ServeHTTP(w, r)
			return
		}

		principal, ok := PrincipalFromContext(r.Context())
		if !ok {
			writeJSONError(w, http.StatusUnauthorized, "unauthorized", "missing authenticated principal")
			return
		}

		switch decision.mode {
		case routeModeAuthenticatedOnly:
			next.ServeHTTP(w, r)
		case routeModeScoped:
			allowed := m.enforcer.Enforce(principal, decision.resource, decision.action, decision.object)
			RecordAuthzDecision(m.logger, r, principal, decision.resource, decision.action, decision.object, allowed)
			if !allowed {
				m.NotifyAuthzDenied(r, principal, decision.resource, decision.action, decision.object)
				writeJSONError(w, http.StatusForbidden, "forbidden", "insufficient permissions")
				return
			}
			next.ServeHTTP(w, r)
		case routeModeCollection:
			ns := strings.TrimSpace(r.URL.Query().Get("namespace"))
			if !m.enforcer.CanAccessNamespace(principal, decision.resource, decision.action, ns) {
				recordAuthzDecision(m.logger, r, principal, decision.resource, decision.action, "namespace", ns, false)
				obj := "*/*"
				if ns != "" {
					obj = ns + "/*"
				}
				m.NotifyAuthzDenied(r, principal, decision.resource, decision.action, obj)
				writeJSONError(w, http.StatusForbidden, "forbidden", "insufficient permissions")
				return
			}
			// Mutating collection endpoints (POST /plans, /exceptions, /connectors) read the target
			// namespace/name from the JSON body inside the handler. Defer allow/deny recording to
			// the handler so passing this coarse namespace pre-check does not emit a premature
			// "authz allowed" log or metric for a request the handler later denies.
			if !isMutatingMethod(r.Method) {
				recordAuthzDecision(m.logger, r, principal, decision.resource, decision.action, "namespace", ns, true)
			}
			next.ServeHTTP(w, r)
		default:
			RecordAuthzDecision(m.logger, r, principal, decision.resource, decision.action, decision.object, false)
			m.NotifyAuthzDenied(r, principal, decision.resource, decision.action, decision.object)
			writeJSONError(w, http.StatusForbidden, "forbidden", "access denied")
		}
	})
}

// RecordAuthzDecision records a Casbin authorization decision metric and emits a structured
// audit log for denials and allowed mutating requests. Empty resource or action values are
// normalized to "unknown". Handler-level authorization checks (such as POST collection creates
// and cross-namespace reference checks) call this so metrics and audit logs match Middleware.Authorize.
func RecordAuthzDecision(logger logr.Logger, r *http.Request, principal *Principal, resource, action, object string, allowed bool) {
	recordAuthzDecision(logger, r, principal, resource, action, "object", object, allowed)
}

func recordAuthzDecision(logger logr.Logger, r *http.Request, principal *Principal, resource, action, targetKey, targetVal string, allowed bool) {
	res := resource
	if res == "" {
		res = "unknown"
	}
	act := action
	if act == "" {
		act = "unknown"
	}

	var subject, method, pattern string
	if principal != nil {
		subject = principal.Subject
	}
	if r != nil {
		method = r.Method
		pattern = r.Pattern
	}

	if !allowed {
		metrics.APIAuthzDecisionsTotal.WithLabelValues(res, act, "deny").Inc()
		logger.Info("authz denied",
			"subject", subject,
			"method", method,
			"pattern", pattern,
			"resource", res,
			"action", act,
			targetKey, targetVal,
		)
		return
	}

	metrics.APIAuthzDecisionsTotal.WithLabelValues(res, act, "allow").Inc()
	if isMutatingMethod(method) {
		logger.Info("authz allowed",
			"subject", subject,
			"method", method,
			"pattern", pattern,
			"resource", res,
			"action", act,
			targetKey, targetVal,
		)
	}
}

func isMutatingMethod(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	default:
		return false
	}
}

func stripIdentityHeaders(h http.Header) {
	h.Del(HeaderUser)
	h.Del(HeaderEmail)
	h.Del(HeaderGroups)
}

func extractBearerToken(header string) (string, bool) {
	if len(header) < len("Bearer ") {
		return "", false
	}
	if !strings.EqualFold(header[:len("Bearer ")], "Bearer ") {
		return "", false
	}
	tok := strings.TrimSpace(header[len("Bearer "):])
	if tok == "" {
		return "", false
	}
	return tok, true
}

func hasPathTraversal(p string) bool {
	if p == "" {
		return false
	}
	return slices.Contains(strings.Split(p, "/"), "..")
}

func writeJSONError(w http.ResponseWriter, statusCode int, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(statusCode)
	_ = json.NewEncoder(w).Encode(ErrorResponse{
		Code:    code,
		Message: message,
	})
}
