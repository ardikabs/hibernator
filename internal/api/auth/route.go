/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package auth

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
)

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

// params holds the values a pattern captured from the {param} segments of a path.
type params map[string]string

// segment is one path element of a pattern: a literal, or a {param} capture when param is set.
type segment struct {
	literal string
	param   string
}

// pattern is a parsed route path, relative to apiV1Prefix, such as /plans/{namespace}/{name}.
type pattern struct {
	raw      string
	segments []segment
}

// parsePattern parses raw, the path after /api/v1. It panics on a malformed pattern because
// patterns are written in code: a missing leading slash, an empty segment, an empty {} name,
// unbalanced braces or a repeated param name.
func parsePattern(raw string) pattern {
	rest, ok := strings.CutPrefix(raw, "/")
	if !ok {
		panic(fmt.Sprintf("route pattern %q must start with /", raw))
	}

	seen := map[string]bool{}
	var segments []segment
	for _, s := range strings.Split(rest, "/") {
		switch {
		case s == "":
			panic(fmt.Sprintf("route pattern %q has an empty segment", raw))
		case strings.HasPrefix(s, "{") && strings.HasSuffix(s, "}"):
			name := s[1 : len(s)-1]
			if name == "" || strings.ContainsAny(name, "{}") {
				panic(fmt.Sprintf("route pattern %q has a malformed param %q", raw, s))
			}
			if seen[name] {
				panic(fmt.Sprintf("route pattern %q repeats param %q", raw, name))
			}
			seen[name] = true
			segments = append(segments, segment{param: name})
		case strings.ContainsAny(s, "{}"):
			panic(fmt.Sprintf("route pattern %q has unbalanced braces in %q", raw, s))
		default:
			segments = append(segments, segment{literal: s})
		}
	}
	return pattern{raw: raw, segments: segments}
}

// String returns the pattern as it was written.
func (p pattern) String() string { return p.raw }

// match reports whether parts fit the pattern: same length, equal literals (case-sensitive),
// and every {param} captures its part.
func (p pattern) match(parts []string) (params, bool) {
	if len(parts) != len(p.segments) {
		return nil, false
	}
	var captured params
	for i, seg := range p.segments {
		if seg.param == "" {
			if seg.literal != parts[i] {
				return nil, false
			}
			continue
		}
		if parts[i] == "" {
			return nil, false
		}
		if captured == nil {
			captured = params{}
		}
		captured[seg.param] = parts[i]
	}
	return captured, true
}

// decider is the Strategy that turns the params captured by a matched pattern into a
// routeDecision.
type decider interface {
	Decide(p params) routeDecision
}

type deciderFunc func(p params) routeDecision

func (f deciderFunc) Decide(p params) routeDecision { return f(p) }

func denyDecision() routeDecision { return routeDecision{mode: routeModeDeny} }

// authenticatedOnly requires a valid session and no permission check.
func authenticatedOnly() decider {
	return deciderFunc(func(params) routeDecision {
		return routeDecision{mode: routeModeAuthenticatedOnly}
	})
}

// collection decides a route over a whole resource, filtered by the caller's scopes afterwards.
func collection(resource, action string) decider {
	return deciderFunc(func(params) routeDecision {
		return routeDecision{mode: routeModeCollection, resource: resource, action: action}
	})
}

// scoped decides a route over one object. The object is the objectParams values joined with /,
// namespace/name when none are given. A param missing from the match denies.
func scoped(resource, action string, objectParams ...string) decider {
	if len(objectParams) == 0 {
		objectParams = []string{"namespace", "name"}
	}
	return deciderFunc(func(p params) routeDecision {
		values := make([]string, 0, len(objectParams))
		for _, name := range objectParams {
			v, ok := p[name]
			if !ok {
				return denyDecision()
			}
			values = append(values, v)
		}
		return routeDecision{
			mode:     routeModeScoped,
			resource: resource,
			action:   action,
			object:   strings.Join(values, "/"),
		}
	})
}

// withGuard is a Decorator that denies unless allowed accepts the value of param, and otherwise
// defers to inner.
func withGuard(param string, allowed func(value string) bool, inner decider) decider {
	return deciderFunc(func(p params) routeDecision {
		v, ok := p[param]
		if !ok || !allowed(v) {
			return denyDecision()
		}
		return inner.Decide(p)
	})
}

// withActionMap is a Decorator that derives the action from the value of param. It denies when
// mapAction reports false or inner denies, and otherwise returns inner's decision with the mapped
// action. inner's own action is ignored.
func withActionMap(param string, mapAction func(value string) (string, bool), inner decider) decider {
	return deciderFunc(func(p params) routeDecision {
		v, ok := p[param]
		if !ok {
			return denyDecision()
		}
		action, ok := mapAction(v)
		if !ok {
			return denyDecision()
		}
		d := inner.Decide(p)
		if d.mode == routeModeDeny {
			return d
		}
		d.action = action
		return d
	})
}

// rule binds a method and a pattern to the decider that authorizes it.
type rule struct {
	method  string
	pattern pattern
	decider decider
}

// route builds a rule. rawPattern is parsed once, at package init, and panics when malformed.
func route(method, rawPattern string, d decider) rule {
	return rule{method: method, pattern: parsePattern(rawPattern), decider: d}
}

func isConnectorKind(kind string) bool { return kind == "CloudProvider" || kind == "K8SCluster" }

// routeTable is the authorization policy: which method and path may reach which resource and
// action. It is ordered and the first matching rule wins; no pattern may shadow a later one.
// Anything not listed is denied. Each (method, pattern) is its own row.
var routeTable = []rule{
	route(http.MethodGet, "/me", authenticatedOnly()),
	// The executor catalog is static product data, not cluster state.
	route(http.MethodGet, "/executors", authenticatedOnly()),
	// Checks parameters against the built-in validators and never reads the cluster.
	route(http.MethodPost, "/executors/{type}/validate", authenticatedOnly()),

	route(http.MethodGet, "/status-board", collection(ResourceStatusBoard, ActionGet)),
	route(http.MethodGet, "/stream/events", collection(ResourceStatusBoard, ActionGet)),
	route(http.MethodGet, "/timeline", collection(ResourceTimeline, ActionGet)),
	route(http.MethodGet, "/events/upcoming", collection(ResourceTimeline, ActionGet)),

	route(http.MethodGet, "/connectors", collection(ResourceConnectors, ActionGet)),
	route(http.MethodPost, "/connectors", collection(ResourceConnectors, ActionCreate)),
	route(http.MethodGet, "/plans", collection(ResourcePlans, ActionGet)),
	route(http.MethodPost, "/plans", collection(ResourcePlans, ActionCreate)),
	route(http.MethodGet, "/exceptions", collection(ResourceExceptions, ActionGet)),
	route(http.MethodPost, "/exceptions", collection(ResourceExceptions, ActionCreate)),

	route(http.MethodGet, "/plans/{namespace}/{name}", scoped(ResourcePlans, ActionGet)),
	route(http.MethodPut, "/plans/{namespace}/{name}", scoped(ResourcePlans, ActionUpdate)),
	route(http.MethodDelete, "/plans/{namespace}/{name}", scoped(ResourcePlans, ActionDelete)),
	route(http.MethodGet, "/exceptions/{namespace}/{name}", scoped(ResourceExceptions, ActionGet)),
	route(http.MethodPut, "/exceptions/{namespace}/{name}", scoped(ResourceExceptions, ActionUpdate)),
	route(http.MethodDelete, "/exceptions/{namespace}/{name}", scoped(ResourceExceptions, ActionDelete)),

	// Casbin objects are namespace/name whatever the kind, so one policy line covers both kinds.
	route(http.MethodGet, "/connectors/{kind}/{namespace}/{name}",
		withGuard("kind", isConnectorKind, scoped(ResourceConnectors, ActionGet))),
	route(http.MethodPut, "/connectors/{kind}/{namespace}/{name}",
		withGuard("kind", isConnectorKind, scoped(ResourceConnectors, ActionUpdate))),
	route(http.MethodDelete, "/connectors/{kind}/{namespace}/{name}",
		withGuard("kind", isConnectorKind, scoped(ResourceConnectors, ActionDelete))),

	// Restore data is read-only and authorized as its own resource, like runner logs. Export is a
	// read of it, changes is an edit of it.
	route(http.MethodGet, "/plans/{namespace}/{name}/restore", scoped(ResourceRestore, ActionGet)),
	route(http.MethodGet, "/plans/{namespace}/{name}/restore/export", scoped(ResourceRestore, ActionGet)),
	route(http.MethodPost, "/plans/{namespace}/{name}/restore/changes", scoped(ResourceRestore, ActionUpdate)),

	// The action comes from the {action} segment; unknown actions are denied.
	route(http.MethodPost, "/plans/{namespace}/{name}/actions/{action}",
		withActionMap("action", planActionCasbinAction, scoped(ResourcePlans, ""))),

	route(http.MethodGet, "/stream/logs/{namespace}/{plan}/{executionId}",
		scoped(ResourceLogs, ActionGet, "namespace", "plan")),
}

// classifyRoute walks routeTable as a Chain of Responsibility: the table is ordered and the
// first rule whose method and pattern match decides; if none does, the request is denied. A path
// outside apiV1Prefix, empty after it, or with an empty segment is denied before the walk.
func classifyRoute(method, cleanPath string) routeDecision {
	rel, ok := strings.CutPrefix(cleanPath, apiV1Prefix)
	if !ok || rel == "" {
		return denyDecision()
	}

	parts := strings.Split(rel, "/")
	if slices.Contains(parts, "") {
		return denyDecision()
	}

	for _, r := range routeTable {
		if r.method != method {
			continue
		}
		if captured, ok := r.pattern.match(parts); ok {
			return r.decider.Decide(captured)
		}
	}
	return denyDecision()
}
