# Schedule Exceptions

This guide covers creating and managing temporary schedule overrides using `ScheduleException` resources.

## Replacing Hibernation for a Weekday Holiday

If your base schedule already covers weekday nights (e.g., `start: "20:00"`, `end: "06:00"`, `daysOfWeek: ["MON", "TUE", "WED", "THU", "FRI"]`), weekends are **already fully hibernated** — wakeup only triggers on listed days.

To keep resources hibernated all day on a **weekday holiday** (e.g., Wednesday), use a `replace` exception covering the full day (the former `extend` type has been removed):

```yaml
apiVersion: hibernator.ardikabs.com/v1alpha1
kind: ScheduleException
metadata:
  name: wednesday-holiday
  namespace: hibernator-system
spec:
  planRef:
    name: dev-plan
  type: replace
  validFrom: "2026-02-11T00:00:00Z"
  validUntil: "2026-02-11T23:59:59Z"
  windows:
    - start: "00:00"
      end: "23:59"
      daysOfWeek: ["WED"]
```

```bash
kubectl apply -f exception.yaml
```

This keeps resources hibernated for all of Wednesday. The base schedule handles the rest — no need to modify it.

## Keeping Resources Awake for Cross-Timezone Work

When a team in a different timezone needs resources to stay alive beyond the normal hibernation start time, use an `awake` exception to carve out active hours (the legacy `suspend` alias is deprecated and emits a warning):

**Scenario**: Your base schedule hibernates weekday resources in `Asia/Jakarta` from 20:00 to 06:00. A team in Japan (UTC+9, 2 hours ahead) needs to debug an issue on Wednesday evening and expects resources to stay up past the Jakarta 20:00 cutoff until end of day:

```yaml
apiVersion: hibernator.ardikabs.com/v1alpha1
kind: ScheduleException
metadata:
  name: japan-team-debug
  namespace: hibernator-system
spec:
  planRef:
    name: dev-plan
  type: awake
  validFrom: "2026-02-11T00:00:00Z"
  validUntil: "2026-02-11T23:59:59Z"
  leadTime: "1h"
  windows:
    - start: "20:00"
      end: "23:59"
      daysOfWeek: ["WED"]
```

The `leadTime: "1h"` prevents the controller from starting a new hibernate cycle within 1 hour before the awake window begins (i.e., no hibernation from 19:00 onward on Wednesday). Resources stay awake until 23:59 on Wednesday instead of going down at 20:00.

## Emergency Incident Override

To keep resources awake during an active incident that may span the full day:

```yaml
apiVersion: hibernator.ardikabs.com/v1alpha1
kind: ScheduleException
metadata:
  name: incident-override
  namespace: hibernator-system
spec:
  planRef:
    name: prod-plan
  type: awake
  validFrom: "2026-02-03T00:00:00Z"
  validUntil: "2026-02-04T23:59:59Z"
  windows:
    - start: "00:00"
      end: "23:59"
      daysOfWeek: ["MON", "TUE", "WED", "THU", "FRI", "SAT", "SUN"]
```

No `leadTime` — the awake carve-out takes effect immediately.

## Replacing the Schedule for Holidays

Replace the entire schedule during a holiday period:

```yaml
apiVersion: hibernator.ardikabs.com/v1alpha1
kind: ScheduleException
metadata:
  name: holiday-week
  namespace: hibernator-system
spec:
  planRef:
    name: prod-plan
  type: replace
  validFrom: "2026-12-24T00:00:00Z"
  validUntil: "2026-12-31T23:59:59Z"
  windows:
    - start: "00:00"
      end: "23:59"
      daysOfWeek: ["MON", "TUE", "WED", "THU", "FRI", "SAT", "SUN"]
```

During the holiday week, the base schedule is ignored and replaced by the exception windows.

## Monitoring Exceptions

### Check Exception State

```bash
kubectl get scheduleexception -n hibernator-system
# NAME                  PLAN       TYPE      STATE    VALIDFROM                  VALIDUNTIL                 AGE
# wednesday-holiday     dev-plan   replace   Active   2026-02-11T00:00:00Z       2026-02-11T23:59:59Z       2d
# japan-team-debug      dev-plan   awake     Pending  2026-02-11T00:00:00Z       2026-02-11T23:59:59Z       1h
```

### Check Plan Exception History

```bash
kubectl get hibernateplan dev-plan -n hibernator-system \
  -o jsonpath='{.status.exceptionReferences}' | jq
```

Up to 10 exception references are tracked, ordered by active state first, then most recent.

## Composing Exceptions

You can apply compatible exceptions to the same plan simultaneously. For example, a `replace` and `awake` exception can coexist — the controller merges them using `mergeByType` semantics.

For detailed scenarios covering `replace` + `awake` and validation rules, see [Composing Multiple Exceptions](composing-multiple-exceptions.md).

## Execution Overrides (Advanced)

`replace` exceptions can also override the **execution intent** for a cycle: which targets run, their parameters, the execution strategy, and failure behavior. `awake` (and deprecated `suspend`) exceptions support `targetOverrides` only (partial wakeup subset) — `executionOverride` remains forbidden on `awake`. Anything not listed in an override follows the base plan spec as-is.

```yaml
apiVersion: hibernator.ardikabs.com/v1alpha1
kind: ScheduleException
metadata:
  name: maintenance-override
  namespace: hibernator-system
spec:
  planRef:
    name: prod-plan
  type: replace
  validFrom: "2026-03-15T00:00:00Z"
  validUntil: "2026-03-16T23:59:59Z"
  windows:
    - start: "00:00"
      end: "23:59"
      daysOfWeek: ["SUN"]
  targetOverrides:
    - targetName: database
      disabled: true
    - targetName: compute
      parameters:
        instanceIds:
          - i-1234567890abcdef0
  executionOverride:
    strategy:
      type: Sequential
    behavior:
      mode: BestEffort
```

In this example:

- The `database` target is skipped entirely for the cycle.
- The `compute` target uses overridden parameters.
- Targets run sequentially, and a single failure does not stop the cycle.

Weekend subset with `awake` (e.g. wake 2 of 10 while hibernated, auto-revert on expiry):

```yaml
apiVersion: hibernator.ardikabs.com/v1alpha1
kind: ScheduleException
metadata:
  name: weekend-dev-subset
  namespace: hibernator-system
spec:
  planRef:
    name: rds-fleet
  type: awake
  validFrom: "2026-09-06T00:00:00Z"
  validUntil: "2026-09-07T23:59:00Z"
  windows:
    - start: "00:00"
      end: "23:59"
      daysOfWeek: ["SAT", "SUN"]
  targetOverrides:
    - targetName: db-prod-01
      disabled: true
    - targetName: db-prod-02
      disabled: true
    # unlisted targets follow base plan as-is; disabled targets stay stopped
    # (disable 8 of 10 to wake only the 2 dev instances for the weekend)
```

!!! warning "Only one exception with overrides per plan"
    `replace` and `awake` (including deprecated `suspend`) share a single override slot: if one exception with `targetOverrides`/`executionOverride` is active for a plan, no second exception with overrides whose validity period overlaps it can be created — even an otherwise compatible `replace` + `awake` pair. Plain exceptions without overrides can still coexist.

!!! note "Disabling on DAG plans"
    Disabling any target — upstream or downstream — is allowed. A disabled target is treated as instantly succeeded, so dependents proceed normally.

!!! warning "Execution overrides are an advanced feature"
    Because execution overrides change the shape of a hibernation/wakeup cycle, they are best suited for operators who understand the target resources and failure modes. Misconfigured overrides can leave resources in an unexpected state.

## Operational Semantics: Retry, Resume, and Restart

The controller locks the resolved execution intent when a cycle starts. This locked intent is preserved for the lifetime of the cycle, including transient errors and recovery:

| Operation | What happens to the exception intent |
|-----------|--------------------------------------|
| **Automatic retry** after a transient error | Keeps the locked intent. The same targets, strategy, and behavior are retried. |
| **Manual retry** (`retry-now` annotation) | Keeps the locked intent. |
| **Resume from suspension** mid-cycle | Keeps the locked intent. |
| **Restart** (`restart=true` annotation) | Keeps the locked intent by default. Add `fresh=true` to start a new cycle and re-evaluate from live state. |
| **Manual override** (`override-action=true`) | Keeps the locked intent by default. Add `fresh=true` to start a new cycle and re-evaluate from live state. |

This means you can safely delete or modify a `ScheduleException` while a cycle is running:

- An **in-flight** cycle (including one in `PhaseError` waiting for retry) continues with the intent it started with.
- A **new** cycle, triggered by `restart`/`override-action` with `fresh=true`, picks up the current plan and exception state.

If you need to abort the locked intent and start fresh, use `restart=true` together with `fresh=true`, or wait for the cycle to complete. For detailed command examples and the complete annotation reference, see the [Override Actions guide](override-actions.md).

## Cleaning Up

Exceptions expire automatically based on `validUntil`. You can delete them early:

```bash
kubectl delete scheduleexception wednesday-holiday -n hibernator-system
```
