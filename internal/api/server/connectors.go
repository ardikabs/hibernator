/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package server

import (
	"maps"
	"net/http"
	"sort"
	"strings"

	"sigs.k8s.io/controller-runtime/pkg/client"

	hibernatorv1alpha1 "github.com/ardikabs/hibernator/api/v1alpha1"
	"github.com/ardikabs/hibernator/internal/api/auth"
	v1 "github.com/ardikabs/hibernator/internal/api/v1"
)

// ListConnectors lists CloudProvider and K8SCluster connectors and their readiness status.
func (s *Server) ListConnectors(w http.ResponseWriter, r *http.Request, params v1.ListConnectorsParams) {
	principal, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized", "missing authenticated principal", nil)
		return
	}

	var listOpts []client.ListOption
	if params.Namespace != nil && strings.TrimSpace(*params.Namespace) != "" {
		listOpts = append(listOpts, client.InNamespace(strings.TrimSpace(*params.Namespace)))
	}

	items := make([]v1.ConnectorSummary, 0)

	if params.Kind == nil || *params.Kind == v1.ConnectorKindCloudProvider {
		var cps hibernatorv1alpha1.CloudProviderList
		if err := s.client.List(r.Context(), &cps, listOpts...); err != nil {
			writeError(w, http.StatusInternalServerError, "list_failed", err.Error(), nil)
			return
		}
		authorized := auth.FilterAuthorized(s.enforcer, principal, auth.ResourceConnectors, auth.ActionGet, cps.Items, func(cp hibernatorv1alpha1.CloudProvider) string {
			return cp.Namespace + "/" + cp.Name
		})
		for _, cp := range authorized {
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
			})
		}
	}

	if params.Kind == nil || *params.Kind == v1.ConnectorKindK8SCluster {
		var kcs hibernatorv1alpha1.K8SClusterList
		if err := s.client.List(r.Context(), &kcs, listOpts...); err != nil {
			writeError(w, http.StatusInternalServerError, "list_failed", err.Error(), nil)
			return
		}
		authorized := auth.FilterAuthorized(s.enforcer, principal, auth.ResourceConnectors, auth.ActionGet, kcs.Items, func(kc hibernatorv1alpha1.K8SCluster) string {
			return kc.Namespace + "/" + kc.Name
		})
		for _, kc := range authorized {
			var clusterType *v1.K8SClusterType
			if kc.Status.ClusterType != "" {
				ct := v1.K8SClusterType(kc.Status.ClusterType)
				clusterType = &ct
			}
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
			})
		}
	}

	sort.Slice(items, func(i, j int) bool {
		if items[i].Kind != items[j].Kind {
			return items[i].Kind < items[j].Kind
		}
		if items[i].Namespace != items[j].Namespace {
			return items[i].Namespace < items[j].Namespace
		}
		return items[i].Name < items[j].Name
	})

	writeJSON(w, http.StatusOK, v1.ConnectorListResponse{Items: items})
}
