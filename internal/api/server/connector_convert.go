/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package server

import (
	"errors"
	"fmt"
	"maps"
	"strings"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	sigsyaml "sigs.k8s.io/yaml"

	hibernatorv1alpha1 "github.com/ardikabs/hibernator/api/v1alpha1"
	"github.com/ardikabs/hibernator/internal/api/ownership"
	v1 "github.com/ardikabs/hibernator/internal/api/v1"
)

// Connectors reference Secrets by name only. Nothing in this file reads, copies or returns
// Secret data: the specs carry names and namespaces, never credentials.

func validConnectorKind(kind v1.ConnectorKind) bool {
	return kind == v1.ConnectorKindCloudProvider || kind == v1.ConnectorKindK8SCluster
}

// validateConnectorSpec checks the request against the CRDs' rules before the API server
// sees it, so the console gets field-level messages instead of a webhook error string.
// AWS auth follows the admission webhook: at least one method, both allowed.
func validateConnectorSpec(kind v1.ConnectorKind, spec v1.ConnectorSpec) error {
	switch kind {
	case v1.ConnectorKindCloudProvider:
		if spec.K8sCluster != nil {
			return errors.New("spec.k8sCluster is not allowed for kind CloudProvider")
		}
		if spec.CloudProvider == nil {
			return errors.New("spec.cloudProvider is required for kind CloudProvider")
		}
		return validateCloudProviderSpec(*spec.CloudProvider)
	case v1.ConnectorKindK8SCluster:
		if spec.CloudProvider != nil {
			return errors.New("spec.cloudProvider is not allowed for kind K8SCluster")
		}
		if spec.K8sCluster == nil {
			return errors.New("spec.k8sCluster is required for kind K8SCluster")
		}
		return validateK8SClusterSpec(*spec.K8sCluster)
	default:
		return fmt.Errorf("unsupported connector kind %q (expected CloudProvider or K8SCluster)", kind)
	}
}

func blank(s string) bool { return strings.TrimSpace(s) == "" }

func validateCloudProviderSpec(spec v1.CloudProviderSpec) error {
	if spec.Type != v1.CloudProviderTypeAws {
		return fmt.Errorf("unsupported cloud provider type %q (expected aws)", spec.Type)
	}
	aws := spec.Aws
	if aws == nil {
		return errors.New("spec.cloudProvider.aws is required when type is aws")
	}
	if blank(aws.AccountId) {
		return errors.New("spec.cloudProvider.aws.accountId is required")
	}
	if blank(aws.Region) {
		return errors.New("spec.cloudProvider.aws.region is required")
	}
	if aws.Auth.ServiceAccount == nil && aws.Auth.Static == nil {
		return errors.New("spec.cloudProvider.aws.auth needs serviceAccount (IRSA) or static (a credentials Secret)")
	}
	if aws.Auth.Static != nil && blank(aws.Auth.Static.SecretRef.Name) {
		return errors.New("spec.cloudProvider.aws.auth.static.secretRef.name is required")
	}
	return nil
}

func validateK8SClusterSpec(spec v1.K8SClusterSpec) error {
	set := 0
	for _, present := range []bool{spec.Eks != nil, spec.Gke != nil, spec.K8s != nil} {
		if present {
			set++
		}
	}
	if set != 1 {
		return errors.New("spec.k8sCluster needs exactly one of eks, gke or k8s")
	}
	if spec.ProviderRef != nil && blank(spec.ProviderRef.Name) {
		return errors.New("spec.k8sCluster.providerRef.name is required when providerRef is set")
	}
	switch {
	case spec.Eks != nil:
		if blank(spec.Eks.Name) || blank(spec.Eks.Region) {
			return errors.New("spec.k8sCluster.eks needs name and region")
		}
		if spec.ProviderRef == nil {
			return errors.New("spec.k8sCluster.providerRef is required for eks: it names the CloudProvider whose credentials reach the cluster")
		}
	case spec.Gke != nil:
		if blank(spec.Gke.Name) || blank(spec.Gke.Project) || blank(spec.Gke.Location) {
			return errors.New("spec.k8sCluster.gke needs name, project and location")
		}
	case spec.K8s != nil:
		inCluster := spec.K8s.InCluster != nil && *spec.K8s.InCluster
		hasKubeconfig := spec.K8s.KubeconfigRef != nil
		if inCluster == hasKubeconfig {
			return errors.New("spec.k8sCluster.k8s needs exactly one of kubeconfigRef or inCluster")
		}
		if hasKubeconfig && blank(spec.K8s.KubeconfigRef.Name) {
			return errors.New("spec.k8sCluster.k8s.kubeconfigRef.name is required")
		}
	}
	return nil
}

func trimOpt(s *string) string {
	if s == nil {
		return ""
	}
	return strings.TrimSpace(*s)
}

func fromV1CloudProviderSpec(spec v1.CloudProviderSpec) hibernatorv1alpha1.CloudProviderSpec {
	out := hibernatorv1alpha1.CloudProviderSpec{Type: hibernatorv1alpha1.CloudProviderType(spec.Type)}
	if spec.Aws != nil {
		aws := &hibernatorv1alpha1.AWSConfig{
			AccountId:     strings.TrimSpace(spec.Aws.AccountId),
			Region:        strings.TrimSpace(spec.Aws.Region),
			AssumeRoleArn: trimOpt(spec.Aws.AssumeRoleArn),
		}
		if spec.Aws.Auth.ServiceAccount != nil {
			aws.Auth.ServiceAccount = &hibernatorv1alpha1.ServiceAccountAuth{}
		}
		if spec.Aws.Auth.Static != nil {
			aws.Auth.Static = &hibernatorv1alpha1.StaticAuth{SecretRef: hibernatorv1alpha1.SecretReference{
				Name:      strings.TrimSpace(spec.Aws.Auth.Static.SecretRef.Name),
				Namespace: trimOpt(spec.Aws.Auth.Static.SecretRef.Namespace),
			}}
		}
		out.AWS = aws
	}
	return out
}

func fromV1K8SClusterSpec(spec v1.K8SClusterSpec) hibernatorv1alpha1.K8SClusterSpec {
	var out hibernatorv1alpha1.K8SClusterSpec
	if spec.ProviderRef != nil {
		out.ProviderRef = &hibernatorv1alpha1.ProviderRef{
			Name:      strings.TrimSpace(spec.ProviderRef.Name),
			Namespace: trimOpt(spec.ProviderRef.Namespace),
		}
	}
	if spec.Eks != nil {
		out.EKS = &hibernatorv1alpha1.EKSConfig{Name: strings.TrimSpace(spec.Eks.Name), Region: strings.TrimSpace(spec.Eks.Region)}
	}
	if spec.Gke != nil {
		out.GKE = &hibernatorv1alpha1.GKEConfig{
			Name:     strings.TrimSpace(spec.Gke.Name),
			Project:  strings.TrimSpace(spec.Gke.Project),
			Location: strings.TrimSpace(spec.Gke.Location),
		}
	}
	if spec.K8s != nil {
		access := &hibernatorv1alpha1.K8SAccessConfig{InCluster: spec.K8s.InCluster != nil && *spec.K8s.InCluster}
		if spec.K8s.KubeconfigRef != nil {
			access.KubeconfigRef = &hibernatorv1alpha1.KubeconfigRef{
				Name:      strings.TrimSpace(spec.K8s.KubeconfigRef.Name),
				Namespace: trimOpt(spec.K8s.KubeconfigRef.Namespace),
			}
		}
		out.K8S = access
	}
	return out
}

func toV1CloudProviderSpec(spec hibernatorv1alpha1.CloudProviderSpec) v1.CloudProviderSpec {
	out := v1.CloudProviderSpec{Type: v1.CloudProviderType(spec.Type)}
	if spec.AWS != nil {
		aws := &v1.AWSConfig{
			AccountId:     spec.AWS.AccountId,
			Region:        spec.AWS.Region,
			AssumeRoleArn: optString(spec.AWS.AssumeRoleArn),
		}
		if spec.AWS.Auth.ServiceAccount != nil {
			aws.Auth.ServiceAccount = &v1.AWSServiceAccountAuth{}
		}
		if spec.AWS.Auth.Static != nil {
			aws.Auth.Static = &v1.AWSStaticAuth{SecretRef: v1.SecretReference{
				Name:      spec.AWS.Auth.Static.SecretRef.Name,
				Namespace: optString(spec.AWS.Auth.Static.SecretRef.Namespace),
			}}
		}
		out.Aws = aws
	}
	return out
}

func toV1K8SClusterSpec(spec hibernatorv1alpha1.K8SClusterSpec) v1.K8SClusterSpec {
	var out v1.K8SClusterSpec
	if spec.ProviderRef != nil {
		out.ProviderRef = &v1.ProviderRef{Name: spec.ProviderRef.Name, Namespace: optString(spec.ProviderRef.Namespace)}
	}
	if spec.EKS != nil {
		out.Eks = &v1.EKSConfig{Name: spec.EKS.Name, Region: spec.EKS.Region}
	}
	if spec.GKE != nil {
		out.Gke = &v1.GKEConfig{Name: spec.GKE.Name, Project: spec.GKE.Project, Location: spec.GKE.Location}
	}
	if spec.K8S != nil {
		access := &v1.K8SAccessConfig{}
		if spec.K8S.InCluster {
			t := true
			access.InCluster = &t
		}
		if spec.K8S.KubeconfigRef != nil {
			access.KubeconfigRef = &v1.SecretReference{
				Name:      spec.K8S.KubeconfigRef.Name,
				Namespace: optString(spec.K8S.KubeconfigRef.Namespace),
			}
		}
		out.K8s = access
	}
	return out
}

func toV1Conditions(conds []metav1.Condition) []v1.Condition {
	if len(conds) == 0 {
		return nil
	}
	out := make([]v1.Condition, 0, len(conds))
	for _, c := range conds {
		var ltt *time.Time
		if !c.LastTransitionTime.IsZero() {
			t := c.LastTransitionTime.Time
			ltt = &t
		}
		var gen *int64
		if c.ObservedGeneration != 0 {
			g := c.ObservedGeneration
			gen = &g
		}
		out = append(out, v1.Condition{
			Type:               c.Type,
			Status:             string(c.Status),
			Reason:             optString(c.Reason),
			Message:            optString(c.Message),
			LastTransitionTime: ltt,
			ObservedGeneration: gen,
		})
	}
	return out
}

func optInt64(v int64) *int64 {
	if v == 0 {
		return nil
	}
	return &v
}

func toV1CloudProviderConnector(cp *hibernatorv1alpha1.CloudProvider, usage *v1.ConnectorUsage) v1.Connector {
	spec := toV1CloudProviderSpec(cp.Spec)
	return v1.Connector{
		Kind:     v1.ConnectorKindCloudProvider,
		Metadata: toV1ObjectMetadata(cp.ObjectMeta),
		Spec:     v1.ConnectorSpec{CloudProvider: &spec},
		Status: v1.ConnectorStatus{
			Ready:              cp.Status.Ready,
			Message:            optString(cp.Status.Message),
			LastValidated:      toTimePtr(cp.Status.LastValidated),
			LastProbeTime:      toTimePtr(cp.Status.LastProbeTime),
			ObservedGeneration: optInt64(cp.Status.ObservedGeneration),
			Conditions:         toV1Conditions(cp.Status.Conditions),
			AllowedExecutors:   append([]string(nil), cp.Status.AllowedExecutors...),
			ExecutorAccess:     toV1ExecutorAccess(cp.Status.ExecutorAccess),
		},
		Ownership: toV1Ownership(ownership.Classify(cp)),
		Usage:     usage,
		Yaml:      optString(renderCleanConnectorYAML("CloudProvider", cp.ObjectMeta, cp.Spec)),
	}
}

func toV1K8SClusterConnector(kc *hibernatorv1alpha1.K8SCluster, usage *v1.ConnectorUsage) v1.Connector {
	spec := toV1K8SClusterSpec(kc.Spec)
	clusterType := k8sClusterTypeOf(kc)
	return v1.Connector{
		Kind:     v1.ConnectorKindK8SCluster,
		Metadata: toV1ObjectMetadata(kc.ObjectMeta),
		Spec:     v1.ConnectorSpec{K8sCluster: &spec},
		Status: v1.ConnectorStatus{
			Ready:              kc.Status.Ready,
			Message:            optString(kc.Status.Message),
			LastValidated:      toTimePtr(kc.Status.LastValidated),
			LastProbeTime:      toTimePtr(kc.Status.LastProbeTime),
			ObservedGeneration: optInt64(kc.Status.ObservedGeneration),
			ClusterType:        clusterType,
			Conditions:         toV1Conditions(kc.Status.Conditions),
			AllowedExecutors:   append([]string(nil), kc.Status.AllowedExecutors...),
			ExecutorAccess:     toV1ExecutorAccess(kc.Status.ExecutorAccess),
		},
		Ownership: toV1Ownership(ownership.Classify(kc)),
		Usage:     usage,
		Yaml:      optString(renderCleanConnectorYAML("K8SCluster", kc.ObjectMeta, kc.Spec)),
	}
}

// renderCleanConnectorYAML renders a GitOps-ready manifest: identity, labels, annotations and
// spec only, without status, server-set metadata or kubectl's last-applied copy.
func renderCleanConnectorYAML(kind string, meta metav1.ObjectMeta, spec any) string {
	annotations := maps.Clone(meta.Annotations)
	delete(annotations, "kubectl.kubernetes.io/last-applied-configuration")
	if len(annotations) == 0 {
		annotations = nil
	}
	clean := map[string]any{
		"apiVersion": hibernatorv1alpha1.GroupVersion.String(),
		"kind":       kind,
		"metadata": metav1.ObjectMeta{
			Name:        meta.Name,
			Namespace:   meta.Namespace,
			Labels:      maps.Clone(meta.Labels),
			Annotations: annotations,
		},
		"spec": spec,
	}
	b, err := sigsyaml.Marshal(clean)
	if err != nil {
		return ""
	}
	return string(b)
}

// k8sClusterTypeOf reports the probed cluster type, or the one the spec names when the
// controller has not probed the cluster yet. It mirrors connector.ClusterTypeOf without
// pulling the probe packages into the API server.
func k8sClusterTypeOf(kc *hibernatorv1alpha1.K8SCluster) *v1.K8SClusterType {
	ct := kc.Status.ClusterType
	if ct == "" {
		switch {
		case kc.Spec.EKS != nil:
			ct = hibernatorv1alpha1.ClusterTypeEKS
		case kc.Spec.GKE != nil:
			ct = hibernatorv1alpha1.ClusterTypeGKE
		case kc.Spec.K8S != nil:
			ct = hibernatorv1alpha1.ClusterTypeK8S
		}
	}
	if ct == "" {
		return nil
	}
	out := v1.K8SClusterType(ct)
	return &out
}

// readyReason returns the reason of the Ready condition, which tells a connector the
// controller skipped (NotInUse) apart from one whose probe failed.
func readyReason(conds []metav1.Condition) *string {
	for _, c := range conds {
		if c.Type == hibernatorv1alpha1.ConditionReady {
			return optString(c.Reason)
		}
	}
	return nil
}
