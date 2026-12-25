/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package state

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	clocktesting "k8s.io/utils/clock/testing"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	hibernatorv1alpha1 "github.com/ardikabs/hibernator/api/v1alpha1"
	"github.com/ardikabs/hibernator/internal/jobresources"
	"github.com/ardikabs/hibernator/internal/message"
	"github.com/ardikabs/hibernator/internal/wellknown"
)

// ---------------------------------------------------------------------------
// State.buildExecutionPlan()
// ---------------------------------------------------------------------------

func TestBuildExecutionPlan_Sequential_OneStagePerTarget(t *testing.T) {
	plan := basePlanForState("p", hibernatorv1alpha1.PhaseHibernating)
	plan.Spec.Targets = []hibernatorv1alpha1.Target{
		{Name: "db"},
		{Name: "app"},
		{Name: "cache"},
	}
	plan.Spec.Execution.Strategy.Type = hibernatorv1alpha1.StrategySequential

	c := newHandlerFakeClient(plan)
	st := newHandlerState(plan, c)

	execPlan, err := st.buildExecutionPlan(plan, false)
	require.NoError(t, err)
	assert.Len(t, execPlan.Stages, 3, "sequential: one stage per target")
}

func TestCreateRunnerJobResources(t *testing.T) {
	plan := basePlanForState("p", hibernatorv1alpha1.PhaseHibernating)
	c := newHandlerFakeClient(plan)
	st := newHandlerState(plan, c)
	profiles := jobresources.DefaultProfiles()
	infra := ExecutorInfra{
		RunnerImage:          "runner:v1",
		RunnerServiceAccount: "hibernator-runner",
		Resources:            profiles.HibernatePlan,
	}
	target := &hibernatorv1alpha1.Target{Name: "db", Type: "rds"}

	err := st.createRunnerJob(context.Background(), logr.Discard(), st.Clock, plan, target, hibernatorv1alpha1.OperationHibernate, infra)
	require.NoError(t, err)

	var jobs batchv1.JobList
	require.NoError(t, c.List(context.Background(), &jobs, client.InNamespace(plan.Namespace)))
	require.Len(t, jobs.Items, 1)
	assert.Equal(t, wellknown.AppName, jobs.Items[0].Labels[wellknown.LabelPartOf])
	assert.Equal(t, wellknown.AppName, jobs.Items[0].Spec.Template.Labels[wellknown.LabelPartOf])
	require.Len(t, jobs.Items[0].Spec.Template.Spec.Containers, 1)
	resources := jobs.Items[0].Spec.Template.Spec.Containers[0].Resources
	assert.Equal(t, "50m", resources.Requests.Cpu().String())
	assert.Equal(t, "128Mi", resources.Requests.Memory().String())
	assert.False(t, hasResource(resources.Limits, corev1.ResourceCPU))
	assert.Equal(t, "512Mi", resources.Limits.Memory().String())
}

func hasResource(resources corev1.ResourceList, name corev1.ResourceName) bool {
	_, ok := resources[name]
	return ok
}

func TestCreateRunnerJobResourcesUsesCustomProfile(t *testing.T) {
	plan := basePlanForState("p", hibernatorv1alpha1.PhaseHibernating)
	c := newHandlerFakeClient(plan)
	st := newHandlerState(plan, c)
	resources := corev1.ResourceRequirements{
		Requests: corev1.ResourceList{
			corev1.ResourceCPU:    resource.MustParse("75m"),
			corev1.ResourceMemory: resource.MustParse("192Mi"),
		},
		Limits: corev1.ResourceList{
			corev1.ResourceMemory: resource.MustParse("1Gi"),
		},
	}
	target := &hibernatorv1alpha1.Target{Name: "db", Type: "rds"}

	err := st.createRunnerJob(context.Background(), logr.Discard(), st.Clock, plan, target, hibernatorv1alpha1.OperationHibernate, ExecutorInfra{
		RunnerImage:          "runner:v1",
		RunnerServiceAccount: "hibernator-runner",
		Resources:            resources,
	})
	require.NoError(t, err)

	var jobs batchv1.JobList
	require.NoError(t, c.List(context.Background(), &jobs, client.InNamespace(plan.Namespace)))
	require.Len(t, jobs.Items, 1)
	container := jobs.Items[0].Spec.Template.Spec.Containers[0]
	assert.Equal(t, "75m", container.Resources.Requests.Cpu().String())
	assert.Equal(t, "192Mi", container.Resources.Requests.Memory().String())
	assert.Equal(t, "1Gi", container.Resources.Limits.Memory().String())
}

func TestBuildExecutionPlan_Parallel_SingleStage(t *testing.T) {
	plan := basePlanForState("p", hibernatorv1alpha1.PhaseHibernating)
	plan.Spec.Targets = []hibernatorv1alpha1.Target{
		{Name: "db"}, {Name: "app"}, {Name: "cache"},
	}
	plan.Spec.Execution.Strategy.Type = hibernatorv1alpha1.StrategyParallel

	c := newHandlerFakeClient(plan)
	st := newHandlerState(plan, c)

	execPlan, err := st.buildExecutionPlan(plan, false)
	require.NoError(t, err)
	assert.Len(t, execPlan.Stages, 1, "parallel: all targets in a single stage")
}

func TestBuildExecutionPlan_DAG_RespectsOrder(t *testing.T) {
	plan := basePlanForState("p", hibernatorv1alpha1.PhaseHibernating)
	plan.Spec.Targets = []hibernatorv1alpha1.Target{
		{Name: "db"}, {Name: "app"},
	}
	plan.Spec.Execution.Strategy.Type = hibernatorv1alpha1.StrategyDAG
	// app depends on db; db must go first.
	plan.Spec.Execution.Strategy.Dependencies = []hibernatorv1alpha1.Dependency{
		{From: "db", To: "app"},
	}

	c := newHandlerFakeClient(plan)
	st := newHandlerState(plan, c)

	execPlan, err := st.buildExecutionPlan(plan, false)
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(execPlan.Stages), 2, "DAG: db before app → at least 2 stages")
	assert.Contains(t, execPlan.Stages[0].Targets, "db")
}

func TestBuildExecutionPlan_Staged_ReturnsCorrectStages(t *testing.T) {
	plan := basePlanForState("p", hibernatorv1alpha1.PhaseHibernating)
	plan.Spec.Targets = []hibernatorv1alpha1.Target{
		{Name: "db"}, {Name: "app"},
	}
	plan.Spec.Execution.Strategy.Type = hibernatorv1alpha1.StrategyStaged
	plan.Spec.Execution.Strategy.Stages = []hibernatorv1alpha1.Stage{
		{Name: "infra", Targets: []string{"db"}},
		{Name: "services", Targets: []string{"app"}},
	}

	c := newHandlerFakeClient(plan)
	st := newHandlerState(plan, c)

	execPlan, err := st.buildExecutionPlan(plan, false)
	require.NoError(t, err)
	assert.Len(t, execPlan.Stages, 2, "staged: two stages as defined")
}

func TestBuildExecutionPlan_UnknownStrategy_ReturnsError(t *testing.T) {
	plan := basePlanForState("p", hibernatorv1alpha1.PhaseHibernating)
	plan.Spec.Targets = []hibernatorv1alpha1.Target{{Name: "db"}}
	plan.Spec.Execution.Strategy.Type = hibernatorv1alpha1.ExecutionStrategyType("Magic")

	c := newHandlerFakeClient(plan)
	st := newHandlerState(plan, c)

	_, err := st.buildExecutionPlan(plan, false)
	assert.Error(t, err, "unknown strategy must return error")
}

func TestBuildExecutionPlan_Reverse_Sequential(t *testing.T) {
	plan := basePlanForState("p", hibernatorv1alpha1.PhaseWakingUp)
	plan.Spec.Targets = []hibernatorv1alpha1.Target{
		{Name: "db"},
		{Name: "app"},
		{Name: "cache"},
	}
	plan.Spec.Execution.Strategy.Type = hibernatorv1alpha1.StrategySequential

	c := newHandlerFakeClient(plan)
	st := newHandlerState(plan, c)

	forward, err := st.buildExecutionPlan(plan, false)
	require.NoError(t, err)
	backward, err := st.buildExecutionPlan(plan, true)
	require.NoError(t, err)

	// Forward: [db] → [app] → [cache]
	// Reverse: [cache] → [app] → [db]
	require.Len(t, forward.Stages, 3)
	require.Len(t, backward.Stages, 3)
	assert.Equal(t, []string{"db"}, forward.Stages[0].Targets)
	assert.Equal(t, []string{"app"}, forward.Stages[1].Targets)
	assert.Equal(t, []string{"cache"}, forward.Stages[2].Targets)

	assert.Equal(t, []string{"cache"}, backward.Stages[0].Targets)
	assert.Equal(t, []string{"app"}, backward.Stages[1].Targets)
	assert.Equal(t, []string{"db"}, backward.Stages[2].Targets)
}

func TestBuildExecutionPlan_Reverse_Parallel(t *testing.T) {
	plan := basePlanForState("p", hibernatorv1alpha1.PhaseWakingUp)
	plan.Spec.Targets = []hibernatorv1alpha1.Target{
		{Name: "db"},
		{Name: "app"},
		{Name: "cache"},
	}
	plan.Spec.Execution.Strategy.Type = hibernatorv1alpha1.StrategyParallel
	plan.Spec.Execution.Strategy.MaxConcurrency = ptr.To(int32(2))

	c := newHandlerFakeClient(plan)
	st := newHandlerState(plan, c)

	forward, err := st.buildExecutionPlan(plan, false)
	require.NoError(t, err)
	backward, err := st.buildExecutionPlan(plan, true)
	require.NoError(t, err)

	// Forward: single stage [db, app, cache]
	// Reverse: single stage [cache, app, db] (reversed target order, even though it is a single stage, but we preserve the intent of reversing the target order for parallel strategy as well)
	require.Len(t, forward.Stages, 1)
	require.Len(t, backward.Stages, 1)
	assert.Equal(t, []string{"db", "app", "cache"}, forward.Stages[0].Targets)
	assert.Equal(t, []string{"cache", "app", "db"}, backward.Stages[0].Targets)
	assert.Equal(t, forward.Stages[0].MaxConcurrency, backward.Stages[0].MaxConcurrency)
}

func TestBuildExecutionPlan_Reverse_DAG_Diamond(t *testing.T) {
	plan := basePlanForState("p", hibernatorv1alpha1.PhaseWakingUp)
	plan.Spec.Targets = []hibernatorv1alpha1.Target{
		{Name: "a"},
		{Name: "b"},
		{Name: "c"},
		{Name: "d"},
		{Name: "e"},
	}
	plan.Spec.Execution.Strategy.Type = hibernatorv1alpha1.StrategyDAG
	// Diamond: a → b, a → c, b → d, c → d
	plan.Spec.Execution.Strategy.Dependencies = []hibernatorv1alpha1.Dependency{
		{From: "a", To: "b"},
		{From: "a", To: "c"},
		{From: "b", To: "d"},
		{From: "c", To: "d"},
		{From: "e", To: "d"},
	}

	c := newHandlerFakeClient(plan)
	st := newHandlerState(plan, c)

	forward, err := st.buildExecutionPlan(plan, false)
	require.NoError(t, err)
	backward, err := st.buildExecutionPlan(plan, true)
	require.NoError(t, err)

	// Forward (shutdown): [a, e] → [b, c] → [d]
	require.Len(t, forward.Stages, 3)
	assert.Equal(t, []string{"a", "e"}, forward.Stages[0].Targets)
	assert.Equal(t, []string{"b", "c"}, forward.Stages[1].Targets)
	assert.Equal(t, []string{"d"}, forward.Stages[2].Targets)

	// Reversed edges: d→b, d→c, d→e, b→a, c→a
	// Reverse (wakeup):  [d] → [b, c, e] → [a]
	// The order might seem a bit differ then Forward, specifically for the 'e' target.
	// In Forward, 'e' can run in stage 1 with 'a' since it has no dependencies.
	// But in Reverse, 'e' depends on 'd', so it technically allowed to run earlier as in stage 2 with 'b' and 'c',
	// not need to be waited until stage 3 with 'a'.
	require.Len(t, backward.Stages, 3)
	assert.Equal(t, []string{"d"}, backward.Stages[0].Targets)
	assert.Equal(t, []string{"b", "c", "e"}, backward.Stages[1].Targets)
	assert.Equal(t, []string{"a"}, backward.Stages[2].Targets)
}

func TestBuildExecutionPlan_Reverse_DAG_DiamondWithSpur(t *testing.T) {
	plan := basePlanForState("p", hibernatorv1alpha1.PhaseWakingUp)
	plan.Spec.Targets = []hibernatorv1alpha1.Target{
		{Name: "a"}, {Name: "b"}, {Name: "c"}, {Name: "d"}, {Name: "e"},
	}
	plan.Spec.Execution.Strategy.Type = hibernatorv1alpha1.StrategyDAG
	// Diamond + spur: a→b, a→c, b→d, c→d, e→d
	plan.Spec.Execution.Strategy.Dependencies = []hibernatorv1alpha1.Dependency{
		{From: "a", To: "b"},
		{From: "a", To: "c"},
		{From: "b", To: "d"},
		{From: "c", To: "d"},
		{From: "e", To: "d"},
	}

	c := newHandlerFakeClient(plan)
	st := newHandlerState(plan, c)

	forward, err := st.buildExecutionPlan(plan, false)
	require.NoError(t, err)
	backward, err := st.buildExecutionPlan(plan, true)
	require.NoError(t, err)

	// Forward (shutdown): [a, e] → [b, c] → [d]
	require.Len(t, forward.Stages, 3)
	assert.Equal(t, []string{"a", "e"}, forward.Stages[0].Targets)
	assert.Equal(t, []string{"b", "c"}, forward.Stages[1].Targets)
	assert.Equal(t, []string{"d"}, forward.Stages[2].Targets)

	// Reversed edges: d→b, d→c, d→e, b→a, c→a
	// Reverse (wakeup): [d] → [b, c, e] → [a]
	// Key: 'e' depends only on 'd' in reverse, so it runs in stage 2 with b,c
	// NOT stuck in stage 3 with 'a' as a naive array flip would produce.
	require.Len(t, backward.Stages, 3)
	assert.Equal(t, []string{"d"}, backward.Stages[0].Targets)
	assert.Equal(t, []string{"b", "c", "e"}, backward.Stages[1].Targets)
	assert.Equal(t, []string{"a"}, backward.Stages[2].Targets)
}

func TestBuildExecutionPlan_Reverse_DAG_Chain(t *testing.T) {
	plan := basePlanForState("p", hibernatorv1alpha1.PhaseWakingUp)
	plan.Spec.Targets = []hibernatorv1alpha1.Target{
		{Name: "a"}, {Name: "b"}, {Name: "c"},
	}
	plan.Spec.Execution.Strategy.Type = hibernatorv1alpha1.StrategyDAG
	// Chain: a → b → c
	plan.Spec.Execution.Strategy.Dependencies = []hibernatorv1alpha1.Dependency{
		{From: "a", To: "b"},
		{From: "b", To: "c"},
	}

	c := newHandlerFakeClient(plan)
	st := newHandlerState(plan, c)

	forward, err := st.buildExecutionPlan(plan, false)
	require.NoError(t, err)
	backward, err := st.buildExecutionPlan(plan, true)
	require.NoError(t, err)

	// Forward: [a] → [b] → [c]
	require.Len(t, forward.Stages, 3)
	assert.Equal(t, []string{"a"}, forward.Stages[0].Targets)
	assert.Equal(t, []string{"b"}, forward.Stages[1].Targets)
	assert.Equal(t, []string{"c"}, forward.Stages[2].Targets)

	// Reverse: [c] → [b] → [a]
	require.Len(t, backward.Stages, 3)
	assert.Equal(t, []string{"c"}, backward.Stages[0].Targets)
	assert.Equal(t, []string{"b"}, backward.Stages[1].Targets)
	assert.Equal(t, []string{"a"}, backward.Stages[2].Targets)
}

func TestBuildExecutionPlan_Reverse_DAG_MultiBranch(t *testing.T) {
	plan := basePlanForState("p", hibernatorv1alpha1.PhaseWakingUp)
	plan.Spec.Targets = []hibernatorv1alpha1.Target{
		{Name: "a"}, {Name: "b"}, {Name: "c"}, {Name: "d"}, {Name: "e"}, {Name: "f"},
	}
	plan.Spec.Execution.Strategy.Type = hibernatorv1alpha1.StrategyDAG
	// Multi-branch: a→b, a→c, b→d, c→e, d→f
	//     a
	//    / \
	//   b   c
	//   |   |
	//   d   e
	//   |
	//   f
	plan.Spec.Execution.Strategy.Dependencies = []hibernatorv1alpha1.Dependency{
		{From: "a", To: "b"},
		{From: "a", To: "c"},
		{From: "b", To: "d"},
		{From: "c", To: "e"},
		{From: "d", To: "f"},
	}

	c := newHandlerFakeClient(plan)
	st := newHandlerState(plan, c)

	forward, err := st.buildExecutionPlan(plan, false)
	require.NoError(t, err)
	backward, err := st.buildExecutionPlan(plan, true)
	require.NoError(t, err)

	// Forward: [a] → [b, c] → [d, e] → [f]
	require.Len(t, forward.Stages, 4)
	assert.Equal(t, []string{"a"}, forward.Stages[0].Targets)
	assert.Equal(t, []string{"b", "c"}, forward.Stages[1].Targets)
	assert.Equal(t, []string{"d", "e"}, forward.Stages[2].Targets)
	assert.Equal(t, []string{"f"}, forward.Stages[3].Targets)

	// Reversed edges: f→d, d→b, e→c, b→a, c→a
	// Reverse: [e, f] → [c, d] → [b] → [a]
	// Key: 'e' and 'f' are leaf nodes in original graph → both become roots in reverse
	require.Len(t, backward.Stages, 4)
	assert.Equal(t, []string{"e", "f"}, backward.Stages[0].Targets)
	assert.Equal(t, []string{"c", "d"}, backward.Stages[1].Targets)
	assert.Equal(t, []string{"b"}, backward.Stages[2].Targets)
	assert.Equal(t, []string{"a"}, backward.Stages[3].Targets)
}

func TestBuildExecutionPlan_Reverse_Staged(t *testing.T) {
	plan := basePlanForState("p", hibernatorv1alpha1.PhaseWakingUp)
	plan.Spec.Targets = []hibernatorv1alpha1.Target{
		{Name: "db"}, {Name: "cache"}, {Name: "app"}, {Name: "web"},
	}
	plan.Spec.Execution.Strategy.Type = hibernatorv1alpha1.StrategyStaged
	plan.Spec.Execution.Strategy.Stages = []hibernatorv1alpha1.Stage{
		{Name: "storage", Parallel: true, Targets: []string{"db", "cache"}},
		{Name: "services", Parallel: true, Targets: []string{"app", "web"}},
	}

	c := newHandlerFakeClient(plan)
	st := newHandlerState(plan, c)

	forward, err := st.buildExecutionPlan(plan, false)
	require.NoError(t, err)
	backward, err := st.buildExecutionPlan(plan, true)
	require.NoError(t, err)

	// Forward: stage[storage: db,cache] → stage[services: app,web]
	require.Len(t, forward.Stages, 2)
	assert.Equal(t, []string{"db", "cache"}, forward.Stages[0].Targets)
	assert.Equal(t, []string{"app", "web"}, forward.Stages[1].Targets)

	// Reverse: stage[services: app,web] → stage[storage: db,cache]
	require.Len(t, backward.Stages, 2)
	assert.Equal(t, []string{"app", "web"}, backward.Stages[0].Targets)
	assert.Equal(t, []string{"db", "cache"}, backward.Stages[1].Targets)
}

// ---------------------------------------------------------------------------
// Runner Job Reliability: ActiveDeadlineSeconds, --timeout, & Stuck Startup
// ---------------------------------------------------------------------------

func TestCreateRunnerJob_ActiveDeadlineAndTimeout(t *testing.T) {
	tests := []struct {
		name           string
		activeDeadline time.Duration
		wantDeadline   int64
		wantTimeoutArg string
	}{
		{
			name:           "zero value falls back to 1h default with 90s grace",
			activeDeadline: 0,
			wantDeadline:   3600,
			wantTimeoutArg: "58m30s",
		},
		{
			name:           "custom 10m deadline subtracts 90s grace",
			activeDeadline: 10 * time.Minute,
			wantDeadline:   600,
			wantTimeoutArg: "8m30s",
		},
		{
			name:           "4m deadline scales grace smoothly to 1m (25%)",
			activeDeadline: 4 * time.Minute,
			wantDeadline:   240,
			wantTimeoutArg: "3m0s",
		},
		{
			name:           "2m deadline scales grace smoothly to 30s (25%)",
			activeDeadline: 2 * time.Minute,
			wantDeadline:   120,
			wantTimeoutArg: "1m30s",
		},
		{
			name:           "short 90s deadline scales grace smoothly to 22s",
			activeDeadline: 90 * time.Second,
			wantDeadline:   90,
			wantTimeoutArg: "1m8s",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			plan := basePlanForState("p", hibernatorv1alpha1.PhaseHibernating)
			c := newHandlerFakeClient(plan)
			st := newHandlerState(plan, c)
			target := &hibernatorv1alpha1.Target{Name: "db", Type: "rds"}

			err := st.createRunnerJob(context.Background(), logr.Discard(), st.Clock, plan, target, hibernatorv1alpha1.OperationHibernate, ExecutorInfra{
				RunnerImage:       "runner:v1",
				JobActiveDeadline: tc.activeDeadline,
			})
			require.NoError(t, err)

			var jobs batchv1.JobList
			require.NoError(t, c.List(context.Background(), &jobs, client.InNamespace(plan.Namespace)))
			require.Len(t, jobs.Items, 1)

			job := jobs.Items[0]
			require.NotNil(t, job.Spec.ActiveDeadlineSeconds)
			assert.Equal(t, tc.wantDeadline, *job.Spec.ActiveDeadlineSeconds)

			require.Len(t, job.Spec.Template.Spec.Containers, 1)
			args := job.Spec.Template.Spec.Containers[0].Args
			timeoutIdx := -1
			for i, a := range args {
				if a == "--timeout" {
					timeoutIdx = i
					break
				}
			}
			require.NotEqual(t, -1, timeoutIdx, "expected --timeout flag in runner args")
			require.Less(t, timeoutIdx+1, len(args))
			assert.Equal(t, tc.wantTimeoutArg, args[timeoutIdx+1])
		})
	}
}

func makeCycleJob(plan *hibernatorv1alpha1.HibernatePlan, jobName, target, executor string, created time.Time) *batchv1.Job {
	labels := map[string]string{
		wellknown.LabelPlan:        plan.Name,
		wellknown.LabelCycleID:     plan.Status.CurrentCycleID,
		wellknown.LabelOperation:   string(plan.Status.CurrentOperation),
		wellknown.LabelTarget:      target,
		wellknown.LabelExecutor:    executor,
		wellknown.LabelExecutionID: "exec-" + jobName,
	}
	return &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:              jobName,
			Namespace:         plan.Namespace,
			UID:               types.UID("uid-" + jobName),
			Labels:            labels,
			CreationTimestamp: metav1.NewTime(created),
		},
		Spec: batchv1.JobSpec{
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{
					Labels: labels,
				},
			},
		},
		Status: batchv1.JobStatus{
			StartTime: ptr.To(metav1.NewTime(created)),
			Active:    1,
		},
	}
}

func makeJobPod(job *batchv1.Job, podName string, created time.Time, status corev1.PodStatus) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:              podName,
			Namespace:         job.Namespace,
			Labels:            job.Spec.Template.Labels,
			CreationTimestamp: metav1.NewTime(created),
			OwnerReferences: []metav1.OwnerReference{{
				APIVersion: "batch/v1",
				Kind:       "Job",
				Name:       job.Name,
				UID:        job.UID,
			}},
		},
		Status: status,
	}
}

func TestGetCurrentCycleJobs_ExcludesDeletingJobs(t *testing.T) {
	base := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	plan := basePlanForState("p", hibernatorv1alpha1.PhaseHibernating)
	plan.Status.CurrentCycleID = "cycle-1"
	plan.Status.CurrentOperation = hibernatorv1alpha1.OperationHibernate

	liveJob := makeCycleJob(plan, "job-live", "db", "rds", base)
	deletingJob := makeCycleJob(plan, "job-deleting", "app", "eks", base)
	deletingJob.Finalizers = []string{"example.com/hold"}
	deletingJob.DeletionTimestamp = ptr.To(metav1.NewTime(base.Add(time.Minute)))

	c := newHandlerFakeClient(plan, liveJob, deletingJob)
	st := newHandlerState(plan, c)

	jobs, err := st.getCurrentCycleJobs(context.Background(), plan)
	require.NoError(t, err)
	require.Len(t, jobs, 1)
	assert.Equal(t, "job-live", jobs[0].Name)
}

func TestUpdateExecutionStatuses_StuckPodStartupGraceAndTimeout(t *testing.T) {
	base := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)

	tests := []struct {
		name         string
		podStatus    *corev1.PodStatus // nil means 0 Pods exist
		wantWaitDiag string
		wantFailDiag string
	}{
		{
			name: "ContainerCreating",
			podStatus: &corev1.PodStatus{
				Phase: corev1.PodPending,
				ContainerStatuses: []corev1.ContainerStatus{{
					Name: "runner",
					State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{
						Reason: "ContainerCreating",
					}},
				}},
			},
			wantWaitDiag: "Waiting for pod startup (ContainerCreating)",
			wantFailDiag: "pod startup timeout (5m0s): ContainerCreating",
		},
		{
			name: "ImagePullBackOff",
			podStatus: &corev1.PodStatus{
				Phase: corev1.PodPending,
				ContainerStatuses: []corev1.ContainerStatus{{
					Name: "runner",
					State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{
						Reason:  "ImagePullBackOff",
						Message: "Back-off pulling image ghcr.io/bad:tag",
					}},
				}},
			},
			wantWaitDiag: "Waiting for pod startup (ImagePullBackOff: Back-off pulling image ghcr.io/bad:tag)",
			wantFailDiag: "pod startup timeout (5m0s): ImagePullBackOff: Back-off pulling image ghcr.io/bad:tag",
		},
		{
			name:         "0-Pod quota block",
			podStatus:    nil,
			wantWaitDiag: "Waiting for pod startup (PodCreationPending: waiting for Kubernetes Job controller to create runner pod)",
			wantFailDiag: "pod startup timeout (5m0s): PodCreationPending: waiting for Kubernetes Job controller to create runner pod",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			plan := basePlanForState("p", hibernatorv1alpha1.PhaseHibernating)
			plan.Status.CurrentCycleID = "cycle-1"
			plan.Status.CurrentOperation = hibernatorv1alpha1.OperationHibernate
			plan.Status.Executions = []hibernatorv1alpha1.ExecutionStatus{{
				Target:   "db",
				Executor: "rds",
				State:    hibernatorv1alpha1.StatePending,
			}}

			job := makeCycleJob(plan, "runner-db-1", "db", "rds", base)
			if tc.podStatus == nil {
				job.Status.Active = 0
			}
			objs := []client.Object{plan, job}
			if tc.podStatus != nil {
				objs = append(objs, makeJobPod(job, "runner-db-1-pod", base, *tc.podStatus))
			}

			c := newHandlerFakeClient(objs...)
			clk := clocktesting.NewFakeClock(base.Add(2 * time.Minute))
			cfg := buildTestConfig(c)
			cfg.Infrastructure.Clock = clk
			st := newState(types.NamespacedName{Name: plan.Name, Namespace: plan.Namespace}, &message.PlanContext{Plan: plan}, cfg)

			// Poll 1: within 5m startup grace -> deterministic waiting diagnostic
			st.updateExecutionStatuses(context.Background(), logr.Discard(), plan, []batchv1.Job{*job})
			assert.Equal(t, tc.wantWaitDiag, plan.Status.Executions[0].Message)
			assert.Nil(t, plan.Status.Executions[0].FinishedAt)
			if tc.podStatus != nil {
				assert.Equal(t, hibernatorv1alpha1.StateRunning, plan.Status.Executions[0].State)
			} else {
				assert.Equal(t, hibernatorv1alpha1.StatePending, plan.Status.Executions[0].State)
			}
			assert.Equal(t, 1, planStatuses(st).Len())

			// Poll 2: still within grace (4m) -> message is deterministic, NO duplicate status write
			clk.Step(2 * time.Minute)
			st.updateExecutionStatuses(context.Background(), logr.Discard(), plan, []batchv1.Job{*job})
			assert.Equal(t, 1, planStatuses(st).Len(), "deterministic diagnostic must not emit redundant status writes")

			// Poll 3: past 5m startup timeout -> fails execution, sets FinishedAt, deletes Job
			clk.Step(2 * time.Minute)
			st.updateExecutionStatuses(context.Background(), logr.Discard(), plan, []batchv1.Job{*job})
			assert.Equal(t, hibernatorv1alpha1.StateFailed, plan.Status.Executions[0].State)
			assert.Equal(t, tc.wantFailDiag, plan.Status.Executions[0].Message)
			require.NotNil(t, plan.Status.Executions[0].FinishedAt)
			assert.Equal(t, 2, planStatuses(st).Len())

			// Verify stuck Job was deleted
			var gotJob batchv1.Job
			err := c.Get(context.Background(), client.ObjectKeyFromObject(job), &gotJob)
			assert.True(t, apierrors.IsNotFound(err), "stuck Job should be deleted after pod startup timeout")
		})
	}
}

func TestUpdateExecutionStatuses_MultiPodBackoffMeasuresFromNewestPod(t *testing.T) {
	base := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	plan := basePlanForState("p", hibernatorv1alpha1.PhaseHibernating)
	plan.Status.CurrentCycleID = "cycle-1"
	plan.Status.CurrentOperation = hibernatorv1alpha1.OperationHibernate
	plan.Status.Executions = []hibernatorv1alpha1.ExecutionStatus{{
		Target:   "db",
		Executor: "rds",
		State:    hibernatorv1alpha1.StateRunning,
	}}

	job := makeCycleJob(plan, "runner-db-backoff", "db", "rds", base)
	job.Status.Failed = 1
	job.Status.Active = 1

	pod1 := makeJobPod(job, "runner-db-backoff-1", base.Add(5*time.Second), corev1.PodStatus{
		Phase: corev1.PodFailed,
	})
	// Pod #2 was just created at base + 10m; current time is base + 11m (1m elapsed < 5m grace)
	pod2 := makeJobPod(job, "runner-db-backoff-2", base.Add(10*time.Minute), corev1.PodStatus{
		Phase: corev1.PodPending,
		ContainerStatuses: []corev1.ContainerStatus{{
			Name:  "runner",
			State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ContainerCreating"}},
		}},
	})

	c := newHandlerFakeClient(plan, job, pod1, pod2)
	clk := clocktesting.NewFakeClock(base.Add(11 * time.Minute))
	cfg := buildTestConfig(c)
	cfg.Infrastructure.Clock = clk
	st := newState(types.NamespacedName{Name: plan.Name, Namespace: plan.Namespace}, &message.PlanContext{Plan: plan}, cfg)

	st.updateExecutionStatuses(context.Background(), logr.Discard(), plan, []batchv1.Job{*job})
	assert.Equal(t, hibernatorv1alpha1.StateRunning, plan.Status.Executions[0].State,
		"newest retry pod is within grace window and must not be timed out using Job StartTime")
	assert.Equal(t, "Waiting for pod startup (ContainerCreating)", plan.Status.Executions[0].Message)
	assert.Nil(t, plan.Status.Executions[0].FinishedAt)
}

func TestUpdateExecutionStatuses_RunningPodNotTimedOut(t *testing.T) {
	base := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	plan := basePlanForState("p", hibernatorv1alpha1.PhaseHibernating)
	plan.Status.CurrentCycleID = "cycle-1"
	plan.Status.CurrentOperation = hibernatorv1alpha1.OperationHibernate
	plan.Status.Executions = []hibernatorv1alpha1.ExecutionStatus{{
		Target:   "db",
		Executor: "rds",
		State:    hibernatorv1alpha1.StatePending,
	}}

	job := makeCycleJob(plan, "runner-db-running", "db", "rds", base)
	pod := makeJobPod(job, "runner-db-running-pod", base, corev1.PodStatus{
		Phase: corev1.PodRunning,
		ContainerStatuses: []corev1.ContainerStatus{{
			Name:  "runner",
			State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}},
		}},
	})

	c := newHandlerFakeClient(plan, job, pod)
	clk := clocktesting.NewFakeClock(base.Add(20 * time.Minute))
	cfg := buildTestConfig(c)
	cfg.Infrastructure.Clock = clk
	st := newState(types.NamespacedName{Name: plan.Name, Namespace: plan.Namespace}, &message.PlanContext{Plan: plan}, cfg)

	st.updateExecutionStatuses(context.Background(), logr.Discard(), plan, []batchv1.Job{*job})

	assert.Equal(t, hibernatorv1alpha1.StateRunning, plan.Status.Executions[0].State)
	assert.Equal(t, "A shutdown operation is already in progress", plan.Status.Executions[0].Message)
	assert.Nil(t, plan.Status.Executions[0].FinishedAt)
}

func TestUpdateExecutionStatuses_DeadlineExceededCapturesConditionAndMarksStaleSync(t *testing.T) {
	base := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	plan := basePlanForState("p", hibernatorv1alpha1.PhaseHibernating)
	plan.Status.CurrentCycleID = "cycle-1"
	plan.Status.CurrentOperation = hibernatorv1alpha1.OperationHibernate
	plan.Status.Executions = []hibernatorv1alpha1.ExecutionStatus{{
		Target:   "db",
		Executor: "rds",
		State:    hibernatorv1alpha1.StateRunning,
		Message:  "A shutdown operation is already in progress",
	}}

	job := makeCycleJob(plan, "runner-db-deadline", "db", "rds", base)
	job.Status.Active = 0
	job.Status.Failed = 0
	job.Status.Conditions = []batchv1.JobCondition{{
		Type:               batchv1.JobFailed,
		Status:             corev1.ConditionTrue,
		Reason:             "DeadlineExceeded",
		Message:            "Job was active longer than specified deadline",
		LastTransitionTime: metav1.NewTime(base.Add(time.Hour)),
	}}

	c := newHandlerFakeClient(plan, job)
	st := newHandlerState(plan, c)

	st.updateExecutionStatuses(context.Background(), logr.Discard(), plan, []batchv1.Job{*job})

	assert.Equal(t, hibernatorv1alpha1.StateFailed, plan.Status.Executions[0].State)
	assert.Equal(t, "DeadlineExceeded: Job was active longer than specified deadline", plan.Status.Executions[0].Message)
	require.NotNil(t, plan.Status.Executions[0].FinishedAt)

	// Synchronous stale label check (no sleep/polling needed)
	var updatedJob batchv1.Job
	require.NoError(t, c.Get(context.Background(), client.ObjectKeyFromObject(job), &updatedJob))
	assert.Equal(t, "true", updatedJob.Labels[wellknown.LabelStaleRunnerJob])
	assert.Equal(t, "terminal-state-reached", updatedJob.Labels[wellknown.LabelStaleReasonRunnerJob])
}

func TestUpdateExecutionStatuses_AlreadyTerminalDoesNotRegress(t *testing.T) {
	base := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	plan := basePlanForState("p", hibernatorv1alpha1.PhaseHibernating)
	plan.Status.CurrentCycleID = "cycle-1"
	plan.Status.CurrentOperation = hibernatorv1alpha1.OperationHibernate
	plan.Status.Executions = []hibernatorv1alpha1.ExecutionStatus{
		{
			Target:     "db",
			Executor:   "rds",
			State:      hibernatorv1alpha1.StateFailed,
			Message:    "pod startup timeout (5m0s): ContainerCreating",
			FinishedAt: ptr.To(metav1.NewTime(base)),
		},
		{
			Target:     "app",
			Executor:   "eks",
			State:      hibernatorv1alpha1.StateCompleted,
			Message:    "scaled down",
			FinishedAt: ptr.To(metav1.NewTime(base)),
		},
	}

	lingeringDBJob := makeCycleJob(plan, "runner-db-1", "db", "rds", base)
	lingeringAppJob := makeCycleJob(plan, "runner-app-1", "app", "eks", base)
	c := newHandlerFakeClient(plan, lingeringDBJob, lingeringAppJob)
	st := newHandlerState(plan, c)

	st.updateExecutionStatuses(context.Background(), logr.Discard(), plan, []batchv1.Job{*lingeringDBJob, *lingeringAppJob})

	assert.Equal(t, hibernatorv1alpha1.StateFailed, plan.Status.Executions[0].State)
	assert.Equal(t, "pod startup timeout (5m0s): ContainerCreating", plan.Status.Executions[0].Message)
	assert.Equal(t, hibernatorv1alpha1.StateCompleted, plan.Status.Executions[1].State)
	assert.Equal(t, "scaled down", plan.Status.Executions[1].Message)
	assert.Equal(t, 0, planStatuses(st).Len())
}

func TestUpdateExecutionStatuses_JobMissingResetClearsLogsAndJobRef(t *testing.T) {
	plan := basePlanForState("p", hibernatorv1alpha1.PhaseHibernating)
	plan.Status.CurrentCycleID = "cycle-1"
	plan.Status.CurrentOperation = hibernatorv1alpha1.OperationHibernate
	plan.Status.Executions = []hibernatorv1alpha1.ExecutionStatus{{
		Target:   "db",
		Executor: "rds",
		State:    hibernatorv1alpha1.StateRunning,
		LogsRef:  "execution-id://old-exec",
		JobRef:   "default/old-job",
	}}

	c := newHandlerFakeClient(plan)
	cfg := buildTestConfig(c)
	cfg.Callbacks.OnJobMissing = func(string) bool { return true }
	st := newState(types.NamespacedName{Name: plan.Name, Namespace: plan.Namespace}, &message.PlanContext{Plan: plan}, cfg)

	st.updateExecutionStatuses(context.Background(), logr.Discard(), plan, nil)

	assert.Equal(t, hibernatorv1alpha1.StatePending, plan.Status.Executions[0].State)
	assert.Empty(t, plan.Status.Executions[0].LogsRef)
	assert.Empty(t, plan.Status.Executions[0].JobRef)
}

func TestPreSuspensionDrain_UnblocksImmediatelyOnPodStartupTimeout(t *testing.T) {
	base := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	plan := basePlanForState("p", hibernatorv1alpha1.PhaseHibernating)
	plan.Status.CurrentCycleID = "cycle-1"
	plan.Status.CurrentOperation = hibernatorv1alpha1.OperationHibernate
	plan.Status.Executions = []hibernatorv1alpha1.ExecutionStatus{{
		Target:   "db",
		Executor: "rds",
		State:    hibernatorv1alpha1.StateRunning,
		LogsRef:  "execution-id://exec-runner-db-stuck",
	}}

	job := makeCycleJob(plan, "runner-db-stuck", "db", "rds", base)
	pod := makeJobPod(job, "runner-db-stuck-pod", base, corev1.PodStatus{
		Phase: corev1.PodPending,
		ContainerStatuses: []corev1.ContainerStatus{{
			Name:  "runner",
			State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ContainerCreating"}},
		}},
	})

	c := newHandlerFakeClient(plan, job, pod)
	clk := clocktesting.NewFakeClock(base.Add(6 * time.Minute))
	cfg := buildTestConfig(c)
	cfg.Infrastructure.Clock = clk
	st := newState(types.NamespacedName{Name: plan.Name, Namespace: plan.Namespace}, &message.PlanContext{Plan: plan}, cfg)
	ps := &preSuspensionState{state: st}

	res, err := ps.Handle(context.Background())
	require.NoError(t, err)
	assert.True(t, res.Requeue, "drain should complete immediately once stuck job exceeds startup timeout")
	assert.Equal(t, hibernatorv1alpha1.StateFailed, plan.Status.Executions[0].State)
	require.NotNil(t, plan.Status.Executions[0].FinishedAt)
	assert.Equal(t, hibernatorv1alpha1.PhaseSuspended, plan.Status.Phase)
}

func TestPreSuspensionDrain_DeletedZeroPodPendingJobUnblocksDrain(t *testing.T) {
	plan := basePlanForState("p", hibernatorv1alpha1.PhaseHibernating)
	plan.Status.CurrentCycleID = "cycle-1"
	plan.Status.CurrentOperation = hibernatorv1alpha1.OperationHibernate
	plan.Status.Executions = []hibernatorv1alpha1.ExecutionStatus{{
		Target:   "db",
		Executor: "rds",
		State:    hibernatorv1alpha1.StatePending,
		LogsRef:  "execution-id://exec-zero-pod",
		JobRef:   "default/runner-db-zero-pod",
	}}

	// No Job exists in the cluster (0-Pod pending Job was deleted).
	c := newHandlerFakeClient(plan)
	st := newHandlerState(plan, c)
	ps := &preSuspensionState{state: st}

	res, err := ps.Handle(context.Background())
	require.NoError(t, err)
	assert.True(t, res.Requeue, "drain should unblock when a 0-Pod pending Job is deleted")
	assert.Empty(t, plan.Status.Executions[0].LogsRef)
	assert.Empty(t, plan.Status.Executions[0].JobRef)
	assert.Equal(t, hibernatorv1alpha1.PhaseSuspended, plan.Status.Phase)
}

func TestUpdateExecutionStatuses_PodStartupTimeoutDefersWhenBothCleanupCallsFail(t *testing.T) {
	base := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	plan := basePlanForState("p", hibernatorv1alpha1.PhaseHibernating)
	plan.Status.CurrentCycleID = "cycle-1"
	plan.Status.CurrentOperation = hibernatorv1alpha1.OperationHibernate
	plan.Status.Executions = []hibernatorv1alpha1.ExecutionStatus{{
		Target:   "db",
		Executor: "rds",
		State:    hibernatorv1alpha1.StateRunning,
	}}

	job := makeCycleJob(plan, "runner-db-transient", "db", "rds", base)
	pod := makeJobPod(job, "runner-db-transient-pod", base, corev1.PodStatus{
		Phase: corev1.PodPending,
		ContainerStatuses: []corev1.ContainerStatus{{
			Name:  "runner",
			State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ContainerCreating"}},
		}},
	})

	c := fake.NewClientBuilder().
		WithScheme(newHandlerScheme()).
		WithObjects(plan, job, pod).
		WithStatusSubresource(&hibernatorv1alpha1.HibernatePlan{}).
		WithInterceptorFuncs(interceptor.Funcs{
			Patch: func(ctx context.Context, cl client.WithWatch, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
				if _, ok := obj.(*batchv1.Job); ok {
					return errors.New("transient apiserver patch failure")
				}
				return cl.Patch(ctx, obj, patch, opts...)
			},
			Delete: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
				if _, ok := obj.(*batchv1.Job); ok {
					return errors.New("transient apiserver delete failure")
				}
				return cl.Delete(ctx, obj, opts...)
			},
		}).
		Build()

	clk := clocktesting.NewFakeClock(base.Add(6 * time.Minute))
	cfg := buildTestConfig(c)
	cfg.Infrastructure.Clock = clk
	st := newState(types.NamespacedName{Name: plan.Name, Namespace: plan.Namespace}, &message.PlanContext{Plan: plan}, cfg)

	st.updateExecutionStatuses(context.Background(), logr.Discard(), plan, []batchv1.Job{*job})

	assert.Equal(t, hibernatorv1alpha1.StateRunning, plan.Status.Executions[0].State,
		"execution must not be marked StateFailed when both stale patch and delete failed")
	assert.Nil(t, plan.Status.Executions[0].FinishedAt)
}

func TestUpdateExecutionStatuses_JobCompleteReplacesStartupWaitingMessage(t *testing.T) {
	base := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	plan := basePlanForState("p", hibernatorv1alpha1.PhaseHibernating)
	plan.Status.CurrentCycleID = "cycle-1"
	plan.Status.CurrentOperation = hibernatorv1alpha1.OperationHibernate
	plan.Status.Executions = []hibernatorv1alpha1.ExecutionStatus{{
		Target:   "db",
		Executor: "rds",
		State:    hibernatorv1alpha1.StateRunning,
		Message:  "Waiting for pod startup (ContainerCreating)",
	}}

	job := makeCycleJob(plan, "runner-db-done", "db", "rds", base)
	job.Status.Active = 0
	job.Status.Succeeded = 1
	job.Status.Conditions = []batchv1.JobCondition{{
		Type:               batchv1.JobComplete,
		Status:             corev1.ConditionTrue,
		LastTransitionTime: metav1.NewTime(base.Add(2 * time.Minute)),
	}}
	pod := makeJobPod(job, "runner-db-done-pod", base, corev1.PodStatus{
		Phase: corev1.PodSucceeded,
		ContainerStatuses: []corev1.ContainerStatus{{
			Name: "runner",
			State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
				ExitCode: 0,
				Reason:   "Completed",
			}},
		}},
	})

	c := newHandlerFakeClient(plan, job, pod)
	st := newHandlerState(plan, c)

	st.updateExecutionStatuses(context.Background(), logr.Discard(), plan, []batchv1.Job{*job})

	assert.Equal(t, hibernatorv1alpha1.StateCompleted, plan.Status.Executions[0].State)
	assert.Equal(t, "Completed shutdown operation", plan.Status.Executions[0].Message)
}

func TestUpdateExecutionStatuses_ZeroPodWithoutStartTimeUsesControllerClockAnchor(t *testing.T) {
	// Simulate apiserver CreationTimestamp 10m behind s.Clock (clock skew or envtest fakeClock).
	apiserverTime := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	controllerTime := apiserverTime.Add(10 * time.Minute)

	plan := basePlanForState("p", hibernatorv1alpha1.PhaseHibernating)
	plan.Status.CurrentCycleID = "cycle-1"
	plan.Status.CurrentOperation = hibernatorv1alpha1.OperationHibernate
	plan.Status.Executions = []hibernatorv1alpha1.ExecutionStatus{{
		Target:   "db",
		Executor: "rds",
		State:    hibernatorv1alpha1.StatePending,
	}}

	job := makeCycleJob(plan, "runner-db-skew", "db", "rds", apiserverTime)
	job.Status.Active = 0
	job.Status.StartTime = nil

	c := newHandlerFakeClient(plan, job)
	clk := clocktesting.NewFakeClock(controllerTime)
	cfg := buildTestConfig(c)
	cfg.Infrastructure.Clock = clk
	st := newState(types.NamespacedName{Name: plan.Name, Namespace: plan.Namespace}, &message.PlanContext{Plan: plan}, cfg)

	// First observation: must NOT fail immediately; stamps StartedAt with controller clock.
	st.updateExecutionStatuses(context.Background(), logr.Discard(), plan, []batchv1.Job{*job})
	assert.Equal(t, hibernatorv1alpha1.StatePending, plan.Status.Executions[0].State)
	require.NotNil(t, plan.Status.Executions[0].StartedAt)
	assert.Equal(t, controllerTime, plan.Status.Executions[0].StartedAt.Time)
	assert.Contains(t, plan.Status.Executions[0].Message, "Waiting for pod startup (PodCreationPending")

	// Advance controller clock past PodStartupTimeout (5m) -> now fails cleanly.
	clk.SetTime(controllerTime.Add(5*time.Minute + time.Second))
	st.updateExecutionStatuses(context.Background(), logr.Discard(), plan, []batchv1.Job{*job})
	assert.Equal(t, hibernatorv1alpha1.StateFailed, plan.Status.Executions[0].State)
	assert.Contains(t, plan.Status.Executions[0].Message, "pod startup timeout (5m0s): PodCreationPending")
}

func TestBuildOperationSummary_FallbackStartTimeWhenExecutionsLackStartedAt(t *testing.T) {
	now := time.Date(2026, 12, 25, 10, 5, 0, 0, time.UTC)
	clk := clocktesting.NewFakeClock(now)
	plan := basePlanForState("p", hibernatorv1alpha1.PhaseHibernating)
	plan.Status.Executions = []hibernatorv1alpha1.ExecutionStatus{{
		Target:   "db",
		Executor: "rds",
		State:    hibernatorv1alpha1.StateFailed,
		Message:  "pod startup timeout (5m0s): PodCreationPending",
	}}

	summary := BuildOperationSummary(clk, plan, hibernatorv1alpha1.OperationHibernate)
	assert.False(t, summary.StartTime.IsZero(), "StartTime must be populated to satisfy CRD required validation")
	assert.Equal(t, now, summary.StartTime.Time)
	assert.False(t, summary.Success)
}
