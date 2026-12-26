//go:build e2e

/*
Copyright 2026 Ardika Saputro.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package tests

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/go-logr/logr"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	hibernatorv1alpha1 "github.com/ardikabs/hibernator/api/v1alpha1"
	runnerstate "github.com/ardikabs/hibernator/cmd/runner/state"
	"github.com/ardikabs/hibernator/internal/api/readiness"
	"github.com/ardikabs/hibernator/internal/restore"
	"github.com/ardikabs/hibernator/internal/wellknown"
	"github.com/ardikabs/hibernator/test/e2e/testutil"
)

var _ = Describe("TargetOverride E2E", func() {
	var (
		plan          *hibernatorv1alpha1.HibernatePlan
		cloudProvider *hibernatorv1alpha1.CloudProvider
		exception     *hibernatorv1alpha1.ScheduleException
	)

	BeforeEach(func() {
		By("Creating mock CloudProvider")
		cloudProvider = &hibernatorv1alpha1.CloudProvider{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "override-aws",
				Namespace: testNamespace,
			},
			Spec: hibernatorv1alpha1.CloudProviderSpec{
				Type: hibernatorv1alpha1.CloudProviderAWS,
				AWS: &hibernatorv1alpha1.AWSConfig{
					AccountId: "123456789012",
					Region:    "us-east-1",
					Auth: hibernatorv1alpha1.AWSAuth{
						ServiceAccount: &hibernatorv1alpha1.ServiceAccountAuth{},
					},
				},
			},
		}
		if err := k8sClient.Create(ctx, cloudProvider); err != nil && !errors.IsAlreadyExists(err) {
			Expect(err).NotTo(HaveOccurred())
		}
	})

	AfterEach(func() {
		By("Cleaning up resources")
		testutil.EnsureDeleted(ctx, k8sClient, exception)
		testutil.EnsureDeleted(ctx, k8sClient, plan)
		testutil.EnsureDeleted(ctx, k8sClient, cloudProvider)
	})

	It("AwakeDisabled: should wake only enabled targets and seed skipped executions", func() {
		baseTime := time.Date(2026, 3, 2, 8, 0, 0, 0, time.UTC) // Monday
		fakeClock.SetTime(baseTime)

		By("Creating HibernatePlan with two noop targets")
		plan, _ = testutil.NewHibernatePlanBuilder("override-awake-test", testNamespace).
			WithSchedule("20:00", "06:00", "MON", "TUE", "WED", "THU", "FRI", "SAT", "SUN").
			WithExecutionStrategy(hibernatorv1alpha1.ExecutionStrategy{
				Type: hibernatorv1alpha1.StrategySequential,
			}).
			WithTarget(
				hibernatorv1alpha1.Target{
					Name: "db-0",
					Type: "noop",
					ConnectorRef: hibernatorv1alpha1.ConnectorRef{
						Kind: "CloudProvider",
						Name: "override-aws",
					},
				},
				hibernatorv1alpha1.Target{
					Name: "db-1",
					Type: "noop",
					ConnectorRef: hibernatorv1alpha1.ConnectorRef{
						Kind: "CloudProvider",
						Name: "override-aws",
					},
				},
			).
			Build()

		Expect(k8sClient.Create(ctx, plan)).To(Succeed())
		testutil.EventuallyPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseActive)

		By("Hibernating both targets (Monday night)")
		fakeClock.SetTime(time.Date(2026, 3, 2, 21, 0, 0, 0, time.UTC))
		testutil.SimulateHibernation(ctx, k8sClient, plan, restoreManager, fakeClock.Now(), "db-0", "db-1")

		By("Creating awake exception disabling db-1")
		exception = testutil.NewScheduleExceptionBuilder("override-awake", testNamespace, plan.Name).
			WithType(hibernatorv1alpha1.ExceptionAwake).
			WithValidity(baseTime.Add(-1*time.Hour), baseTime.Add(48*time.Hour)).
			WithWindows(hibernatorv1alpha1.OffHourWindow{
				Start:      "00:00",
				End:        "23:59",
				DaysOfWeek: []string{"MON", "TUE", "WED", "THU", "FRI", "SAT", "SUN"},
			}).
			WithTargetOverrides(hibernatorv1alpha1.TargetOverride{
				TargetName: "db-1",
				Disabled:   true,
			}).
			Build()

		Expect(k8sClient.Create(ctx, exception)).To(Succeed())
		testutil.EventuallyExceptionState(ctx, k8sClient, exception, hibernatorv1alpha1.ExceptionStateActive)

		By("Triggering wakeup while awake exception is active")
		testutil.TriggerReconcile(ctx, k8sClient, plan)
		testutil.EventuallyPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseWakingUp)

		By("Verifying db-1 is seeded skipped and stays listed")
		Eventually(func() bool {
			_ = k8sClient.Get(ctx, client.ObjectKeyFromObject(plan), plan)
			if len(plan.Status.Executions) != 2 {
				return false
			}
			for _, e := range plan.Status.Executions {
				if e.Target == "db-1" {
					return e.State == hibernatorv1alpha1.StateSkipped &&
						strings.Contains(e.Message, "Skipped: disabled by exception")
				}
			}
			return false
		}).
			WithTimeout(testutil.DefaultTimeout).
			WithPolling(testutil.DefaultInterval).
			Should(BeTrueBecause("db-1 should be seeded skipped"))

		By("Verifying a wakeup Job is created for db-0 only")
		job := testutil.EventuallyJobCreated(ctx, k8sClient, testNamespace, plan.Name, hibernatorv1alpha1.OperationWakeUp, "db-0")
		Expect(job).NotTo(BeNil())

		By("Completing the db-0 wakeup Job")
		testutil.SimulateJobSuccess(ctx, k8sClient, job, fakeClock.Now())
		testutil.EventuallyPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseActive)

		By("Confirming no wakeup Job was ever created for db-1")
		var jl batchv1.JobList
		_ = k8sClient.List(ctx, &jl, client.InNamespace(testNamespace), client.MatchingLabels{
			wellknown.LabelPlan:      plan.Name,
			wellknown.LabelOperation: string(hibernatorv1alpha1.OperationWakeUp),
			wellknown.LabelTarget:    "db-1",
		})
		Expect(jl.Items).To(BeEmpty(), "no wakeup Job must be created for disabled target db-1")
	})

	It("AwakeDisabledOnDAGUpstream: should treat disabled as succeeded and complete", func() {
		baseTime := time.Date(2026, 3, 2, 8, 0, 0, 0, time.UTC) // Monday
		fakeClock.SetTime(baseTime)

		By("Creating DAG HibernatePlan a->b with noop targets")
		plan, _ = testutil.NewHibernatePlanBuilder("override-dag-test", testNamespace).
			WithSchedule("20:00", "06:00", "MON", "TUE", "WED", "THU", "FRI", "SAT", "SUN").
			WithExecutionStrategy(hibernatorv1alpha1.ExecutionStrategy{
				Type: hibernatorv1alpha1.StrategyDAG,
				Dependencies: []hibernatorv1alpha1.Dependency{
					{From: "a", To: "b"},
				},
			}).
			WithTarget(
				hibernatorv1alpha1.Target{
					Name: "a",
					Type: "noop",
					ConnectorRef: hibernatorv1alpha1.ConnectorRef{
						Kind: "CloudProvider",
						Name: "override-aws",
					},
				},
				hibernatorv1alpha1.Target{
					Name: "b",
					Type: "noop",
					ConnectorRef: hibernatorv1alpha1.ConnectorRef{
						Kind: "CloudProvider",
						Name: "override-aws",
					},
				},
			).
			Build()

		Expect(k8sClient.Create(ctx, plan)).To(Succeed())
		testutil.EventuallyPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseActive)

		By("Hibernating both targets (Monday night)")
		fakeClock.SetTime(time.Date(2026, 3, 2, 21, 0, 0, 0, time.UTC))
		testutil.SimulateHibernation(ctx, k8sClient, plan, restoreManager, fakeClock.Now(), "a", "b")

		By("Creating awake exception disabling upstream target a")
		exception = testutil.NewScheduleExceptionBuilder("override-dag", testNamespace, plan.Name).
			WithType(hibernatorv1alpha1.ExceptionAwake).
			WithValidity(baseTime.Add(-1*time.Hour), baseTime.Add(48*time.Hour)).
			WithWindows(hibernatorv1alpha1.OffHourWindow{
				Start:      "00:00",
				End:        "23:59",
				DaysOfWeek: []string{"MON", "TUE", "WED", "THU", "FRI", "SAT", "SUN"},
			}).
			WithTargetOverrides(hibernatorv1alpha1.TargetOverride{
				TargetName: "a",
				Disabled:   true,
			}).
			Build()

		Expect(k8sClient.Create(ctx, exception)).To(Succeed())
		testutil.EventuallyExceptionState(ctx, k8sClient, exception, hibernatorv1alpha1.ExceptionStateActive)

		By("Triggering wakeup while awake exception is active")
		testutil.TriggerReconcile(ctx, k8sClient, plan)
		testutil.EventuallyPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseWakingUp)

		By("Completing the downstream wakeup Job (upstream seeded succeeded)")
		job := testutil.EventuallyJobCreated(ctx, k8sClient, testNamespace, plan.Name, hibernatorv1alpha1.OperationWakeUp, "b")
		testutil.SimulateJobSuccess(ctx, k8sClient, job, fakeClock.Now())

		By("Verifying plan reaches Active (never PhaseError)")
		testutil.EventuallyPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseActive)
	})

	It("AwakeParamsOnStagedNoDisabled: should override specified params, leave others as-is", func() {
		baseTime := time.Date(2026, 3, 2, 8, 0, 0, 0, time.UTC) // Monday
		fakeClock.SetTime(baseTime)

		By("Creating Staged HibernatePlan with base params on all targets")
		plan, _ = testutil.NewHibernatePlanBuilder("override-staged-params", testNamespace).
			WithSchedule("20:00", "06:00", "MON", "TUE", "WED", "THU", "FRI", "SAT", "SUN").
			WithExecutionStrategy(hibernatorv1alpha1.ExecutionStrategy{
				Type: hibernatorv1alpha1.StrategyStaged,
				Stages: []hibernatorv1alpha1.Stage{
					{Name: "stage-a", Parallel: true, Targets: []string{"t0", "t1"}},
					{Name: "stage-b", Parallel: false, Targets: []string{"t2"}},
				},
			}).
			WithTarget(
				stagedNoopTarget("t0", `{"env":"base"}`),
				stagedNoopTarget("t1", `{"env":"base"}`),
				stagedNoopTarget("t2", `{"env":"base"}`),
			).
			Build()

		Expect(k8sClient.Create(ctx, plan)).To(Succeed())
		testutil.EventuallyPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseActive)

		By("Hibernating all targets (Monday night)")
		fakeClock.SetTime(time.Date(2026, 3, 2, 21, 0, 0, 0, time.UTC))
		testutil.SimulateHibernation(ctx, k8sClient, plan, restoreManager, fakeClock.Now(), "t0", "t1", "t2")

		By("Creating awake exception overriding params on t2 only")
		exception = testutil.NewScheduleExceptionBuilder("override-staged-p", testNamespace, plan.Name).
			WithType(hibernatorv1alpha1.ExceptionAwake).
			WithValidity(baseTime.Add(-1*time.Hour), baseTime.Add(48*time.Hour)).
			WithWindows(hibernatorv1alpha1.OffHourWindow{
				Start:      "00:00",
				End:        "23:59",
				DaysOfWeek: []string{"MON", "TUE", "WED", "THU", "FRI", "SAT", "SUN"},
			}).
			WithTargetOverrides(hibernatorv1alpha1.TargetOverride{
				TargetName: "t2",
				Parameters: &hibernatorv1alpha1.Parameters{Raw: []byte(`{"env":"weekend"}`)},
			}).
			Build()

		Expect(k8sClient.Create(ctx, exception)).To(Succeed())
		testutil.EventuallyExceptionState(ctx, k8sClient, exception, hibernatorv1alpha1.ExceptionStateActive)

		By("Triggering wakeup while awake exception is active (wakeup runs stages reversed: t2 first)")
		testutil.TriggerReconcile(ctx, k8sClient, plan)
		testutil.EventuallyPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseWakingUp)

		By("Verifying overridden params on the first-stage Job")
		jobT2 := testutil.EventuallyJobCreated(ctx, k8sClient, testNamespace, plan.Name, hibernatorv1alpha1.OperationWakeUp, "t2")
		assertJobParams([]*batchv1.Job{jobT2}, "t2", `{"env":"weekend"}`)
		testutil.SimulateJobSuccess(ctx, k8sClient, jobT2, fakeClock.Now())

		By("Verifying as-is params on the second-stage Jobs")
		jobs := testutil.EventuallyMultiJobsCreated(ctx, k8sClient, testNamespace, plan.Name, hibernatorv1alpha1.OperationWakeUp, "t0", "t1")
		Expect(jobs).To(HaveLen(2))
		assertJobParams(jobs, "t0", `{"env":"base"}`)
		assertJobParams(jobs, "t1", `{"env":"base"}`)

		By("Completing all wakeup Jobs")
		for _, j := range jobs {
			testutil.SimulateJobSuccess(ctx, k8sClient, j, fakeClock.Now())
		}
		testutil.EventuallyPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseActive)
	})

	It("AwakeDisabledOnStaged: should skip disabled in stage and keep others as-is", func() {
		baseTime := time.Date(2026, 3, 2, 8, 0, 0, 0, time.UTC) // Monday
		fakeClock.SetTime(baseTime)

		By("Creating Staged HibernatePlan with base params on all targets")
		plan, _ = testutil.NewHibernatePlanBuilder("override-staged-dis", testNamespace).
			WithSchedule("20:00", "06:00", "MON", "TUE", "WED", "THU", "FRI", "SAT", "SUN").
			WithExecutionStrategy(hibernatorv1alpha1.ExecutionStrategy{
				Type: hibernatorv1alpha1.StrategyStaged,
				Stages: []hibernatorv1alpha1.Stage{
					{Name: "stage-a", Parallel: true, Targets: []string{"t0", "t1"}},
					{Name: "stage-b", Parallel: false, Targets: []string{"t2"}},
				},
			}).
			WithTarget(
				stagedNoopTarget("t0", `{"env":"base"}`),
				stagedNoopTarget("t1", `{"env":"base"}`),
				stagedNoopTarget("t2", `{"env":"base"}`),
			).
			Build()

		Expect(k8sClient.Create(ctx, plan)).To(Succeed())
		testutil.EventuallyPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseActive)

		By("Hibernating all targets (Monday night)")
		fakeClock.SetTime(time.Date(2026, 3, 2, 21, 0, 0, 0, time.UTC))
		testutil.SimulateHibernation(ctx, k8sClient, plan, restoreManager, fakeClock.Now(), "t0", "t1", "t2")

		By("Creating awake exception disabling t1 and overriding params on t2")
		exception = testutil.NewScheduleExceptionBuilder("override-staged-d", testNamespace, plan.Name).
			WithType(hibernatorv1alpha1.ExceptionAwake).
			WithValidity(baseTime.Add(-1*time.Hour), baseTime.Add(48*time.Hour)).
			WithWindows(hibernatorv1alpha1.OffHourWindow{
				Start:      "00:00",
				End:        "23:59",
				DaysOfWeek: []string{"MON", "TUE", "WED", "THU", "FRI", "SAT", "SUN"},
			}).
			WithTargetOverrides(
				hibernatorv1alpha1.TargetOverride{TargetName: "t1", Disabled: true},
				hibernatorv1alpha1.TargetOverride{
					TargetName: "t2",
					Parameters: &hibernatorv1alpha1.Parameters{Raw: []byte(`{"env":"weekend"}`)},
				},
			).
			Build()

		Expect(k8sClient.Create(ctx, exception)).To(Succeed())
		testutil.EventuallyExceptionState(ctx, k8sClient, exception, hibernatorv1alpha1.ExceptionStateActive)

		By("Triggering wakeup while awake exception is active (wakeup runs stages reversed: t2 first)")
		testutil.TriggerReconcile(ctx, k8sClient, plan)
		testutil.EventuallyPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseWakingUp)

		By("Verifying overridden params on the first-stage Job")
		jobT2 := testutil.EventuallyJobCreated(ctx, k8sClient, testNamespace, plan.Name, hibernatorv1alpha1.OperationWakeUp, "t2")
		assertJobParams([]*batchv1.Job{jobT2}, "t2", `{"env":"weekend"}`)
		testutil.SimulateJobSuccess(ctx, k8sClient, jobT2, fakeClock.Now())

		By("Verifying t1 seeded skipped while t0 runs with as-is params")
		jobT0 := testutil.EventuallyJobCreated(ctx, k8sClient, testNamespace, plan.Name, hibernatorv1alpha1.OperationWakeUp, "t0")
		assertJobParams([]*batchv1.Job{jobT0}, "t0", `{"env":"base"}`)
		testutil.SimulateJobSuccess(ctx, k8sClient, jobT0, fakeClock.Now())
		testutil.EventuallyPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseActive)

		By("Confirming no wakeup Job was ever created for t1")
		var jl batchv1.JobList
		_ = k8sClient.List(ctx, &jl, client.InNamespace(testNamespace), client.MatchingLabels{
			wellknown.LabelPlan:      plan.Name,
			wellknown.LabelOperation: string(hibernatorv1alpha1.OperationWakeUp),
			wellknown.LabelTarget:    "t1",
		})
		Expect(jl.Items).To(BeEmpty(), "no wakeup Job must be created for disabled target t1")
	})

	It("ReplaceDisabledAndParams: should skip disabled target and apply params override on replace-triggered hibernate", func() {
		baseTime := time.Date(2026, 3, 2, 8, 0, 0, 0, time.UTC) // Monday
		fakeClock.SetTime(baseTime)

		By("Creating HibernatePlan with base params on two targets")
		plan, _ = testutil.NewHibernatePlanBuilder("override-replace-test", testNamespace).
			WithSchedule("20:00", "06:00", "MON", "TUE", "WED", "THU", "FRI", "SAT", "SUN").
			WithExecutionStrategy(hibernatorv1alpha1.ExecutionStrategy{
				Type: hibernatorv1alpha1.StrategySequential,
			}).
			WithTarget(
				stagedNoopTarget("db-0", `{"env":"base"}`),
				stagedNoopTarget("db-1", `{"env":"base"}`),
			).
			Build()

		Expect(k8sClient.Create(ctx, plan)).To(Succeed())
		testutil.EventuallyPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseActive)

		By("Creating replace exception with replacement window plus target overrides")
		exception = testutil.NewScheduleExceptionBuilder("override-replace", testNamespace, plan.Name).
			WithType(hibernatorv1alpha1.ExceptionReplace).
			WithValidity(baseTime.Add(-1*time.Hour), baseTime.Add(48*time.Hour)).
			WithWindows(hibernatorv1alpha1.OffHourWindow{
				Start:      "06:00",
				End:        "22:00",
				DaysOfWeek: []string{"MON", "TUE", "WED", "THU", "FRI", "SAT", "SUN"},
			}).
			WithTargetOverrides(
				hibernatorv1alpha1.TargetOverride{TargetName: "db-1", Disabled: true},
				hibernatorv1alpha1.TargetOverride{
					TargetName: "db-0",
					Parameters: &hibernatorv1alpha1.Parameters{Raw: []byte(`{"env":"event"}`)},
				},
			).
			Build()

		Expect(k8sClient.Create(ctx, exception)).To(Succeed())
		testutil.EventuallyExceptionState(ctx, k8sClient, exception, hibernatorv1alpha1.ExceptionStateActive)

		By("Advancing clock into replacement window to trigger hibernation")
		fakeClock.SetTime(time.Date(2026, 3, 2, 10, 0, 0, 0, time.UTC))
		testutil.TriggerReconcile(ctx, k8sClient, plan)
		testutil.TriggerReconcile(ctx, k8sClient, exception)
		testutil.EventuallyPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseHibernating)

		By("Verifying db-1 is seeded skipped and stays listed")
		Eventually(func() bool {
			_ = k8sClient.Get(ctx, client.ObjectKeyFromObject(plan), plan)
			if len(plan.Status.Executions) != 2 {
				return false
			}
			for _, e := range plan.Status.Executions {
				if e.Target == "db-1" {
					return e.State == hibernatorv1alpha1.StateSkipped &&
						strings.Contains(e.Message, "Skipped: disabled by exception")
				}
			}
			return false
		}).
			WithTimeout(testutil.DefaultTimeout).
			WithPolling(testutil.DefaultInterval).
			Should(BeTrueBecause("db-1 should be seeded skipped"))

		By("Verifying hibernate Job for db-0 carries overridden params")
		job := testutil.EventuallyJobCreated(ctx, k8sClient, testNamespace, plan.Name, hibernatorv1alpha1.OperationHibernate, "db-0")
		Expect(job).NotTo(BeNil())
		assertJobParams([]*batchv1.Job{job}, "db-0", `{"env":"event"}`)

		By("Completing hibernate and verifying Hibernated")
		testutil.SimulateJobSuccess(ctx, k8sClient, job, fakeClock.Now())
		testutil.EventuallyPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseHibernated)

		By("Confirming no hibernate Job was ever created for db-1")
		var jl batchv1.JobList
		_ = k8sClient.List(ctx, &jl, client.InNamespace(testNamespace), client.MatchingLabels{
			wellknown.LabelPlan:      plan.Name,
			wellknown.LabelOperation: string(hibernatorv1alpha1.OperationHibernate),
			wellknown.LabelTarget:    "db-1",
		})
		Expect(jl.Items).To(BeEmpty(), "no hibernate Job must be created for disabled target db-1")
	})

	It("AwakePartialEC2ParamOverride_PreservesBaselineAndWakesAllAfterExpiry", func() {
		// 1. Base schedule: 20:00–07:00 MON-FRI targeting all 5 EC2 instances (i-01..i-05).
		baseParams := `{"selector":{"tags":{"env":"dev"}}}`
		partialParams := `{"selector":{"instanceIds":["i-01","i-02"]}}`
		allInstances := []string{"i-01", "i-02", "i-03", "i-04", "i-05"}

		wedMorning := time.Date(2026, 3, 4, 10, 0, 0, 0, time.UTC) // Wednesday
		fakeClock.SetTime(wedMorning)

		By("Creating HibernatePlan with base schedule targeting all 5 EC2 instances")
		plan, _ = testutil.NewHibernatePlanBuilder("override-ec2-partial", testNamespace).
			WithSchedule("20:00", "07:00", "MON", "TUE", "WED", "THU", "FRI").
			WithExecutionStrategy(hibernatorv1alpha1.ExecutionStrategy{
				Type: hibernatorv1alpha1.StrategySequential,
			}).
			WithTarget(hibernatorv1alpha1.Target{
				Name: "ec2-fleet",
				Type: "ec2",
				ConnectorRef: hibernatorv1alpha1.ConnectorRef{
					Kind: "CloudProvider",
					Name: "override-aws",
				},
				Parameters: &hibernatorv1alpha1.Parameters{Raw: []byte(baseParams)},
			}).
			Build()

		Expect(k8sClient.Create(ctx, plan)).To(Succeed())
		testutil.EventuallyPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseActive)

		By("Step 1: Hibernating all 5 EC2 instances under base schedule (Wed 21:00 UTC)")
		fakeClock.SetTime(time.Date(2026, 3, 4, 21, 0, 0, 0, time.UTC))
		testutil.TriggerReconcile(ctx, k8sClient, plan)
		testutil.EventuallyPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseHibernating)

		hibJob1 := testutil.EventuallyJobCreated(ctx, k8sClient, testNamespace, plan.Name, hibernatorv1alpha1.OperationHibernate, "ec2-fleet")
		assertJobParams([]*batchv1.Job{hibJob1}, "ec2-fleet", baseParams)
		assertJobEnvAbsent(hibJob1, "HIBERNATOR_PARTIAL_WAKEUP")

		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(plan), plan)).To(Succeed())
		baseCycleID := plan.Status.CurrentCycleID
		Expect(baseCycleID).NotTo(BeEmpty())

		Expect(restoreManager.SaveState(ctx, testNamespace, plan.Name, "ec2-fleet", &restore.Data{
			Target:    "ec2-fleet",
			Executor:  "ec2",
			Version:   1,
			IsLive:    true,
			CreatedAt: metav1.NewTime(fakeClock.Now()),
			State: map[string]any{
				"i-01": map[string]any{"instanceId": "i-01", "wasRunning": true},
				"i-02": map[string]any{"instanceId": "i-02", "wasRunning": true},
				"i-03": map[string]any{"instanceId": "i-03", "wasRunning": true},
				"i-04": map[string]any{"instanceId": "i-04", "wasRunning": true},
				"i-05": map[string]any{"instanceId": "i-05", "wasRunning": true},
			},
		}, 3, baseCycleID)).To(Succeed())
		testutil.SimulateJobSuccess(ctx, k8sClient, hibJob1, fakeClock.Now())
		testutil.EventuallyPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseHibernated)

		By("Step 2: Adding ScheduleException (awake) to wake only 2 of 5 EC2 instances (Thu 02:00–02:45 UTC)")
		exception = testutil.NewScheduleExceptionBuilder("override-ec2-awake", testNamespace, plan.Name).
			WithType(hibernatorv1alpha1.ExceptionAwake).
			WithValidity(
				time.Date(2026, 3, 5, 1, 0, 0, 0, time.UTC),
				time.Date(2026, 3, 5, 3, 0, 0, 0, time.UTC),
			).
			WithWindows(hibernatorv1alpha1.OffHourWindow{
				Start:      "02:00",
				End:        "02:45",
				DaysOfWeek: []string{"THU"},
			}).
			WithTargetOverrides(hibernatorv1alpha1.TargetOverride{
				TargetName: "ec2-fleet",
				Parameters: &hibernatorv1alpha1.Parameters{Raw: []byte(partialParams)},
			}).
			Build()

		Expect(k8sClient.Create(ctx, exception)).To(Succeed())

		fakeClock.SetTime(time.Date(2026, 3, 5, 2, 0, 0, 0, time.UTC))
		testutil.TriggerReconcile(ctx, k8sClient, exception)
		testutil.EventuallyExceptionState(ctx, k8sClient, exception, hibernatorv1alpha1.ExceptionStateActive)

		testutil.TriggerReconcile(ctx, k8sClient, plan)
		testutil.EventuallyPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseWakingUp)

		wakeJobPartial := testutil.EventuallyJobCreated(ctx, k8sClient, testNamespace, plan.Name, hibernatorv1alpha1.OperationWakeUp, "ec2-fleet")
		assertJobParams([]*batchv1.Job{wakeJobPartial}, "ec2-fleet", partialParams)
		assertJobEnvEquals(wakeJobPartial, "HIBERNATOR_PARTIAL_WAKEUP", "true")

		// Runner skips MarkTargetRestored when HIBERNATOR_PARTIAL_WAKEUP=true so
		// the 3 still-stopped EC2 instances stay live and locked to baseCycleID.
		testutil.SimulateJobSuccess(ctx, k8sClient, wakeJobPartial, fakeClock.Now())
		testutil.EventuallyPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseActive)

		partialData, err := restoreManager.Load(ctx, testNamespace, plan.Name, "ec2-fleet")
		Expect(err).NotTo(HaveOccurred())
		Expect(partialData.IsLive).To(BeTrue(), "partial wakeup must keep restore data live")
		Expect(partialData.CycleID).To(Equal(baseCycleID), "partial wakeup must keep cycle locked")

		By("Step 3: Awake window ends (Thu 02:47 UTC) — the 2 awake EC2 re-hibernate back to base")
		fakeClock.SetTime(time.Date(2026, 3, 5, 2, 47, 0, 0, time.UTC))
		testutil.TriggerReconcile(ctx, k8sClient, plan)
		testutil.EventuallyPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseHibernating)

		hibJob2 := testutil.EventuallyJobCreated(ctx, k8sClient, testNamespace, plan.Name, hibernatorv1alpha1.OperationHibernate, "ec2-fleet")
		assertJobParams([]*batchv1.Job{hibJob2}, "ec2-fleet", baseParams)
		assertJobEnvAbsent(hibJob2, "HIBERNATOR_PARTIAL_WAKEUP")

		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(plan), plan)).To(Succeed())
		Expect(plan.Status.CurrentCycleID).To(Equal(baseCycleID), "re-hibernation must reuse baseCycleID to preserve stopped EC2 state")

		// Runner observes i-01..i-02 running and i-03..i-05 already stopped from Step 1.
		Expect(restoreManager.SaveState(ctx, testNamespace, plan.Name, "ec2-fleet", &restore.Data{
			Target:    "ec2-fleet",
			Executor:  "ec2",
			Version:   1,
			IsLive:    true,
			CreatedAt: metav1.NewTime(fakeClock.Now()),
			State: map[string]any{
				"i-01": map[string]any{"instanceId": "i-01", "wasRunning": true},
				"i-02": map[string]any{"instanceId": "i-02", "wasRunning": true},
				"i-03": map[string]any{"instanceId": "i-03", "wasRunning": false},
				"i-04": map[string]any{"instanceId": "i-04", "wasRunning": false},
				"i-05": map[string]any{"instanceId": "i-05", "wasRunning": false},
			},
		}, 3, plan.Status.CurrentCycleID)).To(Succeed())
		testutil.SimulateJobSuccess(ctx, k8sClient, hibJob2, fakeClock.Now())
		testutil.EventuallyPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseHibernated)

		By("Verifying all 5 EC2 instances are preserved and readiness reports Ready")
		var cm corev1.ConfigMap
		Expect(k8sClient.Get(ctx, types.NamespacedName{
			Namespace: testNamespace,
			Name:      restore.GetRestoreConfigMap(plan.Name),
		}, &cm)).To(Succeed())
		Expect(cm.Annotations).NotTo(HaveKey(wellknown.AnnotationRestoredPrefix + "ec2-fleet"))

		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(plan), plan)).To(Succeed())
		summary := readiness.Summarize(plan, &cm)
		Expect(summary.Status).To(Equal(readiness.StatusReady))
		Expect(summary.Targets).To(HaveLen(1))
		Expect(summary.Targets[0].Status).To(Equal(readiness.StatusReady))

		rehibData, err := restoreManager.Load(ctx, testNamespace, plan.Name, "ec2-fleet")
		Expect(err).NotTo(HaveOccurred())
		Expect(rehibData.IsLive).To(BeTrue())
		Expect(rehibData.CycleID).To(Equal(baseCycleID))
		for _, id := range allInstances {
			st, ok := rehibData.State[id].(map[string]any)
			Expect(ok).To(BeTrue(), "instance %s must exist in restore data", id)
			Expect(st["wasRunning"]).To(Equal(true), "instance %s must preserve wasRunning=true", id)
			Expect(rehibData.Status[id].StaleCount).To(Equal(0), "instance %s must not be stale", id)
		}

		By("Step 4: ScheduleException expires (Thu 03:05 UTC), next base wakeup (Thu 07:05 UTC) wakes all 5 EC2")
		fakeClock.SetTime(time.Date(2026, 3, 5, 3, 5, 0, 0, time.UTC))
		testutil.TriggerReconcile(ctx, k8sClient, exception)
		testutil.EventuallyExceptionState(ctx, k8sClient, exception, hibernatorv1alpha1.ExceptionStateExpired)

		fakeClock.SetTime(time.Date(2026, 3, 5, 7, 5, 0, 0, time.UTC))
		testutil.TriggerReconcile(ctx, k8sClient, plan)
		testutil.EventuallyPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseWakingUp)

		wakeJobFull := testutil.EventuallyJobCreated(ctx, k8sClient, testNamespace, plan.Name, hibernatorv1alpha1.OperationWakeUp, "ec2-fleet")
		assertJobParams([]*batchv1.Job{wakeJobFull}, "ec2-fleet", baseParams)
		assertJobEnvAbsent(wakeJobFull, "HIBERNATOR_PARTIAL_WAKEUP")

		// Verify the runner's LoadRestoreData sees all 5 EC2 instances eligible for wakeup.
		loadedRD, found, err := runnerstate.LoadRestoreData(ctx, restoreManager, logr.Discard(), testNamespace, plan.Name, "ec2-fleet")
		Expect(err).NotTo(HaveOccurred())
		Expect(found).To(BeTrue())
		Expect(loadedRD.IsLive).To(BeTrue())
		Expect(loadedRD.Data).To(HaveLen(5))
		for _, id := range allInstances {
			raw, exists := loadedRD.Data[id]
			Expect(exists).To(BeTrue(), "instance %s must be loaded for full wakeup", id)
			var inst struct {
				WasRunning bool `json:"wasRunning"`
			}
			Expect(json.Unmarshal(raw, &inst)).To(Succeed())
			Expect(inst.WasRunning).To(BeTrue(), "instance %s must wake up", id)
		}

		// Normal full wakeup marks target restored; postWakeupCleanup unlocks restore data.
		Expect(restoreManager.MarkTargetRestored(ctx, testNamespace, plan.Name, "ec2-fleet")).To(Succeed())
		testutil.SimulateJobSuccess(ctx, k8sClient, wakeJobFull, fakeClock.Now())
		testutil.EventuallyPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseActive)

		Eventually(func() bool {
			rd, err := restoreManager.Load(ctx, testNamespace, plan.Name, "ec2-fleet")
			if err != nil || rd == nil {
				return false
			}
			var updatedCM corev1.ConfigMap
			if err := k8sClient.Get(ctx, types.NamespacedName{
				Namespace: testNamespace,
				Name:      restore.GetRestoreConfigMap(plan.Name),
			}, &updatedCM); err != nil {
				return false
			}
			_, annotated := updatedCM.Annotations[wellknown.AnnotationRestoredPrefix+"ec2-fleet"]
			return !rd.IsLive && rd.CycleID == "" && !annotated
		}).
			WithTimeout(testutil.DefaultTimeout).
			WithPolling(testutil.DefaultInterval).
			Should(BeTrueBecause("full wakeup must unlock restore data and clear restored annotations"))

		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(plan), plan)).To(Succeed())
		Expect(k8sClient.Get(ctx, types.NamespacedName{
			Namespace: testNamespace,
			Name:      restore.GetRestoreConfigMap(plan.Name),
		}, &cm)).To(Succeed())
		finalSummary := readiness.Summarize(plan, &cm)
		Expect(finalSummary.Status).To(Equal(readiness.StatusRestored))
		Expect(finalSummary.Targets[0].Message).To(ContainSubstring("previous wakeup"))
	})

	It("AwakeDisabled_RehibernationClearsStaleRestoredStatus", func() {
		// Reproduces the 4-target plan where 3 targets are disabled in an awake
		// exception, 1 target wakes (MarkTargetRestored sets restored-t1), and then
		// the next hibernation clears the stale annotation so readiness shows Ready.
		wedMorning := time.Date(2026, 3, 4, 10, 0, 0, 0, time.UTC)
		fakeClock.SetTime(wedMorning)

		targetNames := []string{"t1", "t2", "t3", "t4"}
		plan, _ = testutil.NewHibernatePlanBuilder("override-disabled-readiness", testNamespace).
			WithSchedule("20:00", "07:00", "MON", "TUE", "WED", "THU", "FRI").
			WithExecutionStrategy(hibernatorv1alpha1.ExecutionStrategy{
				Type: hibernatorv1alpha1.StrategySequential,
			}).
			WithTarget(
				stagedNoopTarget("t1", `{"env":"base"}`),
				stagedNoopTarget("t2", `{"env":"base"}`),
				stagedNoopTarget("t3", `{"env":"base"}`),
				stagedNoopTarget("t4", `{"env":"base"}`),
			).
			Build()

		Expect(k8sClient.Create(ctx, plan)).To(Succeed())
		testutil.EventuallyPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseActive)

		By("Hibernating all 4 targets under base schedule (Wed 21:00 UTC)")
		fakeClock.SetTime(time.Date(2026, 3, 4, 21, 0, 0, 0, time.UTC))
		testutil.TriggerReconcile(ctx, k8sClient, plan)
		testutil.EventuallyPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseHibernating)
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(plan), plan)).To(Succeed())
		baseCycleID := plan.Status.CurrentCycleID
		for _, name := range targetNames {
			j := testutil.EventuallyJobCreated(ctx, k8sClient, testNamespace, plan.Name, hibernatorv1alpha1.OperationHibernate, name)
			Expect(restoreManager.SaveState(ctx, testNamespace, plan.Name, name, &restore.Data{
				Target:    name,
				Executor:  "noop",
				Version:   1,
				IsLive:    true,
				CreatedAt: metav1.NewTime(fakeClock.Now()),
				State:     map[string]any{"res-1": map[string]any{"wasRunning": true}},
			}, 3, baseCycleID)).To(Succeed())
			testutil.SimulateJobSuccess(ctx, k8sClient, j, fakeClock.Now())
		}
		testutil.EventuallyPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseHibernated)

		By("Waking only t1 via awake exception disabling t2, t3, t4 (Thu 02:00–02:45 UTC)")
		exception = testutil.NewScheduleExceptionBuilder("override-disabled-3of4", testNamespace, plan.Name).
			WithType(hibernatorv1alpha1.ExceptionAwake).
			WithValidity(
				time.Date(2026, 3, 5, 1, 0, 0, 0, time.UTC),
				time.Date(2026, 3, 5, 3, 0, 0, 0, time.UTC),
			).
			WithWindows(hibernatorv1alpha1.OffHourWindow{
				Start:      "02:00",
				End:        "02:45",
				DaysOfWeek: []string{"THU"},
			}).
			WithTargetOverrides(
				hibernatorv1alpha1.TargetOverride{TargetName: "t2", Disabled: true},
				hibernatorv1alpha1.TargetOverride{TargetName: "t3", Disabled: true},
				hibernatorv1alpha1.TargetOverride{TargetName: "t4", Disabled: true},
			).
			Build()

		Expect(k8sClient.Create(ctx, exception)).To(Succeed())
		fakeClock.SetTime(time.Date(2026, 3, 5, 2, 0, 0, 0, time.UTC))
		testutil.TriggerReconcile(ctx, k8sClient, exception)
		testutil.EventuallyExceptionState(ctx, k8sClient, exception, hibernatorv1alpha1.ExceptionStateActive)

		testutil.TriggerReconcile(ctx, k8sClient, plan)
		testutil.EventuallyPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseWakingUp)

		wakeT1 := testutil.EventuallyJobCreated(ctx, k8sClient, testNamespace, plan.Name, hibernatorv1alpha1.OperationWakeUp, "t1")
		assertJobEnvAbsent(wakeT1, "HIBERNATOR_PARTIAL_WAKEUP")
		Expect(restoreManager.MarkTargetRestored(ctx, testNamespace, plan.Name, "t1")).To(Succeed())
		testutil.SimulateJobSuccess(ctx, k8sClient, wakeT1, fakeClock.Now())
		testutil.EventuallyPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseActive)

		By("Confirming t1 is Restored (previous wakeup) while t2..t4 stay Ready during the awake window")
		var cm corev1.ConfigMap
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(plan), plan)).To(Succeed())
		Expect(k8sClient.Get(ctx, types.NamespacedName{
			Namespace: testNamespace,
			Name:      restore.GetRestoreConfigMap(plan.Name),
		}, &cm)).To(Succeed())
		Expect(cm.Annotations[wellknown.AnnotationRestoredPrefix+"t1"]).To(Equal("true"))
		awakeSummary := readiness.Summarize(plan, &cm)
		Expect(awakeSummary.Targets[0].Status).To(Equal(readiness.StatusRestored))
		Expect(awakeSummary.Targets[0].Message).To(ContainSubstring("previous wakeup"))
		Expect(awakeSummary.Targets[1].Status).To(Equal(readiness.StatusReady))

		By("Re-hibernating after the awake window ends (Thu 02:47 UTC)")
		fakeClock.SetTime(time.Date(2026, 3, 5, 2, 47, 0, 0, time.UTC))
		testutil.TriggerReconcile(ctx, k8sClient, plan)
		testutil.EventuallyPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseHibernating)
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(plan), plan)).To(Succeed())
		Expect(plan.Status.CurrentCycleID).To(Equal(baseCycleID))
		for _, name := range targetNames {
			j := testutil.EventuallyJobCreated(ctx, k8sClient, testNamespace, plan.Name, hibernatorv1alpha1.OperationHibernate, name)
			wasRunning := name == "t1"
			Expect(restoreManager.SaveState(ctx, testNamespace, plan.Name, name, &restore.Data{
				Target:    name,
				Executor:  "noop",
				Version:   1,
				IsLive:    true,
				CreatedAt: metav1.NewTime(fakeClock.Now()),
				State:     map[string]any{"res-1": map[string]any{"wasRunning": wasRunning}},
			}, 3, plan.Status.CurrentCycleID)).To(Succeed())
			testutil.SimulateJobSuccess(ctx, k8sClient, j, fakeClock.Now())
		}
		testutil.EventuallyPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseHibernated)

		By("Verifying stale restored-t1 annotation is cleared and readiness reports Ready for all 4 targets")
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(plan), plan)).To(Succeed())
		Expect(k8sClient.Get(ctx, types.NamespacedName{
			Namespace: testNamespace,
			Name:      restore.GetRestoreConfigMap(plan.Name),
		}, &cm)).To(Succeed())
		Expect(cm.Annotations).NotTo(HaveKey(wellknown.AnnotationRestoredPrefix + "t1"))

		hibSummary := readiness.Summarize(plan, &cm)
		Expect(hibSummary.Status).To(Equal(readiness.StatusReady))
		for _, tr := range hibSummary.Targets {
			Expect(tr.Status).To(Equal(readiness.StatusReady), "target %s should be Ready after re-hibernation", tr.Target)
		}
	})
})

// stagedNoopTarget builds a noop target with explicit raw params for params assertions.
func stagedNoopTarget(name, paramsJSON string) hibernatorv1alpha1.Target {
	return hibernatorv1alpha1.Target{
		Name: name,
		Type: "noop",
		ConnectorRef: hibernatorv1alpha1.ConnectorRef{
			Kind: "CloudProvider",
			Name: "override-aws",
		},
		Parameters: &hibernatorv1alpha1.Parameters{Raw: []byte(paramsJSON)},
	}
}

// assertJobParams finds the runner Job for target and asserts its
// HIBERNATOR_TARGET_PARAMS env equals wantJSON.
func assertJobParams(jobs []*batchv1.Job, target, wantJSON string) {
	for _, j := range jobs {
		if j.Labels[wellknown.LabelTarget] != target {
			continue
		}
		for _, c := range j.Spec.Template.Spec.Containers {
			for _, e := range c.Env {
				if e.Name == "HIBERNATOR_TARGET_PARAMS" {
					Expect(e.Value).To(Equal(wantJSON), "params for target %q", target)
					return
				}
			}
		}
		Fail("HIBERNATOR_TARGET_PARAMS env not found for target " + target)
	}
	Fail("no Job found for target " + target)
}

func assertJobEnvEquals(job *batchv1.Job, name, want string) {
	for _, c := range job.Spec.Template.Spec.Containers {
		for _, e := range c.Env {
			if e.Name == name {
				Expect(e.Value).To(Equal(want), "env %s on job %s", name, job.Name)
				return
			}
		}
	}
	Fail("env " + name + " not found on job " + job.Name)
}

func assertJobEnvAbsent(job *batchv1.Job, name string) {
	for _, c := range job.Spec.Template.Spec.Containers {
		for _, e := range c.Env {
			if e.Name == name {
				Fail("unexpected env " + name + "=" + e.Value + " on job " + job.Name)
			}
		}
	}
}
