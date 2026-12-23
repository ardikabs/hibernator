# Schedule Exceptions

Schedule exceptions provide temporary deviations from a plan's base schedule. They are defined as independent `ScheduleException` CRDs that reference a `HibernatePlan`.

## Exception Types

### Awake

Keeps resources awake during specified windows (carve-out from hibernation):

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

!!! note "Deprecated alias: `suspend`"
    `type: suspend` is retained strictly as a deprecated alias for `awake`. It behaves identically to `awake` across admission, scheduler, timeline, CLI, and Web UI, and emits a deprecation warning advising migration to `awake`.

**Use cases**:

- **Cross-timezone Collaboration**: The base schedule hibernates resources at 20:00 Asia/Jakarta, but a team in Bangalore (IST/UTC+5:30) needs to continue debugging on Wednesday night. The `awake` exception holds off hibernation from 20:00–23:59, keeping resources alive past the normal cutoff.
- **Late Night Maintenance**: An SRE needs to perform a manual database migration starting at 21:00 on a Tuesday. An `awake` exception ensures the resources stay awake during the maintenance window.

The `leadTime` field creates a buffer before the awake window. With `leadTime: "1h"`, the controller won't start a new hibernation cycle within 1 hour before the awake window begins (i.e., from 19:00 onward).

### Replace

Completely replaces the base schedule during the exception period:

```yaml
apiVersion: hibernator.ardikabs.com/v1alpha1
kind: ScheduleException
metadata:
  name: holiday-schedule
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

**Use cases**:

- **Annual Change Freeze**: Apply a completely different schedule during year-end holidays where resources remain hibernated 24/7.
- **Public Holiday**: Replace the weekday schedule with an all-day hibernation window on a specific holiday.
- **Migration Period**: During a major infrastructure migration week, apply a more relaxed hibernation schedule (e.g., only 00:00–04:00) to allow for longer working hours.

!!! note "Removed type: `extend`"
    The `extend` exception type has been removed. Use `replace` instead to specify the desired hibernation windows for the exception period.

## Lifecycle States

| State | Description |
|-------|-------------|
| `Pending` | Exception is created but not yet within its valid period |
| `Active` | Exception is currently in effect |
| `Expired` | Exception has passed its `validUntil` time |
| `Detached` | Referenced plan no longer exists |

## Composable Exceptions

Multiple exceptions can coexist on the same plan. Whether they are allowed depends on two factors: whether their **schedule windows collide** (overlap in time-of-day on shared days), and whether their **types** form a permitted pair.

### Non-Colliding Windows (Any Type Combination)

If two exceptions target different days or non-overlapping time ranges, they are always allowed regardless of type:

| Combination | Windows Collide? | Allowed | Behavior |
|-------------|-----------------|---------|----------|
| awake + awake | No | Yes | Windows merged during evaluation |
| replace + replace | No | Yes | Each replaces for its own days |
| replace + awake | No | Yes | Each applies independently |

### Colliding Windows (Type Pairing Rules)

When windows do collide, only `replace` + `awake` (including the deprecated `suspend` alias) is permitted:

| Combination | Windows Collide? | Allowed | Behavior |
|-------------|-----------------|---------|----------|
| replace + awake | Yes | Yes | Replace becomes the new base; awake carves out |
| awake + awake (or awake + suspend) | Yes | No | Redundant — merge into a single awake exception |
| replace + replace | Yes | No | Ambiguous — which replacement wins? |

### Evaluation Order

When multiple exceptions are active, the controller composes them in this order:

1. **Replace** (if present): overwrites the base schedule entirely
2. **Awake** (including deprecated `suspend`): carves out windows from the effective result

The controller uses `mergeByType` semantics — windows of the same canonical type are merged before cross-type composition.

For practical scenarios showing how to combine exceptions (`replace` + `awake`), see the [Composing Multiple Exceptions](../user-guides/composing-multiple-exceptions.md) operational guide.

## Execution Overrides

Schedule exceptions can optionally override the execution properties used during a hibernation or wakeup cycle. This lets a single plan behave differently when the exception is active without permanently changing the base plan.

Overrideable fields include:

- `targetOverrides`: enable, disable, or parameterize individual targets for the cycle
- `executionOverride`: change the `strategy` or `behavior` for the cycle (`replace` only; forbidden on `awake`)

When a cycle starts while an exception with overrides is active, the controller merges the exception overrides onto the base plan and **locks the result**. The locked intent is recorded in the plan status and used for the remainder of the cycle, regardless of later changes to the exception.

## Cycle Intent Locking

Schedule exceptions participate in the `HibernatePlan` cycle intent locking mechanism. When a cycle starts, the controller composes active exceptions into the plan's `status.planSnapshot`, and that locked intent is used for the remainder of the cycle regardless of later exception changes. For the full explanation of intent locking, including the `restart`, `override-action`, and `fresh=true` annotations, see the [HibernatePlan concept](../concepts/hibernateplan.md#cycle-intent-locking).

## Validation Rules

- `validUntil` must be after `validFrom`
- At least one window must be specified
- `type: extend` is rejected with a migration message advising `replace`
- `type: suspend` is accepted with a deprecation warning advising `awake`
- `leadTime` is only valid for `awake` (and deprecated alias `suspend`) exceptions
- `executionOverride` is forbidden on `awake` (and deprecated alias `suspend`) exceptions
- **Window-level overlap detection**: exceptions with overlapping validity periods are checked for schedule window collisions (time-of-day + day-of-week), not just temporal overlap
- Same-type exceptions with colliding windows are rejected (including `awake` + `suspend`; merge into one instead)
- Cross-type colliding windows are allowed only for `replace` + `awake`
- The controller automatically transitions exception states based on time

## See Also

- [API Reference: ScheduleException](../reference/api.md#scheduleexception) — Full field documentation
- [User Guide: Schedule Exceptions](../user-guides/schedule-exceptions.md) — Step-by-step operations
