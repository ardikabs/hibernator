/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"

	hibernatorv1alpha1 "github.com/ardikabs/hibernator/api/v1alpha1"
	"github.com/ardikabs/hibernator/internal/api/readiness"
	v1 "github.com/ardikabs/hibernator/internal/api/v1"
	"github.com/ardikabs/hibernator/internal/restore"
	"github.com/ardikabs/hibernator/internal/wellknown"
)

// restoreEntrySuffix is the ConfigMap data key suffix of a target's restore entry (`<target>.json`).
const restoreEntrySuffix = ".json"

// GetPlanRestore returns the restore data saved for a plan: per target, the resource state
// captured at hibernation that wakeup restores. It reads the plan's restore ConfigMap, the
// same object `kubectl hibernator restore list|inspect` reads, and never writes it. The
// ConfigMap comes from the API server, not the informer cache: its resourceVersion guards the
// next change, and a lagging cache would hand back the data from before the last one.
func (s *Server) GetPlanRestore(w http.ResponseWriter, r *http.Request, namespace string, name string) {
	ctx := r.Context()

	var plan hibernatorv1alpha1.HibernatePlan
	if err := s.client.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, &plan); err != nil {
		if apierrors.IsNotFound(err) {
			writeError(w, http.StatusNotFound, "not_found", fmt.Sprintf("HibernatePlan %s/%s not found", namespace, name), nil)
			return
		}
		writeError(w, http.StatusInternalServerError, "get_failed", err.Error(), nil)
		return
	}

	var cm corev1.ConfigMap
	err := s.apiReader.Get(ctx, types.NamespacedName{Namespace: namespace, Name: restore.GetRestoreConfigMap(name)}, &cm)
	switch {
	case apierrors.IsNotFound(err):
		// The restore point is created on the first hibernation.
		writeJSON(w, http.StatusOK, toV1PlanRestore(&plan, nil))
		return
	case err != nil:
		writeError(w, http.StatusInternalServerError, "get_failed", fmt.Sprintf("read restore data: %v", err), nil)
		return
	}

	writeJSON(w, http.StatusOK, toV1PlanRestore(&plan, &cm))
}

// toV1PlanRestore builds the restore view of a plan. A nil cm means the plan has no restore
// data yet. Both GET and the change endpoint answer with it, so a client sees the same shape
// after an edit as on a fresh read.
func toV1PlanRestore(plan *hibernatorv1alpha1.HibernatePlan, cm *corev1.ConfigMap) v1.PlanRestoreResponse {
	resp := v1.PlanRestoreResponse{Namespace: plan.Namespace, Plan: plan.Name, Targets: []v1.RestoreTarget{}}
	if cm == nil {
		return resp
	}
	resp.Targets = toV1RestoreTargets(plan, cm)
	if cm.ResourceVersion != "" {
		resp.ResourceVersion = optString(cm.ResourceVersion)
	}
	if by := cm.Annotations[wellknown.AnnotationRestoreModifiedBy]; by != "" {
		resp.ModifiedBy = optString(by)
	}
	if raw := cm.Annotations[wellknown.AnnotationRestoreModifiedAt]; raw != "" {
		if at, err := time.Parse(time.RFC3339, raw); err == nil {
			at = at.UTC()
			resp.ModifiedAt = &at
		}
	}
	return resp
}

// toV1RestoreTargets converts every `<target>.json` entry of cm. Targets the plan defines come
// first in spec order, then leftover entries by name, so the view follows the plan's layout.
func toV1RestoreTargets(plan *hibernatorv1alpha1.HibernatePlan, cm *corev1.ConfigMap) []v1.RestoreTarget {
	order := make(map[string]int, len(plan.Spec.Targets))
	for i, t := range plan.Spec.Targets {
		order[t.Name] = i
	}

	activePlan := readiness.IsPlanEffectivelyActive(plan)
	targets := make([]v1.RestoreTarget, 0, len(cm.Data))
	for key, raw := range cm.Data {
		targetName, ok := strings.CutSuffix(key, restoreEntrySuffix)
		if !ok || targetName == "" {
			continue
		}
		_, inPlan := order[targetName]
		restored := cm.Annotations[wellknown.AnnotationRestoredPrefix+targetName] == "true"
		targets = append(targets, toV1RestoreTarget(targetName, raw, inPlan, restored, activePlan))
	}

	sort.SliceStable(targets, func(i, j int) bool {
		oi, iIn := order[targets[i].Target]
		oj, jIn := order[targets[j].Target]
		switch {
		case iIn && jIn:
			return oi < oj
		case iIn != jIn:
			return iIn
		default:
			return targets[i].Target < targets[j].Target
		}
	})
	return targets
}

func toV1RestoreTarget(targetName, raw string, inPlan, restored, activePlan bool) v1.RestoreTarget {
	out := v1.RestoreTarget{
		Target:    targetName,
		InPlan:    inPlan,
		Restored:  restored,
		Resources: []v1.RestoreResource{},
	}

	var data restore.Data
	if err := json.Unmarshal([]byte(raw), &data); err != nil {
		out.Error = optString(fmt.Sprintf("unreadable restore entry: %v", err))
		return out
	}

	if data.Target != "" {
		out.Target = data.Target
	}
	out.Executor = data.Executor
	out.IsLive = data.IsLive
	if out.IsLive {
		out.Restored = false
	} else if !out.Restored && inPlan && activePlan && data.CycleID == "" {
		out.Restored = true
	}
	out.Version = data.Version
	out.CycleId = optString(data.CycleID)
	if !data.CreatedAt.IsZero() {
		t := data.CreatedAt.UTC()
		out.CreatedAt = &t
	}
	if data.CapturedAt != nil && !data.CapturedAt.IsZero() {
		t := data.CapturedAt.UTC()
		out.CapturedAt = &t
	}

	ids := make([]string, 0, len(data.State))
	for id := range data.State {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	for _, id := range ids {
		res := v1.RestoreResource{Id: id, State: stateObject(data.State[id])}
		if st, ok := data.Status[id]; ok {
			res.StaleCount = st.StaleCount
			res.Excluded = st.Excluded
			if st.LastReportedAt != nil && !st.LastReportedAt.IsZero() {
				t := st.LastReportedAt.UTC()
				res.LastReportedAt = &t
			}
		}
		out.Resources = append(out.Resources, res)
	}
	return out
}

// stateObject keeps the contract's state an object: executors save objects, and anything else
// is wrapped rather than dropped.
func stateObject(v any) map[string]any {
	if m, ok := v.(map[string]any); ok {
		return m
	}
	return map[string]any{"value": v}
}
