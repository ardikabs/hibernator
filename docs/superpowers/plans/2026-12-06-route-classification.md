# Route Classification Refactor Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Replace the segment-count dispatch in `classifyRoute` with a declarative route table in `internal/api/auth/route.go`, with every `(method, path)` yielding the decision it yields today.

**Architecture:** A `routeTable` of `rule{method, pattern, decider}` rows. `classifyRoute` walks the rows in order (Chain of Responsibility) and the first match's `decider` (Strategy) produces the `routeDecision`. Special cases (connector `{kind}` allowlist, plan-action rename) wrap a decider (Decorator). No match means deny.

**Tech Stack:** Go (package `auth`), testify `assert`/`require`, `sigs.k8s.io/yaml` (already a direct dependency, `go.mod:54`).

**Spec:** `docs/superpowers/specs/2026-12-06-route-classification-design.md`

## Global Constraints

- Every `(method, path)` yields exactly the decision it yields today. A changed decision is a bug.
- Default is deny (`routeModeDeny`, 403). A path or method with no row must never become more permissive.
- The caller passes `path.Clean(r.URL.Path)`. Paths outside `/api/v1/`, `/api/v1/` itself, and any path with an empty segment are denied.
- `classifyRoute(method, cleanPath string) routeDecision` keeps its name, signature and package-private visibility. The call site in `Middleware.Handler` (`middleware.go:143`) is not edited.
- `PlanActions() []string` stays exported (`internal/api/server/server.go:285` uses it).
- `Middleware.Handler`'s enforcement `switch`, the healthz bypass, `Resource*`/`Action*` constants, `openapi.yaml`, `gen.go` and Casbin policy are not edited.
- No new module dependency.
- The existing tests `TestClassifyConnectorRoutes`, `TestClassifyExecutorRoutes`, `TestClassifyPlanRestoreRoutes`, `TestClassifyPlanActionRoutes`, `TestPlanActionsListsEveryCasbinAction` and `TestMiddlewareAuthNAndAuthZ` pass with their assertions unchanged. Task 1 only moves them to another file.
- New Go files start with the repo header:
  ```go
  /*
  Copyright 2026 Ardika Saputro.
  Licensed under the Apache License, Version 2.0.
  */
  ```
- AGENTS.md: never commit automatically and never run `test/e2e/...`. Each task ends at a checkpoint (`git diff --stat`), not a commit. The user commits.

## Review Focus

Behaviors the spec implies but no existing test pins. Each is pinned by a test in Task 3 (`TestClassifyByTableEdgeCases` and `TestRouteTableStructure`).

1. An empty segment, trailing slash or double slash (`/api/v1/plans//x`, `/api/v1/plans/`) is denied. No `{param}` may match an empty value.
2. Literals and methods are case-sensitive (`/api/v1/Plans`, method `get`) and are denied.
3. Methods not in the table (`HEAD`, `PATCH`, `OPTIONS`) on otherwise-known paths are denied. Healthz `HEAD` is handled in `Handler`, not here.
4. Param values pass into `object` verbatim, with no trimming or sanitizing, so `/api/v1/plans/team-a/*` yields object `team-a/*`, as today.
5. An earlier broad row must not shadow a later specific one (each row matches itself first), and extra trailing segments (`/api/v1/plans/a/b/c/d/e/f`) are denied.

---

### Task 1: Move the route model and its tests, verbatim

A pure move that gives the later tasks a home. No logic changes.

**Files:**
- Create: `internal/api/auth/route.go`
- Modify: `internal/api/auth/middleware.go` (remove lines 176-424: `routeAuthMode` through `classifyPlanActionRoute`, including `PlanActions` and `planActionCasbinAction`; keep `extractBearerToken` and everything above `routeAuthMode`)
- Create: `internal/api/auth/route_test.go`
- Modify: `internal/api/auth/middleware_test.go` (remove lines 190-292: the five tests listed in Global Constraints)

**Interfaces:**
- Produces: package-level symbols unchanged in name and signature: `routeAuthMode` and its four constants, `routeDecision`, `classifyRoute`, the `classify*Route` helpers, `PlanActions`, `planActionCasbinAction`. They now live in `route.go`.

- [ ] **Step 1: Record the baseline**

Run: `go test ./internal/api/auth/ -count=1 -v 2>&1 | grep -E '^(--- |ok|FAIL)' | sort > /private/tmp/claude-502/s/769556771933/scratchpad/auth-before.txt`. Expected: file ends with `ok` and has no `FAIL`.

- [ ] **Step 2: Move the code**

Cut the listed ranges from `middleware.go` into `route.go` (package `auth`, repo header, imports `net/http`, `slices`, `strings` as needed). Cut the five tests into `route_test.go` (imports `testing`, `assert`). Fix imports in all four files so each compiles.

- [ ] **Step 3: Verify build and vet**

Run: `go build ./internal/api/... && go vet ./internal/api/auth/`
Expected: no output.

- [ ] **Step 4: Verify identical test results**

Run the Step 1 command to a second file and `diff` it against the first.
Expected: no diff, so the same test names pass.

- [ ] **Step 5: Checkpoint**

Run: `git diff --stat`. Expected: `middleware.go` and `middleware_test.go` lose about the lines `route.go` and `route_test.go` gain. Do not commit.

---

### Task 2: Pattern matcher, deciders and decorators

The machinery. Nothing uses it yet.

**Files:**
- Modify: `internal/api/auth/route.go`
- Test: `internal/api/auth/route_test.go`

**Interfaces:**
- Produces (all in `route.go`):
  - `type params map[string]string`
  - `type pattern struct{ /* raw string; segments */ }`
  - `func parsePattern(raw string) pattern`. `raw` is the path after `/api/v1`, for example `/plans/{namespace}/{name}`. Panics on a malformed pattern: no leading `/`, an empty segment, an empty `{}` name, unbalanced braces, or a duplicate param name.
  - `func (p pattern) String() string`, which returns the `raw` string.
  - `func (p pattern) match(parts []string) (params, bool)`. It matches when the part count is equal, literals are equal (case-sensitive), and each `{param}` captures its part.
  - `type decider interface{ Decide(p params) routeDecision }`
  - `func authenticatedOnly() decider`
  - `func collection(resource, action string) decider`
  - `func scoped(resource, action string, objectParams ...string) decider`. The object is the named params joined with `/`. With no `objectParams` it is `namespace` + `/` + `name`. A named param that is missing from `params` yields deny.
  - `func withGuard(param string, allowed func(value string) bool, inner decider) decider`. It yields deny when `allowed(p[param])` is false, and otherwise `inner`'s decision.
  - `func withActionMap(param string, mapAction func(value string) (string, bool), inner decider) decider`. It yields deny when `mapAction` reports `false` or `inner` denies, and otherwise `inner`'s decision with `action` replaced by the mapped one. Document on the function that `inner`'s own action is ignored.

- [ ] **Step 1: Write the failing tests** in `route_test.go`:
  - `TestParsePattern`: `parsePattern("/plans/{namespace}/{name}").String()` equals that string. `assert.Panics` for `""`, `"plans"`, `"/plans//x"`, `"/plans/{}"`, `"/plans/{ns"`, `"/plans/{a}/{a}"`.
  - `TestPatternMatch`: `/plans/{namespace}/{name}` matches `["plans","team-a","app"]` with `params{"namespace":"team-a","name":"app"}`. It does not match `["plans","team-a"]`, `["plans","team-a","app","x"]` or `["Plans","team-a","app"]`.
  - `TestDeciders`:
    - `authenticatedOnly()` gives `routeDecision{mode: routeModeAuthenticatedOnly}`.
    - `collection(ResourcePlans, ActionGet)` gives mode `routeModeCollection` with that resource and action and empty object.
    - `scoped(ResourcePlans, ActionGet)` with `{"namespace":"team-a","name":"app"}` gives object `team-a/app`.
    - `scoped(ResourceLogs, ActionGet, "namespace", "plan")` with `{"namespace":"team-a","plan":"app"}` gives object `team-a/app`.
    - A `scoped` decider whose named param is missing gives `routeModeDeny`.
    - `withGuard` denies when the predicate is false and passes `inner` through when true.
    - `withActionMap` replaces the action when mapped, denies when unmapped, and keeps deny from a denying `inner`.

- [ ] **Step 2: Run to verify failure**

Run: `go test ./internal/api/auth/ -count=1 -run 'TestParsePattern|TestPatternMatch|TestDeciders'`
Expected: FAIL to compile (`undefined: parsePattern` and the rest).

- [ ] **Step 3: Implement** the interfaces above in `route.go`. Doc comments name the pattern each type plays (Strategy for `decider`, Decorator for `withGuard` and `withActionMap`). The decider implementations are small unexported struct types or closures. The implementer chooses.

- [ ] **Step 4: Run to verify pass**

Run: the Step 2 command. Expected: `ok`.

- [ ] **Step 5: Checkpoint**

Run: `go vet ./internal/api/auth/ && git diff --stat`. Do not commit.

---

### Task 3: The route table, `classifyByTable`, and the equivalence check

Builds the new classifier alongside the old one. The old `classifyRoute` still runs everywhere. The new one is only called by the tests.

**Files:**
- Modify: `internal/api/auth/route.go`
- Test: `internal/api/auth/route_test.go`
- Create: `internal/api/auth/route_equivalence_test.go` (temporary, deleted in Task 4)

**Interfaces:**
- Consumes: Task 2's `parsePattern`, `pattern`, `decider` and constructors, plus the existing `planActionCasbinAction(seg string) (string, bool)`.
- Produces:
  - `type rule struct{ method string; pattern pattern; decider decider }`
  - `func route(method, rawPattern string, d decider) rule`, which calls `parsePattern`.
  - `var routeTable []rule`. It reproduces the policy table in the spec exactly: 27 rows. Each `(method, pattern)` is its own row.
  - `func classifyByTable(method, cleanPath string) routeDecision`. It denies unless the path has the `apiV1Prefix`, is non-empty after it, and has no empty segment. Then it splits and returns the first matching rule's `Decide`, else deny.
  - Row-specific wiring:
    - `/connectors/{kind}/{namespace}/{name}`: `withGuard("kind", ...)` allowing only `"CloudProvider"` and `"K8SCluster"`.
    - `/plans/{namespace}/{name}/actions/{action}`: `withActionMap("action", planActionCasbinAction, scoped(ResourcePlans, ""))`.
    - `/stream/logs/{namespace}/{plan}/{executionId}`: `scoped(ResourceLogs, ActionGet, "namespace", "plan")`.
    - `/executors/{type}/validate`: `authenticatedOnly()`, `POST` only.

- [ ] **Step 1: Write the failing tests**

In `route_test.go`:
- `TestRouteTableStructure`:
  - No two rules share `(method, pattern.String())`.
  - For every rule, build a sample parts slice (literals as written, each `{param}` as `"sample"`). The first rule in `routeTable` that matches `(method, parts)` is that same rule. (Review Focus 5.)
- `TestClassifyByTableEdgeCases`: each of these is `routeDecision{mode: routeModeDeny}`:
  - `GET /api/v1/plans//x`
  - `GET /api/v1/plans/`
  - `GET /api/v1/` and `GET /api/v1`
  - `GET /api/v2/plans`
  - `GET /plans`
  - `GET /api/v1/Plans`
  - `get /api/v1/plans`
  - `HEAD /api/v1/plans`
  - `PATCH /api/v1/plans/team-a/app`
  - `OPTIONS /api/v1/connectors`
  - `GET /api/v1/plans/a/b/c/d/e/f`
  
  One more case is positive: `GET /api/v1/plans/team-a/*` gives `routeDecision{mode: routeModeScoped, resource: ResourcePlans, action: ActionGet, object: "team-a/*"}`. (Review Focus 1-5.)

In `route_equivalence_test.go`, `TestClassifyByTableMatchesClassifyRoute`: assert `classifyByTable(m, p) == classifyRoute(m, p)` for:
- Methods `GET POST PUT DELETE PATCH HEAD` and lowercase `get`.
- Paths `"/api/v1/" + join(segs, "/")` over a vocabulary of about 25 segments that includes: `plans exceptions connectors executors stream events logs restore changes export actions upcoming validate me status-board timeline suspend cancel-override delete CloudProvider K8SCluster team-a app rds ""`.
- Exhaustive for 0-4 segments. For 5 and 6 segments, a seeded random sample (fixed seed, at least 200,000 paths).
- Prefix variants: `""`, `"/api/v1"`, `"/api/v1/"`, `"/api/v1x/plans"`, `"/api/v2/plans"`.
- On a mismatch, `t.Fatalf` with method, path, and both decisions.

- [ ] **Step 2: Run to verify failure**

Run: `go test ./internal/api/auth/ -count=1 -run 'TestRouteTableStructure|TestClassifyByTable'`
Expected: FAIL to compile (`undefined: routeTable`, `classifyByTable`).

- [ ] **Step 3: Implement** `rule`, `route`, `routeTable` and `classifyByTable` as specified above. Doc comments name Chain of Responsibility on `classifyByTable` and say the table is ordered and first match wins.

- [ ] **Step 4: Run to verify pass**

Run: the Step 2 command with `-v`. Expected: `ok`, and the equivalence test reports no mismatch.

- [ ] **Step 5: Prove the equivalence check can fail**

Temporarily change one row, for example the `PUT` connectors row's action from `ActionUpdate` to `ActionGet`. Rerun the Step 2 command. Expected: FAIL, naming `PUT /api/v1/connectors/CloudProvider/x/y` or a similar path. Revert the change and rerun. Expected: `ok`.

- [ ] **Step 6: Checkpoint**

Run: `go vet ./internal/api/auth/ && git diff --stat`. Do not commit.

---

### Task 4: Swap in the new classifier and delete the old code

**Files:**
- Modify: `internal/api/auth/route.go`
- Modify: `internal/api/auth/route_test.go`
- Delete: `internal/api/auth/route_equivalence_test.go`

**Interfaces:**
- Consumes: Task 3's `classifyByTable` and `routeTable`.
- Produces: `classifyRoute` implemented by the table. The old `classifyRoute` body and `classifySingleSegmentRoute`, `classifyTwoSegmentRoute`, `classifyThreeSegmentRoute`, `classifyPlanSubresourceRoute`, `classifyConnectorRoute`, `classifyPlanRestoreRoute`, `classifyPlanActionRoute` are gone.

- [ ] **Step 1: Delete** the old `classifyRoute` and the seven `classify*Route` helpers. Rename `classifyByTable` to `classifyRoute`. Delete `route_equivalence_test.go`. In `route_test.go`, rename `TestClassifyByTableEdgeCases` to `TestClassifyRouteEdgeCases`, and update its calls.

- [ ] **Step 2: Run the whole auth package**

Run: `go test ./internal/api/auth/ -count=1 -v 2>&1 | grep -E '^(--- |ok|FAIL)' | sort > /private/tmp/claude-502/s/769556771933/scratchpad/auth-after.txt`
Expected: `ok`. Compared with the Task 1 baseline, every baseline test is still present and passing. The new tests are extra. `TestMiddlewareAuthNAndAuthZ` and the five moved tests pass with unchanged assertions.

- [ ] **Step 3: Run the dependents**

Run: `go build ./... && go vet ./internal/api/... && go test ./internal/api/... -count=1`
Expected: `ok` for all packages. (`server_test.go:458` exercises `auth.PlanActions()`.)

- [ ] **Step 4: Lint**

Run: `make lint`. Expected: no new findings in `internal/api/auth`. If `golangci-lint` is not installed, say so in the report and run `gofmt -l internal/api/auth` instead. Expected: no output.

- [ ] **Step 5: Checkpoint**

Run: `git diff --stat`. Expected: `route.go` shrinks by the old helpers and `route_equivalence_test.go` is deleted. Do not commit.

---

### Task 5: Spec coverage test

**Files:**
- Test: `internal/api/auth/route_test.go`
- Modify: `docs/superpowers/specs/2026-12-06-route-classification-design.md` (set `Status:` to `implemented`)

**Interfaces:**
- Consumes: `routeTable`, `rule`, `pattern.String()`, `healthzPath`.

- [ ] **Step 1: Write the test** `TestRouteTableMatchesOpenAPISpec`:
  - Read `../../../api/openapi/v1/openapi.yaml` and unmarshal with `sigs.k8s.io/yaml` into a struct whose `Paths` is `map[string]map[string]any`.
  - Build the spec set as `UPPER(method) + " " + path` with the `/api/v1` prefix trimmed. Only use keys that are HTTP methods: `get put post delete patch head options`.
  - Remove exactly `GET` + `healthzPath` (trimmed the same way). The healthz bypass lives in `Middleware.Handler`.
  - Build the table set as `rule.method + " " + rule.pattern.String()`.
  - Assert both set differences are empty. The failure message lists the operations missing from the table and the rows missing from the spec.
  - This works because the table's param names equal the spec's (`{namespace}`, `{name}`, `{kind}`, `{action}`, `{type}`, `{plan}`, `{executionId}`).

- [ ] **Step 2: Run to verify pass**

Run: `go test ./internal/api/auth/ -count=1 -run TestRouteTableMatchesOpenAPISpec -v`
Expected: PASS. If it fails on a real mismatch, stop and report it. Do not change decisions to make it pass.

- [ ] **Step 3: Prove it fails both ways**

Temporarily delete one row from `routeTable`. Expected: FAIL, naming that operation as missing from the table. Restore it. Temporarily add a row for `GET /nonexistent`. Expected: FAIL, naming it as missing from the spec. Remove it. Rerun. Expected: PASS.

- [ ] **Step 4: Final full run**

Run: `go test ./internal/api/... -count=1 && gofmt -l internal/api/auth`
Expected: `ok` for every package and no `gofmt` output.

- [ ] **Step 5: Mark the spec implemented**

In the spec, change the `Status:` line to `implemented`.

- [ ] **Step 6: Checkpoint**

Run: `git status --short && git diff --stat`. Report: the files changed, the test counts, and that nothing was committed. Suggested commit message for the user: `refactor(api): table-driven route classification`.
