//go:build e2e

package tests

import (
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
	"github.com/ardikabs/hibernator/internal/restore"
	"github.com/ardikabs/hibernator/internal/wellknown"
	"github.com/ardikabs/hibernator/test/e2e/testutil"
)

var _ = Describe("Revert operation E2E", func() {
	var (
		plan          *hibernatorv1alpha1.HibernatePlan
		cloudProvider *hibernatorv1alpha1.CloudProvider
	)

	BeforeEach(func() {
		By("Creating mock CloudProvider")
		cloudProvider = &hibernatorv1alpha1.CloudProvider{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "global-aws",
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

		if plan != nil {
			restoreCM := &corev1.ConfigMap{
				ObjectMeta: metav1.ObjectMeta{
					Name:      restore.GetRestoreConfigMap(plan.Name),
					Namespace: plan.Namespace,
				},
			}
			testutil.EnsureDeleted(ctx, k8sClient, restoreCM)
		}

		testutil.EnsureDeleted(ctx, k8sClient, plan)
		testutil.EnsureDeleted(ctx, k8sClient, cloudProvider)
	})

	// buildRevertPlan creates a HibernatePlan with two noop targets and strict behavior.
	// Strict behavior is required so that a partial hibernation failure lands the plan in PhaseError.
	buildRevertPlan := func(name string) {
		plan, _ = testutil.NewHibernatePlanBuilder(name, testNamespace).
			WithSchedule("20:00", "06:00", "MON", "TUE").
			WithBehavior(hibernatorv1alpha1.Behavior{
				Mode:    hibernatorv1alpha1.BehaviorStrict,
				Retries: ptr.To(int32(0)),
			}).
			WithExecutionStrategy(hibernatorv1alpha1.ExecutionStrategy{
				Type: hibernatorv1alpha1.StrategySequential,
			}).
			WithTarget(
				hibernatorv1alpha1.Target{
					Name: "database",
					Type: "noop",
					ConnectorRef: hibernatorv1alpha1.ConnectorRef{
						Kind: "CloudProvider",
						Name: "global-aws",
					},
				},
				hibernatorv1alpha1.Target{
					Name: "cache",
					Type: "noop",
					ConnectorRef: hibernatorv1alpha1.ConnectorRef{
						Kind: "CloudProvider",
						Name: "global-aws",
					},
				},
			).
			Build()
		Expect(k8sClient.Create(ctx, plan)).To(Succeed())
	}

	// setRevertAnnotation patches the plan with the revert annotation.
	setRevertAnnotation := func() {
		Eventually(func() error {
			if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(plan), plan); err != nil {
				return err
			}
			patch := client.MergeFrom(plan.DeepCopy())
			if plan.Annotations == nil {
				plan.Annotations = make(map[string]string)
			}
			plan.Annotations[wellknown.AnnotationRevert] = "true"
			return k8sClient.Patch(ctx, plan, patch)
		}, testutil.DefaultTimeout, testutil.DefaultInterval).Should(Succeed())
	}

	It("RevertOnActiveWindow: should revert to Active when the revert annotation is applied during the active window", func() {
		By("Creating plan at Monday 08:00 UTC (active window)")
		fakeClock.SetTime(time.Date(2026, 2, 9, 8, 0, 0, 0, time.UTC))
		buildRevertPlan("revert-active-test")
		testutil.EventuallyPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseActive)

		By("Advancing time to hibernation window and failing partially")
		fakeClock.SetTime(time.Date(2026, 2, 9, 20, 1, 11, 0, time.UTC))
		testutil.EventuallyPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseHibernating)

		databaseJob := testutil.EventuallyJobCreated(ctx, k8sClient, testNamespace, plan.Name, hibernatorv1alpha1.OperationHibernate, "database")
		testutil.SimulateJobSuccess(ctx, k8sClient, databaseJob, fakeClock.Now())
		Expect(restoreManager.Save(ctx, plan.Namespace, plan.Name, "database", &restore.Data{
			Target: "database",
			IsLive: true,
		})).To(Succeed())

		cacheJob := testutil.EventuallyJobCreated(ctx, k8sClient, testNamespace, plan.Name, hibernatorv1alpha1.OperationHibernate, "cache")
		testutil.SimulateJobFailure(ctx, k8sClient, cacheJob, fakeClock.Now())
		testutil.EventuallyPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseError)

		By("Advancing time to active window")
		fakeClock.SetTime(time.Date(2026, 2, 10, 6, 1, 10, 0, time.UTC))
		testutil.ConsistentllyAtPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseError, 2*time.Second)

		By("Applying revert annotation and verifying plan transitions to WakingUp for revert")
		setRevertAnnotation()
		testutil.EventuallyPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseWakingUp)

		By("Simulating successful wakeup for previous successful targets")
		cacheWakeupJob := testutil.EventuallyJobCreated(ctx, k8sClient, testNamespace, plan.Name, hibernatorv1alpha1.OperationWakeUp, "cache")
		testutil.SimulateJobSuccess(ctx, k8sClient, cacheWakeupJob, fakeClock.Now())
		databaseWakeupJob := testutil.EventuallyJobCreated(ctx, k8sClient, testNamespace, plan.Name, hibernatorv1alpha1.OperationWakeUp, "database")
		testutil.SimulateJobSuccess(ctx, k8sClient, databaseWakeupJob, fakeClock.Now())

		By("Verifying plan returns to Active and revert annotation is consumed")
		testutil.EventuallyPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseActive)
		testutil.EventuallyAnnotationRemoved(ctx, k8sClient, plan, wellknown.AnnotationRevert)
		Expect(plan.Spec.Suspend).To(BeFalse())
	})

	It("RevertOnHibernationWindow: should revert to Suspended when the revert annotation is applied during the hibernation window", func() {
		By("Creating plan at Monday 08:00 UTC (active window)")
		fakeClock.SetTime(time.Date(2026, 2, 9, 8, 0, 0, 0, time.UTC))
		buildRevertPlan("revert-suspend-test")
		testutil.EventuallyPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseActive)

		By("Advancing time to hibernation window and failing partially")
		fakeClock.SetTime(time.Date(2026, 2, 9, 20, 1, 11, 0, time.UTC))
		testutil.EventuallyPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseHibernating)

		databaseJob := testutil.EventuallyJobCreated(ctx, k8sClient, testNamespace, plan.Name, hibernatorv1alpha1.OperationHibernate, "database")
		testutil.SimulateJobSuccess(ctx, k8sClient, databaseJob, fakeClock.Now())
		Expect(restoreManager.Save(ctx, plan.Namespace, plan.Name, "database", &restore.Data{
			Target: "database",
			IsLive: true,
		})).To(Succeed())

		cacheJob := testutil.EventuallyJobCreated(ctx, k8sClient, testNamespace, plan.Name, hibernatorv1alpha1.OperationHibernate, "cache")
		testutil.SimulateJobFailure(ctx, k8sClient, cacheJob, fakeClock.Now())
		testutil.EventuallyPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseError)

		By("Applying revert annotation while still in hibernation window")
		fakeClock.SetTime(time.Date(2026, 2, 9, 22, 0, 0, 0, time.UTC))
		testutil.ConsistentllyAtPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseError, 2*time.Second)
		setRevertAnnotation()
		testutil.TriggerReconcile(ctx, k8sClient, plan)

		By("Verifying plan transitions to WakingUp for revert")
		testutil.EventuallyPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseWakingUp)

		By("Simulating successful wakeup for both targets")
		cacheWakeupJob := testutil.EventuallyJobCreated(ctx, k8sClient, testNamespace, plan.Name, hibernatorv1alpha1.OperationWakeUp, "cache")
		testutil.SimulateJobSuccess(ctx, k8sClient, cacheWakeupJob, fakeClock.Now())
		databaseWakeupJob := testutil.EventuallyJobCreated(ctx, k8sClient, testNamespace, plan.Name, hibernatorv1alpha1.OperationWakeUp, "database")
		testutil.SimulateJobSuccess(ctx, k8sClient, databaseWakeupJob, fakeClock.Now())

		By("Verifying plan settles in Suspended until the window ends, with revert reason and annotation consumed")
		testutil.EventuallyPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseSuspended)
		testutil.EventuallyAnnotationRemoved(ctx, k8sClient, plan, wellknown.AnnotationRevert)
		// The suspension is annotation-only (suspend-until = next wake-up), so spec stays untouched.
		Expect(plan.Spec.Suspend).To(BeFalse())
		// The deadline is the next wake-up (Tue 06:00) plus the 1m schedule buffer configured in
		// the suite plus the 10s safety buffer the controller adds.
		Expect(plan.Annotations).To(HaveKeyWithValue(wellknown.AnnotationSuspendUntil,
			time.Date(2026, 2, 10, 6, 1, 10, 0, time.UTC).Format(time.RFC3339)))
		Expect(plan.Annotations[wellknown.AnnotationSuspendReason]).To(Equal("revert"))
	})

	It("RevertSuspendResume: should resume to Active when the suspend-until deadline passes and hibernate on the next window", func() {
		By("Creating plan at Monday 08:00 UTC (active window)")
		fakeClock.SetTime(time.Date(2026, 2, 9, 8, 0, 0, 0, time.UTC))
		buildRevertPlan("revert-suspend-resume-test")
		testutil.EventuallyPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseActive)

		By("Advancing time to hibernation window and failing partially")
		fakeClock.SetTime(time.Date(2026, 2, 9, 20, 1, 11, 0, time.UTC))
		testutil.EventuallyPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseHibernating)

		databaseJob := testutil.EventuallyJobCreated(ctx, k8sClient, testNamespace, plan.Name, hibernatorv1alpha1.OperationHibernate, "database")
		testutil.SimulateJobSuccess(ctx, k8sClient, databaseJob, fakeClock.Now())
		Expect(restoreManager.Save(ctx, plan.Namespace, plan.Name, "database", &restore.Data{
			Target: "database",
			IsLive: true,
		})).To(Succeed())

		cacheJob := testutil.EventuallyJobCreated(ctx, k8sClient, testNamespace, plan.Name, hibernatorv1alpha1.OperationHibernate, "cache")
		testutil.SimulateJobFailure(ctx, k8sClient, cacheJob, fakeClock.Now())
		testutil.EventuallyPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseError)

		By("Applying revert annotation while still in hibernation window")
		fakeClock.SetTime(time.Date(2026, 2, 9, 22, 0, 0, 0, time.UTC))
		testutil.ConsistentllyAtPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseError, 2*time.Second)
		setRevertAnnotation()
		testutil.TriggerReconcile(ctx, k8sClient, plan)
		testutil.EventuallyPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseWakingUp)

		cacheWakeupJob := testutil.EventuallyJobCreated(ctx, k8sClient, testNamespace, plan.Name, hibernatorv1alpha1.OperationWakeUp, "cache")
		testutil.SimulateJobSuccess(ctx, k8sClient, cacheWakeupJob, fakeClock.Now())
		databaseWakeupJob := testutil.EventuallyJobCreated(ctx, k8sClient, testNamespace, plan.Name, hibernatorv1alpha1.OperationWakeUp, "database")
		testutil.SimulateJobSuccess(ctx, k8sClient, databaseWakeupJob, fakeClock.Now())

		By("Verifying plan is Suspended with suspend-until set")
		testutil.EventuallyPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseSuspended)
		Expect(plan.Annotations).To(HaveKeyWithValue(wellknown.AnnotationSuspendUntil,
			time.Date(2026, 2, 10, 6, 1, 10, 0, time.UTC).Format(time.RFC3339)))
		Expect(plan.Spec.Suspend).To(BeFalse())

		By("Advancing time past the suspend-until deadline")
		fakeClock.SetTime(time.Date(2026, 2, 10, 6, 2, 0, 0, time.UTC))
		testutil.TriggerReconcile(ctx, k8sClient, plan)

		By("Verifying plan resumes to Active and suspension annotations are removed")
		testutil.EventuallyPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseActive)
		testutil.EventuallyAnnotationRemoved(ctx, k8sClient, plan, wellknown.AnnotationSuspendUntil)
		testutil.EventuallyAnnotationRemoved(ctx, k8sClient, plan, wellknown.AnnotationSuspendReason)
		Expect(plan.Spec.Suspend).To(BeFalse())

		By("Advancing time to the next hibernation window (Tuesday 20:01:11 UTC)")
		fakeClock.SetTime(time.Date(2026, 2, 10, 20, 1, 11, 0, time.UTC))
		testutil.TriggerReconcile(ctx, k8sClient, plan)
		testutil.EventuallyPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseHibernating)
	})

	It("RevertOnNoLiveRestoreData: should no-op revert when no live restore data exists", func() {
		By("Creating plan with a single target at Monday 08:00 UTC")
		fakeClock.SetTime(time.Date(2026, 2, 9, 8, 0, 0, 0, time.UTC))

		plan, _ = testutil.NewHibernatePlanBuilder("revert-noop-test", testNamespace).
			WithSchedule("20:00", "06:00", "MON", "TUE").
			WithBehavior(hibernatorv1alpha1.Behavior{
				Mode:    hibernatorv1alpha1.BehaviorStrict,
				Retries: ptr.To(int32(0)),
			}).
			WithExecutionStrategy(hibernatorv1alpha1.ExecutionStrategy{
				Type: hibernatorv1alpha1.StrategySequential,
			}).
			WithTarget(hibernatorv1alpha1.Target{
				Name: "database",
				Type: "noop",
				ConnectorRef: hibernatorv1alpha1.ConnectorRef{
					Kind: "CloudProvider",
					Name: "global-aws",
				},
			}).
			Build()
		Expect(k8sClient.Create(ctx, plan)).To(Succeed())

		testutil.EventuallyPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseActive)

		By("Advancing time to hibernation window and failing the only target")
		fakeClock.SetTime(time.Date(2026, 2, 9, 20, 1, 11, 0, time.UTC))
		testutil.EventuallyPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseHibernating)

		databaseJob := testutil.EventuallyJobCreated(ctx, k8sClient, testNamespace, plan.Name, hibernatorv1alpha1.OperationHibernate, "database")
		testutil.SimulateJobFailure(ctx, k8sClient, databaseJob, fakeClock.Now())
		testutil.EventuallyPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseError)

		By("Applying revert annotation without any live restore data")
		setRevertAnnotation()
		testutil.TriggerReconcile(ctx, k8sClient, plan)

		By("Verifying plan stays in Error, annotation is removed, and status explains why")
		testutil.ConsistentllyAtPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseError, testutil.MinConsistentDuration)
		testutil.EventuallyAnnotationRemoved(ctx, k8sClient, plan, wellknown.AnnotationRevert)
		testutil.EventuallyErrorMessageContains(ctx, k8sClient, plan, "no targets have live restore data")
	})

	It("RevertOnWakeupFailure: should return to Error and remove the revert annotation when wakeup fails during revert", func() {
		By("Creating plan at Monday 08:00 UTC (active window)")
		fakeClock.SetTime(time.Date(2026, 2, 9, 8, 0, 0, 0, time.UTC))
		buildRevertPlan("revert-wakeup-fail-test")
		testutil.EventuallyPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseActive)

		By("Advancing time to hibernation window and failing partially")
		fakeClock.SetTime(time.Date(2026, 2, 9, 20, 1, 11, 0, time.UTC))
		testutil.EventuallyPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseHibernating)

		databaseJob := testutil.EventuallyJobCreated(ctx, k8sClient, testNamespace, plan.Name, hibernatorv1alpha1.OperationHibernate, "database")
		testutil.SimulateJobSuccess(ctx, k8sClient, databaseJob, fakeClock.Now())
		Expect(restoreManager.Save(ctx, plan.Namespace, plan.Name, "database", &restore.Data{
			Target: "database",
			IsLive: true,
		})).To(Succeed())

		cacheJob := testutil.EventuallyJobCreated(ctx, k8sClient, testNamespace, plan.Name, hibernatorv1alpha1.OperationHibernate, "cache")
		testutil.SimulateJobFailure(ctx, k8sClient, cacheJob, fakeClock.Now())
		// cache failed hibernation — no live restore data for it

		testutil.EventuallyPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseError)

		By("Applying revert annotation")
		setRevertAnnotation()
		testutil.TriggerReconcile(ctx, k8sClient, plan)

		By("Verifying plan transitions to WakingUp for revert")
		testutil.EventuallyPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseWakingUp)

		By("Simulating wakeup failure for the previously-successful target")
		cacheWakeupJob := testutil.EventuallyJobCreated(ctx, k8sClient, testNamespace, plan.Name, hibernatorv1alpha1.OperationWakeUp, "cache")
		testutil.SimulateJobSuccess(ctx, k8sClient, cacheWakeupJob, fakeClock.Now())
		databaseWakeupJob := testutil.EventuallyJobCreated(ctx, k8sClient, testNamespace, plan.Name, hibernatorv1alpha1.OperationWakeUp, "database")
		testutil.SimulateJobFailure(ctx, k8sClient, databaseWakeupJob, fakeClock.Now())

		By("Verifying plan returns to Error, revert annotation is removed, and OperationTrigger is cleared to prevent retry loop")
		testutil.EventuallyPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseError)
		testutil.EventuallyAnnotationRemoved(ctx, k8sClient, plan, wellknown.AnnotationRevert)
		Expect(plan.Status.ErrorMessage).NotTo(BeEmpty())
		Expect(plan.Status.OperationTrigger).To(BeEmpty(), "OperationTrigger should be cleared after failed revert to prevent retry loop")
	})

	It("RevertMidHibernating: should drain running shutdown job, stop remaining stages, wake completed targets, and settle in Suspended during off-hours", func() {
		By("Creating 3-target sequential plan at Monday 08:00 UTC (active window)")
		fakeClock.SetTime(time.Date(2026, 2, 9, 8, 0, 0, 0, time.UTC))
		plan, _ = testutil.NewHibernatePlanBuilder("revert-mid-hibernating-test", testNamespace).
			WithSchedule("20:00", "06:00", "MON", "TUE").
			WithBehavior(hibernatorv1alpha1.Behavior{
				Mode:    hibernatorv1alpha1.BehaviorStrict,
				Retries: ptr.To(int32(0)),
			}).
			WithExecutionStrategy(hibernatorv1alpha1.ExecutionStrategy{
				Type: hibernatorv1alpha1.StrategySequential,
			}).
			WithTarget(
				hibernatorv1alpha1.Target{
					Name:         "database",
					Type:         "noop",
					ConnectorRef: hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "global-aws"},
				},
				hibernatorv1alpha1.Target{
					Name:         "cache",
					Type:         "noop",
					ConnectorRef: hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "global-aws"},
				},
				hibernatorv1alpha1.Target{
					Name:         "worker",
					Type:         "noop",
					ConnectorRef: hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "global-aws"},
				},
			).
			Build()
		Expect(k8sClient.Create(ctx, plan)).To(Succeed())
		testutil.EventuallyPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseActive)

		By("Advancing time to hibernation window; database completes with live restore data, cache starts running")
		fakeClock.SetTime(time.Date(2026, 2, 9, 20, 1, 11, 0, time.UTC))
		testutil.EventuallyPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseHibernating)

		databaseJob := testutil.EventuallyJobCreated(ctx, k8sClient, testNamespace, plan.Name, hibernatorv1alpha1.OperationHibernate, "database")
		testutil.SimulateJobSuccess(ctx, k8sClient, databaseJob, fakeClock.Now())
		Expect(restoreManager.Save(ctx, plan.Namespace, plan.Name, "database", &restore.Data{
			Target: "database",
			IsLive: true,
		})).To(Succeed())

		cacheJob := testutil.EventuallyJobCreated(ctx, k8sClient, testNamespace, plan.Name, hibernatorv1alpha1.OperationHibernate, "cache")
		testutil.SimulateJobRunning(ctx, k8sClient, cacheJob, fakeClock.Now())
		testutil.TriggerReconcile(ctx, k8sClient, plan)
		testutil.EventuallyTargetState(ctx, k8sClient, plan, 1, hibernatorv1alpha1.StateRunning)

		By("Applying revert annotation while cache shutdown job is still running")
		setRevertAnnotation()
		testutil.TriggerReconcile(ctx, k8sClient, plan)

		By("Verifying plan stays in Hibernating while draining cache and does not dispatch worker")
		testutil.ConsistentllyAtPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseHibernating, testutil.MinConsistentDuration)
		var workerJobs batchv1.JobList
		Expect(k8sClient.List(ctx, &workerJobs,
			client.InNamespace(testNamespace),
			client.MatchingLabels{
				wellknown.LabelPlan:      plan.Name,
				wellknown.LabelOperation: string(hibernatorv1alpha1.OperationHibernate),
				wellknown.LabelTarget:    "worker",
			},
		)).To(Succeed())
		Expect(workerJobs.Items).To(BeEmpty(), "pending stage target 'worker' must never be dispatched for shutdown once revert is requested")

		By("Completing in-flight cache shutdown job so drain finishes and plan transitions to WakingUp")
		testutil.SimulateJobSuccess(ctx, k8sClient, cacheJob, fakeClock.Now())
		testutil.EventuallyPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseWakingUp)

		By("Simulating wakeup jobs succeeding (reverse sequential order: worker, cache, database)")
		workerWakeJob := testutil.EventuallyJobCreated(ctx, k8sClient, testNamespace, plan.Name, hibernatorv1alpha1.OperationWakeUp, "worker")
		testutil.SimulateJobSuccess(ctx, k8sClient, workerWakeJob, fakeClock.Now())
		cacheWakeJob := testutil.EventuallyJobCreated(ctx, k8sClient, testNamespace, plan.Name, hibernatorv1alpha1.OperationWakeUp, "cache")
		testutil.SimulateJobSuccess(ctx, k8sClient, cacheWakeJob, fakeClock.Now())
		databaseWakeJob := testutil.EventuallyJobCreated(ctx, k8sClient, testNamespace, plan.Name, hibernatorv1alpha1.OperationWakeUp, "database")
		testutil.SimulateJobSuccess(ctx, k8sClient, databaseWakeJob, fakeClock.Now())

		By("Verifying plan settles in Suspended until end of off-hours window with revert reason and annotation consumed")
		testutil.EventuallyPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseSuspended)
		testutil.EventuallyAnnotationRemoved(ctx, k8sClient, plan, wellknown.AnnotationRevert)
		Expect(plan.Spec.Suspend).To(BeFalse())
		Expect(plan.Annotations[wellknown.AnnotationSuspendReason]).To(Equal("revert"))
		Expect(plan.Annotations).To(HaveKeyWithValue(wellknown.AnnotationSuspendUntil,
			time.Date(2026, 2, 10, 6, 1, 10, 0, time.UTC).Format(time.RFC3339)))
	})

	It("RevertMidHibernatingNoLiveData: should cleanly settle in Suspended during off-hours when no target captured live restore data", func() {
		By("Creating plan at Monday 08:00 UTC (active window)")
		fakeClock.SetTime(time.Date(2026, 2, 9, 8, 0, 0, 0, time.UTC))
		buildRevertPlan("revert-mid-hib-nolive-test")
		testutil.EventuallyPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseActive)

		By("Advancing time to hibernation window; database starts running without saving restore data")
		fakeClock.SetTime(time.Date(2026, 2, 9, 20, 1, 11, 0, time.UTC))
		testutil.EventuallyPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseHibernating)

		databaseJob := testutil.EventuallyJobCreated(ctx, k8sClient, testNamespace, plan.Name, hibernatorv1alpha1.OperationHibernate, "database")
		testutil.SimulateJobRunning(ctx, k8sClient, databaseJob, fakeClock.Now())
		testutil.TriggerReconcile(ctx, k8sClient, plan)
		testutil.EventuallyTargetState(ctx, k8sClient, plan, 0, hibernatorv1alpha1.StateRunning)

		By("Applying revert annotation while database is running, then letting database finish without live restore data")
		setRevertAnnotation()
		testutil.TriggerReconcile(ctx, k8sClient, plan)
		testutil.ConsistentllyAtPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseHibernating, testutil.MinConsistentDuration)

		testutil.SimulateJobSuccess(ctx, k8sClient, databaseJob, fakeClock.Now())

		By("Verifying plan bypasses WakingUp/Error and auto-suspends through the off-hours window")
		testutil.EventuallyPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseSuspended)
		testutil.EventuallyAnnotationRemoved(ctx, k8sClient, plan, wellknown.AnnotationRevert)
		Expect(plan.Spec.Suspend).To(BeFalse())
		Expect(plan.Annotations[wellknown.AnnotationSuspendReason]).To(Equal("revert"))
		Expect(plan.Status.ErrorMessage).To(BeEmpty())
	})

	It("RevertFromSuspendedMidHibernating: should clear suspension, wake hibernated targets, and return to Active during on-hours", func() {
		By("Creating plan at Monday 08:00 UTC (active window)")
		fakeClock.SetTime(time.Date(2026, 2, 9, 8, 0, 0, 0, time.UTC))
		buildRevertPlan("revert-from-suspended-test")
		testutil.EventuallyPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseActive)

		By("Advancing time to hibernation window; database completes with live restore data, cache starts running")
		fakeClock.SetTime(time.Date(2026, 2, 9, 20, 1, 11, 0, time.UTC))
		testutil.EventuallyPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseHibernating)

		databaseJob := testutil.EventuallyJobCreated(ctx, k8sClient, testNamespace, plan.Name, hibernatorv1alpha1.OperationHibernate, "database")
		testutil.SimulateJobSuccess(ctx, k8sClient, databaseJob, fakeClock.Now())
		Expect(restoreManager.Save(ctx, plan.Namespace, plan.Name, "database", &restore.Data{
			Target: "database",
			IsLive: true,
		})).To(Succeed())

		cacheJob := testutil.EventuallyJobCreated(ctx, k8sClient, testNamespace, plan.Name, hibernatorv1alpha1.OperationHibernate, "cache")
		testutil.SimulateJobRunning(ctx, k8sClient, cacheJob, fakeClock.Now())
		testutil.TriggerReconcile(ctx, k8sClient, plan)
		testutil.EventuallyTargetState(ctx, k8sClient, plan, 1, hibernatorv1alpha1.StateRunning)

		By("Suspending plan mid-hibernation via annotation-only suspend-until")
		Eventually(func() error {
			if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(plan), plan); err != nil {
				return err
			}
			patch := client.MergeFrom(plan.DeepCopy())
			if plan.Annotations == nil {
				plan.Annotations = make(map[string]string)
			}
			plan.Annotations[wellknown.AnnotationSuspendUntil] = time.Date(2026, 2, 10, 12, 0, 0, 0, time.UTC).Format(time.RFC3339)
			plan.Annotations[wellknown.AnnotationSuspendReason] = "manual halt"
			return k8sClient.Patch(ctx, plan, patch)
		}, testutil.DefaultTimeout, testutil.DefaultInterval).Should(Succeed())

		By("Draining running cache job so plan enters PhaseSuspended with suspended-at-phase=Hibernating")
		testutil.SimulateJobSuccess(ctx, k8sClient, cacheJob, fakeClock.Now())
		testutil.EventuallyPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseSuspended)
		Expect(plan.Annotations[wellknown.AnnotationSuspendedAtPhase]).To(Equal(string(hibernatorv1alpha1.PhaseHibernating)))

		By("Advancing time to active window (still before suspend-until) and applying revert annotation")
		fakeClock.SetTime(time.Date(2026, 2, 10, 7, 0, 0, 0, time.UTC))
		setRevertAnnotation()
		testutil.TriggerReconcile(ctx, k8sClient, plan)

		By("Verifying suspension markers are cleared and plan transitions to WakingUp")
		testutil.EventuallyPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseWakingUp)
		testutil.EventuallyAnnotationRemoved(ctx, k8sClient, plan, wellknown.AnnotationSuspendUntil)
		testutil.EventuallyAnnotationRemoved(ctx, k8sClient, plan, wellknown.AnnotationSuspendedAtPhase)

		By("Simulating wakeup jobs succeeding")
		cacheWakeJob := testutil.EventuallyJobCreated(ctx, k8sClient, testNamespace, plan.Name, hibernatorv1alpha1.OperationWakeUp, "cache")
		testutil.SimulateJobSuccess(ctx, k8sClient, cacheWakeJob, fakeClock.Now())
		databaseWakeJob := testutil.EventuallyJobCreated(ctx, k8sClient, testNamespace, plan.Name, hibernatorv1alpha1.OperationWakeUp, "database")
		testutil.SimulateJobSuccess(ctx, k8sClient, databaseWakeJob, fakeClock.Now())

		By("Verifying plan settles in Active with revert annotation removed and spec.suspend untouched")
		testutil.EventuallyPhase(ctx, k8sClient, plan, hibernatorv1alpha1.PhaseActive)
		testutil.EventuallyAnnotationRemoved(ctx, k8sClient, plan, wellknown.AnnotationRevert)
		Expect(plan.Spec.Suspend).To(BeFalse())
	})
})
