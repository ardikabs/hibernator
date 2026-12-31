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

// The console creates, edits and deletes connectors with the controller's ServiceAccount; the
// reconcilers only read them, so these write verbs exist for hibernator-api alone.
// +kubebuilder:rbac:groups=hibernator.ardikabs.com,resources=cloudproviders,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=hibernator.ardikabs.com,resources=k8sclusters,verbs=get;list;watch;create;update;patch;delete

// ListConnectors lists CloudProvider and K8SCluster connectors and their readiness status.
func (s *Server) ListConnectors(w http.ResponseWriter, r *http.Request, params v1.ListConnectorsParams) {
	principal, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized", "missing authenticated principal", nil)
		return
	}

	var cps hibernatorv1alpha1.CloudProviderList
	if err := s.client.List(r.Context(), &cps); err != nil {
		writeError(w, http.StatusInternalServerError, "list_failed", err.Error(), nil)
		return
	}
	cloudProviders := auth.FilterAuthorized(s.enforcer, principal, auth.ResourceConnectors, auth.ActionGet, cps.Items, func(cp hibernatorv1alpha1.CloudProvider) string {
		return cp.Namespace + "/" + cp.Name
	})

	var kcs hibernatorv1alpha1.K8SClusterList
	if err := s.client.List(r.Context(), &kcs); err != nil {
		writeError(w, http.StatusInternalServerError, "list_failed", err.Error(), nil)
		return
	}
	clusters := auth.FilterAuthorized(s.enforcer, principal, auth.ResourceConnectors, auth.ActionGet, kcs.Items, func(kc hibernatorv1alpha1.K8SCluster) string {
		return kc.Namespace + "/" + kc.Name
	})

	nsFilter := ""
	if params.Namespace != nil {
		nsFilter = strings.TrimSpace(*params.Namespace)
	}
	searchNeedle := ""
	if params.Search != nil {
		searchNeedle = strings.ToLower(strings.TrimSpace(*params.Search))
	}

	var summary v1.ConnectorSummaryCounts
	nsSet := make(map[string]struct{})

	type connectorCandidate struct {
		kind      v1.ConnectorKind
		namespace string
		name      string
		cp        *hibernatorv1alpha1.CloudProvider
		kc        *hibernatorv1alpha1.K8SCluster
	}

	filtered := make([]connectorCandidate, 0, len(cloudProviders)+len(clusters))

	for i := range cloudProviders {
		cp := &cloudProviders[i]
		summary.Total++
		if cp.Status.Ready {
			summary.Ready++
		} else {
			summary.NotReady++
		}
		if cp.Namespace != "" {
			nsSet[cp.Namespace] = struct{}{}
		}

		if !matchesConnectorFilter(
			v1.ConnectorKindCloudProvider,
			cp.Namespace,
			cp.Name,
			cp.Status.Ready,
			string(cp.Spec.Type),
			cp.Status.Message,
			nsFilter,
			params.Kind,
			params.Ready,
			searchNeedle,
		) {
			continue
		}
		filtered = append(filtered, connectorCandidate{
			kind:      v1.ConnectorKindCloudProvider,
			namespace: cp.Namespace,
			name:      cp.Name,
			cp:        cp,
		})
	}

	for i := range clusters {
		kc := &clusters[i]
		summary.Total++
		if kc.Status.Ready {
			summary.Ready++
		} else {
			summary.NotReady++
		}
		if kc.Namespace != "" {
			nsSet[kc.Namespace] = struct{}{}
		}

		rawType := ""
		if ct := k8sClusterTypeOf(kc); ct != nil {
			rawType = string(*ct)
		}
		if !matchesConnectorFilter(
			v1.ConnectorKindK8SCluster,
			kc.Namespace,
			kc.Name,
			kc.Status.Ready,
			rawType,
			kc.Status.Message,
			nsFilter,
			params.Kind,
			params.Ready,
			searchNeedle,
		) {
			continue
		}
		filtered = append(filtered, connectorCandidate{
			kind:      v1.ConnectorKindK8SCluster,
			namespace: kc.Namespace,
			name:      kc.Name,
			kc:        kc,
		})
	}

	sort.Slice(filtered, func(i, j int) bool {
		if filtered[i].kind != filtered[j].kind {
			return filtered[i].kind < filtered[j].kind
		}
		if filtered[i].namespace != filtered[j].namespace {
			return filtered[i].namespace < filtered[j].namespace
		}
		return filtered[i].name < filtered[j].name
	})

	start, end, pageInfo := resolvePageBounds(params.Limit, params.Offset, len(filtered))
	page := filtered[start:end]

	facets := v1.ConnectorFacets{
		Namespaces: sortedKeys(nsSet),
	}

	items := make([]v1.ConnectorSummary, 0, len(page))
	if len(page) == 0 {
		writeJSON(w, http.StatusOK, v1.ConnectorListResponse{
			Items:      items,
			Summary:    summary,
			Pagination: pageInfo,
			Facets:     facets,
		})
		return
	}

	// Usage counts are optional: if the cluster-wide reference scan fails, list the connectors
	// without usedByCount rather than failing the whole list. The scan lists every plan and
	// cluster, so it only runs once the returned page has at least one connector.
	refs, err := s.collectConnectorReferences(r.Context())
	if err != nil {
		s.log.Error(err, "listing connectors without usage counts")
	}
	usedByCount := func(key connectorKey) *int {
		if refs == nil {
			return nil
		}
		n := len(refs[key])
		return &n
	}

	for _, cand := range page {
		if cand.cp != nil {
			cp := cand.cp
			var providerType *v1.CloudProviderType
			if cp.Spec.Type != "" {
				pt := v1.CloudProviderType(cp.Spec.Type)
				providerType = &pt
			}
			items = append(items, v1.ConnectorSummary{
				Kind:             v1.ConnectorKindCloudProvider,
				Namespace:        cp.Namespace,
				Name:             cp.Name,
				Ready:            cp.Status.Ready,
				Message:          optString(cp.Status.Message),
				LastValidated:    toTimePtr(cp.Status.LastValidated),
				LastProbeTime:    toTimePtr(cp.Status.LastProbeTime),
				ProviderType:     providerType,
				AllowedExecutors: append([]string(nil), cp.Status.AllowedExecutors...),
				ExecutorAccess:   toV1ExecutorAccess(cp.Status.ExecutorAccess),
				Labels:           maps.Clone(cp.Labels),
				Ownership:        toV1OwnershipPtr(ownership.Classify(cp)),
				ReadyReason:      readyReason(cp.Status.Conditions),
				UsedByCount:      usedByCount(connectorKey{v1.ConnectorKindCloudProvider, cp.Namespace, cp.Name}),
			})
			continue
		}

		kc := cand.kc
		clusterType := k8sClusterTypeOf(kc)
		items = append(items, v1.ConnectorSummary{
			Kind:             v1.ConnectorKindK8SCluster,
			Namespace:        kc.Namespace,
			Name:             kc.Name,
			Ready:            kc.Status.Ready,
			Message:          optString(kc.Status.Message),
			LastValidated:    toTimePtr(kc.Status.LastValidated),
			LastProbeTime:    toTimePtr(kc.Status.LastProbeTime),
			ClusterType:      clusterType,
			AllowedExecutors: append([]string(nil), kc.Status.AllowedExecutors...),
			ExecutorAccess:   toV1ExecutorAccess(kc.Status.ExecutorAccess),
			Labels:           maps.Clone(kc.Labels),
			Ownership:        toV1OwnershipPtr(ownership.Classify(kc)),
			ReadyReason:      readyReason(kc.Status.Conditions),
			UsedByCount:      usedByCount(connectorKey{v1.ConnectorKindK8SCluster, kc.Namespace, kc.Name}),
		})
	}

	writeJSON(w, http.StatusOK, v1.ConnectorListResponse{
		Items:      items,
		Summary:    summary,
		Pagination: pageInfo,
		Facets:     facets,
	})
}

func connectorTypeHumanLabel(rawType string) string {
	switch strings.ToLower(rawType) {
	case "aws":
		return "AWS"
	case "eks":
		return "EKS"
	case "gke":
		return "GKE"
	case "k8s":
		return "Kubernetes"
	case "":
		return "Unknown"
	default:
		return rawType
	}
}

func matchesConnectorFilter(
	kind v1.ConnectorKind,
	namespace string,
	name string,
	ready bool,
	rawType string,
	message string,
	nsFilter string,
	kindFilter *v1.ConnectorKind,
	readyFilter *bool,
	searchNeedle string,
) bool {
	if nsFilter != "" && namespace != nsFilter {
		return false
	}
	if kindFilter != nil && *kindFilter != "" && kind != *kindFilter {
		return false
	}
	if readyFilter != nil && ready != *readyFilter {
		return false
	}
	if searchNeedle != "" {
		if !containsFold(name, searchNeedle) &&
			!containsFold(namespace, searchNeedle) &&
			!containsFold(string(kind), searchNeedle) &&
			!containsFold(rawType, searchNeedle) &&
			!containsFold(connectorTypeHumanLabel(rawType), searchNeedle) &&
			!containsFold(message, searchNeedle) {
			return false
		}
	}
	return true
}

// GetConnector returns one connector's spec, probe status, ownership and usage.
func (s *Server) GetConnector(w http.ResponseWriter, r *http.Request, kind v1.ConnectorKind, namespace string, name string) {
	principal, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized", "missing authenticated principal", nil)
		return
	}
	if !validConnectorKind(kind) {
		writeError(w, http.StatusBadRequest, "bad_request", fmt.Sprintf("unsupported connector kind %q", kind), nil)
		return
	}

	obj, ok := s.getConnectorObject(w, r.Context(), s.client, kind, namespace, name)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, toV1Connector(obj, s.optionalConnectorUsage(r.Context(), principal, kind, namespace, name)))
}

// CreateConnector creates a connector stamped managed-by=hibernator and part-of=hibernator (D11).
func (s *Server) CreateConnector(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized", "missing authenticated principal", nil)
		return
	}

	var req v1.CreateConnectorRequest
	if !decodeJSON(w, r, &req) {
		return
	}

	ns := strings.TrimSpace(req.Metadata.Namespace)
	name := strings.TrimSpace(req.Metadata.Name)
	if ns == "" || name == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "metadata.namespace and metadata.name are required", nil)
		return
	}
	if !validConnectorKind(req.Kind) {
		writeError(w, http.StatusBadRequest, "bad_request", fmt.Sprintf("unsupported connector kind %q (expected CloudProvider or K8SCluster)", req.Kind), nil)
		return
	}

	if !s.enforceAndAudit(r, principal, auth.ResourceConnectors, auth.ActionCreate, ns+"/"+name) {
		writeError(w, http.StatusForbidden, "forbidden", "insufficient permissions", nil)
		return
	}

	if err := validateConnectorSpec(req.Kind, req.Spec); err != nil {
		s.recordAPIAudit(r, principal, audit.OutcomeFailed, "connector.create", string(req.Kind), ns, name,
			fmt.Sprintf("Failed to create %s %s/%s", req.Kind, ns, name), err.Error())
		writeError(w, http.StatusBadRequest, "bad_request", err.Error(), nil)
		return
	}
	if err := validateConnectorSecretRefs(ns, req.Spec); err != nil {
		s.recordAPIAudit(r, principal, audit.OutcomeFailed, "connector.create", string(req.Kind), ns, name,
			fmt.Sprintf("Failed to create %s %s/%s", req.Kind, ns, name), err.Error())
		writeError(w, http.StatusBadRequest, "validation_failed", err.Error(), nil)
		return
	}
	if !s.authorizeConnectorRefs(w, r, principal, ns, k8sClusterConnectorRefs(req.Spec)) {
		return
	}
	if err := validateProtectedMetadata(req.Metadata.Labels, req.Metadata.Annotations, nil, nil); err != nil {
		s.recordAPIAudit(r, principal, audit.OutcomeFailed, "connector.create", string(req.Kind), ns, name,
			fmt.Sprintf("Failed to create %s %s/%s", req.Kind, ns, name), err.Error())
		writeError(w, http.StatusBadRequest, "protected_metadata", err.Error(), nil)
		return
	}

	labels := maps.Clone(req.Metadata.Labels)
	if labels == nil {
		labels = make(map[string]string)
	}
	labels[wellknown.LabelManagedBy] = wellknown.AppName
	labels[wellknown.LabelPartOf] = wellknown.AppName
	meta := metav1.ObjectMeta{
		Name:        name,
		Namespace:   ns,
		Labels:      labels,
		Annotations: createAnnotations(req.Metadata.Annotations),
	}

	var obj client.Object
	switch req.Kind {
	case v1.ConnectorKindCloudProvider:
		obj = &hibernatorv1alpha1.CloudProvider{ObjectMeta: meta, Spec: fromV1CloudProviderSpec(*req.Spec.CloudProvider)}
	default:
		obj = &hibernatorv1alpha1.K8SCluster{ObjectMeta: meta, Spec: fromV1K8SClusterSpec(*req.Spec.K8sCluster)}
	}

	if err := s.client.Create(r.Context(), obj); err != nil {
		s.recordAPIAudit(r, principal, audit.OutcomeFailed, "connector.create", string(req.Kind), ns, name,
			fmt.Sprintf("Failed to create %s %s/%s", req.Kind, ns, name), err.Error())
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

	s.recordAPIAudit(r, principal, audit.OutcomeAllowed, "connector.create", string(req.Kind), ns, name,
		formatConnectorAuditSummary("Created", req.Kind, obj), "")
	if cand, ok := buildConnectorCreatedActivity(obj, principal.Subject, s.clock.Now().UTC()); ok {
		s.recordActivity(r.Context(), cand.event, cand.dedupeKey)
	}
	_ = s.cache.BumpEpoch(r.Context())
	// Plans may already name the connector before it exists, so a new connector is not
	// necessarily unused.
	writeJSON(w, http.StatusCreated, toV1Connector(obj, s.optionalConnectorUsage(r.Context(), principal, req.Kind, ns, name)))
}

// UpdateConnector replaces an editable connector's spec, returning 409 for GitOps-managed ones (D10).
func (s *Server) UpdateConnector(w http.ResponseWriter, r *http.Request, kind v1.ConnectorKind, namespace string, name string) {
	principal, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized", "missing authenticated principal", nil)
		return
	}
	if !validConnectorKind(kind) {
		writeError(w, http.StatusBadRequest, "bad_request", fmt.Sprintf("unsupported connector kind %q", kind), nil)
		return
	}

	// Read live, not from the cache: the resourceVersion guard below must not see a version
	// older than the caller's previous save.
	existing, err := readConnectorObject(r.Context(), s.apiReader, kind, namespace, name)
	if err != nil {
		s.recordAPIAudit(r, principal, audit.OutcomeFailed, "connector.update", string(kind), namespace, name,
			fmt.Sprintf("Failed to update %s %s/%s", kind, namespace, name), err.Error())
		writeConnectorGetError(w, kind, namespace, name, err)
		return
	}
	info := ownership.Classify(existing)
	if !info.Editable {
		s.recordAPIAudit(r, principal, audit.OutcomeFailed, "connector.update", string(kind), namespace, name,
			fmt.Sprintf("Failed to update %s %s/%s", kind, namespace, name), info.Reason)
		writeError(w, http.StatusConflict, "gitops_managed", info.Reason, toV1OwnershipPtr(info))
		return
	}

	var req v1.UpdateConnectorRequest
	if !decodeJSON(w, r, &req) {
		return
	}

	rv, labels, annotations := updateMetadataFields(req.Metadata)
	if rv != "" && rv != existing.GetResourceVersion() {
		reason := fmt.Sprintf("%s %s/%s was modified (resourceVersion %s, now %s); reload and retry", kind, namespace, name, rv, existing.GetResourceVersion())
		s.recordAPIAudit(r, principal, audit.OutcomeFailed, "connector.update", string(kind), namespace, name,
			fmt.Sprintf("Failed to update %s %s/%s", kind, namespace, name), reason)
		writeError(w, http.StatusConflict, "conflict", reason, nil)
		return
	}
	if err := validateProtectedMetadata(labels, annotations, existing.GetLabels(), existing.GetAnnotations()); err != nil {
		s.recordAPIAudit(r, principal, audit.OutcomeFailed, "connector.update", string(kind), namespace, name,
			fmt.Sprintf("Failed to update %s %s/%s", kind, namespace, name), err.Error())
		writeError(w, http.StatusBadRequest, "protected_metadata", err.Error(), nil)
		return
	}
	if err := validateConnectorSpec(kind, req.Spec); err != nil {
		s.recordAPIAudit(r, principal, audit.OutcomeFailed, "connector.update", string(kind), namespace, name,
			fmt.Sprintf("Failed to update %s %s/%s", kind, namespace, name), err.Error())
		writeError(w, http.StatusBadRequest, "bad_request", err.Error(), nil)
		return
	}
	if err := validateConnectorSecretRefs(namespace, req.Spec); err != nil {
		s.recordAPIAudit(r, principal, audit.OutcomeFailed, "connector.update", string(kind), namespace, name,
			fmt.Sprintf("Failed to update %s %s/%s", kind, namespace, name), err.Error())
		writeError(w, http.StatusBadRequest, "validation_failed", err.Error(), nil)
		return
	}
	if !s.authorizeConnectorRefs(w, r, principal, namespace, k8sClusterConnectorRefs(req.Spec)) {
		return
	}

	// The copy keeps the read object's resourceVersion, so the API server rejects the write
	// if the object changed since our read, as UpdatePlan does.
	var updated client.Object
	switch cur := existing.(type) {
	case *hibernatorv1alpha1.CloudProvider:
		cp := cur.DeepCopy()
		cp.Spec = fromV1CloudProviderSpec(*req.Spec.CloudProvider)
		updated = cp
	case *hibernatorv1alpha1.K8SCluster:
		kc := cur.DeepCopy()
		kc.Spec = fromV1K8SClusterSpec(*req.Spec.K8sCluster)
		updated = kc
	}
	updated.SetLabels(mergeMetadata(existing.GetLabels(), labels, isReservedLabel))
	updated.SetAnnotations(mergeMetadata(existing.GetAnnotations(), annotations, isReservedAnnotation))

	if err := s.client.Update(r.Context(), updated); err != nil {
		s.recordAPIAudit(r, principal, audit.OutcomeFailed, "connector.update", string(kind), namespace, name,
			fmt.Sprintf("Failed to update %s %s/%s", kind, namespace, name), err.Error())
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

	s.recordAPIAudit(r, principal, audit.OutcomeAllowed, "connector.update", string(kind), namespace, name,
		formatConnectorAuditSummary("Updated", kind, updated), "")
	_ = s.cache.BumpEpoch(r.Context())
	writeJSON(w, http.StatusOK, toV1Connector(updated, s.optionalConnectorUsage(r.Context(), principal, kind, namespace, name)))
}

// DeleteConnector deletes an editable connector that nothing references.
//
// The reference check runs here, not in the admission webhook, so it only covers deletes made
// through this API; kubectl and GitOps deletes are not blocked. A plan that starts using the
// connector between the check and the delete is not caught either: the controller then marks
// that plan's target as missing its connector.
func (s *Server) DeleteConnector(w http.ResponseWriter, r *http.Request, kind v1.ConnectorKind, namespace string, name string) {
	principal, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized", "missing authenticated principal", nil)
		return
	}
	if !validConnectorKind(kind) {
		writeError(w, http.StatusBadRequest, "bad_request", fmt.Sprintf("unsupported connector kind %q", kind), nil)
		return
	}

	// Read live, not from the cache: the resourceVersion guard below must not see a version
	// older than the caller's previous save.
	existing, err := readConnectorObject(r.Context(), s.apiReader, kind, namespace, name)
	if err != nil {
		s.recordAPIAudit(r, principal, audit.OutcomeFailed, "connector.delete", string(kind), namespace, name,
			fmt.Sprintf("Failed to delete %s %s/%s", kind, namespace, name), err.Error())
		writeConnectorGetError(w, kind, namespace, name, err)
		return
	}
	info := ownership.Classify(existing)
	if !info.Editable {
		s.recordAPIAudit(r, principal, audit.OutcomeFailed, "connector.delete", string(kind), namespace, name,
			fmt.Sprintf("Failed to delete %s %s/%s", kind, namespace, name), info.Reason)
		writeError(w, http.StatusConflict, "gitops_managed", info.Reason, toV1OwnershipPtr(info))
		return
	}

	// Fail closed: a connector whose references cannot be checked is not deleted.
	usage, err := s.connectorUsageFor(r.Context(), principal, kind, namespace, name)
	if err != nil {
		s.recordAPIAudit(r, principal, audit.OutcomeFailed, "connector.delete", string(kind), namespace, name,
			fmt.Sprintf("Failed to delete %s %s/%s", kind, namespace, name), err.Error())
		writeError(w, http.StatusInternalServerError, "list_failed", err.Error(), nil)
		return
	}
	if len(usage.References) > 0 || usage.HiddenCount > 0 {
		msg := connectorInUseMessage(kind, namespace, name, usage)
		s.recordAPIAudit(r, principal, audit.OutcomeFailed, "connector.delete", string(kind), namespace, name,
			fmt.Sprintf("Failed to delete %s %s/%s", kind, namespace, name), msg)
		writeJSON(w, http.StatusConflict, v1.ErrorResponse{
			Code:    "connector_in_use",
			Message: msg,
			Usage:   &usage,
		})
		return
	}

	uid := existing.GetUID()
	rv := existing.GetResourceVersion()
	preconditions := client.Preconditions{UID: &uid, ResourceVersion: &rv}
	if err := s.client.Delete(r.Context(), existing, preconditions); err != nil {
		s.recordAPIAudit(r, principal, audit.OutcomeFailed, "connector.delete", string(kind), namespace, name,
			fmt.Sprintf("Failed to delete %s %s/%s", kind, namespace, name), err.Error())
		if apierrors.IsConflict(err) {
			writeError(w, http.StatusConflict, "conflict", fmt.Sprintf("%s %s/%s changed since it was read; reload and retry: %v", kind, namespace, name, err), nil)
			return
		}
		if apierrors.IsNotFound(err) {
			writeError(w, http.StatusNotFound, "not_found", fmt.Sprintf("%s %s/%s not found", kind, namespace, name), nil)
			return
		}
		if writeKubeRejection(w, err) {
			return
		}
		writeError(w, http.StatusInternalServerError, "delete_failed", err.Error(), nil)
		return
	}

	s.recordAPIAudit(r, principal, audit.OutcomeAllowed, "connector.delete", string(kind), namespace, name,
		formatConnectorAuditSummary("Deleted", kind, existing), "")
	if existing.GetDeletionTimestamp() == nil {
		if cand, ok := buildConnectorDeletedActivity(existing, principal.Subject, s.clock.Now().UTC()); ok {
			s.recordActivity(r.Context(), cand.event, cand.dedupeKey)
		}
	}
	_ = s.cache.BumpEpoch(r.Context())
	w.WriteHeader(http.StatusNoContent)
}

func formatConnectorAuditSummary(verb string, kind v1.ConnectorKind, obj client.Object) string {
	ns := obj.GetNamespace()
	name := obj.GetName()
	var detail string
	switch o := obj.(type) {
	case *hibernatorv1alpha1.CloudProvider:
		if o.Spec.Type != "" {
			detail = fmt.Sprintf(" (type=%s)", o.Spec.Type)
		}
	case *hibernatorv1alpha1.K8SCluster:
		if ct := k8sClusterTypeOf(o); ct != nil {
			detail = fmt.Sprintf(" (type=%s)", *ct)
		}
	}
	return fmt.Sprintf("%s %s %s/%s%s", verb, kind, ns, name, detail)
}

// readConnectorObject reads a connector by kind through reader without writing
// an HTTP response, so write handlers can audit lookup errors before responding.
func readConnectorObject(ctx context.Context, reader client.Reader, kind v1.ConnectorKind, namespace, name string) (client.Object, error) {
	var obj client.Object
	if kind == v1.ConnectorKindCloudProvider {
		obj = &hibernatorv1alpha1.CloudProvider{}
	} else {
		obj = &hibernatorv1alpha1.K8SCluster{}
	}
	if err := reader.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, obj); err != nil {
		return nil, err
	}
	return obj, nil
}

func writeConnectorGetError(w http.ResponseWriter, kind v1.ConnectorKind, namespace, name string, err error) {
	if apierrors.IsNotFound(err) {
		writeError(w, http.StatusNotFound, "not_found", fmt.Sprintf("%s %s/%s not found", kind, namespace, name), nil)
		return
	}
	writeError(w, http.StatusInternalServerError, "get_failed", err.Error(), nil)
}

// getConnectorObject reads a connector by kind through reader, writing the error response when
// it fails. Write handlers call readConnectorObject directly so they can audit before responding.
func (s *Server) getConnectorObject(w http.ResponseWriter, ctx context.Context, reader client.Reader, kind v1.ConnectorKind, namespace, name string) (client.Object, bool) {
	obj, err := readConnectorObject(ctx, reader, kind, namespace, name)
	if err != nil {
		writeConnectorGetError(w, kind, namespace, name, err)
		return nil, false
	}
	return obj, true
}

func toV1Connector(obj client.Object, usage *v1.ConnectorUsage) v1.Connector {
	switch o := obj.(type) {
	case *hibernatorv1alpha1.CloudProvider:
		return toV1CloudProviderConnector(o, usage)
	case *hibernatorv1alpha1.K8SCluster:
		return toV1K8SClusterConnector(o, usage)
	}
	return v1.Connector{}
}

type connectorKey struct {
	kind      v1.ConnectorKind
	namespace string
	name      string
}

// collectConnectorReferences maps every connector to the objects that use it: HibernatePlan
// targets (an omitted connectorRef namespace means the plan's own) and, for CloudProviders,
// K8SCluster providerRefs. It lists across all namespaces, not only the caller's, so delete
// protection cannot be bypassed by a caller who cannot see the plans.
func (s *Server) collectConnectorReferences(ctx context.Context) (map[connectorKey][]v1.ConnectorReference, error) {
	var plans hibernatorv1alpha1.HibernatePlanList
	if err := s.client.List(ctx, &plans); err != nil {
		return nil, fmt.Errorf("list HibernatePlans: %w", err)
	}
	var clusters hibernatorv1alpha1.K8SClusterList
	if err := s.client.List(ctx, &clusters); err != nil {
		return nil, fmt.Errorf("list K8SClusters: %w", err)
	}

	refs := make(map[connectorKey][]v1.ConnectorReference)
	for _, p := range plans.Items {
		perConnector := make(map[connectorKey][]string)
		var order []connectorKey
		for _, t := range p.Spec.Targets {
			ns := t.ConnectorRef.Namespace
			if ns == "" {
				ns = p.Namespace
			}
			key := connectorKey{v1.ConnectorKind(t.ConnectorRef.Kind), ns, t.ConnectorRef.Name}
			if _, seen := perConnector[key]; !seen {
				order = append(order, key)
			}
			perConnector[key] = append(perConnector[key], t.Name)
		}
		for _, key := range order {
			refs[key] = append(refs[key], v1.ConnectorReference{
				Kind:      v1.ConnectorReferenceKindHibernatePlan,
				Namespace: p.Namespace,
				Name:      p.Name,
				Targets:   perConnector[key],
			})
		}
	}
	for _, kc := range clusters.Items {
		if kc.Spec.ProviderRef == nil || kc.Spec.ProviderRef.Name == "" {
			continue
		}
		ns := kc.Spec.ProviderRef.Namespace
		if ns == "" {
			ns = kc.Namespace
		}
		key := connectorKey{v1.ConnectorKindCloudProvider, ns, kc.Spec.ProviderRef.Name}
		refs[key] = append(refs[key], v1.ConnectorReference{
			Kind:      v1.ConnectorReferenceKindK8SCluster,
			Namespace: kc.Namespace,
			Name:      kc.Name,
		})
	}

	for key := range refs {
		list := refs[key]
		sort.SliceStable(list, func(i, j int) bool {
			if list[i].Kind != list[j].Kind {
				return list[i].Kind < list[j].Kind
			}
			if list[i].Namespace != list[j].Namespace {
				return list[i].Namespace < list[j].Namespace
			}
			return list[i].Name < list[j].Name
		})
	}
	return refs, nil
}

// connectorUsageFor names the references the caller may read and counts the rest, so the
// answer never reveals plan or cluster names outside the caller's scope.
func (s *Server) connectorUsageFor(ctx context.Context, principal *auth.Principal, kind v1.ConnectorKind, namespace, name string) (v1.ConnectorUsage, error) {
	all, err := s.collectConnectorReferences(ctx)
	if err != nil {
		return v1.ConnectorUsage{}, err
	}
	usage := v1.ConnectorUsage{References: []v1.ConnectorReference{}}
	for _, ref := range all[connectorKey{kind, namespace, name}] {
		resource := auth.ResourcePlans
		if ref.Kind == v1.ConnectorReferenceKindK8SCluster {
			resource = auth.ResourceConnectors
		}
		if s.enforcer.Enforce(principal, resource, auth.ActionGet, ref.Namespace+"/"+ref.Name) {
			usage.References = append(usage.References, ref)
		} else {
			usage.HiddenCount++
		}
	}
	return usage, nil
}

// optionalConnectorUsage is connectorUsageFor for responses that can go without usage: when the
// reference scan fails it logs and returns nil, so the response omits usage instead of failing.
func (s *Server) optionalConnectorUsage(ctx context.Context, principal *auth.Principal, kind v1.ConnectorKind, namespace, name string) *v1.ConnectorUsage {
	usage, err := s.connectorUsageFor(ctx, principal, kind, namespace, name)
	if err != nil {
		s.log.Error(err, "returning connector without usage", "kind", kind, "namespace", namespace, "name", name)
		return nil
	}
	return &usage
}

func connectorInUseMessage(kind v1.ConnectorKind, namespace, name string, usage v1.ConnectorUsage) string {
	parts := make([]string, 0, len(usage.References)+1)
	for _, ref := range usage.References {
		label := ref.Namespace + "/" + ref.Name
		if ref.Kind == v1.ConnectorReferenceKindK8SCluster {
			label = "K8SCluster " + label
		} else if len(ref.Targets) > 0 {
			label += " (targets " + strings.Join(ref.Targets, ", ") + ")"
		}
		parts = append(parts, label)
	}
	if usage.HiddenCount > 0 {
		parts = append(parts, fmt.Sprintf("%d more you cannot see", usage.HiddenCount))
	}
	return fmt.Sprintf("%s %s/%s is still in use by %s; remove those references first", kind, namespace, name, strings.Join(parts, ", "))
}
