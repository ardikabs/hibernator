/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package server

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	toolscache "k8s.io/client-go/tools/cache"
	"k8s.io/client-go/tools/events"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/cache/informertest"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllertest"
	ctrlmetrics "sigs.k8s.io/controller-runtime/pkg/metrics"

	hibernatorv1alpha1 "github.com/ardikabs/hibernator/api/v1alpha1"
	"github.com/ardikabs/hibernator/internal/api/auth"
	v1 "github.com/ardikabs/hibernator/internal/api/v1"
	"github.com/ardikabs/hibernator/internal/wellknown"
)

const (
	watchTestRBACNamespace = "hibernator-system"
	watchTestRBACName      = "hibernator-rbac-cm"
)

// initialListInformer extends FakeInformer, whose Add always reports a live
// event, with the ability to replay objects as part of the initial list.
type initialListInformer struct {
	*controllertest.FakeInformer
	handlers []toolscache.ResourceEventHandler
}

func (i *initialListInformer) AddEventHandler(h toolscache.ResourceEventHandler) (toolscache.ResourceEventHandlerRegistration, error) {
	i.handlers = append(i.handlers, h)
	return i.FakeInformer.AddEventHandler(h)
}

// DeleteTombstone reports a delete the informer only learned of through a relist.
func (i *initialListInformer) DeleteTombstone(key string, obj metav1.Object) {
	for _, h := range i.handlers {
		h.OnDelete(toolscache.DeletedFinalStateUnknown{Key: key, Obj: obj})
	}
}

func (i *initialListInformer) AddInitial(obj metav1.Object) {
	for _, h := range i.handlers {
		h.OnAdd(obj, true)
	}
}

type recordingStreamBus struct {
	*MemoryStreamBus
	mu     sync.Mutex
	events []v1.FleetStreamEvent
}

func (b *recordingStreamBus) PublishFleetEvent(_ context.Context, ev v1.FleetStreamEvent) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.events = append(b.events, ev)
	return nil
}

func (b *recordingStreamBus) published() []v1.FleetStreamEvent {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]v1.FleetStreamEvent(nil), b.events...)
}

type watchEnv struct {
	informers map[string]*initialListInformer
	cache     *spyViewCache
	bus       *recordingStreamBus
	enforcer  *auth.Enforcer
	recorder  *events.FakeRecorder
}

func newWatchEnv(t *testing.T) *watchEnv {
	t.Helper()
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, hibernatorv1alpha1.AddToScheme(scheme))

	fake := &informertest.FakeInformers{
		Scheme:         scheme,
		InformersByGVK: map[schema.GroupVersionKind]toolscache.SharedIndexInformer{},
	}
	informers := map[string]*initialListInformer{}
	for _, obj := range []client.Object{
		&hibernatorv1alpha1.HibernatePlan{},
		&hibernatorv1alpha1.ScheduleException{},
		&hibernatorv1alpha1.CloudProvider{},
		&hibernatorv1alpha1.K8SCluster{},
		&corev1.ConfigMap{},
	} {
		gvks, _, err := scheme.ObjectKinds(obj)
		require.NoError(t, err)
		// Unsynced: the post-sync epoch bump only fires when a test syncs them.
		inf := &initialListInformer{FakeInformer: controllertest.NewFakeInformer()}
		fake.InformersByGVK[gvks[0]] = inf
		informers[gvks[0].Kind] = inf
	}

	enforcer, err := auth.NewEnforcer("", "")
	require.NoError(t, err)

	env := &watchEnv{
		informers: informers,
		cache:     newSpyViewCache(),
		bus:       &recordingStreamBus{MemoryStreamBus: NewMemoryStreamBus()},
		enforcer:  enforcer,
		recorder:  events.NewFakeRecorder(16),
	}

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	require.NoError(t, setupInformerWatchers(ctx, fake, nil, env.cache, env.bus, nil, enforcer,
		watchTestRBACNamespace, watchTestRBACName, env.recorder, logr.Discard()))
	return env
}

func watchTestObjects() map[string]client.Object {
	meta := func(name string) metav1.ObjectMeta {
		return metav1.ObjectMeta{Namespace: "team-a", Name: name, ResourceVersion: "1"}
	}
	return map[string]client.Object{
		"HibernatePlan":     &hibernatorv1alpha1.HibernatePlan{ObjectMeta: meta("app")},
		"ScheduleException": &hibernatorv1alpha1.ScheduleException{ObjectMeta: meta("freeze")},
		"CloudProvider":     &hibernatorv1alpha1.CloudProvider{ObjectMeta: meta("aws")},
		"K8SCluster":        &hibernatorv1alpha1.K8SCluster{ObjectMeta: meta("eks")},
		"ConfigMap": &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{
			Namespace: "team-a", Name: "restore-app", ResourceVersion: "1",
			Labels: map[string]string{wellknown.LabelPlan: "app"},
		}},
	}
}

func rbacConfigMap(resourceVersion, policy string) *corev1.ConfigMap {
	return &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: watchTestRBACNamespace, Name: watchTestRBACName, ResourceVersion: resourceVersion,
		},
		Data: map[string]string{auth.ConfigMapPolicyCSVKey: policy},
	}
}

func TestWatchersSuppressInitialListAdds(t *testing.T) {
	env := newWatchEnv(t)

	for kind, obj := range watchTestObjects() {
		env.informers[kind].AddInitial(obj)
	}
	assert.Zero(t, env.cache.bumpCalls.Load(), "initial list must not bump the view cache epoch")
	assert.Empty(t, env.bus.published(), "initial list must not broadcast fleet events")

	for kind, obj := range watchTestObjects() {
		env.informers[kind].Add(obj)
	}
	assert.EqualValues(t, 5, env.cache.bumpCalls.Load(), "live adds bump the epoch once per object")
	assert.Len(t, env.bus.published(), 5, "live adds broadcast one fleet event per object")
}

func TestWatchersSkipNoopResyncUpdates(t *testing.T) {
	env := newWatchEnv(t)

	for kind, obj := range watchTestObjects() {
		env.informers[kind].Update(obj, obj.DeepCopyObject().(client.Object))
	}
	assert.Zero(t, env.cache.bumpCalls.Load(), "resync with an unchanged resourceVersion must not bump the epoch")
	assert.Empty(t, env.bus.published(), "resync with an unchanged resourceVersion must not broadcast")

	for kind, obj := range watchTestObjects() {
		changed := obj.DeepCopyObject().(client.Object)
		changed.SetResourceVersion("2")
		env.informers[kind].Update(obj, changed)
	}
	assert.EqualValues(t, 5, env.cache.bumpCalls.Load())
	events := env.bus.published()
	require.Len(t, events, 5)
	for _, ev := range events {
		assert.Equal(t, "team-a", ptr.Deref(ev.Namespace, ""))
	}
}

// ResourceKind drives per-kind authorization on the SSE stream, so each watched
// type must announce itself as its own kind with its own event types, on both
// the live and the delete paths.
func TestWatchersPublishPerKindFleetEvents(t *testing.T) {
	want := map[string]struct {
		kind                v1.FleetStreamResourceKind
		updatedType         v1.FleetStreamEventType
		deletedType         v1.FleetStreamEventType
		wantName            string
		wantResourceVersion string
	}{
		"HibernatePlan":     {v1.FleetStreamResourceKindHibernatePlan, v1.FleetStreamEventTypePlanUpdated, v1.FleetStreamEventTypePlanDeleted, "app", "1"},
		"ScheduleException": {v1.FleetStreamResourceKindScheduleException, v1.FleetStreamEventTypeExceptionUpdated, v1.FleetStreamEventTypeExceptionDeleted, "freeze", "1"},
		"CloudProvider":     {v1.FleetStreamResourceKindCloudProvider, v1.FleetStreamEventTypeConnectorUpdated, v1.FleetStreamEventTypeConnectorDeleted, "aws", "1"},
		"K8SCluster":        {v1.FleetStreamResourceKindK8SCluster, v1.FleetStreamEventTypeConnectorUpdated, v1.FleetStreamEventTypeConnectorDeleted, "eks", "1"},
		// A restore ConfigMap change is reported as a change to its plan.
		"ConfigMap": {v1.FleetStreamResourceKindHibernatePlan, v1.FleetStreamEventTypePlanUpdated, v1.FleetStreamEventTypePlanUpdated, "app", "1"},
	}

	for kind, exp := range want {
		t.Run(kind, func(t *testing.T) {
			env := newWatchEnv(t)
			obj := watchTestObjects()[kind]
			inf := env.informers[kind]

			inf.Add(obj)
			inf.Delete(obj)
			// A delete the informer only learns of through a relist arrives as a tombstone.
			inf.DeleteTombstone("team-a/"+exp.wantName, obj)

			events := env.bus.published()
			require.Len(t, events, 3)
			for i, wantType := range []v1.FleetStreamEventType{exp.updatedType, exp.deletedType, exp.deletedType} {
				ev := events[i]
				assert.Equal(t, wantType, ev.Type, "event %d type", i)
				assert.Equal(t, exp.kind, ptr.Deref(ev.ResourceKind, ""), "event %d resource kind", i)
				assert.Equal(t, "team-a", ptr.Deref(ev.Namespace, ""))
				assert.Equal(t, exp.wantName, ptr.Deref(ev.Name, ""))
				assert.Equal(t, exp.wantResourceVersion, ptr.Deref(ev.ResourceVersion, ""),
					"replicas dedupe a shared change by resourceVersion")
			}
			assert.EqualValues(t, 3, env.cache.bumpCalls.Load(), "every change invalidates cached views")
		})
	}
}

// A restore ConfigMap that loses (or changes) its plan label stops feeding that
// plan's readiness, so the plan it used to belong to must be invalidated too;
// the new object alone no longer says which plan that was.
func TestWatchersInvalidatePlanWhenRestoreConfigMapLosesItsLabel(t *testing.T) {
	env := newWatchEnv(t)
	cm := env.informers["ConfigMap"]

	labelled := watchTestObjects()["ConfigMap"].(*corev1.ConfigMap)
	stripped := labelled.DeepCopy()
	stripped.ResourceVersion = "2"
	stripped.Labels = nil

	cm.Update(labelled, stripped)

	events := env.bus.published()
	require.Len(t, events, 1)
	assert.Equal(t, v1.FleetStreamEventTypePlanUpdated, events[0].Type)
	assert.Equal(t, "app", ptr.Deref(events[0].Name, ""), "the plan the ConfigMap used to feed")
	assert.EqualValues(t, 1, env.cache.bumpCalls.Load())

	// Moving the ConfigMap to another plan changes both plans' readiness.
	env = newWatchEnv(t)
	moved := labelled.DeepCopy()
	moved.ResourceVersion = "2"
	moved.Labels = map[string]string{wellknown.LabelPlan: "other"}
	env.informers["ConfigMap"].Update(labelled, moved)

	var names []string
	for _, ev := range env.bus.published() {
		names = append(names, ptr.Deref(ev.Name, ""))
	}
	assert.ElementsMatch(t, []string{"app", "other"}, names)
}

// An unchanged resourceVersion is a resync, which redelivers identical content;
// the RBAC policy must not be reloaded for it.
func TestWatchersIgnoreRBACResyncWithSameResourceVersion(t *testing.T) {
	env := newWatchEnv(t)
	alice := &auth.Principal{Subject: "github:alice"}
	cm := env.informers["ConfigMap"]

	cm.AddInitial(rbacConfigMap("1", "p, github:alice, plans, get, */*, allow"))
	require.True(t, env.enforcer.Enforce(alice, auth.ResourcePlans, auth.ActionGet, "team-a/app"))

	cm.Update(rbacConfigMap("1", "p, github:alice, plans, get, */*, allow"),
		rbacConfigMap("1", "p, github:alice, exceptions, get, */*, allow"))
	assert.True(t, env.enforcer.Enforce(alice, auth.ResourcePlans, auth.ActionGet, "team-a/app"),
		"a resync at the same resourceVersion must keep the loaded policy")

	cm.Update(rbacConfigMap("1", "p, github:alice, plans, get, */*, allow"),
		rbacConfigMap("2", "p, github:alice, exceptions, get, */*, allow"))
	assert.False(t, env.enforcer.Enforce(alice, auth.ResourcePlans, auth.ActionGet, "team-a/app"))
	assert.True(t, env.enforcer.Enforce(alice, auth.ResourceExceptions, auth.ActionGet, "team-a/app"))
}

func TestWatchersLoadRBACPolicyDuringInitialList(t *testing.T) {
	env := newWatchEnv(t)
	admin := &auth.Principal{Subject: "github:alice"}
	cm := env.informers["ConfigMap"]

	require.False(t, env.enforcer.Enforce(admin, auth.ResourcePlans, auth.ActionGet, "team-a/app"))

	cm.AddInitial(rbacConfigMap("1", "p, github:alice, *, *, */*, allow"))
	assert.True(t, env.enforcer.Enforce(admin, auth.ResourcePlans, auth.ActionGet, "team-a/app"),
		"policy in the initial list must be loaded even though broadcasts are suppressed")

	cm.Update(rbacConfigMap("1", "p, github:alice, *, *, */*, allow"),
		rbacConfigMap("2", "p, github:alice, statusboard, get, */*, allow"))
	assert.False(t, env.enforcer.Enforce(admin, auth.ResourcePlans, auth.ActionGet, "team-a/app"),
		"policy edits after the initial list must hot-reload")
	assert.True(t, env.enforcer.Enforce(admin, auth.ResourceStatusBoard, auth.ActionGet, "team-a/app"))

	cm.Delete(rbacConfigMap("2", ""))
	assert.False(t, env.enforcer.Enforce(admin, auth.ResourceStatusBoard, auth.ActionGet, "team-a/app"),
		"deleting the RBAC ConfigMap clears the policy")

	assert.Zero(t, env.cache.bumpCalls.Load(), "RBAC policy changes do not touch the view cache")
	assert.Empty(t, env.bus.published())
}

func TestWatchersBumpEpochOnceAfterInitialSync(t *testing.T) {
	env := newWatchEnv(t)

	for kind, obj := range watchTestObjects() {
		env.informers[kind].AddInitial(obj)
	}
	for _, inf := range env.informers {
		inf.Synced()
	}

	// Views cached by an earlier process may predate changes made while no
	// watcher was running, so the synced cache invalidates them in one bump.
	require.Eventually(t, func() bool { return env.cache.bumpCalls.Load() == 1 }, 2*time.Second, 10*time.Millisecond)
	assert.Never(t, func() bool { return env.cache.bumpCalls.Load() > 1 }, 100*time.Millisecond, 10*time.Millisecond)
	assert.Empty(t, env.bus.published(), "initial sync must not broadcast fleet events")
}

func gatherMetricValue(t *testing.T, name string, wantLabels map[string]string) float64 {
	t.Helper()
	families, err := ctrlmetrics.Registry.Gather()
	require.NoError(t, err)
	for _, fam := range families {
		if fam.GetName() != name {
			continue
		}
		for _, m := range fam.GetMetric() {
			if len(wantLabels) > 0 {
				matched := 0
				for _, lp := range m.GetLabel() {
					if v, ok := wantLabels[lp.GetName()]; ok && v == lp.GetValue() {
						matched++
					}
				}
				if matched != len(wantLabels) {
					continue
				}
			}
			if c := m.GetCounter(); c != nil {
				return c.GetValue()
			}
			if g := m.GetGauge(); g != nil {
				return g.GetValue()
			}
		}
	}
	return 0
}

func TestWatchersRBACReloadFailureEmitsEventAndMetrics(t *testing.T) {
	env := newWatchEnv(t)
	alice := &auth.Principal{Subject: "github:alice"}
	cm := env.informers["ConfigMap"]

	beforeSuccess := gatherMetricValue(t, "hibernator_api_rbac_reload_total", map[string]string{"result": "success"})
	beforeErr := gatherMetricValue(t, "hibernator_api_rbac_reload_total", map[string]string{"result": "error"})

	// Seed a valid initial policy.
	validV1 := rbacConfigMap("1", "p, github:alice, plans, get, team-a/*, allow")
	cm.AddInitial(validV1)
	require.True(t, env.enforcer.Enforce(alice, auth.ResourcePlans, auth.ActionGet, "team-a/app"))
	assert.Equal(t, float64(1), gatherMetricValue(t, "hibernator_api_rbac_policy_valid", nil))
	assert.Equal(t, beforeSuccess+1, gatherMetricValue(t, "hibernator_api_rbac_reload_total", map[string]string{"result": "success"}))
	assert.Empty(t, env.recorder.Events)

	// Push a malformed RBAC ConfigMap update: must emit Warning RBACPolicyReloadFailed,
	// flip APIRBACPolicyValid to 0, increment error counter, and keep previous policy.
	malformedV2 := rbacConfigMap("2", "p, github:alice, plans, get, team-a/*") // missing eft
	cm.Update(validV1, malformedV2)

	assert.True(t, env.enforcer.Enforce(alice, auth.ResourcePlans, auth.ActionGet, "team-a/app"),
		"previous policy must remain active after a malformed ConfigMap update")
	assert.Equal(t, float64(0), gatherMetricValue(t, "hibernator_api_rbac_policy_valid", nil))
	assert.Equal(t, beforeErr+1, gatherMetricValue(t, "hibernator_api_rbac_reload_total", map[string]string{"result": "error"}))

	select {
	case ev := <-env.recorder.Events:
		assert.Contains(t, ev, "Warning RBACPolicyReloadFailed")
		assert.Contains(t, ev, "failed to load Casbin RBAC policy; keeping previous policy")
	case <-time.After(time.Second):
		t.Fatal("expected Warning RBACPolicyReloadFailed event on malformed RBAC ConfigMap")
	}

	// Recover with a valid ConfigMap update: flips APIRBACPolicyValid back to 1
	// and increments success counter.
	validV3 := rbacConfigMap("3", "p, github:alice, exceptions, get, team-a/*, allow")
	cm.Update(malformedV2, validV3)

	assert.False(t, env.enforcer.Enforce(alice, auth.ResourcePlans, auth.ActionGet, "team-a/app"))
	assert.True(t, env.enforcer.Enforce(alice, auth.ResourceExceptions, auth.ActionGet, "team-a/freeze"))
	assert.Equal(t, float64(1), gatherMetricValue(t, "hibernator_api_rbac_policy_valid", nil))
	assert.Equal(t, beforeSuccess+2, gatherMetricValue(t, "hibernator_api_rbac_reload_total", map[string]string{"result": "success"}))
	assert.Empty(t, env.recorder.Events)
}

func TestWatchersDeduplicateInitialRBACResourceVersion(t *testing.T) {
	env := newWatchEnv(t)
	alice := &auth.Principal{Subject: "github:alice"}
	cm := env.informers["ConfigMap"]

	// Simulate loadInitialRBACPolicy having already loaded RV "10".
	initialValid := rbacConfigMap("10", "p, github:alice, plans, get, dev/*, allow")
	require.NoError(t, env.enforcer.LoadFromConfigMap(initialValid))

	beforeSuccess := gatherMetricValue(t, "hibernator_api_rbac_reload_total", map[string]string{"result": "success"})
	beforeErr := gatherMetricValue(t, "hibernator_api_rbac_reload_total", map[string]string{"result": "error"})

	// Informer initial list replays the exact same RV "10": must be skipped (no double count).
	cm.AddInitial(initialValid)
	assert.Equal(t, beforeSuccess, gatherMetricValue(t, "hibernator_api_rbac_reload_total", map[string]string{"result": "success"}))
	assert.True(t, env.enforcer.Enforce(alice, auth.ResourcePlans, auth.ActionGet, "dev/app"))

	// Simulate a malformed RV "11" already attempted at startup: informer replay must not double-count or double-event.
	initialBad := rbacConfigMap("11", "p, bad-rule")
	require.Error(t, env.enforcer.LoadFromConfigMap(initialBad))
	cm.AddInitial(initialBad)
	assert.Equal(t, beforeErr, gatherMetricValue(t, "hibernator_api_rbac_reload_total", map[string]string{"result": "error"}))
	assert.Empty(t, env.recorder.Events)

	// A new RV "12" reloads normally.
	updatedV12 := rbacConfigMap("12", "p, github:alice, plans, get, prod/*, allow")
	cm.Update(initialBad, updatedV12)
	assert.Equal(t, beforeSuccess+1, gatherMetricValue(t, "hibernator_api_rbac_reload_total", map[string]string{"result": "success"}))
	assert.True(t, env.enforcer.Enforce(alice, auth.ResourcePlans, auth.ActionGet, "prod/app"))
	assert.False(t, env.enforcer.Enforce(alice, auth.ResourcePlans, auth.ActionGet, "dev/app"))

	// Deleting clears the seen RV so recreating with even the same RV reloads cleanly.
	cm.Delete(updatedV12)
	assert.Equal(t, beforeSuccess+2, gatherMetricValue(t, "hibernator_api_rbac_reload_total", map[string]string{"result": "success"}))
	assert.False(t, env.enforcer.HasSeenConfigMapVersion("12"))
}

func TestWatchersEmitSemanticActivityAndSeedAfterSync(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, hibernatorv1alpha1.AddToScheme(scheme))

	now := time.Now().UTC()
	existingPlan := &hibernatorv1alpha1.HibernatePlan{
		ObjectMeta: metav1.ObjectMeta{Namespace: "team-a", Name: "seeded-plan", ResourceVersion: "1"},
		Status: hibernatorv1alpha1.HibernatePlanStatus{
			Phase:              hibernatorv1alpha1.PhaseError,
			LastTransitionTime: &metav1.Time{Time: now.Add(-10 * time.Minute)},
			ErrorMessage:       "timeout",
		},
	}
	reader := fake.NewClientBuilder().WithScheme(scheme).WithObjects(existingPlan).Build()

	fakeInf := &informertest.FakeInformers{
		Scheme:         scheme,
		InformersByGVK: map[schema.GroupVersionKind]toolscache.SharedIndexInformer{},
	}
	informers := map[string]*initialListInformer{}
	for _, obj := range []client.Object{
		&hibernatorv1alpha1.HibernatePlan{},
		&hibernatorv1alpha1.ScheduleException{},
		&hibernatorv1alpha1.CloudProvider{},
		&hibernatorv1alpha1.K8SCluster{},
		&corev1.ConfigMap{},
	} {
		gvks, _, err := scheme.ObjectKinds(obj)
		require.NoError(t, err)
		inf := &initialListInformer{FakeInformer: controllertest.NewFakeInformer()}
		fakeInf.InformersByGVK[gvks[0]] = inf
		informers[gvks[0].Kind] = inf
	}

	cacheSpy := newSpyViewCache()
	bus := &recordingStreamBus{MemoryStreamBus: NewMemoryStreamBus()}
	activity := NewMemoryActivityStore(50)
	enforcer, err := auth.NewEnforcer("", "")
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	require.NoError(t, setupInformerWatchers(ctx, fakeInf, reader, cacheSpy, bus, activity, enforcer,
		watchTestRBACNamespace, watchTestRBACName, events.NewFakeRecorder(8), logr.Discard()))

	// Initial list add does not record live activity or broadcast.
	informers["HibernatePlan"].AddInitial(existingPlan)
	items, err := activity.List(ctx)
	require.NoError(t, err)
	assert.Empty(t, items)
	assert.Empty(t, bus.published())

	// Syncing only the 4 CRD informers triggers cold-start seeding without waiting on ConfigMap.
	for _, kind := range []string{"HibernatePlan", "ScheduleException", "CloudProvider", "K8SCluster"} {
		informers[kind].Synced()
	}
	require.Eventually(t, func() bool {
		list, _ := activity.List(ctx)
		return len(list) == 1
	}, 2*time.Second, 10*time.Millisecond)
	assert.Zero(t, cacheSpy.bumpCalls.Load(), "view cache epoch bump must still wait for ConfigMap informer sync")
	assert.Empty(t, bus.published(), "seeded events must never broadcast over SSE")

	// Syncing ConfigMap completes all informers and triggers the post-sync epoch bump.
	informers["ConfigMap"].Synced()
	require.Eventually(t, func() bool {
		return cacheSpy.bumpCalls.Load() == 1
	}, 2*time.Second, 10*time.Millisecond)

	// Live phase transition Active -> Error records plan.failed and broadcasts an activity SSE frame.
	oldP := &hibernatorv1alpha1.HibernatePlan{
		ObjectMeta: metav1.ObjectMeta{Namespace: "team-a", Name: "live-plan", ResourceVersion: "10"},
		Status:     hibernatorv1alpha1.HibernatePlanStatus{Phase: hibernatorv1alpha1.PhaseHibernating},
	}
	newP := oldP.DeepCopy()
	newP.ResourceVersion = "11"
	newP.Status.Phase = hibernatorv1alpha1.PhaseError
	newP.Status.ErrorMessage = "failed to stop RDS"
	informers["HibernatePlan"].Update(oldP, newP)

	// Restore ConfigMap update must NOT create an activity event.
	cm := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: "team-a", Name: "restore-live-plan", ResourceVersion: "1",
			Labels: map[string]string{wellknown.LabelPlan: "live-plan"},
		},
	}
	informers["ConfigMap"].Add(cm)

	items, err = activity.List(ctx)
	require.NoError(t, err)
	require.Len(t, items, 2)
	assert.Equal(t, v1.ActivityEventKindPlanFailed, items[0].Kind)
	assert.Equal(t, v1.ActivitySeverityError, items[0].Severity)
	assert.Equal(t, "failed to stop RDS", ptr.Deref(items[0].Detail, ""))

	var activityFrames int
	for _, ev := range bus.published() {
		if ev.Type == v1.FleetStreamEventTypeActivity {
			activityFrames++
		}
	}
	assert.Equal(t, 1, activityFrames)
}
