---
date: December 15, 2026
status: investigated
component: Plan worker (revert state / revert gate)
---

# Findings: A failed revert wakeup can start a second revert because a stale informer snapshot restores the `revert` annotation

## Problem Description

E2E spec `Revert operation E2E: RevertOnWakeupFailure` fails intermittently with
`Expected <PlanPhase>: WakingUp to equal <PlanPhase>: Error` after a 30 s timeout. It failed on CI
(roughly one run in three, on a 4-process parallel runner) and 2 times in 40 on an idle laptop.

In production the same sequence means: when the wakeup of a user-triggered revert fails, the plan
should land in `Error` and stay there until the user re-applies the revert annotation. Instead, it can
re-enter `WakingUp` on its own and start a second revert, creating new wakeup jobs.

## Root Cause Analysis

Evidence from the controller logs of two failing runs (sequence identical in both):

1. `wakeup failed during revert, clearing revert state to prevent retry loop`: `wakingUpState.OnError`
   removes the `revert` annotation with a `Patch` against the API server.
2. `plan-level error, transitioning to PhaseError` then recovery aborts, as expected.
3. Immediately after: `reverting plan from error state` (a second `revertState.Handle`) and `queued
   transition to WakingUp for revert`.

Why step 3 happens:

- `setError` clears `OperationTrigger` for revert-triggered runs (`state.go`, "clear the trigger to
  prevent automatic retry loops"). That switches off the protection documented on `revertGate`
  ("skipped when `OperationTrigger == TriggerRevert`"), so after the failure only the annotation
  stops a second revert.
- The worker takes annotations from the informer-cached snapshot delivered by the reconciler
  (`worker.mergeIncoming` keeps only the worker's optimistic *status* and replaces everything else,
  including annotations, with the incoming snapshot).
- Two writers touch the same plan at once: the synchronous annotation `Patch` and the asynchronous
  status writer. A reconcile started by the status-write event can read the cache before the annotation
  `Patch` event is applied (log: a `stored plan context` with `phase: WakingUp` appears between the
  patch and the move to `Error`). That snapshot still carries `revert=true`.
- Merged in, it puts `revert=true` back into the worker's plan while the optimistic status is already
  `Error` with an empty trigger, so `revertGate` fires and `revertState` finds live restore data
  (`IsLive`) and starts a new revert.

The `revert` annotation removal is not at fault (no `failed to remove revert annotation` in the logs); the
worker acts on a stale copy of an annotation it had just consumed.

## Proposed Solutions

### Option A: Re-check the annotation against the API server before reverting (chosen)
In `revertState.Handle`, do an uncached `APIReader.Get` of the plan and stop if the live object no longer
carries `revert=true`; also drop the stale annotation from the in-memory plan.
- **Pros**: the `Patch` is synchronous, so a live read always sees the removal; one extra GET only when a
  revert is about to start; no new state.
- **Cons**: one more API call per revert attempt.

### Option B: Tombstone consumed annotations in `mergeIncoming`
Keep the keys the worker deleted and strip them from incoming snapshots until a snapshot confirms they are
gone.
- **Pros**: protects every annotation the worker consumes.
- **Cons**: adds hidden state to the worker; a legitimate re-apply right after consumption could be swallowed.

### Option C: Keep `OperationTrigger=TriggerRevert` after a failed revert
- **Cons**: contradicts `setError` and the E2E assertion that the trigger is cleared; larger behavioural change.

## Resolution

Option A. Out of scope: other places that consume annotations from the same cache (for example the idle
state) can have the same staleness window; they are not part of this fix.

## Impact of Fix

- A failed revert wakeup stays in `Error` until the user re-applies the annotation, deterministically.
- The `RevertOnWakeupFailure` E2E spec stops flaking.
