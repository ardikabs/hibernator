/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package server

import (
	"context"
	"fmt"
	"time"

	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/tools/cache"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	crcache "sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"

	hibernatorv1alpha1 "github.com/ardikabs/hibernator/api/v1alpha1"
	"github.com/ardikabs/hibernator/internal/api/auth"
	v1 "github.com/ardikabs/hibernator/internal/api/v1"
	"github.com/ardikabs/hibernator/internal/metrics"
	"github.com/ardikabs/hibernator/internal/wellknown"
)

// SetupInformerWatchers registers controller-runtime cache event handlers to
// invalidate cached API views, publish SSE fleet delta events, and hot-reload
// Casbin RBAC policies when the RBAC ConfigMap changes.
func SetupInformerWatchers(
	ctx context.Context,
	mgr ctrl.Manager,
	viewCache ViewCache,
	bus StreamBus,
	activity ActivityStore,
	enforcer *auth.Enforcer,
	rbacNamespace string,
	rbacName string,
	log logr.Logger,
) error {
	if mgr == nil {
		return fmt.Errorf("manager must not be nil")
	}
	return setupInformerWatchers(ctx, mgr.GetCache(), mgr.GetClient(), viewCache, bus, activity, enforcer, rbacNamespace, rbacName, mgr.GetEventRecorder("hibernator-api"), log)
}

// fleetEventFunc builds the fleet event describing obj, leaving Type and
// Timestamp to the caller. It returns false when obj is not the watched type.
type fleetEventFunc func(obj any) (v1.FleetStreamEvent, bool)

type fleetActivityHooks struct {
	onAdd    func(obj any, now time.Time) []activityCandidate
	onUpdate func(oldObj, newObj any, now time.Time) []activityCandidate
	onDelete func(obj any, now time.Time) []activityCandidate
}

func setupInformerWatchers(
	ctx context.Context,
	informers crcache.Informers,
	reader client.Reader,
	viewCache ViewCache,
	bus StreamBus,
	activity ActivityStore,
	enforcer *auth.Enforcer,
	rbacNamespace string,
	rbacName string,
	recorder events.EventRecorder,
	log logr.Logger,
) error {
	if log.GetSink() == nil {
		log = logr.Discard()
	}

	var synced []cache.DoneChecker
	var crdSynced []cache.DoneChecker
	register := func(obj client.Object, isCRD bool, handler cache.ResourceEventHandlerDetailedFuncs) error {
		checker, err := registerHandler(ctx, informers, obj, handler)
		if err != nil {
			return err
		}
		synced = append(synced, checker)
		if isCRD {
			crdSynced = append(crdSynced, checker)
		}
		return nil
	}

	// The initial list replays every existing object as an add. Those are not
	// changes, and forwarding them would bump the epoch and broadcast to every
	// SSE client once per object on each start; SSE clients load their initial
	// state over REST instead.
	watchFleet := func(obj client.Object, updated, deleted v1.FleetStreamEventType, toEvent fleetEventFunc, hooks fleetActivityHooks) error {
		publish := func(evType v1.FleetStreamEventType, changed any, now time.Time) {
			ev, ok := toEvent(changed)
			if !ok {
				return
			}
			ev.Type = evType
			ev.Timestamp = now
			invalidateAndPublish(ctx, viewCache, bus, log, ev)
		}
		emitActivity := func(candidates []activityCandidate) {
			if activity == nil {
				return
			}
			for _, cand := range candidates {
				recordActivity(ctx, activity, bus, log, cand.event, cand.dedupeKey)
			}
		}
		return register(obj, true, cache.ResourceEventHandlerDetailedFuncs{
			AddFunc: func(obj any, isInInitialList bool) {
				if !isInInitialList {
					now := time.Now().UTC()
					publish(updated, obj, now)
					if hooks.onAdd != nil {
						emitActivity(hooks.onAdd(obj, now))
					}
				}
			},
			UpdateFunc: func(oldObj, newObj any) {
				now := time.Now().UTC()
				publish(updated, newObj, now)
				if hooks.onUpdate != nil {
					emitActivity(hooks.onUpdate(oldObj, newObj, now))
				}
			},
			DeleteFunc: func(obj any) {
				now := time.Now().UTC()
				unwrapped := unwrapDeleted(obj)
				publish(deleted, unwrapped, now)
				if hooks.onDelete != nil {
					emitActivity(hooks.onDelete(unwrapped, now))
				}
			},
		})
	}

	if err := watchFleet(&hibernatorv1alpha1.HibernatePlan{},
		v1.FleetStreamEventTypePlanUpdated, v1.FleetStreamEventTypePlanDeleted,
		func(obj any) (v1.FleetStreamEvent, bool) {
			plan, ok := obj.(*hibernatorv1alpha1.HibernatePlan)
			if !ok {
				return v1.FleetStreamEvent{}, false
			}
			return v1.FleetStreamEvent{
				ResourceKind:    ptrFleetKind(v1.FleetStreamResourceKindHibernatePlan),
				Namespace:       optString(plan.Namespace),
				Name:            optString(plan.Name),
				ResourceVersion: optString(plan.ResourceVersion),
				Phase:           planPhasePtr(plan.Status.Phase),
			}, true
		},
		fleetActivityHooks{
			onAdd: func(obj any, now time.Time) []activityCandidate {
				plan, ok := obj.(*hibernatorv1alpha1.HibernatePlan)
				if !ok {
					return nil
				}
				return []activityCandidate{buildPlanCreatedActivity(plan, "", now)}
			},
			onUpdate: func(oldObj, newObj any, now time.Time) []activityCandidate {
				oldPlan, ok1 := oldObj.(*hibernatorv1alpha1.HibernatePlan)
				newPlan, ok2 := newObj.(*hibernatorv1alpha1.HibernatePlan)
				if !ok1 || !ok2 {
					return nil
				}
				return diffPlanUpdate(oldPlan, newPlan, now)
			},
			onDelete: func(obj any, now time.Time) []activityCandidate {
				plan, ok := obj.(*hibernatorv1alpha1.HibernatePlan)
				if !ok {
					return nil
				}
				return []activityCandidate{buildPlanDeletedActivity(plan, "", now)}
			},
		},
	); err != nil {
		return fmt.Errorf("watch HibernatePlans: %w", err)
	}

	if err := watchFleet(&hibernatorv1alpha1.ScheduleException{},
		v1.FleetStreamEventTypeExceptionUpdated, v1.FleetStreamEventTypeExceptionDeleted,
		func(obj any) (v1.FleetStreamEvent, bool) {
			exc, ok := obj.(*hibernatorv1alpha1.ScheduleException)
			if !ok {
				return v1.FleetStreamEvent{}, false
			}
			return v1.FleetStreamEvent{
				ResourceKind:    ptrFleetKind(v1.FleetStreamResourceKindScheduleException),
				Namespace:       optString(exc.Namespace),
				Name:            optString(exc.Name),
				ResourceVersion: optString(exc.ResourceVersion),
			}, true
		},
		fleetActivityHooks{
			onAdd: func(obj any, now time.Time) []activityCandidate {
				exc, ok := obj.(*hibernatorv1alpha1.ScheduleException)
				if !ok {
					return nil
				}
				return []activityCandidate{buildExceptionCreatedActivity(exc, "", now)}
			},
			onUpdate: func(oldObj, newObj any, now time.Time) []activityCandidate {
				oldExc, ok1 := oldObj.(*hibernatorv1alpha1.ScheduleException)
				newExc, ok2 := newObj.(*hibernatorv1alpha1.ScheduleException)
				if !ok1 || !ok2 {
					return nil
				}
				return diffExceptionUpdate(oldExc, newExc, now)
			},
			onDelete: func(obj any, now time.Time) []activityCandidate {
				exc, ok := obj.(*hibernatorv1alpha1.ScheduleException)
				if !ok {
					return nil
				}
				return []activityCandidate{buildExceptionDeletedActivity(exc, "", now)}
			},
		},
	); err != nil {
		return fmt.Errorf("watch ScheduleExceptions: %w", err)
	}

	if err := watchFleet(&hibernatorv1alpha1.CloudProvider{},
		v1.FleetStreamEventTypeConnectorUpdated, v1.FleetStreamEventTypeConnectorDeleted,
		func(obj any) (v1.FleetStreamEvent, bool) {
			cp, ok := obj.(*hibernatorv1alpha1.CloudProvider)
			if !ok {
				return v1.FleetStreamEvent{}, false
			}
			return v1.FleetStreamEvent{
				ResourceKind:    ptrFleetKind(v1.FleetStreamResourceKindCloudProvider),
				Namespace:       optString(cp.Namespace),
				Name:            optString(cp.Name),
				ResourceVersion: optString(cp.ResourceVersion),
			}, true
		},
		fleetActivityHooks{
			onAdd: func(obj any, now time.Time) []activityCandidate {
				cp, ok := obj.(*hibernatorv1alpha1.CloudProvider)
				if !ok {
					return nil
				}
				if cand, ok := buildConnectorCreatedActivity(cp, "", now); ok {
					return []activityCandidate{cand}
				}
				return nil
			},
			onUpdate: func(oldObj, newObj any, now time.Time) []activityCandidate {
				oldCP, ok1 := oldObj.(*hibernatorv1alpha1.CloudProvider)
				newCP, ok2 := newObj.(*hibernatorv1alpha1.CloudProvider)
				if !ok1 || !ok2 {
					return nil
				}
				return diffCloudProviderUpdate(oldCP, newCP, now)
			},
			onDelete: func(obj any, now time.Time) []activityCandidate {
				cp, ok := obj.(*hibernatorv1alpha1.CloudProvider)
				if !ok {
					return nil
				}
				if cand, ok := buildConnectorDeletedActivity(cp, "", now); ok {
					return []activityCandidate{cand}
				}
				return nil
			},
		},
	); err != nil {
		return fmt.Errorf("watch CloudProviders: %w", err)
	}

	if err := watchFleet(&hibernatorv1alpha1.K8SCluster{},
		v1.FleetStreamEventTypeConnectorUpdated, v1.FleetStreamEventTypeConnectorDeleted,
		func(obj any) (v1.FleetStreamEvent, bool) {
			kc, ok := obj.(*hibernatorv1alpha1.K8SCluster)
			if !ok {
				return v1.FleetStreamEvent{}, false
			}
			return v1.FleetStreamEvent{
				ResourceKind:    ptrFleetKind(v1.FleetStreamResourceKindK8SCluster),
				Namespace:       optString(kc.Namespace),
				Name:            optString(kc.Name),
				ResourceVersion: optString(kc.ResourceVersion),
			}, true
		},
		fleetActivityHooks{
			onAdd: func(obj any, now time.Time) []activityCandidate {
				kc, ok := obj.(*hibernatorv1alpha1.K8SCluster)
				if !ok {
					return nil
				}
				if cand, ok := buildConnectorCreatedActivity(kc, "", now); ok {
					return []activityCandidate{cand}
				}
				return nil
			},
			onUpdate: func(oldObj, newObj any, now time.Time) []activityCandidate {
				oldKC, ok1 := oldObj.(*hibernatorv1alpha1.K8SCluster)
				newKC, ok2 := newObj.(*hibernatorv1alpha1.K8SCluster)
				if !ok1 || !ok2 {
					return nil
				}
				return diffK8SClusterUpdate(oldKC, newKC, now)
			},
			onDelete: func(obj any, now time.Time) []activityCandidate {
				kc, ok := obj.(*hibernatorv1alpha1.K8SCluster)
				if !ok {
					return nil
				}
				if cand, ok := buildConnectorDeletedActivity(kc, "", now); ok {
					return []activityCandidate{cand}
				}
				return nil
			},
		},
	); err != nil {
		return fmt.Errorf("watch K8SClusters: %w", err)
	}

	onConfigMap := func(deleted, isInInitialList bool, obj any) {
		cm, ok := obj.(*corev1.ConfigMap)
		if !ok {
			return
		}
		// The RBAC branch ignores isInInitialList on purpose: the startup read
		// can miss or fail, and the initial list is then the first time this
		// process sees the policy. When startup already attempted this exact
		// ResourceVersion, skip to avoid double-reloading metrics and events.
		if enforcer != nil && rbacName != "" && cm.Namespace == rbacNamespace && cm.Name == rbacName {
			if deleted {
				if err := enforcer.Reload("", ""); err != nil {
					metrics.APIRBACPolicyValid.Set(0)
					metrics.APIRBACReloadTotal.WithLabelValues("error").Inc()
					log.Error(err, "failed to clear Casbin policy on RBAC ConfigMap deletion")
				} else {
					metrics.APIRBACPolicyValid.Set(1)
					metrics.APIRBACReloadTotal.WithLabelValues("success").Inc()
				}
				return
			}
			if enforcer.HasSeenConfigMapVersion(cm.ResourceVersion) {
				return
			}
			if err := enforcer.LoadFromConfigMap(cm); err != nil {
				metrics.APIRBACPolicyValid.Set(0)
				metrics.APIRBACReloadTotal.WithLabelValues("error").Inc()
				if recorder != nil {
					recorder.Eventf(cm, nil, corev1.EventTypeWarning, "RBACPolicyReloadFailed", "ReloadRBACPolicy",
						"failed to load Casbin RBAC policy; keeping previous policy: %v", err)
				}
				log.Error(err, "failed to reload Casbin policy from RBAC ConfigMap; keeping previous policy",
					"namespace", cm.Namespace, "name", cm.Name)
			} else {
				metrics.APIRBACPolicyValid.Set(1)
				metrics.APIRBACReloadTotal.WithLabelValues("success").Inc()
				log.Info("reloaded Casbin RBAC policy from ConfigMap", "namespace", cm.Namespace, "name", cm.Name)
			}
			return
		}

		if isInInitialList {
			return
		}
		if planName := cm.Labels[wellknown.LabelPlan]; planName != "" {
			invalidateAndPublish(ctx, viewCache, bus, log, v1.FleetStreamEvent{
				Type:            v1.FleetStreamEventTypePlanUpdated,
				ResourceKind:    ptrFleetKind(v1.FleetStreamResourceKindHibernatePlan),
				Namespace:       optString(cm.Namespace),
				Name:            optString(planName),
				ResourceVersion: optString(cm.ResourceVersion),
				Timestamp:       time.Now().UTC(),
			})
		}
	}

	if err := register(&corev1.ConfigMap{}, false, cache.ResourceEventHandlerDetailedFuncs{
		AddFunc: func(obj any, isInInitialList bool) { onConfigMap(false, isInInitialList, obj) },
		UpdateFunc: func(oldObj, obj any) {
			onConfigMap(false, false, obj)
			// Losing or changing the plan label also ends this ConfigMap's
			// contribution to the plan it used to belong to.
			oldCM, oldOK := oldObj.(*corev1.ConfigMap)
			newCM, newOK := obj.(*corev1.ConfigMap)
			if oldOK && newOK && oldCM.Labels[wellknown.LabelPlan] != "" &&
				oldCM.Labels[wellknown.LabelPlan] != newCM.Labels[wellknown.LabelPlan] &&
				(enforcer == nil || rbacName == "" || oldCM.Namespace != rbacNamespace || oldCM.Name != rbacName) {
				onConfigMap(false, false, oldObj)
			}
		},
		DeleteFunc: func(obj any) { onConfigMap(true, false, unwrapDeleted(obj)) },
	}); err != nil {
		return fmt.Errorf("watch ConfigMaps: %w", err)
	}

	if viewCache != nil {
		// Views cached in Valkey can outlive this process and predate writes
		// made while no watcher ran. The suppressed initial-list adds would
		// have invalidated them, so one bump after sync stands in for all.
		go func() {
			if !cache.WaitFor(ctx, "", synced...) {
				return
			}
			if err := viewCache.BumpEpoch(ctx); err != nil {
				log.Error(err, "failed to bump view cache epoch after informer sync")
			}
		}()
	}

	if activity != nil && reader != nil {
		// Cold-start activity seeding only reads the four CRD informers, so it
		// does not need to block on the cluster-wide ConfigMap informer.
		go func() {
			if !cache.WaitFor(ctx, "", crdSynced...) {
				return
			}
			if err := seedActivityStore(ctx, reader, activity, time.Now().UTC()); err != nil {
				log.Error(err, "failed to seed activity store after CRD informer sync")
			}
		}()
	}

	return nil
}

// registerHandler adds handler to obj's informer and returns a checker that
// is done once the handler has received the informer's initial list.
func registerHandler(
	ctx context.Context,
	informers crcache.Informers,
	obj client.Object,
	handler cache.ResourceEventHandlerDetailedFuncs,
) (cache.DoneChecker, error) {
	inf, err := informers.GetInformer(ctx, obj)
	if err != nil {
		return nil, err
	}
	if onUpdate := handler.UpdateFunc; onUpdate != nil {
		handler.UpdateFunc = func(oldObj, newObj any) {
			if isNoopUpdate(oldObj, newObj) {
				return
			}
			onUpdate(oldObj, newObj)
		}
	}
	reg, err := inf.AddEventHandler(handler)
	if err != nil {
		return nil, err
	}
	return reg.HasSyncedChecker(), nil
}

// isNoopUpdate reports a periodic resync, which redelivers the cached object
// unchanged. The apiserver bumps resourceVersion on every write, so an equal
// version means identical content and nothing to invalidate or reload.
func isNoopUpdate(oldObj, newObj any) bool {
	o, ok := oldObj.(client.Object)
	if !ok {
		return false
	}
	n, ok := newObj.(client.Object)
	if !ok {
		return false
	}
	rv := n.GetResourceVersion()
	return rv != "" && rv == o.GetResourceVersion()
}

func invalidateAndPublish(ctx context.Context, viewCache ViewCache, bus StreamBus, log logr.Logger, ev v1.FleetStreamEvent) {
	if viewCache != nil {
		if err := viewCache.BumpEpoch(ctx); err != nil {
			log.Error(err, "failed to bump view cache epoch")
		}
	}
	if bus != nil {
		if err := bus.PublishFleetEvent(ctx, ev); err != nil {
			log.Error(err, "failed to publish fleet stream event", "type", ev.Type)
		}
	}
}

func unwrapDeleted(obj any) any {
	if d, ok := obj.(cache.DeletedFinalStateUnknown); ok {
		return d.Obj
	}
	return obj
}

func ptrFleetKind(k v1.FleetStreamResourceKind) *v1.FleetStreamResourceKind {
	return &k
}

func planPhasePtr(p hibernatorv1alpha1.PlanPhase) *v1.PlanPhase {
	if p == "" {
		return nil
	}
	v := v1.PlanPhase(p)
	return &v
}
