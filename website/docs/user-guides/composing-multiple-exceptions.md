# Composing Multiple Exceptions

This guide covers combining multiple `ScheduleException` resources on the same `HibernatePlan` — when it's allowed, how the controller composes them, and practical scenarios.

## When You Need Multiple Exceptions

A single exception handles one deviation. But real operations often require layered adjustments:

- A **holiday replace** defines a special schedule, and you also need an **awake** carve-out for a release deployment
- Two separate teams request independent **replace** or **awake** windows on different days

!!! note
    The former `extend` exception type has been removed; use `replace` instead. The `suspend` type is retained strictly as a deprecated alias for `awake`.

## Compatibility Rules

Whether two exceptions can coexist depends on two factors: whether their **schedule windows collide** (overlap in time-of-day on shared days), and whether their **types** form a permitted pair.

### Non-Colliding Windows

If two exceptions target different days or non-overlapping time ranges, they are **always allowed** regardless of type:

```yaml
# replace-monday: 06:00–12:00 on MON
# replace-thursday: 14:00–20:00 on THU
# → No collision. Both accepted and merged during evaluation.
```

### Colliding Windows

When windows overlap in time on the same day, only `replace` + `awake` (including the deprecated `suspend` alias) is permitted:

| Combination | Allowed | Why |
|-------------|---------|-----|
| replace + awake | Yes | Replace becomes the new base; awake carves out |
| awake + awake (or awake + suspend) | No | Redundant — merge into a single awake exception |
| replace + replace | No | Ambiguous — which replacement wins? |

!!! tip
    If you need two overlapping windows of the same type, combine them into a single exception with multiple windows instead.

## Composition Order

When multiple exceptions are active, the controller applies them in a deterministic order:

1. **Replace** (if present): overwrites the base schedule entirely
2. **Awake** (including deprecated `suspend`): carves out windows from the effective result

This means an `awake` exception always wins over `replace` (and the base schedule) for the time ranges it covers.

## Scenarios

### Replace + Awake: Holiday Schedule with a Release Window

**Situation**: During a holiday week with a custom schedule, you need resources alive for a Friday evening release.

```yaml
# 1. Replace: holiday schedule (hibernate 18:00–10:00)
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
    - start: "18:00"
      end: "10:00"
      daysOfWeek: ["MON", "TUE", "WED", "THU", "FRI"]
```

```yaml
# 2. Awake: keep resources alive for Friday release
apiVersion: hibernator.ardikabs.com/v1alpha1
kind: ScheduleException
metadata:
  name: friday-release
  namespace: hibernator-system
spec:
  planRef:
    name: prod-plan
  type: awake
  validFrom: "2026-12-26T00:00:00Z"
  validUntil: "2026-12-26T23:59:59Z"
  leadTime: "1h"
  windows:
    - start: "18:00"
      end: "22:00"
      daysOfWeek: ["FRI"]
```

**Result on Friday**:

- 00:00–10:00: Hibernated (replaced schedule's overnight window)
- 10:00–17:00: Awake (replaced schedule's active window; leadTime prevents hibernate after 17:00)
- 17:00–22:00: Awake (leadTime buffer + awake carve-out)
- 22:00–06:00: Hibernated (replaced schedule resumes)

### Non-Colliding Same-Type: Independent Replace Windows

**Situation**: Two separate events need custom hibernation on different days.

```yaml
# Team A: replace for Monday training day
apiVersion: hibernator.ardikabs.com/v1alpha1
kind: ScheduleException
metadata:
  name: monday-training
  namespace: hibernator-system
spec:
  planRef:
    name: dev-plan
  type: replace
  validFrom: "2026-03-02T00:00:00Z"
  validUntil: "2026-03-02T23:59:59Z"
  windows:
    - start: "00:00"
      end: "23:59"
      daysOfWeek: ["MON"]
```

```yaml
# Team B: replace for Friday offsite
apiVersion: hibernator.ardikabs.com/v1alpha1
kind: ScheduleException
metadata:
  name: friday-offsite
  namespace: hibernator-system
spec:
  planRef:
    name: dev-plan
  type: replace
  validFrom: "2026-03-06T00:00:00Z"
  validUntil: "2026-03-06T23:59:59Z"
  windows:
    - start: "00:00"
      end: "23:59"
      daysOfWeek: ["FRI"]
```

These are accepted because their windows don't collide (different days). The controller merges both during evaluation.

## Validation Errors

The webhook rejects invalid combinations at admission time. Common rejection messages:

| Scenario | Error |
|----------|-------|
| Two `awake` (or `awake` + `suspend`) exceptions with overlapping windows | `colliding same-type "awake" exceptions cannot coexist; merge windows into a single exception` |
| Two `replace` exceptions with overlapping windows | `colliding same-type "replace" exceptions cannot coexist; merge windows into a single exception` |
| Deprecated `suspend` type | Warning: `exception type 'suspend' is deprecated and will be removed in a future release; migrate to 'awake'` |
| Removed `extend` type | Error: `exception type 'extend' has been removed; use 'replace' instead` |

## Monitoring Composed Exceptions

Check which exceptions are active on a plan:

```bash
kubectl get scheduleexception -n hibernator-system -l hibernator.ardikabs.com/plan=dev-plan
```

Check the plan's exception references:

```bash
kubectl get hibernateplan dev-plan -n hibernator-system \
  -o jsonpath='{.status.exceptionReferences}' | jq
```

Up to 10 exception references are tracked, ordered by active state first.

## See Also

- [Concepts: Schedule Exceptions](../concepts/schedule-exceptions.md) — Type definitions, lifecycle states, and composition rules
- [User Guide: Schedule Exceptions](schedule-exceptions.md) — Creating individual exceptions
- [Schedule Boundaries](schedule-boundaries.md) — Edge cases in schedule evaluation
