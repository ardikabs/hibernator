# Route classification refactor (design)

Status: implemented, then revised (see "Revision: policy keyed by the matched route" at the end,
which supersedes the table walk and parts of Constraints and Non-goals below). Size: small change.

## Intent and why

`classifyRoute` in `internal/api/auth/middleware.go` maps `(method, path)` to an
authorization decision for the hibernator console API. It is the authorization gate, and
it is hard to read: it dispatches on segment count into `classifySingleSegmentRoute`,
`classifyTwoSegmentRoute`, ... and the 4- and 5-segment cases branch again on
`parts[0] == "plans"`, `parts[3] == "restore"`. The URL shape lives in comments, helpers
take positional string arguments, and one resource (plans) is spread over five functions.
Adding a classification means choosing the right helper and repeating the
method-to-action switch.

Goal: the same decisions, expressed as a table that reads like the OpenAPI paths, in a
dedicated `internal/api/auth/route.go`, with a named extension point for new kinds of
classification.

## Goals

- Every `(method, path)` yields exactly the decision it yields today.
- The whole URL-to-permission policy is readable in one place.
- A new route that fits an existing mode is one table row. A new kind of check is one new
  type, with no edits to existing code.
- A test fails when an OpenAPI operation has no route row, or a row matches no operation.

## Non-goals and anti-goals

- No change to what any route allows or denies. A decision that changes is a bug, even if
  the new answer looks more sensible.
- No change to `Middleware.Handler`'s enforcement flow (`routeModeDeny`,
  `AuthenticatedOnly`, `Scoped`, `Collection` switch), the healthz bypass, token
  handling, path-traversal check, or Casbin policy.
- No new dependency. No change to `openapi.yaml`, `gen.go`, or the `Resource*` /
  `Action*` constants.
- Anti-goal: an unmatched or half-matched path must never become less strict than today.
  Default stays deny.

## Constraints

- Fails closed: no matching row means `routeModeDeny` (403).
- The caller passes `path.Clean(r.URL.Path)`. Empty segments and anything outside
  `/api/v1/` are denied, as today.
- `PlanActions()` stays exported (`internal/api/server/server.go:285` uses it).
- Existing tests (`TestClassify*`, `TestMiddlewareAuthNAndAuthZ`) pass unchanged. They are
  the characterization suite.

## Approaches considered

- **A. Declarative route table (chosen).** Rules are data. A generic matcher walks them.
- **B. One classifier type per resource.** Groups code by resource, but each classifier
  stays imperative segment-juggling. Modest readability gain.
- **C. Reuse `http.ServeMux` as the matcher.** Same matching as the real router, but path
  values exist only inside dispatch and the mux normalizes paths its own way. Hard to
  prove behavior-preserving on a security gate.

Chosen: A, named by these patterns:

| Pattern | Kind | Role |
|---|---|---|
| Strategy | Behavioral | `decider` interface (`Decide(params) routeDecision`). Implementations: `authenticatedOnly`, `collection`, `scoped`. |
| Chain of Responsibility | Behavioral | `classifyRoute` walks the ordered rules. First rule whose method and pattern match decides. No match falls through to deny. |
| Decorator | Structural | Special cases wrap a decider: a guard that can veto (connector `{kind}` allowlist), and an action mapper (`cancel-override` becomes `override`). |

## Design

`route.go` holds the route model and everything specific to it:

- The model: `routeAuthMode`, `routeDecision`, `params`, `decider`, `rule`, `pattern`.
- A pattern parser (run once at package init) for strings like
  `/plans/{namespace}/{name}/actions/{action}`. A `{param}` segment matches any non-empty
  segment and captures it. A literal segment matches exactly.
- `classifyRoute(method, cleanPath string) routeDecision`: same signature and package
  visibility as today, so the middleware call site is unchanged.
- Deciders and decorators: `authenticatedOnly()`, `collection(resource, action)`,
  `scoped(resource, action)` (object is `{namespace}/{name}` from params, or an explicit
  param list for logs), `withGuard(param, predicate, inner)`,
  `withActionMap(param, mapping, inner)`.
- The plan-action mapping (`planActionCasbinAction`) and `PlanActions()`.
- `routeTable`: the policy. Today's policy, which the table must reproduce exactly:

| Method | Pattern | Decision |
|---|---|---|
| GET | `/me`, `/executors` | authenticated only |
| POST | `/executors/{type}/validate` | authenticated only |
| GET | `/status-board`, `/stream/events` | collection, statusboard, get |
| GET | `/timeline`, `/events/upcoming` | collection, timeline, get |
| GET, POST | `/connectors`, `/plans`, `/exceptions` | collection, get / create |
| GET, PUT, DELETE | `/plans/{namespace}/{name}`, `/exceptions/{namespace}/{name}` | scoped, get / update / delete |
| GET, PUT, DELETE | `/connectors/{kind}/{namespace}/{name}` | scoped, connectors, kind in {CloudProvider, K8SCluster} |
| GET | `/plans/{namespace}/{name}/restore` | scoped, restore, get |
| GET | `/plans/{namespace}/{name}/restore/export` | scoped, restore, get |
| POST | `/plans/{namespace}/{name}/restore/changes` | scoped, restore, update |
| POST | `/plans/{namespace}/{name}/actions/{action}` | scoped, plans, mapped action (unknown action denied) |
| GET | `/stream/logs/{namespace}/{plan}/{executionId}` | scoped, logs, get, object `{namespace}/{plan}` |

Everything else is denied. All paths are under `/api/v1/`.

`middleware.go` keeps the `Resource*` / `Action*` constants, the middleware, and the
healthz bypass. The old `classify*` helpers and the types move out.

Tests: the existing classify tests move to `route_test.go` unchanged. New tests:

- A coverage test that parses `api/openapi/v1/openapi.yaml` and fails if an operation
  (other than the healthz bypass) has no matching rule, or a rule matches no operation.
- A table-structure test: patterns parse, no two rules are identical in `(method,
  pattern)`.

## Left to the builder

- Exact names and file-internal layout, within the patterns above.
- Whether `params` is a map or a small struct.
- How the coverage test reads the spec. `sigs.k8s.io/yaml` is already a direct
  dependency (`go.mod:54`), so no new module is needed.
- Rule order where patterns overlap (none do today; keep literals before params if one
  appears).
- Before deleting the old `classifyRoute`, run a one-off equivalence check: generate
  method x path combinations (known routes, near-misses, wrong methods, empty segments,
  extra segments) and assert old and new agree. Remove the old code and the check once
  green.

## Calls (agreed 2026-12-06)

- Keep the spec-coverage test as is. It compares raw pattern strings against
  `api/openapi/v1/openapi.yaml`, so it depends on that file's location and a spec-side
  parameter rename fails it. Accepted: it fails loudly and safely.
- `Resource*` / `Action*` constants stay in `middleware.go`. They are the Casbin
  permission vocabulary, not route-specific.
- The healthz bypass stays in `Handler`, not in the route table. The table's modes all run
  after authentication, and a public mode would reorder `Handler`, which is a non-goal.

## Revision: policy keyed by the matched route (2026-12-06)

Why: walking `routeTable` per request costs more as routes are added, and the matcher was a
second parser of URLs the router had already parsed. The cost was small (about 140 ns for 27
rows), so the driver is that a new route should add nothing per request and that the router and
the policy cannot drift apart.

What changed:

- `routeTable` stays the readable policy and is compiled at init into `policy`, a map keyed by the
  pattern the generated router registers (`"GET /api/v1/plans/{namespace}/{name}"`). Rows no longer
  depend on order. The Chain of Responsibility walk is gone. Strategy (`decider`) and Decorator
  (`withGuard`, `withActionMap`) are unchanged.
- `Middleware.Handler` authenticates only (healthz bypass, token, identity headers, traversal).
  `Middleware.Authorize` authorizes: it looks up `http.Request.Pattern`, reads `{param}` values
  from `r.PathValue`, and runs the same Enforce / CanAccessNamespace switch as before. The server
  installs it as the generated router's per-route `Middlewares`.
- `server.New` records every pattern the generated code registers and fails if `auth.VerifyPolicy`
  finds a route without a policy row or a row without a route.
- healthz is a row with `routeModePublic`, because the router now registers it behind `Authorize`.
  The unauthenticated bypass itself still lives in `Handler`.
- `classifyRoute` and `pattern.match` no longer exist. The characterization tests keep their
  assertions and run through a real `http.ServeMux` registered with every policy pattern.

Behavior changes, accepted:

- An authenticated request to a path the router does not serve now gets the router's 404, and a
  wrong method on a known path gets 405, instead of 403. Unauthenticated callers still get 401
  first, so route existence is not disclosed to them.
- Parameter binding in the generated wrapper runs before `Authorize`, so a malformed parameter
  on a route the caller may not use answers 400 where it used to answer 403.
- A non-clean path (`//`) is redirected by the router for an authenticated caller instead of being
  denied. The redirect target is authenticated and authorized again.

Kept identical, and proven so: for every combination in a 9.5M method x path sweep (segments drawn
from the route vocabulary plus near-misses, 8 methods) the new decision equals the original
`classifyRoute` decision, with healthz now answering `routeModePublic`. HEAD stays denied on every
route except healthz. A `{param}` value that is empty or contains `/` (an encoded `%2F`) is denied,
which keeps an object like `team-a/x` from being forged out of one path segment.

Not measured: the router's own matching cost. `decisionFor` itself takes about 37 ns for a route
without params and 270-360 ns for a scoped route, almost all of it allocation (the `params` map, the
value slice, the joined object), the same cost as before and now independent of the route's position.
