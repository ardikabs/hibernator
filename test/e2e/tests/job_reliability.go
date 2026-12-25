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
	"slices"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	hibernatorv1alpha1 "github.com/ardikabs/hibernator/api/v1alpha1"
	"github.com/ardikabs/hibernator/internal/wellknown"
	"github.com/ardikabs/hibernator/test/e2e/testutil"
)

// offHoursAround returns a 4-hour UTC off-hours window centered on t so tests
// remain inside the hibernation window at any time of day (including midnight).
func offHoursAround(t time.Time) (start, end string) {
	utc := t.UTC()
	return utc.Add(-2 * time.Hour).Format("15:04"), utc.Add(2 * time.Hour).Format("15:04")
}

var _ = Describe("Runner Job Reliability E2E", func() {
	var (
		plan          *hibernatorv1alpha1.HibernatePlan
		cloudProvider *hibernatorv1alpha1.CloudProvider
	)

	BeforeEach(func() {
		By("Creating mock CloudProvider")
		cloudProvider = &hibernatorv1alpha1.CloudProvider{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "job-reliability-aws",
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
		By("Cleaning up plan, pods, and provider")
		if plan != nil && plan.Name != "" {
			var podList corev1.PodList
			if err := k8sClient.List(ctx, &podList,
				client.InNamespace(testNamespace),
				client.MatchingLabels{wellknown.LabelPlan: plan.Name},
			); err == nil {
				for i := range podList.Items {
					_ = k8sClient.Delete(ctx, &podList.Items[i])
				}
			}
		}
		testutil.EnsureDeleted(ctx, k8sClient, plan)
		testutil.EnsureDeleted(ctx, k8sClient, cloudProvider)
		plan = nil
	})

	It("ContainerCreatingTimeoutStrict: should surface waiting diagnostic, fail after startup timeout, delete stuck Job, and enter PhaseError", func() {
		// Align fakeClock with wall-clock time so envtest's Pod CreationTimestamp matches.
		baseTime := time.Now().UTC().Truncate(time.Second)
		fakeClock.SetTime(baseTime)
		winStart, winEnd := offHoursAround(baseTime)

		By("Creating Strict HibernatePlan with Retries=0 and active off-hours window")
		plan, _ = testutil.NewHibernatePlanBuilder("job-rel-strict-stuck", testNamespace).
			WithSchedule(winStart, winEnd, "MON", "TUE", "WED", "THU", "FRI", "SAT", "SUN").
			WithExecutionStrategy(hibernatorv1alpha1.ExecutionStrategy{
				Type: hibernatorv1alpha1.StrategySequential,
			}).
			WithBehavior(hibernatorv1alpha1.Behavior{
				Mode:    hibernatorv1alpha1.BehaviorStrict,
				Retries: ptr.To(int32(0)),
			}).
			WithTarget(hibernatorv1alpha1.Target{
				Name: "database",
				Type: "noop",
				ConnectorRef: hibernatorv1alpha1.ConnectorRef{
					Kind: "CloudProvider",
					Name: "job-reliability-aws",
				},
			}).
			Build()

		Expect(k8sClient.Create(ctx, plan)).To(Succeed())

		By("Verifying plan enters Hibernating and creates runner Job with ActiveDeadlineSeconds and --timeout")
		testutil.EventuallyPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseHibernating)
		job := testutil.EventuallyJobCreated(ctx, k8sClient, testNamespace, plan.Name, hibernatorv1alpha1.OperationHibernate, "database")
		Expect(job.Spec.ActiveDeadlineSeconds).NotTo(BeNil())
		Expect(*job.Spec.ActiveDeadlineSeconds).To(Equal(int64(wellknown.DefaultJobActiveDeadline.Seconds())))
		Expect(job.Spec.Template.Spec.Containers).NotTo(BeEmpty())
		Expect(slices.Contains(job.Spec.Template.Spec.Containers[0].Args, "--timeout")).To(BeTrue())

		By("Simulating runner Pod stuck in ContainerCreating")
		pod := testutil.SimulateJobPodWaiting(ctx, k8sClient, job, "ContainerCreating", `MountVolume.SetUp failed for volume "stream-token"`)

		By("Advancing clock within startup grace (1m < 5m) and verifying live waiting diagnostic")
		fakeClock.SetTime(pod.CreationTimestamp.Time.Add(1 * time.Minute))
		Eventually(func() string {
			testutil.TriggerReconcile(ctx, k8sClient, plan)
			_ = k8sClient.Get(ctx, client.ObjectKeyFromObject(plan), plan)
			if len(plan.Status.Executions) == 0 {
				return ""
			}
			return plan.Status.Executions[0].Message
		}, testutil.DefaultTimeout, testutil.DefaultInterval).Should(ContainSubstring("Waiting for pod startup (ContainerCreating:"))
		Expect(plan.Status.Phase).To(Equal(hibernatorv1alpha1.PhaseHibernating))
		Expect(plan.Status.Executions[0].State).To(Equal(hibernatorv1alpha1.StateRunning))

		By("Advancing clock past PodStartupTimeout (5m) and verifying plan transitions to PhaseError")
		fakeClock.SetTime(pod.CreationTimestamp.Time.Add(wellknown.DefaultPodStartupTimeout + 5*time.Second))
		testutil.EventuallyPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseError)

		By("Verifying execution failure diagnostics and partial history")
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(plan), plan)).To(Succeed())
		Expect(plan.Status.Executions).To(HaveLen(1))
		Expect(plan.Status.Executions[0].State).To(Equal(hibernatorv1alpha1.StateFailed))
		Expect(plan.Status.Executions[0].FinishedAt).NotTo(BeNil())
		Expect(plan.Status.Executions[0].Message).To(ContainSubstring("pod startup timeout"))
		Expect(plan.Status.Executions[0].Message).To(ContainSubstring("ContainerCreating"))
		Expect(plan.Status.ExecutionHistory).NotTo(BeEmpty())

		By("Verifying stuck runner Job was deleted (or marked stale)")
		Eventually(func() bool {
			var current batchv1.Job
			err := k8sClient.Get(ctx, client.ObjectKeyFromObject(job), &current)
			if errors.IsNotFound(err) {
				return true
			}
			if err != nil {
				return false
			}
			return current.DeletionTimestamp != nil || current.Labels[wellknown.LabelStaleRunnerJob] == "true"
		}, testutil.DefaultTimeout, testutil.DefaultInterval).Should(BeTrue())
	})

	It("StuckPodAutoRetryRecovery: should auto-retry after startup timeout and reach Hibernated when replacement Job succeeds", func() {
		baseTime := time.Now().UTC().Truncate(time.Second)
		fakeClock.SetTime(baseTime)
		winStart, winEnd := offHoursAround(baseTime)

		By("Creating Strict HibernatePlan with Retries=1")
		plan, _ = testutil.NewHibernatePlanBuilder("job-rel-retry-stuck", testNamespace).
			WithSchedule(winStart, winEnd, "MON", "TUE", "WED", "THU", "FRI", "SAT", "SUN").
			WithExecutionStrategy(hibernatorv1alpha1.ExecutionStrategy{
				Type: hibernatorv1alpha1.StrategySequential,
			}).
			WithBehavior(hibernatorv1alpha1.Behavior{
				Mode:    hibernatorv1alpha1.BehaviorStrict,
				Retries: ptr.To(int32(1)),
			}).
			WithTarget(hibernatorv1alpha1.Target{
				Name: "database",
				Type: "noop",
				ConnectorRef: hibernatorv1alpha1.ConnectorRef{
					Kind: "CloudProvider",
					Name: "job-reliability-aws",
				},
			}).
			Build()

		Expect(k8sClient.Create(ctx, plan)).To(Succeed())
		testutil.EventuallyPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseHibernating)

		By("Simulating first runner Pod stuck in ImagePullBackOff")
		firstJob := testutil.EventuallyJobCreated(ctx, k8sClient, testNamespace, plan.Name, hibernatorv1alpha1.OperationHibernate, "database")
		pod := testutil.SimulateJobPodWaiting(ctx, k8sClient, firstJob, "ImagePullBackOff", "Back-off pulling image")

		By("Confirming waiting diagnostic within startup grace so the worker's 10s requeue timer is armed")
		fakeClock.SetTime(pod.CreationTimestamp.Time.Add(1 * time.Minute))
		Eventually(func() string {
			testutil.TriggerReconcile(ctx, k8sClient, plan)
			_ = k8sClient.Get(ctx, client.ObjectKeyFromObject(plan), plan)
			if len(plan.Status.Executions) == 0 {
				return ""
			}
			return plan.Status.Executions[0].Message
		}, testutil.DefaultTimeout, testutil.DefaultInterval).Should(ContainSubstring("Waiting for pod startup (ImagePullBackOff:"))

		By("Advancing clock past PodStartupTimeout once so auto-recovery dispatches a replacement Job")
		// Do NOT call TriggerReconcile in the polling loop below: envtest stamps the newly created
		// replacement Job's CreationTimestamp with real wall-clock time, so an extra reconcile while
		// fakeClock is +5m5s ahead of wall-clock time would immediately time out the 0-Pod retry Job.
		fakeClock.SetTime(pod.CreationTimestamp.Time.Add(wellknown.DefaultPodStartupTimeout + 5*time.Second))

		var retryJob *batchv1.Job
		Eventually(func() bool {
			var jobList batchv1.JobList
			if err := k8sClient.List(ctx, &jobList, client.InNamespace(testNamespace), client.MatchingLabels{
				wellknown.LabelPlan:      plan.Name,
				wellknown.LabelOperation: string(hibernatorv1alpha1.OperationHibernate),
				wellknown.LabelTarget:    "database",
			}); err != nil {
				return false
			}
			for i := range jobList.Items {
				j := &jobList.Items[i]
				if j.Name == firstJob.Name || j.DeletionTimestamp != nil {
					continue
				}
				if _, stale := j.Labels[wellknown.LabelStaleRunnerJob]; stale {
					continue
				}
				retryJob = j
				return true
			}
			return false
		}, testutil.DefaultTimeout, testutil.DefaultInterval).Should(BeTrueBecause("auto-recovery should dispatch a replacement Job after pod startup timeout"))

		By("Re-aligning fakeClock with wall-clock time and succeeding the replacement Job")
		fakeClock.SetTime(time.Now().UTC())
		testutil.SimulateJobSuccess(ctx, k8sClient, retryJob, fakeClock.Now())
		testutil.EventuallyPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseHibernated)
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(plan), plan)).To(Succeed())
		Expect(plan.Status.Executions[0].State).To(Equal(hibernatorv1alpha1.StateCompleted))
	})

	It("StuckPodBestEffortContinues: should fail stuck target and proceed to remaining targets in BestEffort mode", func() {
		baseTime := time.Now().UTC().Truncate(time.Second)
		fakeClock.SetTime(baseTime)
		winStart, winEnd := offHoursAround(baseTime)

		By("Creating BestEffort Sequential HibernatePlan with two targets")
		plan, _ = testutil.NewHibernatePlanBuilder("job-rel-besteffort-stuck", testNamespace).
			WithSchedule(winStart, winEnd, "MON", "TUE", "WED", "THU", "FRI", "SAT", "SUN").
			WithExecutionStrategy(hibernatorv1alpha1.ExecutionStrategy{
				Type: hibernatorv1alpha1.StrategySequential,
			}).
			WithBehavior(hibernatorv1alpha1.Behavior{
				Mode: hibernatorv1alpha1.BehaviorBestEffort,
			}).
			WithTarget(
				hibernatorv1alpha1.Target{
					Name: "target-a",
					Type: "noop",
					ConnectorRef: hibernatorv1alpha1.ConnectorRef{
						Kind: "CloudProvider",
						Name: "job-reliability-aws",
					},
				},
				hibernatorv1alpha1.Target{
					Name: "target-b",
					Type: "noop",
					ConnectorRef: hibernatorv1alpha1.ConnectorRef{
						Kind: "CloudProvider",
						Name: "job-reliability-aws",
					},
				},
			).
			Build()

		Expect(k8sClient.Create(ctx, plan)).To(Succeed())
		testutil.EventuallyPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseHibernating)

		By("Simulating target-a stuck in ContainerCreating")
		jobA := testutil.EventuallyJobCreated(ctx, k8sClient, testNamespace, plan.Name, hibernatorv1alpha1.OperationHibernate, "target-a")
		podA := testutil.SimulateJobPodWaiting(ctx, k8sClient, jobA, "ContainerCreating", "failed to create pod sandbox")

		By("Confirming waiting diagnostic within startup grace so the worker's 10s requeue timer is armed")
		fakeClock.SetTime(podA.CreationTimestamp.Time.Add(1 * time.Minute))
		Eventually(func() string {
			testutil.TriggerReconcile(ctx, k8sClient, plan)
			_ = k8sClient.Get(ctx, client.ObjectKeyFromObject(plan), plan)
			if len(plan.Status.Executions) == 0 {
				return ""
			}
			return plan.Status.Executions[0].Message
		}, testutil.DefaultTimeout, testutil.DefaultInterval).Should(ContainSubstring("Waiting for pod startup (ContainerCreating:"))

		By("Advancing clock past PodStartupTimeout once so target-a fails and target-b is dispatched")
		// Avoid TriggerReconcile while fakeClock is ahead of envtest's wall-clock CreationTimestamp
		// so the freshly created 0-Pod jobB is not immediately timed out on a second reconcile.
		fakeClock.SetTime(podA.CreationTimestamp.Time.Add(wellknown.DefaultPodStartupTimeout + 5*time.Second))

		Eventually(func() bool {
			_ = k8sClient.Get(ctx, client.ObjectKeyFromObject(plan), plan)
			return len(plan.Status.Executions) == 2 &&
				plan.Status.Executions[0].State == hibernatorv1alpha1.StateFailed
		}, testutil.DefaultTimeout, testutil.DefaultInterval).Should(BeTrue())
		Expect(plan.Status.Executions[0].Message).To(ContainSubstring("pod startup timeout"))
		Expect(plan.Status.Executions[0].Message).To(ContainSubstring("ContainerCreating"))

		jobB := testutil.EventuallyJobCreated(ctx, k8sClient, testNamespace, plan.Name, hibernatorv1alpha1.OperationHibernate, "target-b")

		By("Re-aligning fakeClock with wall-clock time and succeeding target-b")
		fakeClock.SetTime(time.Now().UTC())
		testutil.SimulateJobSuccess(ctx, k8sClient, jobB, fakeClock.Now())

		By("Verifying plan completes hibernation despite target-a startup timeout")
		testutil.EventuallyPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseHibernated)
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(plan), plan)).To(Succeed())
		Expect(plan.Status.Executions[0].State).To(Equal(hibernatorv1alpha1.StateFailed))
		Expect(plan.Status.Executions[1].State).To(Equal(hibernatorv1alpha1.StateCompleted))
	})

	It("DeadlineExceededWithZeroFailedCount: should react to JobFailed DeadlineExceeded even when Status.Failed is 0", func() {
		baseTime := time.Now().UTC().Truncate(time.Second)
		fakeClock.SetTime(baseTime)
		winStart, winEnd := offHoursAround(baseTime)

		By("Creating Strict HibernatePlan with Retries=0")
		plan, _ = testutil.NewHibernatePlanBuilder("job-rel-deadline-zero-failed", testNamespace).
			WithSchedule(winStart, winEnd, "MON", "TUE", "WED", "THU", "FRI", "SAT", "SUN").
			WithExecutionStrategy(hibernatorv1alpha1.ExecutionStrategy{
				Type: hibernatorv1alpha1.StrategySequential,
			}).
			WithBehavior(hibernatorv1alpha1.Behavior{
				Mode:    hibernatorv1alpha1.BehaviorStrict,
				Retries: ptr.To(int32(0)),
			}).
			WithTarget(hibernatorv1alpha1.Target{
				Name: "database",
				Type: "noop",
				ConnectorRef: hibernatorv1alpha1.ConnectorRef{
					Kind: "CloudProvider",
					Name: "job-reliability-aws",
				},
			}).
			Build()

		Expect(k8sClient.Create(ctx, plan)).To(Succeed())
		testutil.EventuallyPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseHibernating)

		By("Simulating Kubernetes ActiveDeadlineSeconds expiry with Status.Failed=0")
		job := testutil.EventuallyJobCreated(ctx, k8sClient, testNamespace, plan.Name, hibernatorv1alpha1.OperationHibernate, "database")
		testutil.SimulateJobDeadlineExceeded(ctx, k8sClient, job, fakeClock.Now())

		By("Verifying plan reacts via condition-based Job predicate and transitions to PhaseError")
		Eventually(func() hibernatorv1alpha1.PlanPhase {
			_ = k8sClient.Get(ctx, client.ObjectKeyFromObject(plan), plan)
			return plan.Status.Phase
		}, testutil.DefaultTimeout, testutil.DefaultInterval).Should(Equal(hibernatorv1alpha1.PhaseError))

		Expect(plan.Status.Executions).To(HaveLen(1))
		Expect(plan.Status.Executions[0].State).To(Equal(hibernatorv1alpha1.StateFailed))
		Expect(plan.Status.Executions[0].Message).To(ContainSubstring("DeadlineExceeded"))
	})
})
