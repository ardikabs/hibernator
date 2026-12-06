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

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	hibernatorv1alpha1 "github.com/ardikabs/hibernator/api/v1alpha1"
	"github.com/ardikabs/hibernator/internal/api/auth"
	"github.com/ardikabs/hibernator/internal/api/ownership"
	v1 "github.com/ardikabs/hibernator/internal/api/v1"
	"github.com/ardikabs/hibernator/internal/wellknown"
)

// ListExceptions lists ScheduleExceptions visible to the authenticated user (F6).
func (s *Server) ListExceptions(w http.ResponseWriter, r *http.Request, params v1.ListExceptionsParams) {
	principal, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized", "missing authenticated principal", nil)
		return
	}

	var listOpts []client.ListOption
	if params.Namespace != nil && strings.TrimSpace(*params.Namespace) != "" {
		listOpts = append(listOpts, client.InNamespace(strings.TrimSpace(*params.Namespace)))
	}

	var excList hibernatorv1alpha1.ScheduleExceptionList
	if err := s.client.List(r.Context(), &excList, listOpts...); err != nil {
		writeError(w, http.StatusInternalServerError, "list_failed", err.Error(), nil)
		return
	}

	authorized := auth.FilterAuthorized(s.enforcer, principal, auth.ResourceExceptions, auth.ActionGet, excList.Items, func(e hibernatorv1alpha1.ScheduleException) string {
		return e.Namespace + "/" + e.Name
	})

	sort.Slice(authorized, func(i, j int) bool {
		if authorized[i].Namespace == authorized[j].Namespace {
			return authorized[i].Name < authorized[j].Name
		}
		return authorized[i].Namespace < authorized[j].Namespace
	})

	now := s.clock.Now().UTC()
	items := make([]v1.ScheduleException, 0, len(authorized))
	for i := range authorized {
		exc := &authorized[i]
		if params.Plan != nil && *params.Plan != "" && exc.Spec.PlanRef.Name != *params.Plan {
			continue
		}
		if params.State != nil && string(defaultExceptionState(exc.Status.State)) != string(*params.State) {
			continue
		}
		if params.Type != nil && string(exc.Spec.Type) != string(*params.Type) {
			continue
		}
		items = append(items, toV1Exception(exc, now))
	}

	writeJSON(w, http.StatusOK, v1.ExceptionListResponse{Items: items})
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
		writeError(w, http.StatusBadRequest, "bad_request", err.Error(), nil)
		return
	}

	if err := validateProtectedMetadata(req.Metadata.Labels, req.Metadata.Annotations, nil, nil); err != nil {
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

	_ = s.cache.BumpEpoch(r.Context())
	writeJSON(w, http.StatusCreated, toV1Exception(exc, s.clock.Now().UTC()))
}

// UpdateException updates an editable ScheduleException, returning 409 Conflict for GitOps-managed objects (D10).
func (s *Server) UpdateException(w http.ResponseWriter, r *http.Request, namespace string, name string) {
	// Read live, not from the cache, so the guards below never compare against a version
	// older than the caller's previous save.
	var existing hibernatorv1alpha1.ScheduleException
	if err := s.apiReader.Get(r.Context(), types.NamespacedName{Namespace: namespace, Name: name}, &existing); err != nil {
		if apierrors.IsNotFound(err) {
			writeError(w, http.StatusNotFound, "not_found", fmt.Sprintf("ScheduleException %s/%s not found", namespace, name), nil)
			return
		}
		writeError(w, http.StatusInternalServerError, "get_failed", err.Error(), nil)
		return
	}

	info := ownership.Classify(&existing)
	if !info.Editable {
		writeError(w, http.StatusConflict, "gitops_managed", info.Reason, toV1OwnershipPtr(info))
		return
	}

	var req v1.UpdateExceptionRequest
	if !decodeJSON(w, r, &req) {
		return
	}

	rv, labels, annotations := updateMetadataFields(req.Metadata)
	if rv != "" && rv != existing.ResourceVersion {
		writeError(w, http.StatusConflict, "conflict", fmt.Sprintf("ScheduleException %s/%s was modified (resourceVersion %s, now %s); reload and retry", namespace, name, rv, existing.ResourceVersion), nil)
		return
	}
	if err := validateProtectedMetadata(labels, annotations, existing.Labels, existing.Annotations); err != nil {
		writeError(w, http.StatusBadRequest, "protected_metadata", err.Error(), nil)
		return
	}

	spec, err := fromV1ExceptionSpec(req.Spec)
	if err != nil {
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

	_ = s.cache.BumpEpoch(r.Context())
	writeJSON(w, http.StatusOK, toV1Exception(updated, s.clock.Now().UTC()))
}

// DeleteException deletes an editable ScheduleException, returning 409 Conflict for GitOps-managed objects (D10).
func (s *Server) DeleteException(w http.ResponseWriter, r *http.Request, namespace string, name string) {
	// Read live, not from the cache, so the guards below never compare against a version
	// older than the caller's previous save.
	var existing hibernatorv1alpha1.ScheduleException
	if err := s.apiReader.Get(r.Context(), types.NamespacedName{Namespace: namespace, Name: name}, &existing); err != nil {
		if apierrors.IsNotFound(err) {
			writeError(w, http.StatusNotFound, "not_found", fmt.Sprintf("ScheduleException %s/%s not found", namespace, name), nil)
			return
		}
		writeError(w, http.StatusInternalServerError, "get_failed", err.Error(), nil)
		return
	}

	info := ownership.Classify(&existing)
	if !info.Editable {
		writeError(w, http.StatusConflict, "gitops_managed", info.Reason, toV1OwnershipPtr(info))
		return
	}

	// Preconditions make the API server refuse the delete if the object changed
	// between the read above and now (e.g. GitOps adopted it).
	preconditions := client.Preconditions{UID: &existing.UID, ResourceVersion: &existing.ResourceVersion}
	if err := s.client.Delete(r.Context(), &existing, preconditions); err != nil {
		if apierrors.IsConflict(err) {
			writeError(w, http.StatusConflict, "conflict", fmt.Sprintf("ScheduleException %s/%s changed since it was read; reload and retry: %v", namespace, name, err), nil)
			return
		}
		if apierrors.IsNotFound(err) {
			writeError(w, http.StatusNotFound, "not_found", fmt.Sprintf("ScheduleException %s/%s not found", namespace, name), nil)
			return
		}
		writeError(w, http.StatusInternalServerError, "delete_failed", err.Error(), nil)
		return
	}

	_ = s.cache.BumpEpoch(r.Context())
	w.WriteHeader(http.StatusNoContent)
}
