# Runner Job Resource Configuration Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Configure default and workload-specific resource requirements for HibernatePlan runner Jobs and connector probe Jobs through operator/Helm settings.

**Architecture:** Add an internal package that parses and resolves a shared resource profile plus optional HibernatePlan and connector-probe overrides. Parse the configuration at controller startup, pass the resolved profiles through provider setup, and apply them to the runner containers in both Job builders. Expose the structured configuration in Helm values and forward it to the controller as JSON in `RUNNER_JOB_RESOURCES`.

**Tech Stack:** Go, Kubernetes `corev1.ResourceRequirements` and `resource.Quantity`, Helm chart templates.

**Spec:** `docs/superpowers/specs/2026-11-29-runner-job-resource-config-design.md`

## Global Constraints

- Built-in defaults are CPU request `50m`, memory request `128Mi`, and memory limit `512Mi`.
- CPU limits are absent by default, but may be set in a workload override.
- Apply resources to the runner container in both HibernatePlan execution Jobs and connector probe Jobs.
- Configure through operator/Helm settings, not CRDs or individual resources.
- Do not run E2E tests without asking first; do not auto-commit.

## Review Focus

- Empty or unset `RUNNER_JOB_RESOURCES` must resolve to the exact built-in defaults. Pin this in Task 1.
- Partial workload overrides must preserve default resource entries they omit. Pin this in Task 1.
- Malformed JSON or invalid Kubernetes quantities must be logged by the controller and cause both workloads to use built-in defaults. Pin parser errors in Task 1 and logged fallback in Task 2.
- An explicitly configured workload CPU limit must be preserved, while the built-in profile has none. Pin this in Task 1 and Task 2.
- Both Job builders must apply only their resolved workload profile to the runner container. Pin this in Task 2.
- The Helm Deployment must serialize the values object into the controller environment. Verify this in Task 3 with Helm rendering.

---

### Task 1: Add resource profile parsing and resolution

**Files:**
- Create: `internal/jobresources/config.go`
- Create: `internal/jobresources/config_test.go`

**Interfaces:**
- Produces `jobresources.Config` with `Default`, `HibernatePlan`, and `ConnectorProbe` fields of type `corev1.ResourceRequirements` and JSON field names `default`, `hibernatePlan`, and `connectorProbe`.
- Produces `jobresources.Profiles` with resolved `HibernatePlan` and `ConnectorProbe` `corev1.ResourceRequirements` values.
- Produces `jobresources.DefaultProfiles() Profiles` and `jobresources.Parse(raw string) (Profiles, error)`. An empty string uses built-in defaults; otherwise it parses JSON, applies the shared default layer, and merges each workload layer by resource name. Invalid JSON or quantities return an error from `Parse`.

- [ ] **Step 1: Write failing tests for built-in defaults and profile resolution**

Add `TestDefaultProfiles` and `TestParse_EmptyUsesDefaults` asserting that both profiles have requests `cpu=50m`, `memory=128Mi`, and limits `memory=512Mi`, with no `limits.cpu` entry. Add `TestParse_CustomDefault` proving shared defaults are configurable, and `TestParse_MergesWorkloadOverride` proving omitted entries inherit defaults while a workload-specific `limits.cpu` value is accepted. Add `TestParse_InvalidConfiguration` for malformed JSON and invalid Kubernetes quantities; each case must return an error so the controller can log it and select built-in defaults.

- [ ] **Step 2: Run the focused tests and confirm they fail**

Run: `go test ./internal/jobresources -run 'TestParse' -count=1`
Expected: FAIL because the package and parser do not exist yet.

- [ ] **Step 3: Implement `Config`, `Profiles`, and `Parse` in `internal/jobresources/config.go`**

Use `resource.MustParse` only for known built-in constants. Resolve layers in this order: built-in defaults, configured shared defaults, then workload overrides. Return JSON and quantity decoding errors to the caller. Merge each `ResourceList` key independently so absent workload entries inherit defaults.

- [ ] **Step 4: Run the focused tests and verify profile resolution**

Run: `go test ./internal/jobresources -count=1`
Expected: PASS; malformed configuration returns an error, and all built-in default, custom shared profile, merge, and CPU-limit assertions pass.

### Task 2: Wire profiles into controller and both Job builders

**Files:**
- Modify: `cmd/controller/app/app.go`
- Create: `cmd/controller/app/app_test.go`
- Modify: `internal/provider/setup.go`
- Modify: `internal/provider/processor/setup.go`
- Modify: `internal/provider/processor/plan/state/state_config.go`
- Modify: `internal/provider/processor/plan/state/state_execution.go`
- Modify: `internal/provider/connector/setup.go`
- Modify: `internal/provider/connector/types.go`
- Modify: `internal/provider/connector/job.go`
- Test: `internal/provider/processor/plan/state/state_execution_test.go`
- Test: `internal/provider/connector/job_test.go`

**Interfaces:**
- Consume `jobresources.Profiles` and `jobresources.Parse` from Task 1.
- Add `JobResources string` to controller `Options`, populated from `RUNNER_JOB_RESOURCES`.
- Resolve profiles at the beginning of `Run`. On parse error, log it at error level and use `jobresources.DefaultProfiles()` without preventing controller startup.
- Pass `jobresources.Profiles` through `provider.ProviderOptions` and `processor.Options`. Put the resolved HibernatePlan profile in `state.ExecutorInfra` and the resolved connector-probe profile in `connector.JobConfig`.

- [ ] **Step 1: Write failing tests for resource propagation to both runner containers**

Add `TestCreateRunnerJobResources` asserting that the HibernatePlan Job builder applies its resolved profile to the `runner` container. Add `TestBuildProbeJobResources` asserting that `BuildProbeJob` applies its profile to the probe `runner` container, including a case where the connector profile sets a CPU limit and the shared default does not. Add `TestLoadJobResources_InvalidFallsBackAndLogs` asserting that invalid JSON returns built-in profiles and emits an error log.

- [ ] **Step 2: Run the focused Job-builder tests and confirm they fail**

Run: `go test ./internal/provider/processor/plan/state ./internal/provider/connector ./cmd/controller/app -run 'Test(CreateRunnerJob|BuildProbeJob|LoadJobResources).*Resources|TestLoadJobResources_InvalidFallsBackAndLogs' -count=1`
Expected: FAIL because the Job builders do not yet accept or apply resource requirements.

- [ ] **Step 3: Parse controller configuration and wire resolved profiles through provider setup**

Read `RUNNER_JOB_RESOURCES` in `ParseFlags`. Add `loadJobResources(raw string, log logr.Logger) jobresources.Profiles` in the controller app. It calls `jobresources.Parse`; on error it logs the error and returns `jobresources.DefaultProfiles()`. Call it before manager creation and pass the result through `provider.ProviderOptions`, `processor.Options`, `state.ExecutorInfra`, and connector options/config.

- [ ] **Step 4: Apply resources to both runner containers**

Set `Resources` on the HibernatePlan runner container from `state.ExecutorInfra` and on the connector probe runner container from `connector.JobConfig`. Do not change resources for other containers or Jobs.

- [ ] **Step 5: Run targeted tests and package tests**

Run: `go test ./internal/jobresources ./cmd/controller/app ./internal/provider/processor/... ./internal/provider/connector/... -count=1`
Expected: PASS, including profile parsing, Job-builder resource assertions, and existing unit tests in the affected packages.

### Task 3: Expose settings through Helm and document them

**Files:**
- Modify: `charts/hibernator/values.yaml`
- Modify: `charts/hibernator/templates/deployment.yaml`
- Modify: `charts/hibernator/README.md`

**Interfaces:**
- Add `.Values.operator.jobResources` with `default`, `hibernatePlan`, and `connectorProbe` profiles.
- Set the default profile to requests `cpu: 50m`, `memory: 128Mi` and limits `memory: 512Mi`; leave workload override profiles empty by default.
- Add a `RUNNER_JOB_RESOURCES` environment entry whose value is the JSON serialization of `.Values.operator.jobResources`.

- [ ] **Step 1: Add Helm defaults and render the structured environment variable**

Set the default values and update the Deployment template to pass the whole profile object as JSON. Keep workload overrides empty so both Job types inherit the shared defaults.

- [ ] **Step 2: Update the chart values documentation**

Document the shared profile, both workload overrides, inheritance behavior, supported CPU/memory requests and limits, that CPU limits are unset unless explicitly overridden, and that invalid JSON or quantities are logged and fall back to built-in defaults.

- [ ] **Step 3: Verify the rendered chart**

Run: `helm lint charts/hibernator`
Run: `helm template hibernator charts/hibernator --namespace hibernator-system`
Expected: lint passes; rendered controller Deployment contains `RUNNER_JOB_RESOURCES` with the documented default values and empty workload overrides.

- [ ] **Step 4: Run final non-E2E verification**

Run: `go test ./internal/jobresources ./cmd/controller/app ./internal/provider/processor/... ./internal/provider/connector/... -count=1`
Expected: PASS. Do not run `test/e2e/...` without user approval.
