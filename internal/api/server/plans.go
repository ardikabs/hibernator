/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package server

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"sort"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	hibernatorv1alpha1 "github.com/ardikabs/hibernator/api/v1alpha1"
	"github.com/ardikabs/hibernator/internal/api/auth"
	"github.com/ardikabs/hibernator/internal/api/ownership"
	"github.com/ardikabs/hibernator/internal/api/readiness"
	v1 "github.com/ardikabs/hibernator/internal/api/v1"
	"github.com/ardikabs/hibernator/internal/audit"
	"github.com/ardikabs/hibernator/internal/restore"
	"github.com/ardikabs/hibernator/internal/wellknown"
)

// ListPlans lists HibernatePlans visible to the authenticated user.
func (s *Server) ListPlans(w http.ResponseWriter, r *http.Request, params v1.ListPlansParams) {
	principal, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized", "missing authenticated principal", nil)
		return
	}

	var listOpts []client.ListOption
	if params.Namespace != nil && strings.TrimSpace(*params.Namespace) != "" {
		listOpts = append(listOpts, client.InNamespace(strings.TrimSpace(*params.Namespace)))
	}

	var planList hibernatorv1alpha1.HibernatePlanList
	if err := s.client.List(r.Context(), &planList, listOpts...); err != nil {
		writeError(w, http.StatusInternalServerError, "list_failed", err.Error(), nil)
		return
	}

	authorized := auth.FilterAuthorized(s.enforcer, principal, auth.ResourcePlans, auth.ActionGet, planList.Items, func(p hibernatorv1alpha1.HibernatePlan) string {
		return p.Namespace + "/" + p.Name
	})

	sort.Slice(authorized, func(i, j int) bool {
		if authorized[i].Namespace == authorized[j].Namespace {
			return authorized[i].Name < authorized[j].Name
		}
		return authorized[i].Namespace < authorized[j].Namespace
	})

	items := make([]v1.HibernatePlan, 0, len(authorized))
	for i := range authorized {
		p := &authorized[i]
		cm := s.loadRestoreConfigMap(r.Context(), p.Namespace, p.Name)
		rd := readiness.Summarize(p, cm)
		items = append(items, toV1Plan(p, rd))
	}

	writeJSON(w, http.StatusOK, v1.PlanListResponse{Items: items})
}

// GetPlan fetches a single HibernatePlan with wakeup readiness and ownership info.
func (s *Server) GetPlan(w http.ResponseWriter, r *http.Request, namespace string, name string) {
	var plan hibernatorv1alpha1.HibernatePlan
	if err := s.client.Get(r.Context(), types.NamespacedName{Namespace: namespace, Name: name}, &plan); err != nil {
		if apierrors.IsNotFound(err) {
			writeError(w, http.StatusNotFound, "not_found", fmt.Sprintf("HibernatePlan %s/%s not found", namespace, name), nil)
			return
		}
		writeError(w, http.StatusInternalServerError, "get_failed", err.Error(), nil)
		return
	}

	cm := s.loadRestoreConfigMap(r.Context(), plan.Namespace, plan.Name)
	rd := readiness.Summarize(&plan, cm)
	out := toV1Plan(&plan, rd)
	s.populatePlanSchedule(r.Context(), &plan, &out)
	writeJSON(w, http.StatusOK, out)
}

// populatePlanSchedule fills out.Controls (including nextWakeUp) and out.NextEvent
// from a single namespace exception lookup. Listing exceptions is best-effort so a
// failure leaves the projections omitted rather than failing the plan read.
func (s *Server) populatePlanSchedule(ctx context.Context, plan *hibernatorv1alpha1.HibernatePlan, out *v1.HibernatePlan) {
	now := s.clock.Now()
	controls := toV1PlanControls(plan, now)
	if len(plan.Spec.Schedule.OffHours) > 0 {
		var excList hibernatorv1alpha1.ScheduleExceptionList
		if err := s.client.List(ctx, &excList, client.InNamespace(plan.Namespace)); err != nil {
			s.log.Error(err, "list exceptions for plan schedule projection", "namespace", plan.Namespace, "name", plan.Name)
		} else {
			_, schedExcs := summarizeActivePlanExceptions(plan, indexExceptionsByPlan(excList.Items)[plan.Namespace+"/"+plan.Name], now)
			controls.NextWakeUp = nextScheduledWakeUp(s.clock, plan, schedExcs)
			controls.InHibernationWindow = ptr.To(isInHibernationWindow(s.clock, plan, schedExcs))
			out.NextEvent = s.computePlanNextEvent(plan, controls.Suspended, schedExcs)
		}
	}
	out.Controls = &controls
}

// CreatePlan creates a HibernatePlan stamped with managed-by=hibernator and part-of=hibernator (D11).
func (s *Server) CreatePlan(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized", "missing authenticated principal", nil)
		return
	}

	var req v1.CreatePlanRequest
	if !decodeJSON(w, r, &req) {
		return
	}

	ns := strings.TrimSpace(req.Metadata.Namespace)
	name := strings.TrimSpace(req.Metadata.Name)
	if ns == "" || name == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "metadata.namespace and metadata.name are required", nil)
		return
	}

	if !s.enforceAndAudit(r, principal, auth.ResourcePlans, auth.ActionCreate, ns+"/"+name) {
		writeError(w, http.StatusForbidden, "forbidden", "insufficient permissions", nil)
		return
	}

	spec, err := fromV1PlanSpec(req.Spec)
	if err != nil {
		s.recordAPIAudit(r, principal, audit.OutcomeFailed, "plan.create", string(v1.AuditResourceKindHibernatePlan), ns, name,
			fmt.Sprintf("Failed to create HibernatePlan %s/%s", ns, name), err.Error())
		writeError(w, http.StatusBadRequest, "bad_request", err.Error(), nil)
		return
	}
	if !s.authorizeConnectorRefs(w, r, principal, ns, planConnectorRefs(spec)) {
		return
	}

	if err := validateProtectedMetadata(req.Metadata.Labels, req.Metadata.Annotations, nil, nil); err != nil {
		s.recordAPIAudit(r, principal, audit.OutcomeFailed, "plan.create", string(v1.AuditResourceKindHibernatePlan), ns, name,
			fmt.Sprintf("Failed to create HibernatePlan %s/%s", ns, name), err.Error())
		writeError(w, http.StatusBadRequest, "protected_metadata", err.Error(), nil)
		return
	}

	labels := maps.Clone(req.Metadata.Labels)
	if labels == nil {
		labels = make(map[string]string)
	}
	labels[wellknown.LabelManagedBy] = wellknown.AppName
	labels[wellknown.LabelPartOf] = wellknown.AppName

	plan := &hibernatorv1alpha1.HibernatePlan{
		ObjectMeta: metav1.ObjectMeta{
			Name:        name,
			Namespace:   ns,
			Labels:      labels,
			Annotations: createAnnotations(req.Metadata.Annotations),
		},
		Spec: spec,
	}

	if err := s.client.Create(r.Context(), plan); err != nil {
		s.recordAPIAudit(r, principal, audit.OutcomeFailed, "plan.create", string(v1.AuditResourceKindHibernatePlan), ns, name,
			fmt.Sprintf("Failed to create HibernatePlan %s/%s", ns, name), err.Error())
		if apierrors.IsAlreadyExists(err) {
			writeError(w, http.StatusConflict, "already_exists", err.Error(), nil)
			return
		}
		if writeKubeRejection(w, err) {
			return
		}
		writeError(w, http.StatusInternalServerError, "create_failed", err.Error(), nil)
		return
	}

	s.recordAPIAudit(r, principal, audit.OutcomeAllowed, "plan.create", string(v1.AuditResourceKindHibernatePlan), ns, name,
		fmt.Sprintf("Created HibernatePlan %s/%s (%d targets, suspend=%t)", ns, name, len(plan.Spec.Targets), plan.Spec.Suspend), "")
	cand := buildPlanCreatedActivity(plan, principal.Subject, s.clock.Now().UTC())
	s.recordActivity(r.Context(), cand.event, cand.dedupeKey)
	_ = s.cache.BumpEpoch(r.Context())
	rd := readiness.Summarize(plan, nil)
	writeJSON(w, http.StatusCreated, toV1Plan(plan, rd))
}

// UpdatePlan updates an editable HibernatePlan, returning 409 Conflict for GitOps-managed objects (D10).
func (s *Server) UpdatePlan(w http.ResponseWriter, r *http.Request, namespace string, name string) {
	principal, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized", "missing authenticated principal", nil)
		return
	}

	// Read live, not from the cache, so the guards below never compare against a version
	// older than the caller's previous save.
	var existing hibernatorv1alpha1.HibernatePlan
	if err := s.apiReader.Get(r.Context(), types.NamespacedName{Namespace: namespace, Name: name}, &existing); err != nil {
		s.recordAPIAudit(r, principal, audit.OutcomeFailed, "plan.update", string(v1.AuditResourceKindHibernatePlan), namespace, name,
			fmt.Sprintf("Failed to update HibernatePlan %s/%s", namespace, name), err.Error())
		if apierrors.IsNotFound(err) {
			writeError(w, http.StatusNotFound, "not_found", fmt.Sprintf("HibernatePlan %s/%s not found", namespace, name), nil)
			return
		}
		writeError(w, http.StatusInternalServerError, "get_failed", err.Error(), nil)
		return
	}

	info := ownership.Classify(&existing)
	if !info.Editable {
		s.recordAPIAudit(r, principal, audit.OutcomeFailed, "plan.update", string(v1.AuditResourceKindHibernatePlan), namespace, name,
			fmt.Sprintf("Failed to update HibernatePlan %s/%s", namespace, name), info.Reason)
		writeError(w, http.StatusConflict, "gitops_managed", info.Reason, toV1OwnershipPtr(info))
		return
	}

	var req v1.UpdatePlanRequest
	if !decodeJSON(w, r, &req) {
		return
	}

	rv, labels, annotations := updateMetadataFields(req.Metadata)
	if rv != "" && rv != existing.ResourceVersion {
		reason := fmt.Sprintf("HibernatePlan %s/%s was modified (resourceVersion %s, now %s); reload and retry", namespace, name, rv, existing.ResourceVersion)
		s.recordAPIAudit(r, principal, audit.OutcomeFailed, "plan.update", string(v1.AuditResourceKindHibernatePlan), namespace, name,
			fmt.Sprintf("Failed to update HibernatePlan %s/%s", namespace, name), reason)
		writeError(w, http.StatusConflict, "conflict", reason, nil)
		return
	}
	if err := validateProtectedMetadata(labels, annotations, existing.Labels, existing.Annotations); err != nil {
		s.recordAPIAudit(r, principal, audit.OutcomeFailed, "plan.update", string(v1.AuditResourceKindHibernatePlan), namespace, name,
			fmt.Sprintf("Failed to update HibernatePlan %s/%s", namespace, name), err.Error())
		writeError(w, http.StatusBadRequest, "protected_metadata", err.Error(), nil)
		return
	}

	spec, err := fromV1PlanSpec(req.Spec)
	if err != nil {
		s.recordAPIAudit(r, principal, audit.OutcomeFailed, "plan.update", string(v1.AuditResourceKindHibernatePlan), namespace, name,
			fmt.Sprintf("Failed to update HibernatePlan %s/%s", namespace, name), err.Error())
		writeError(w, http.StatusBadRequest, "bad_request", err.Error(), nil)
		return
	}
	if !s.authorizeConnectorRefs(w, r, principal, namespace, planConnectorRefs(spec)) {
		return
	}

	// The copy keeps the read object's resourceVersion, and Update sends it, so
	// the API server rejects the write atomically if the object changed since our
	// read. The guard above already ensured a client rv equals that version.
	updated := existing.DeepCopy()
	updated.Spec = spec
	updated.Labels = mergeMetadata(updated.Labels, labels, isReservedLabel)
	updated.Annotations = mergeMetadata(updated.Annotations, annotations, isReservedAnnotation)

	if err := s.client.Update(r.Context(), updated); err != nil {
		s.recordAPIAudit(r, principal, audit.OutcomeFailed, "plan.update", string(v1.AuditResourceKindHibernatePlan), namespace, name,
			fmt.Sprintf("Failed to update HibernatePlan %s/%s", namespace, name), err.Error())
		if apierrors.IsConflict(err) {
			writeError(w, http.StatusConflict, "conflict", err.Error(), nil)
			return
		}
		if writeKubeRejection(w, err) {
			return
		}
		writeError(w, http.StatusInternalServerError, "update_failed", err.Error(), nil)
		return
	}

	summary := fmt.Sprintf("Updated HibernatePlan %s/%s", namespace, name)
	if existing.Spec.Suspend != updated.Spec.Suspend {
		action := v1.PlanActionResume
		detail := "spec.suspend set to false"
		if updated.Spec.Suspend {
			action = v1.PlanActionSuspend
			detail = "spec.suspend set to true"
		}
		summary = fmt.Sprintf("Updated HibernatePlan %s/%s (%s)", namespace, name, detail)
		cand := buildPlanActionActivity(updated, action, principal.Subject, detail, s.clock.Now().UTC())
		s.recordActivity(r.Context(), cand.event, cand.dedupeKey)
	}
	s.recordAPIAudit(r, principal, audit.OutcomeAllowed, "plan.update", string(v1.AuditResourceKindHibernatePlan), namespace, name, summary, "")
	_ = s.cache.BumpEpoch(r.Context())
	cm := s.loadRestoreConfigMap(r.Context(), updated.Namespace, updated.Name)
	rd := readiness.Summarize(updated, cm)
	writeJSON(w, http.StatusOK, toV1Plan(updated, rd))
}

// DeletePlan deletes an editable HibernatePlan, returning 409 Conflict for GitOps-managed objects (D10).
func (s *Server) DeletePlan(w http.ResponseWriter, r *http.Request, namespace string, name string) {
	principal, _ := auth.PrincipalFromContext(r.Context())

	// Read live, not from the cache, so the guards below never compare against a version
	// older than the caller's previous save.
	var existing hibernatorv1alpha1.HibernatePlan
	if err := s.apiReader.Get(r.Context(), types.NamespacedName{Namespace: namespace, Name: name}, &existing); err != nil {
		s.recordAPIAudit(r, principal, audit.OutcomeFailed, "plan.delete", string(v1.AuditResourceKindHibernatePlan), namespace, name,
			fmt.Sprintf("Failed to delete HibernatePlan %s/%s", namespace, name), err.Error())
		if apierrors.IsNotFound(err) {
			writeError(w, http.StatusNotFound, "not_found", fmt.Sprintf("HibernatePlan %s/%s not found", namespace, name), nil)
			return
		}
		writeError(w, http.StatusInternalServerError, "get_failed", err.Error(), nil)
		return
	}

	info := ownership.Classify(&existing)
	if !info.Editable {
		s.recordAPIAudit(r, principal, audit.OutcomeFailed, "plan.delete", string(v1.AuditResourceKindHibernatePlan), namespace, name,
			fmt.Sprintf("Failed to delete HibernatePlan %s/%s", namespace, name), info.Reason)
		writeError(w, http.StatusConflict, "gitops_managed", info.Reason, toV1OwnershipPtr(info))
		return
	}

	// Preconditions make the API server refuse the delete if the object changed
	// between the read above and now (e.g. GitOps adopted it).
	preconditions := client.Preconditions{UID: &existing.UID, ResourceVersion: &existing.ResourceVersion}
	if err := s.client.Delete(r.Context(), &existing, preconditions); err != nil {
		s.recordAPIAudit(r, principal, audit.OutcomeFailed, "plan.delete", string(v1.AuditResourceKindHibernatePlan), namespace, name,
			fmt.Sprintf("Failed to delete HibernatePlan %s/%s", namespace, name), err.Error())
		if apierrors.IsConflict(err) {
			writeError(w, http.StatusConflict, "conflict", fmt.Sprintf("HibernatePlan %s/%s changed since it was read; reload and retry: %v", namespace, name, err), nil)
			return
		}
		if apierrors.IsNotFound(err) {
			writeError(w, http.StatusNotFound, "not_found", fmt.Sprintf("HibernatePlan %s/%s not found", namespace, name), nil)
			return
		}
		if writeKubeRejection(w, err) {
			return
		}
		writeError(w, http.StatusInternalServerError, "delete_failed", err.Error(), nil)
		return
	}

	s.recordAPIAudit(r, principal, audit.OutcomeAllowed, "plan.delete", string(v1.AuditResourceKindHibernatePlan), namespace, name,
		fmt.Sprintf("Deleted HibernatePlan %s/%s", namespace, name), "")
	if existing.DeletionTimestamp == nil {
		subject := ""
		if principal != nil {
			subject = principal.Subject
		}
		cand := buildPlanDeletedActivity(&existing, subject, s.clock.Now().UTC())
		s.recordActivity(r.Context(), cand.event, cand.dedupeKey)
	}
	_ = s.cache.BumpEpoch(r.Context())
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) loadRestoreConfigMap(ctx context.Context, namespace, planName string) *corev1.ConfigMap {
	var cm corev1.ConfigMap
	err := s.client.Get(ctx, types.NamespacedName{
		Namespace: namespace,
		Name:      restore.GetRestoreConfigMap(planName),
	}, &cm)
	if err != nil {
		return nil
	}
	return &cm
}
