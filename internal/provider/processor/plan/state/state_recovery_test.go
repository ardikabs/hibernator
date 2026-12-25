/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package state

import (
	"context"
	"testing"
	"time"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	hibernatorv1alpha1 "github.com/ardikabs/hibernator/api/v1alpha1"
	"github.com/ardikabs/hibernator/internal/wellknown"
)

// ---------------------------------------------------------------------------
// recoveryState
// ---------------------------------------------------------------------------

func TestRecoveryState_Handle_MaxRetriesExceeded_CancelsRetry(t *testing.T) {
	plan := basePlanForState("p", hibernatorv1alpha1.PhaseError)
	plan.Status.RetryCount = wellknown.DefaultRecoveryMaxRetryAttempts
	plan.Status.ErrorMessage = "something went wrong"

	c := newHandlerFakeClient(plan)
	st := newHandlerState(plan, c)

	h := &recoveryState{state: st}
	result, err := h.Handle(context.Background())
	require.NoError(t, err)

	assert.Zero(t, result.RequeueAfter, "no retry should be scheduled when max retries exhausted")
	assert.False(t, result.Requeue)
}

func TestRecoveryState_Handle_BackoffPending_SchedulesRetryTimer(t *testing.T) {
	plan := basePlanForState("p", hibernatorv1alpha1.PhaseError)
	plan.Status.RetryCount = 0
	plan.Status.ErrorMessage = "transient error"
	// Set LastRetryTime to now so the backoff window has not yet elapsed.
	now := metav1.NewTime(time.Now())
	plan.Status.LastRetryTime = ptr.To(now)

	c := newHandlerFakeClient(plan)
	st := newHandlerState(plan, c)

	h := &recoveryState{state: st}
	result, err := h.Handle(context.Background())
	require.NoError(t, err)

	assert.True(t, result.RequeueAfter > 0, "retry timer should be scheduled while within backoff window")
}

func TestRecoveryState_HandleManualRetry_PreservesErrorAndResetsAtomically(t *testing.T) {
	now := metav1.NewTime(time.Now())
	plan := basePlanForState("p", hibernatorv1alpha1.PhaseError)
	plan.Annotations = map[string]string{
		wellknown.AnnotationRetryNow: "true",
	}
	plan.Spec.Execution.Strategy.Type = hibernatorv1alpha1.StrategyParallel
	plan.Spec.Targets = []hibernatorv1alpha1.Target{
		{Name: "db", Type: "rds"},
		{Name: "app", Type: "eks"},
	}
	plan.Status.CurrentCycleID = "cycle-1"
	plan.Status.CurrentOperation = hibernatorv1alpha1.OperationHibernate
	plan.Status.CurrentStageIndex = 0
	plan.Status.RetryCount = 3
	plan.Status.LastRetryTime = ptr.To(now)
	plan.Status.ErrorMessage = "invalid configuration: permanent error"
	plan.Status.Executions = []hibernatorv1alpha1.ExecutionStatus{
		{
			Target:     "db",
			Executor:   "rds",
			State:      hibernatorv1alpha1.StateFailed,
			Message:    "permanent failure",
			StartedAt:  ptr.To(now),
			FinishedAt: ptr.To(now),
			LogsRef:    "execution-id://old-db",
			JobRef:     "default/old-db-job",
		},
		{
			Target:     "app",
			Executor:   "eks",
			State:      hibernatorv1alpha1.StateCompleted,
			Message:    "completed",
			StartedAt:  ptr.To(now),
			FinishedAt: ptr.To(now),
			LogsRef:    "execution-id://old-app",
			JobRef:     "default/old-app-job",
		},
	}

	c := newHandlerFakeClient(plan)
	st := newHandlerState(plan, c)

	h := &recoveryState{state: st}
	result, err := h.Handle(context.Background())
	require.NoError(t, err)
	assert.True(t, result.Requeue)

	assert.Equal(t, int32(1), plan.Status.RetryCount, "manual retry resets RetryCount and records attempt 1 of the new cycle")
	require.NotNil(t, plan.Status.LastRetryTime)
	assert.Equal(t, "invalid configuration: permanent error", plan.Status.ErrorMessage, "original error context must be preserved")
	assert.NotContains(t, plan.Status.ErrorMessage, "unknown error")
	assert.Equal(t, hibernatorv1alpha1.PhaseHibernating, plan.Status.Phase)
	assert.Equal(t, hibernatorv1alpha1.TriggerRetry, plan.Status.OperationTrigger)
	assert.NotContains(t, plan.Annotations, wellknown.AnnotationRetryNow)

	// Failed target must be reset to Pending with timestamps and refs cleared.
	assert.Equal(t, hibernatorv1alpha1.StatePending, plan.Status.Executions[0].State)
	assert.Nil(t, plan.Status.Executions[0].StartedAt)
	assert.Nil(t, plan.Status.Executions[0].FinishedAt)
	assert.Empty(t, plan.Status.Executions[0].LogsRef)
	assert.Empty(t, plan.Status.Executions[0].JobRef)

	// Completed target must remain untouched.
	assert.Equal(t, hibernatorv1alpha1.StateCompleted, plan.Status.Executions[1].State)
	assert.NotNil(t, plan.Status.Executions[1].StartedAt)
	assert.NotNil(t, plan.Status.Executions[1].FinishedAt)
	assert.Equal(t, "execution-id://old-app", plan.Status.Executions[1].LogsRef)
	assert.Equal(t, "default/old-app-job", plan.Status.Executions[1].JobRef)
}

func TestRecoveryState_HandleManualRetry_EmptyErrorUsesManualMessage(t *testing.T) {
	plan := basePlanForState("p", hibernatorv1alpha1.PhaseError)
	plan.Annotations = map[string]string{
		wellknown.AnnotationRetryNow: "true",
	}
	plan.Spec.Execution.Strategy.Type = hibernatorv1alpha1.StrategySequential
	plan.Spec.Targets = []hibernatorv1alpha1.Target{{Name: "db", Type: "rds"}}
	plan.Status.CurrentCycleID = "cycle-1"
	plan.Status.CurrentOperation = hibernatorv1alpha1.OperationWakeUp
	plan.Status.RetryCount = wellknown.DefaultRecoveryMaxRetryAttempts
	plan.Status.ErrorMessage = ""

	c := newHandlerFakeClient(plan)
	st := newHandlerState(plan, c)

	h := &recoveryState{state: st}
	result, err := h.Handle(context.Background())
	require.NoError(t, err)
	assert.True(t, result.Requeue)

	assert.Equal(t, int32(1), plan.Status.RetryCount)
	assert.Equal(t, "manual retry triggered", plan.Status.ErrorMessage)
	assert.Equal(t, hibernatorv1alpha1.PhaseWakingUp, plan.Status.Phase)
}

func TestRecoveryState_HandleRetry_ClearsExecutionTimestampsAndRefs(t *testing.T) {
	past := metav1.NewTime(time.Now().Add(-10 * time.Minute))
	plan := basePlanForState("p", hibernatorv1alpha1.PhaseError)
	plan.Spec.Execution.Strategy.Type = hibernatorv1alpha1.StrategyParallel
	plan.Spec.Targets = []hibernatorv1alpha1.Target{
		{Name: "db", Type: "rds"},
		{Name: "cache", Type: "ec2"},
	}
	plan.Status.CurrentCycleID = "cycle-1"
	plan.Status.CurrentOperation = hibernatorv1alpha1.OperationHibernate
	plan.Status.CurrentStageIndex = 0
	plan.Status.RetryCount = 0
	plan.Status.LastRetryTime = ptr.To(past)
	plan.Status.ErrorMessage = "transient timeout"
	plan.Status.Executions = []hibernatorv1alpha1.ExecutionStatus{
		{
			Target:     "db",
			Executor:   "rds",
			State:      hibernatorv1alpha1.StateFailed,
			StartedAt:  ptr.To(past),
			FinishedAt: ptr.To(past),
			LogsRef:    "execution-id://exec-db",
			JobRef:     "default/runner-db-1",
		},
		{
			Target:     "cache",
			Executor:   "ec2",
			State:      hibernatorv1alpha1.StateCompleted,
			StartedAt:  ptr.To(past),
			FinishedAt: ptr.To(past),
			LogsRef:    "execution-id://exec-cache",
			JobRef:     "default/runner-cache-1",
		},
	}

	c := newHandlerFakeClient(plan)
	st := newHandlerState(plan, c)
	h := &recoveryState{state: st}

	result, err := h.Handle(context.Background())
	require.NoError(t, err)
	assert.True(t, result.Requeue)

	assert.Equal(t, hibernatorv1alpha1.StatePending, plan.Status.Executions[0].State)
	assert.Nil(t, plan.Status.Executions[0].FinishedAt)
	assert.Nil(t, plan.Status.Executions[0].StartedAt)
	assert.Empty(t, plan.Status.Executions[0].LogsRef)
	assert.Empty(t, plan.Status.Executions[0].JobRef)

	assert.Equal(t, hibernatorv1alpha1.StateCompleted, plan.Status.Executions[1].State)
	assert.NotNil(t, plan.Status.Executions[1].FinishedAt)
	assert.NotNil(t, plan.Status.Executions[1].StartedAt)
	assert.Equal(t, "execution-id://exec-cache", plan.Status.Executions[1].LogsRef)
	assert.Equal(t, "default/runner-cache-1", plan.Status.Executions[1].JobRef)
}

func TestRecoveryState_RelabelStaleFailedJobs(t *testing.T) {
	plan := basePlanForState("p", hibernatorv1alpha1.PhaseError)
	plan.Status.CurrentCycleID = "cycle-1"
	plan.Status.CurrentOperation = hibernatorv1alpha1.OperationHibernate
	plan.Status.Executions = []hibernatorv1alpha1.ExecutionStatus{
		{Target: "db", Executor: "rds", State: hibernatorv1alpha1.StateFailed},
		{Target: "stuck", Executor: "ec2", State: hibernatorv1alpha1.StateFailed},
		{Target: "stuck-del", Executor: "ec2", State: hibernatorv1alpha1.StateFailed},
		{Target: "ok", Executor: "eks", State: hibernatorv1alpha1.StateCompleted},
		{Target: "ok-retried", Executor: "eks", State: hibernatorv1alpha1.StateCompleted},
		{Target: "active", Executor: "eks", State: hibernatorv1alpha1.StateRunning},
	}

	labelsFor := func(target string) map[string]string {
		return map[string]string{
			wellknown.LabelPlan:      plan.Name,
			wellknown.LabelCycleID:   plan.Status.CurrentCycleID,
			wellknown.LabelOperation: string(plan.Status.CurrentOperation),
			wellknown.LabelTarget:    target,
		}
	}

	deadlineJob := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "job-deadline-zero-failed",
			Namespace: plan.Namespace,
			Labels:    labelsFor("db"),
		},
		Status: batchv1.JobStatus{
			Failed: 0,
			Conditions: []batchv1.JobCondition{{
				Type:   batchv1.JobFailed,
				Status: corev1.ConditionTrue,
				Reason: "DeadlineExceeded",
			}},
		},
	}

	succeededJob := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "job-succeeded",
			Namespace: plan.Namespace,
			Labels:    labelsFor("ok"),
		},
		Status: batchv1.JobStatus{
			Succeeded: 1,
			Conditions: []batchv1.JobCondition{{
				Type:   batchv1.JobComplete,
				Status: corev1.ConditionTrue,
			}},
		},
	}

	succeededAfterRetryJob := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "job-succeeded-after-retry",
			Namespace: plan.Namespace,
			Labels:    labelsFor("ok-retried"),
		},
		Status: batchv1.JobStatus{
			Failed:    1,
			Succeeded: 1,
			Conditions: []batchv1.JobCondition{{
				Type:   batchv1.JobComplete,
				Status: corev1.ConditionTrue,
			}},
		},
	}

	// Stranded non-terminal Job for a StateFailed target (with finalizer so we can
	// assert both stale label and DeletionTimestamp set by Delete).
	strandedJobHeld := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:       "job-stranded-held",
			Namespace:  plan.Namespace,
			Labels:     labelsFor("stuck"),
			Finalizers: []string{"test.hibernator/hold"},
		},
		Status: batchv1.JobStatus{
			Active: 1,
			Failed: 0,
		},
	}

	// Stranded non-terminal Job without finalizer is removed completely.
	strandedJobDeleted := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "job-stranded-deleted",
			Namespace: plan.Namespace,
			Labels:    labelsFor("stuck-del"),
		},
		Status: batchv1.JobStatus{
			Active: 1,
			Failed: 0,
		},
	}

	runningJob := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "job-still-active",
			Namespace: plan.Namespace,
			Labels:    labelsFor("active"),
		},
		Status: batchv1.JobStatus{
			Active: 1,
		},
	}

	c := newHandlerFakeClient(plan, deadlineJob, succeededJob, succeededAfterRetryJob, strandedJobHeld, strandedJobDeleted, runningJob)
	st := newHandlerState(plan, c)
	h := &recoveryState{state: st}

	h.relabelStaleFailedJobs(context.Background(), logr.Discard(), plan, hibernatorv1alpha1.OperationHibernate)

	var gotDeadline batchv1.Job
	require.NoError(t, c.Get(context.Background(), client.ObjectKeyFromObject(deadlineJob), &gotDeadline))
	assert.Equal(t, "true", gotDeadline.Labels[wellknown.LabelStaleRunnerJob])
	assert.Equal(t, "retry-recovery", gotDeadline.Labels[wellknown.LabelStaleReasonRunnerJob])

	var gotSucceeded batchv1.Job
	require.NoError(t, c.Get(context.Background(), client.ObjectKeyFromObject(succeededJob), &gotSucceeded))
	assert.NotContains(t, gotSucceeded.Labels, wellknown.LabelStaleRunnerJob, "JobComplete=True Job must NEVER be labeled stale")

	var gotSucceededRetry batchv1.Job
	require.NoError(t, c.Get(context.Background(), client.ObjectKeyFromObject(succeededAfterRetryJob), &gotSucceededRetry))
	assert.NotContains(t, gotSucceededRetry.Labels, wellknown.LabelStaleRunnerJob, "JobComplete=True Job with prior pod failure must NEVER be labeled stale")

	var gotStrandedHeld batchv1.Job
	require.NoError(t, c.Get(context.Background(), client.ObjectKeyFromObject(strandedJobHeld), &gotStrandedHeld))
	assert.Equal(t, "true", gotStrandedHeld.Labels[wellknown.LabelStaleRunnerJob])
	assert.Equal(t, "retry-recovery", gotStrandedHeld.Labels[wellknown.LabelStaleReasonRunnerJob])
	assert.NotNil(t, gotStrandedHeld.DeletionTimestamp, "stranded non-terminal Job for StateFailed target should be deleted")

	var gotStrandedDel batchv1.Job
	err := c.Get(context.Background(), client.ObjectKeyFromObject(strandedJobDeleted), &gotStrandedDel)
	assert.True(t, apierrors.IsNotFound(err), "stranded non-terminal Job without finalizer should be deleted")

	var gotRunning batchv1.Job
	require.NoError(t, c.Get(context.Background(), client.ObjectKeyFromObject(runningJob), &gotRunning))
	assert.NotContains(t, gotRunning.Labels, wellknown.LabelStaleRunnerJob)
}
