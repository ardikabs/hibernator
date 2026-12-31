/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package server

import (
	"fmt"
	"maps"
	"net/http"
	"sort"
	"strings"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	hibernatorv1alpha1 "github.com/ardikabs/hibernator/api/v1alpha1"
	"github.com/ardikabs/hibernator/internal/api/auth"
	"github.com/ardikabs/hibernator/internal/api/ownership"
	v1 "github.com/ardikabs/hibernator/internal/api/v1"
	"github.com/ardikabs/hibernator/internal/audit"
	"github.com/ardikabs/hibernator/internal/wellknown"
)

const highExceptionCountThreshold = 3

func exceptionTimingFlags(exc *hibernatorv1alpha1.ScheduleException, now time.Time) (expiringSoon, stale bool) {
	stale = exc.Status.State == hibernatorv1alpha1.ExceptionStateExpired ||
		(!exc.Spec.ValidUntil.IsZero() && now.After(exc.Spec.ValidUntil.Time))
	expiringSoon = !stale &&
		(exc.Status.State == "" || exc.Status.State == hibernatorv1alpha1.ExceptionStateActive || exc.Status.State == hibernatorv1alpha1.ExceptionStatePending) &&
		!exc.Spec.ValidUntil.IsZero() &&
		exc.Spec.ValidUntil.Sub(now) <= 24*time.Hour
	return expiringSoon, stale
}

// ListExceptions lists ScheduleExceptions visible to the authenticated user (F6).
func (s *Server) ListExceptions(w http.ResponseWriter, r *http.Request, params v1.ListExceptionsParams) {
	principal, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized", "missing authenticated principal", nil)
		return
	}

	var excList hibernatorv1alpha1.ScheduleExceptionList
	if err := s.client.List(r.Context(), &excList); err != nil {
		writeError(w, http.StatusInternalServerError, "list_failed", err.Error(), nil)
		return
	}

	authorized := auth.FilterAuthorized(s.enforcer, principal, auth.ResourceExceptions, auth.ActionGet, excList.Items, func(e hibernatorv1alpha1.ScheduleException) string {
		return e.Namespace + "/" + e.Name
	})

	now := s.clock.Now().UTC()
	nsFilter := ""
	if params.Namespace != nil {
		nsFilter = strings.TrimSpace(*params.Namespace)
	}
	searchNeedle := ""
	if params.Search != nil {
		searchNeedle = strings.ToLower(strings.TrimSpace(*params.Search))
	}

	summary := v1.ExceptionSummary{
		HighCountPlans: make([]v1.PlanExceptionCount, 0),
	}
	nsSet := make(map[string]struct{})
	byPlan := make(map[string]*v1.PlanExceptionCount)

	filtered := make([]*hibernatorv1alpha1.ScheduleException, 0, len(authorized))
	for i := range authorized {
		exc := &authorized[i]
		state := defaultExceptionState(exc.Status.State)
		expiringSoon, stale := exceptionTimingFlags(exc, now)
		targetNs := exc.Spec.PlanRef.Namespace
		if targetNs == "" {
			targetNs = exc.Namespace
		}

		// Pre-filter summary and facets cover all RBAC-authorized exceptions.
		summary.Total++
		switch state {
		case hibernatorv1alpha1.ExceptionStateActive:
			summary.Active++
		case hibernatorv1alpha1.ExceptionStatePending:
			summary.Pending++
		case hibernatorv1alpha1.ExceptionStateExpired:
			summary.Expired++
		case hibernatorv1alpha1.ExceptionStateDetached:
			summary.Detached++
		}
		if expiringSoon {
			summary.ExpiringSoon++
		}
		if stale {
			summary.Stale++
		}
		if exc.Namespace != "" {
			nsSet[exc.Namespace] = struct{}{}
		}

		planKey := targetNs + "/" + exc.Spec.PlanRef.Name
		entry, ok := byPlan[planKey]
		if !ok {
			entry = &v1.PlanExceptionCount{
				Namespace: targetNs,
				PlanName:  exc.Spec.PlanRef.Name,
			}
			byPlan[planKey] = entry
		}
		entry.Total++
		if state == hibernatorv1alpha1.ExceptionStateActive {
			entry.ActiveCount++
		}

		if !matchesExceptionFilter(exc, state, targetNs, expiringSoon, stale, nsFilter, params, searchNeedle) {
			continue
		}
		filtered = append(filtered, exc)
	}

	for _, entry := range byPlan {
		if entry.Total >= highExceptionCountThreshold {
			summary.HighCountPlans = append(summary.HighCountPlans, *entry)
		}
	}
	sort.Slice(summary.HighCountPlans, func(i, j int) bool {
		a, b := summary.HighCountPlans[i], summary.HighCountPlans[j]
		if a.Total != b.Total {
			return a.Total > b.Total
		}
		if a.Namespace != b.Namespace {
			return a.Namespace < b.Namespace
		}
		return a.PlanName < b.PlanName
	})

	sort.Slice(filtered, func(i, j int) bool {
		if filtered[i].Namespace != filtered[j].Namespace {
			return filtered[i].Namespace < filtered[j].Namespace
		}
		return filtered[i].Name < filtered[j].Name
	})

	start, end, pageInfo := resolvePageBounds(params.Limit, params.Offset, len(filtered))
	page := filtered[start:end]

	items := make([]v1.ScheduleException, 0, len(page))
	for _, exc := range page {
		items = append(items, toV1Exception(exc, now))
	}

	writeJSON(w, http.StatusOK, v1.ExceptionListResponse{
		Items:      items,
		Summary:    summary,
		Pagination: pageInfo,
		Facets: v1.ExceptionFacets{
			Namespaces: sortedKeys(nsSet),
		},
	})
}

func matchesExceptionFilter(
	exc *hibernatorv1alpha1.ScheduleException,
	state hibernatorv1alpha1.ExceptionState,
	targetNs string,
	expiringSoon bool,
	stale bool,
	nsFilter string,
	params v1.ListExceptionsParams,
	searchNeedle string,
) bool {
	if nsFilter != "" && exc.Namespace != nsFilter {
		return false
	}
	if params.Plan != nil && *params.Plan != "" && exc.Spec.PlanRef.Name != *params.Plan {
		return false
	}
	if params.State != nil && *params.State != "" && string(state) != string(*params.State) {
		return false
	}
	if params.Type != nil && *params.Type != "" && string(exc.Spec.Type) != string(*params.Type) {
		return false
	}
	if params.ExpiringSoon != nil && expiringSoon != *params.ExpiringSoon {
		return false
	}
	if params.Stale != nil && stale != *params.Stale {
		return false
	}
	if searchNeedle != "" {
		own := ownership.Classify(exc)
		if !containsFold(exc.Name, searchNeedle) &&
			!containsFold(exc.Namespace, searchNeedle) &&
			!containsFold(exc.Spec.PlanRef.Name, searchNeedle) &&
			!containsFold(targetNs, searchNeedle) &&
			!containsFold(string(exc.Spec.Type), searchNeedle) &&
			!containsFold(string(state), searchNeedle) &&
			!containsFold(exc.Status.Message, searchNeedle) &&
			!containsFold(own.Reference, searchNeedle) &&
			!containsFold(exc.Annotations[wellknown.AnnotationPurpose], searchNeedle) &&
			!containsFold(exc.Annotations[wellknown.AnnotationReference], searchNeedle) {
			return false
		}
	}
	return true
}

// GetException returns ScheduleException details and D10 ownership info.
func (s *Server) GetException(w http.ResponseWriter, r *http.Request, namespace string, name string) {
	var exc hibernatorv1alpha1.ScheduleException
	if err := s.client.Get(r.Context(), types.NamespacedName{Namespace: namespace, Name: name}, &exc); err != nil {
		if apierrors.IsNotFound(err) {
			writeError(w, http.StatusNotFound, "not_found", fmt.Sprintf("ScheduleException %s/%s not found", namespace, name), nil)
			return
		}
		writeError(w, http.StatusInternalServerError, "get_failed", err.Error(), nil)
		return
	}

	writeJSON(w, http.StatusOK, toV1Exception(&exc, s.clock.Now().UTC()))
}

// CreateException creates a ScheduleException managed by hibernator (allowed even targeting GitOps-managed plans).
func (s *Server) CreateException(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized", "missing authenticated principal", nil)
		return
	}

	var req v1.CreateExceptionRequest
	if !decodeJSON(w, r, &req) {
		return
	}

	ns := strings.TrimSpace(req.Metadata.Namespace)
	name := strings.TrimSpace(req.Metadata.Name)
	if ns == "" || name == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "metadata.namespace and metadata.name are required", nil)
		return
	}

	if !s.enforceAndAudit(r, principal, auth.ResourceExceptions, auth.ActionCreate, ns+"/"+name) {
		writeError(w, http.StatusForbidden, "forbidden", "insufficient permissions", nil)
		return
	}

	spec, err := fromV1ExceptionSpec(req.Spec)
	if err != nil {
		s.recordAPIAudit(r, principal, audit.OutcomeFailed, "exception.create", string(v1.AuditResourceKindScheduleException), ns, name,
			fmt.Sprintf("Failed to create ScheduleException %s/%s", ns, name), err.Error())
		writeError(w, http.StatusBadRequest, "bad_request", err.Error(), nil)
		return
	}

	if err := validateProtectedMetadata(req.Metadata.Labels, req.Metadata.Annotations, nil, nil); err != nil {
		s.recordAPIAudit(r, principal, audit.OutcomeFailed, "exception.create", string(v1.AuditResourceKindScheduleException), ns, name,
			fmt.Sprintf("Failed to create ScheduleException %s/%s", ns, name), err.Error())
		writeError(w, http.StatusBadRequest, "protected_metadata", err.Error(), nil)
		return
	}

	labels := maps.Clone(req.Metadata.Labels)
	if labels == nil {
		labels = make(map[string]string)
	}
	labels[wellknown.LabelManagedBy] = wellknown.AppName
	labels[wellknown.LabelPartOf] = wellknown.AppName
	if spec.PlanRef.Name != "" {
		labels[wellknown.LabelPlan] = spec.PlanRef.Name
	}

	exc := &hibernatorv1alpha1.ScheduleException{
		ObjectMeta: metav1.ObjectMeta{
			Name:        name,
			Namespace:   ns,
			Labels:      labels,
			Annotations: createAnnotations(req.Metadata.Annotations),
		},
		Spec: spec,
	}

	if err := s.client.Create(r.Context(), exc); err != nil {
		s.recordAPIAudit(r, principal, audit.OutcomeFailed, "exception.create", string(v1.AuditResourceKindScheduleException), ns, name,
			fmt.Sprintf("Failed to create ScheduleException %s/%s", ns, name), err.Error())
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

	s.recordAPIAudit(r, principal, audit.OutcomeAllowed, "exception.create", string(v1.AuditResourceKindScheduleException), ns, name,
		formatExceptionAuditSummary("Created", exc), "")
	now := s.clock.Now().UTC()
	cand := buildExceptionCreatedActivity(exc, principal.Subject, now)
	s.recordActivity(r.Context(), cand.event, cand.dedupeKey)
	_ = s.cache.BumpEpoch(r.Context())
	writeJSON(w, http.StatusCreated, toV1Exception(exc, now))
}

// UpdateException updates an editable ScheduleException, returning 409 Conflict for GitOps-managed objects (D10).
func (s *Server) UpdateException(w http.ResponseWriter, r *http.Request, namespace string, name string) {
	principal, _ := auth.PrincipalFromContext(r.Context())

	// Read live, not from the cache, so the guards below never compare against a version
	// older than the caller's previous save.
	var existing hibernatorv1alpha1.ScheduleException
	if err := s.apiReader.Get(r.Context(), types.NamespacedName{Namespace: namespace, Name: name}, &existing); err != nil {
		s.recordAPIAudit(r, principal, audit.OutcomeFailed, "exception.update", string(v1.AuditResourceKindScheduleException), namespace, name,
			fmt.Sprintf("Failed to update ScheduleException %s/%s", namespace, name), err.Error())
		if apierrors.IsNotFound(err) {
			writeError(w, http.StatusNotFound, "not_found", fmt.Sprintf("ScheduleException %s/%s not found", namespace, name), nil)
			return
		}
		writeError(w, http.StatusInternalServerError, "get_failed", err.Error(), nil)
		return
	}

	info := ownership.Classify(&existing)
	if !info.Editable {
		s.recordAPIAudit(r, principal, audit.OutcomeFailed, "exception.update", string(v1.AuditResourceKindScheduleException), namespace, name,
			fmt.Sprintf("Failed to update ScheduleException %s/%s", namespace, name), info.Reason)
		writeError(w, http.StatusConflict, "gitops_managed", info.Reason, toV1OwnershipPtr(info))
		return
	}

	var req v1.UpdateExceptionRequest
	if !decodeJSON(w, r, &req) {
		return
	}

	rv, labels, annotations := updateMetadataFields(req.Metadata)
	if rv != "" && rv != existing.ResourceVersion {
		reason := fmt.Sprintf("ScheduleException %s/%s was modified (resourceVersion %s, now %s); reload and retry", namespace, name, rv, existing.ResourceVersion)
		s.recordAPIAudit(r, principal, audit.OutcomeFailed, "exception.update", string(v1.AuditResourceKindScheduleException), namespace, name,
			fmt.Sprintf("Failed to update ScheduleException %s/%s", namespace, name), reason)
		writeError(w, http.StatusConflict, "conflict", reason, nil)
		return
	}
	if err := validateProtectedMetadata(labels, annotations, existing.Labels, existing.Annotations); err != nil {
		s.recordAPIAudit(r, principal, audit.OutcomeFailed, "exception.update", string(v1.AuditResourceKindScheduleException), namespace, name,
			fmt.Sprintf("Failed to update ScheduleException %s/%s", namespace, name), err.Error())
		writeError(w, http.StatusBadRequest, "protected_metadata", err.Error(), nil)
		return
	}

	spec, err := fromV1ExceptionSpec(req.Spec)
	if err != nil {
		s.recordAPIAudit(r, principal, audit.OutcomeFailed, "exception.update", string(v1.AuditResourceKindScheduleException), namespace, name,
			fmt.Sprintf("Failed to update ScheduleException %s/%s", namespace, name), err.Error())
		writeError(w, http.StatusBadRequest, "bad_request", err.Error(), nil)
		return
	}

	// The copy keeps the read object's resourceVersion, and Update sends it, so
	// the API server rejects the write atomically if the object changed since our
	// read. The guard above already ensured a client rv equals that version.
	updated := existing.DeepCopy()
	updated.Spec = spec
	updated.Labels = syncPlanLabel(mergeMetadata(updated.Labels, labels, isReservedLabel), spec.PlanRef.Name)
	updated.Annotations = mergeMetadata(updated.Annotations, annotations, isReservedAnnotation)

	if err := s.client.Update(r.Context(), updated); err != nil {
		s.recordAPIAudit(r, principal, audit.OutcomeFailed, "exception.update", string(v1.AuditResourceKindScheduleException), namespace, name,
			fmt.Sprintf("Failed to update ScheduleException %s/%s", namespace, name), err.Error())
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

	s.recordAPIAudit(r, principal, audit.OutcomeAllowed, "exception.update", string(v1.AuditResourceKindScheduleException), namespace, name,
		formatExceptionAuditSummary("Updated", updated), "")
	_ = s.cache.BumpEpoch(r.Context())
	writeJSON(w, http.StatusOK, toV1Exception(updated, s.clock.Now().UTC()))
}

// DeleteException deletes an editable ScheduleException, returning 409 Conflict for GitOps-managed objects (D10).
func (s *Server) DeleteException(w http.ResponseWriter, r *http.Request, namespace string, name string) {
	principal, _ := auth.PrincipalFromContext(r.Context())

	// Read live, not from the cache, so the guards below never compare against a version
	// older than the caller's previous save.
	var existing hibernatorv1alpha1.ScheduleException
	if err := s.apiReader.Get(r.Context(), types.NamespacedName{Namespace: namespace, Name: name}, &existing); err != nil {
		s.recordAPIAudit(r, principal, audit.OutcomeFailed, "exception.delete", string(v1.AuditResourceKindScheduleException), namespace, name,
			fmt.Sprintf("Failed to delete ScheduleException %s/%s", namespace, name), err.Error())
		if apierrors.IsNotFound(err) {
			writeError(w, http.StatusNotFound, "not_found", fmt.Sprintf("ScheduleException %s/%s not found", namespace, name), nil)
			return
		}
		writeError(w, http.StatusInternalServerError, "get_failed", err.Error(), nil)
		return
	}

	info := ownership.Classify(&existing)
	if !info.Editable {
		s.recordAPIAudit(r, principal, audit.OutcomeFailed, "exception.delete", string(v1.AuditResourceKindScheduleException), namespace, name,
			fmt.Sprintf("Failed to delete ScheduleException %s/%s", namespace, name), info.Reason)
		writeError(w, http.StatusConflict, "gitops_managed", info.Reason, toV1OwnershipPtr(info))
		return
	}

	// Preconditions make the API server refuse the delete if the object changed
	// between the read above and now (e.g. GitOps adopted it).
	preconditions := client.Preconditions{UID: &existing.UID, ResourceVersion: &existing.ResourceVersion}
	if err := s.client.Delete(r.Context(), &existing, preconditions); err != nil {
		s.recordAPIAudit(r, principal, audit.OutcomeFailed, "exception.delete", string(v1.AuditResourceKindScheduleException), namespace, name,
			fmt.Sprintf("Failed to delete ScheduleException %s/%s", namespace, name), err.Error())
		if apierrors.IsConflict(err) {
			writeError(w, http.StatusConflict, "conflict", fmt.Sprintf("ScheduleException %s/%s changed since it was read; reload and retry: %v", namespace, name, err), nil)
			return
		}
		if apierrors.IsNotFound(err) {
			writeError(w, http.StatusNotFound, "not_found", fmt.Sprintf("ScheduleException %s/%s not found", namespace, name), nil)
			return
		}
		if writeKubeRejection(w, err) {
			return
		}
		writeError(w, http.StatusInternalServerError, "delete_failed", err.Error(), nil)
		return
	}

	s.recordAPIAudit(r, principal, audit.OutcomeAllowed, "exception.delete", string(v1.AuditResourceKindScheduleException), namespace, name,
		formatExceptionAuditSummary("Deleted", &existing), "")
	if existing.DeletionTimestamp == nil {
		subject := ""
		if principal != nil {
			subject = principal.Subject
		}
		cand := buildExceptionDeletedActivity(&existing, subject, s.clock.Now().UTC())
		s.recordActivity(r.Context(), cand.event, cand.dedupeKey)
	}
	_ = s.cache.BumpEpoch(r.Context())
	w.WriteHeader(http.StatusNoContent)
}

func formatExceptionAuditSummary(verb string, exc *hibernatorv1alpha1.ScheduleException) string {
	parts := []string{fmt.Sprintf("type=%s", exc.Spec.Type)}
	if exc.Spec.PlanRef.Name != "" {
		planRef := exc.Spec.PlanRef.Name
		if exc.Spec.PlanRef.Namespace != "" && exc.Spec.PlanRef.Namespace != exc.Namespace {
			planRef = exc.Spec.PlanRef.Namespace + "/" + planRef
		}
		parts = append(parts, "plan="+planRef)
	}
	if purpose := strings.TrimSpace(exc.Annotations[wellknown.AnnotationPurpose]); purpose != "" {
		parts = append(parts, "purpose="+purpose)
	}
	if ref := strings.TrimSpace(exc.Annotations[wellknown.AnnotationReference]); ref != "" {
		parts = append(parts, "ref="+ref)
	}
	return fmt.Sprintf("%s ScheduleException %s/%s (%s)", verb, exc.Namespace, exc.Name, strings.Join(parts, ", "))
}
