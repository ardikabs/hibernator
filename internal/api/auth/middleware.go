/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package auth

import (
	"encoding/json"
	"errors"
	"net/http"
	"path"
	"slices"
	"strings"

	"github.com/go-logr/logr"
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
}

// Middleware wraps an http.Handler with AuthN and AuthZ enforcement for /api/v1/... endpoints.
type Middleware struct {
	authenticator Authenticator
	enforcer      *Enforcer
	logger        logr.Logger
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
	}, nil
}

// Handler wraps next with AuthN and Casbin AuthZ checks.
// Its signature matches func(http.Handler) http.Handler for net/http and oapi-codegen std-http-server.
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
			writeJSONError(w, http.StatusForbidden, "forbidden", "access denied")
			return
		}

		decision := classifyRoute(r.Method, path.Clean(r.URL.Path))
		switch decision.mode {
		case routeModeAuthenticatedOnly:
			next.ServeHTTP(w, r)
			return
		case routeModeScoped:
			if !m.enforcer.Enforce(principal, decision.resource, decision.action, decision.object) {
				writeJSONError(w, http.StatusForbidden, "forbidden", "insufficient permissions")
				return
			}
			next.ServeHTTP(w, r)
			return
		case routeModeCollection:
			ns := strings.TrimSpace(r.URL.Query().Get("namespace"))
			if !m.enforcer.CanAccessNamespace(principal, decision.resource, decision.action, ns) {
				writeJSONError(w, http.StatusForbidden, "forbidden", "insufficient permissions")
				return
			}
			next.ServeHTTP(w, r)
			return
		default:
			writeJSONError(w, http.StatusForbidden, "forbidden", "access denied")
			return
		}
	})
}

func stripIdentityHeaders(h http.Header) {
	h.Del(HeaderUser)
	h.Del(HeaderEmail)
	h.Del(HeaderGroups)
}

type routeAuthMode int

const (
	routeModeDeny routeAuthMode = iota
	routeModeAuthenticatedOnly
	routeModeScoped
	routeModeCollection
)

type routeDecision struct {
	mode     routeAuthMode
	resource string
	action   string
	object   string
}

func classifyRoute(method, cleanPath string) routeDecision {
	rel, ok := strings.CutPrefix(cleanPath, apiV1Prefix)
	if !ok || rel == "" {
		return routeDecision{mode: routeModeDeny}
	}

	parts := strings.Split(rel, "/")
	if slices.Contains(parts, "") {
		return routeDecision{mode: routeModeDeny}
	}

	switch len(parts) {
	case 1:
		return classifySingleSegmentRoute(method, parts[0])
	case 2:
		return classifyTwoSegmentRoute(method, parts[0], parts[1])
	case 3:
		return classifyThreeSegmentRoute(method, parts[0], parts[1], parts[2])
	case 4:
		if parts[0] == "plans" {
			return classifyPlanSubresourceRoute(method, parts[1], parts[2], parts[3])
		}
		// /api/v1/connectors/{kind}/{namespace}/{name}
		return classifyConnectorRoute(method, parts[0], parts[1], parts[2], parts[3])
	case 5:
		if parts[0] == "plans" {
			// /api/v1/plans/{namespace}/{name}/restore/{changes|export}
			if parts[3] == "restore" {
				return classifyPlanRestoreRoute(method, parts[1], parts[2], parts[4])
			}
			// /api/v1/plans/{namespace}/{name}/actions/{action}
			return classifyPlanActionRoute(method, parts[1], parts[2], parts[3], parts[4])
		}
		// /api/v1/stream/logs/{namespace}/{plan}/{executionId}
		if method == http.MethodGet && parts[0] == "stream" && parts[1] == "logs" {
			return routeDecision{
				mode:     routeModeScoped,
				resource: ResourceLogs,
				action:   ActionGet,
				object:   parts[2] + "/" + parts[3],
			}
		}
	}

	return routeDecision{mode: routeModeDeny}
}

func classifySingleSegmentRoute(method, seg string) routeDecision {
	switch seg {
	case "me":
		if method == http.MethodGet {
			return routeDecision{mode: routeModeAuthenticatedOnly}
		}
	case "executors":
		// The executor catalog is static product data, not cluster state.
		if method == http.MethodGet {
			return routeDecision{mode: routeModeAuthenticatedOnly}
		}
	case "status-board":
		if method == http.MethodGet {
			return routeDecision{mode: routeModeCollection, resource: ResourceStatusBoard, action: ActionGet}
		}
	case "timeline":
		if method == http.MethodGet {
			return routeDecision{mode: routeModeCollection, resource: ResourceTimeline, action: ActionGet}
		}
	case "connectors":
		switch method {
		case http.MethodGet:
			return routeDecision{mode: routeModeCollection, resource: ResourceConnectors, action: ActionGet}
		case http.MethodPost:
			return routeDecision{mode: routeModeCollection, resource: ResourceConnectors, action: ActionCreate}
		}
	case "plans":
		switch method {
		case http.MethodGet:
			return routeDecision{mode: routeModeCollection, resource: ResourcePlans, action: ActionGet}
		case http.MethodPost:
			return routeDecision{mode: routeModeCollection, resource: ResourcePlans, action: ActionCreate}
		}
	case "exceptions":
		switch method {
		case http.MethodGet:
			return routeDecision{mode: routeModeCollection, resource: ResourceExceptions, action: ActionGet}
		case http.MethodPost:
			return routeDecision{mode: routeModeCollection, resource: ResourceExceptions, action: ActionCreate}
		}
	}
	return routeDecision{mode: routeModeDeny}
}

func classifyTwoSegmentRoute(method, first, second string) routeDecision {
	switch {
	case first == "events" && second == "upcoming" && method == http.MethodGet:
		return routeDecision{mode: routeModeCollection, resource: ResourceTimeline, action: ActionGet}
	case first == "stream" && second == "events" && method == http.MethodGet:
		return routeDecision{mode: routeModeCollection, resource: ResourceStatusBoard, action: ActionGet}
	}
	return routeDecision{mode: routeModeDeny}
}

func classifyThreeSegmentRoute(method, resSegment, ns, name string) routeDecision {
	// /api/v1/executors/{type}/validate checks parameters against the built-in validators and
	// never reads the cluster.
	if resSegment == "executors" {
		if method == http.MethodPost && name == "validate" {
			return routeDecision{mode: routeModeAuthenticatedOnly}
		}
		return routeDecision{mode: routeModeDeny}
	}

	var resource string
	switch resSegment {
	case "plans":
		resource = ResourcePlans
	case "exceptions":
		resource = ResourceExceptions
	default:
		return routeDecision{mode: routeModeDeny}
	}

	var action string
	switch method {
	case http.MethodGet:
		action = ActionGet
	case http.MethodPut:
		action = ActionUpdate
	case http.MethodDelete:
		action = ActionDelete
	default:
		return routeDecision{mode: routeModeDeny}
	}

	return routeDecision{
		mode:     routeModeScoped,
		resource: resource,
		action:   action,
		object:   ns + "/" + name,
	}
}

// classifyPlanSubresourceRoute scopes /api/v1/plans/{namespace}/{name}/{subresource}.
// Restore data is read-only and authorized as its own resource, like runner logs.
func classifyPlanSubresourceRoute(method, ns, name, sub string) routeDecision {
	if sub == "restore" && method == http.MethodGet {
		return routeDecision{
			mode:     routeModeScoped,
			resource: ResourceRestore,
			action:   ActionGet,
			object:   ns + "/" + name,
		}
	}
	return routeDecision{mode: routeModeDeny}
}

// classifyConnectorRoute scopes a single connector the same way the list does: Casbin objects
// are namespace/name, whatever the kind, so one policy line covers both kinds.
func classifyConnectorRoute(method, resSegment, kind, ns, name string) routeDecision {
	if resSegment != "connectors" || (kind != "CloudProvider" && kind != "K8SCluster") {
		return routeDecision{mode: routeModeDeny}
	}
	var action string
	switch method {
	case http.MethodGet:
		action = ActionGet
	case http.MethodPut:
		action = ActionUpdate
	case http.MethodDelete:
		action = ActionDelete
	default:
		return routeDecision{mode: routeModeDeny}
	}
	return routeDecision{
		mode:     routeModeScoped,
		resource: ResourceConnectors,
		action:   action,
		object:   ns + "/" + name,
	}
}

// PlanActions lists the Casbin actions of the plan-action endpoint, in menu order.
func PlanActions() []string {
	return []string{ActionSuspend, ActionResume, ActionOverride, ActionRestart, ActionRetry, ActionRevert}
}

// planActionCasbinAction maps the {action} path segment to its Casbin action. Ending an
// override is part of the override permission.
func planActionCasbinAction(seg string) (string, bool) {
	switch seg {
	case ActionSuspend, ActionResume, ActionOverride, ActionRestart, ActionRetry, ActionRevert:
		return seg, true
	case "cancel-override":
		return ActionOverride, true
	}
	return "", false
}

// classifyPlanRestoreRoute authorizes the restore data explorer's sub-routes: export is a read
// of the restore resource, changes is an edit of it.
func classifyPlanRestoreRoute(method, ns, name, seg string) routeDecision {
	var action string
	switch {
	case seg == "export" && method == http.MethodGet:
		action = ActionGet
	case seg == "changes" && method == http.MethodPost:
		action = ActionUpdate
	default:
		return routeDecision{mode: routeModeDeny}
	}
	return routeDecision{
		mode:     routeModeScoped,
		resource: ResourceRestore,
		action:   action,
		object:   ns + "/" + name,
	}
}

// classifyPlanActionRoute scopes POST /api/v1/plans/{namespace}/{name}/actions/{action}.
func classifyPlanActionRoute(method, ns, name, sub, actionSeg string) routeDecision {
	if method != http.MethodPost || sub != "actions" {
		return routeDecision{mode: routeModeDeny}
	}
	act, ok := planActionCasbinAction(actionSeg)
	if !ok {
		return routeDecision{mode: routeModeDeny}
	}
	return routeDecision{
		mode:     routeModeScoped,
		resource: ResourcePlans,
		action:   act,
		object:   ns + "/" + name,
	}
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
