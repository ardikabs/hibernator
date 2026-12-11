/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	hibernatorv1alpha1 "github.com/ardikabs/hibernator/api/v1alpha1"
	v1 "github.com/ardikabs/hibernator/internal/api/v1"
	"github.com/ardikabs/hibernator/internal/wellknown"
)

// noSecretAccess fails the test if any handler reads or writes a Secret: connectors reference
// Secrets by name only, and the API must never touch their contents.
func noSecretAccess(t *testing.T) interceptor.Funcs {
	t.Helper()
	isSecret := func(obj client.Object) bool {
		_, ok := obj.(*corev1.Secret)
		return ok
	}
	isSecretList := func(list client.ObjectList) bool {
		_, ok := list.(*corev1.SecretList)
		return ok
	}
	return interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			if isSecret(obj) {
				t.Errorf("handler read Secret %s", key)
			}
			return c.Get(ctx, key, obj, opts...)
		},
		List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
			if isSecretList(list) {
				t.Errorf("handler listed Secrets")
			}
			return c.List(ctx, list, opts...)
		},
		Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
			if isSecret(obj) {
				t.Errorf("handler created a Secret")
			}
			return c.Create(ctx, obj, opts...)
		},
		Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
			if isSecret(obj) {
				t.Errorf("handler updated a Secret")
			}
			return c.Update(ctx, obj, opts...)
		},
	}
}

func testCloudProvider(ns, name string, labels map[string]string) *hibernatorv1alpha1.CloudProvider {
	return &hibernatorv1alpha1.CloudProvider{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name, Labels: labels},
		Spec: hibernatorv1alpha1.CloudProviderSpec{
			Type: hibernatorv1alpha1.CloudProviderAWS,
			AWS: &hibernatorv1alpha1.AWSConfig{
				AccountId: "123456789012",
				Region:    "us-east-1",
				Auth:      hibernatorv1alpha1.AWSAuth{ServiceAccount: &hibernatorv1alpha1.ServiceAccountAuth{}},
			},
		},
		Status: hibernatorv1alpha1.CloudProviderStatus{
			Ready:            true,
			Message:          "credentials verified",
			AllowedExecutors: []string{"rds", "ec2"},
			Conditions: []metav1.Condition{{
				Type:    "Ready",
				Status:  metav1.ConditionTrue,
				Reason:  "Probed",
				Message: "ok",
			}},
		},
	}
}

func planUsing(ns, name string, refs ...hibernatorv1alpha1.ConnectorRef) *hibernatorv1alpha1.HibernatePlan {
	p := baseTestPlan(ns, name, hibernatorv1alpha1.PhaseActive, nil)
	p.Spec.Targets = nil
	for i, ref := range refs {
		p.Spec.Targets = append(p.Spec.Targets, hibernatorv1alpha1.Target{
			Name:         []string{"db", "cache", "app"}[i%3],
			Type:         "rds",
			ConnectorRef: ref,
		})
	}
	return p
}

func awsCreateRequest(ns, name string) v1.CreateConnectorRequest {
	return v1.CreateConnectorRequest{
		Kind:     v1.ConnectorKindCloudProvider,
		Metadata: v1.CreateObjectMetadata{Namespace: ns, Name: name},
		Spec: v1.ConnectorSpec{CloudProvider: &v1.CloudProviderSpec{
			Type: v1.CloudProviderTypeAws,
			Aws: &v1.AWSConfig{
				AccountId: "123456789012",
				Region:    "eu-west-1",
				Auth: v1.AWSAuth{Static: &v1.AWSStaticAuth{
					SecretRef: v1.SecretReference{Name: "aws-creds"},
				}},
			},
		}},
	}
}

func TestCreateConnectorStampsOwnershipAndScopesNamespace(t *testing.T) {
	env := newTestEnvWithInterceptor(t, noSecretAccess(t))
	bob := mintToken("github:bob", "group:team-a")

	rec := doReq(t, env.handler, http.MethodPost, "/api/v1/connectors", bob, awsCreateRequest("team-a", "aws-dev"))
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	var created v1.Connector
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &created))
	assert.Equal(t, v1.ConnectorKindCloudProvider, created.Kind)
	assert.Equal(t, v1.OwnershipSourceHibernator, created.Ownership.Source)
	assert.True(t, created.Ownership.Editable)
	require.NotNil(t, created.Yaml)
	assert.Contains(t, *created.Yaml, "kind: CloudProvider")
	assert.Contains(t, *created.Yaml, "aws-creds")
	assert.Empty(t, created.Usage.References)

	var stored hibernatorv1alpha1.CloudProvider
	require.NoError(t, env.client.Get(context.Background(), types.NamespacedName{Namespace: "team-a", Name: "aws-dev"}, &stored))
	assert.Equal(t, wellknown.AppName, stored.Labels[wellknown.LabelManagedBy])
	assert.Equal(t, wellknown.AppName, stored.Labels[wellknown.LabelPartOf])
	require.NotNil(t, stored.Spec.AWS)
	require.NotNil(t, stored.Spec.AWS.Auth.Static)
	assert.Equal(t, "aws-creds", stored.Spec.AWS.Auth.Static.SecretRef.Name)
	assert.Nil(t, stored.Spec.AWS.Auth.ServiceAccount)

	rec = doReq(t, env.handler, http.MethodPost, "/api/v1/connectors", bob, awsCreateRequest("team-b", "aws-dev"))
	assert.Equal(t, http.StatusForbidden, rec.Code, "team-a cannot create in team-b")

	rec = doReq(t, env.handler, http.MethodPost, "/api/v1/connectors", bob, awsCreateRequest("team-a", "aws-dev"))
	assert.Equal(t, http.StatusConflict, rec.Code, "duplicate name")
	assert.Equal(t, "already_exists", decodeError(t, rec.Body.Bytes()).Code)

	gitops := awsCreateRequest("team-a", "sneaky")
	gitops.Metadata.Labels = map[string]string{"argocd.argoproj.io/instance": "x"}
	rec = doReq(t, env.handler, http.MethodPost, "/api/v1/connectors", bob, gitops)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Equal(t, "protected_metadata", decodeError(t, rec.Body.Bytes()).Code)
}

func TestCreateK8SClusterConnector(t *testing.T) {
	env := newTestEnvWithInterceptor(t, noSecretAccess(t))
	admin := mintToken("github:alice")

	req := v1.CreateConnectorRequest{
		Kind:     v1.ConnectorKindK8SCluster,
		Metadata: v1.CreateObjectMetadata{Namespace: "hibernator-system", Name: "staging"},
		Spec: v1.ConnectorSpec{K8sCluster: &v1.K8SClusterSpec{
			K8s: &v1.K8SAccessConfig{KubeconfigRef: &v1.SecretReference{Name: "staging-kubeconfig", Namespace: ptr.To("hibernator-system")}},
		}},
	}
	rec := doReq(t, env.handler, http.MethodPost, "/api/v1/connectors", admin, req)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	var stored hibernatorv1alpha1.K8SCluster
	require.NoError(t, env.client.Get(context.Background(), types.NamespacedName{Namespace: "hibernator-system", Name: "staging"}, &stored))
	require.NotNil(t, stored.Spec.K8S)
	require.NotNil(t, stored.Spec.K8S.KubeconfigRef)
	assert.Equal(t, "staging-kubeconfig", stored.Spec.K8S.KubeconfigRef.Name)
	assert.Equal(t, "hibernator-system", stored.Spec.K8S.KubeconfigRef.Namespace)
	assert.False(t, stored.Spec.K8S.InCluster)

	eks := v1.CreateConnectorRequest{
		Kind:     v1.ConnectorKindK8SCluster,
		Metadata: v1.CreateObjectMetadata{Namespace: "hibernator-system", Name: "prod-eks"},
		Spec: v1.ConnectorSpec{K8sCluster: &v1.K8SClusterSpec{
			ProviderRef: &v1.ProviderRef{Name: "aws-prod"},
			Eks:         &v1.EKSConfig{Name: "prod", Region: "us-east-1"},
		}},
	}
	rec = doReq(t, env.handler, http.MethodPost, "/api/v1/connectors", admin, eks)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	var created v1.Connector
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &created))
	require.NotNil(t, created.Spec.K8sCluster)
	require.NotNil(t, created.Spec.K8sCluster.ProviderRef)
	assert.Equal(t, "aws-prod", created.Spec.K8sCluster.ProviderRef.Name)
	require.NotNil(t, created.Status.ClusterType, "an unprobed cluster reports the type its spec names")
	assert.Equal(t, v1.K8SClusterTypeEks, *created.Status.ClusterType)
}

func TestConnectorSpecValidation(t *testing.T) {
	env := newTestEnv(t)
	admin := mintToken("github:alice")

	cases := map[string]v1.CreateConnectorRequest{
		"aws without auth": func() v1.CreateConnectorRequest {
			r := awsCreateRequest("team-a", "x")
			r.Spec.CloudProvider.Aws.Auth = v1.AWSAuth{}
			return r
		}(),
		"aws without region": func() v1.CreateConnectorRequest {
			r := awsCreateRequest("team-a", "x")
			r.Spec.CloudProvider.Aws.Region = " "
			return r
		}(),
		"aws type without aws block": func() v1.CreateConnectorRequest {
			r := awsCreateRequest("team-a", "x")
			r.Spec.CloudProvider.Aws = nil
			return r
		}(),
		"static auth without secret name": func() v1.CreateConnectorRequest {
			r := awsCreateRequest("team-a", "x")
			r.Spec.CloudProvider.Aws.Auth.Static.SecretRef.Name = ""
			return r
		}(),
		"kind CloudProvider with a cluster spec": {
			Kind:     v1.ConnectorKindCloudProvider,
			Metadata: v1.CreateObjectMetadata{Namespace: "team-a", Name: "x"},
			Spec:     v1.ConnectorSpec{K8sCluster: &v1.K8SClusterSpec{K8s: &v1.K8SAccessConfig{InCluster: ptr.To(true)}}},
		},
		"both specs": {
			Kind:     v1.ConnectorKindK8SCluster,
			Metadata: v1.CreateObjectMetadata{Namespace: "team-a", Name: "x"},
			Spec: v1.ConnectorSpec{
				CloudProvider: awsCreateRequest("team-a", "x").Spec.CloudProvider,
				K8sCluster:    &v1.K8SClusterSpec{K8s: &v1.K8SAccessConfig{InCluster: ptr.To(true)}},
			},
		},
		"cluster with two access blocks": {
			Kind:     v1.ConnectorKindK8SCluster,
			Metadata: v1.CreateObjectMetadata{Namespace: "team-a", Name: "x"},
			Spec: v1.ConnectorSpec{K8sCluster: &v1.K8SClusterSpec{
				Gke: &v1.GKEConfig{Name: "c", Project: "p", Location: "l"},
				K8s: &v1.K8SAccessConfig{InCluster: ptr.To(true)},
			}},
		},
		"cluster with no access block": {
			Kind:     v1.ConnectorKindK8SCluster,
			Metadata: v1.CreateObjectMetadata{Namespace: "team-a", Name: "x"},
			Spec:     v1.ConnectorSpec{K8sCluster: &v1.K8SClusterSpec{}},
		},
		"k8s with kubeconfig and in-cluster": {
			Kind:     v1.ConnectorKindK8SCluster,
			Metadata: v1.CreateObjectMetadata{Namespace: "team-a", Name: "x"},
			Spec: v1.ConnectorSpec{K8sCluster: &v1.K8SClusterSpec{K8s: &v1.K8SAccessConfig{
				InCluster:     ptr.To(true),
				KubeconfigRef: &v1.SecretReference{Name: "kc"},
			}}},
		},
		"k8s with neither kubeconfig nor in-cluster": {
			Kind:     v1.ConnectorKindK8SCluster,
			Metadata: v1.CreateObjectMetadata{Namespace: "team-a", Name: "x"},
			Spec:     v1.ConnectorSpec{K8sCluster: &v1.K8SClusterSpec{K8s: &v1.K8SAccessConfig{InCluster: ptr.To(false)}}},
		},
		"eks without providerRef": {
			Kind:     v1.ConnectorKindK8SCluster,
			Metadata: v1.CreateObjectMetadata{Namespace: "team-a", Name: "x"},
			Spec:     v1.ConnectorSpec{K8sCluster: &v1.K8SClusterSpec{Eks: &v1.EKSConfig{Name: "c", Region: "r"}}},
		},
		"gke missing project": {
			Kind:     v1.ConnectorKindK8SCluster,
			Metadata: v1.CreateObjectMetadata{Namespace: "team-a", Name: "x"},
			Spec:     v1.ConnectorSpec{K8sCluster: &v1.K8SClusterSpec{Gke: &v1.GKEConfig{Name: "c", Location: "l"}}},
		},
		"unknown kind": {
			Kind:     v1.ConnectorKind("Database"),
			Metadata: v1.CreateObjectMetadata{Namespace: "team-a", Name: "x"},
			Spec:     awsCreateRequest("team-a", "x").Spec,
		},
	}
	for name, req := range cases {
		t.Run(name, func(t *testing.T) {
			rec := doReq(t, env.handler, http.MethodPost, "/api/v1/connectors", admin, req)
			assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
		})
	}
}

func TestGetConnectorReportsUsageWithoutLeakingHiddenPlans(t *testing.T) {
	cp := testCloudProvider("team-a", "aws-prod", nil)
	cp.Annotations = map[string]string{"kubectl.kubernetes.io/last-applied-configuration": `{"secret":"leak"}`, "team": "a"}
	samePlan := planUsing("team-a", "nightly", hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "aws-prod"})
	otherNsPlan := planUsing("team-b", "batch", hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "aws-prod", Namespace: "team-a"})
	unrelated := planUsing("team-b", "unrelated", hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "aws-prod"}) // team-b/aws-prod, not ours
	wrongKind := planUsing("team-a", "cluster-plan", hibernatorv1alpha1.ConnectorRef{Kind: "K8SCluster", Name: "aws-prod"})
	kc := &hibernatorv1alpha1.K8SCluster{
		ObjectMeta: metav1.ObjectMeta{Namespace: "team-a", Name: "eks-prod"},
		Spec: hibernatorv1alpha1.K8SClusterSpec{
			ProviderRef: &hibernatorv1alpha1.ProviderRef{Name: "aws-prod"},
			EKS:         &hibernatorv1alpha1.EKSConfig{Name: "prod", Region: "us-east-1"},
		},
	}

	env := newTestEnvWithInterceptor(t, noSecretAccess(t), cp, samePlan, otherNsPlan, unrelated, wrongKind, kc)
	bob := mintToken("github:bob", "group:team-a")

	rec := doReq(t, env.handler, http.MethodGet, "/api/v1/connectors/CloudProvider/team-a/aws-prod", bob, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var got v1.Connector
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	require.NotNil(t, got.Spec.CloudProvider)
	assert.Equal(t, "123456789012", got.Spec.CloudProvider.Aws.AccountId)
	assert.NotNil(t, got.Spec.CloudProvider.Aws.Auth.ServiceAccount, "IRSA presence survives the round trip")
	assert.True(t, got.Status.Ready)
	require.Len(t, got.Status.Conditions, 1)
	assert.Equal(t, "Ready", got.Status.Conditions[0].Type)
	assert.Equal(t, []string{"rds", "ec2"}, got.Status.AllowedExecutors)
	require.NotNil(t, got.Yaml)
	assert.NotContains(t, *got.Yaml, "last-applied-configuration", "the export is a clean manifest")
	assert.Contains(t, *got.Yaml, "team: a")

	// team-a can read team-a/nightly and the cluster; team-b/batch is hidden but counted.
	assert.Equal(t, 1, got.Usage.HiddenCount)
	require.Len(t, got.Usage.References, 2)
	assert.Equal(t, v1.ConnectorReference{Kind: v1.ConnectorReferenceKindHibernatePlan, Namespace: "team-a", Name: "nightly", Targets: []string{"db"}}, got.Usage.References[0])
	assert.Equal(t, v1.ConnectorReferenceKindK8SCluster, got.Usage.References[1].Kind)
	assert.Equal(t, "eks-prod", got.Usage.References[1].Name)
	assert.NotContains(t, rec.Body.String(), "batch")

	// An admin sees everything.
	rec = doReq(t, env.handler, http.MethodGet, "/api/v1/connectors/CloudProvider/team-a/aws-prod", mintToken("github:alice"), nil)
	require.Equal(t, http.StatusOK, rec.Code)
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	assert.Equal(t, 0, got.Usage.HiddenCount)
	assert.Len(t, got.Usage.References, 3)

	rec = doReq(t, env.handler, http.MethodGet, "/api/v1/connectors/CloudProvider/team-a/missing", bob, nil)
	assert.Equal(t, http.StatusNotFound, rec.Code)
	rec = doReq(t, env.handler, http.MethodGet, "/api/v1/connectors/Database/team-a/aws-prod", bob, nil)
	assert.Contains(t, []int{http.StatusBadRequest, http.StatusForbidden}, rec.Code, "unknown kind is refused")
	rec = doReq(t, env.handler, http.MethodGet, "/api/v1/connectors/CloudProvider/team-b/aws-prod", bob, nil)
	assert.Equal(t, http.StatusForbidden, rec.Code, "team-a cannot read team-b connectors")

	// The list carries the total usage count and ownership.
	rec = doReq(t, env.handler, http.MethodGet, "/api/v1/connectors?kind=CloudProvider", bob, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	var list v1.ConnectorListResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &list))
	require.Len(t, list.Items, 1)
	require.NotNil(t, list.Items[0].UsedByCount)
	assert.Equal(t, 3, *list.Items[0].UsedByCount)
	require.NotNil(t, list.Items[0].Ownership)
	assert.Equal(t, v1.OwnershipSourceNaked, list.Items[0].Ownership.Source)
	require.NotNil(t, list.Items[0].ReadyReason)
	assert.Equal(t, "Probed", *list.Items[0].ReadyReason)
}

func TestUpdateConnectorGuards(t *testing.T) {
	argo := testCloudProvider("team-a", "argo-aws", map[string]string{"argocd.argoproj.io/instance": "platform"})
	naked := testCloudProvider("team-a", "naked-aws", nil)
	env := newTestEnvWithInterceptor(t, noSecretAccess(t), argo, naked)
	bob := mintToken("github:bob", "group:team-a")

	body := v1.UpdateConnectorRequest{Spec: awsCreateRequest("team-a", "x").Spec}

	rec := doReq(t, env.handler, http.MethodPut, "/api/v1/connectors/CloudProvider/team-a/argo-aws", bob, body)
	require.Equal(t, http.StatusConflict, rec.Code)
	e := decodeError(t, rec.Body.Bytes())
	assert.Equal(t, "gitops_managed", e.Code)
	require.NotNil(t, e.Ownership)
	assert.False(t, e.Ownership.Editable)

	stale := body
	stale.Metadata = &v1.UpdateObjectMetadata{ResourceVersion: ptr.To("1")}
	var current hibernatorv1alpha1.CloudProvider
	require.NoError(t, env.client.Get(context.Background(), types.NamespacedName{Namespace: "team-a", Name: "naked-aws"}, &current))
	require.NotEqual(t, "1", current.ResourceVersion)
	rec = doReq(t, env.handler, http.MethodPut, "/api/v1/connectors/CloudProvider/team-a/naked-aws", bob, stale)
	assert.Equal(t, http.StatusConflict, rec.Code)
	assert.Equal(t, "conflict", decodeError(t, rec.Body.Bytes()).Code)

	wrongKind := v1.UpdateConnectorRequest{Spec: v1.ConnectorSpec{K8sCluster: &v1.K8SClusterSpec{K8s: &v1.K8SAccessConfig{InCluster: ptr.To(true)}}}}
	rec = doReq(t, env.handler, http.MethodPut, "/api/v1/connectors/CloudProvider/team-a/naked-aws", bob, wrongKind)
	assert.Equal(t, http.StatusBadRequest, rec.Code)

	rec = doReq(t, env.handler, http.MethodPut, "/api/v1/connectors/CloudProvider/team-a/naked-aws", bob, body)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.NoError(t, env.client.Get(context.Background(), types.NamespacedName{Namespace: "team-a", Name: "naked-aws"}, &current))
	assert.Equal(t, "eu-west-1", current.Spec.AWS.Region)
	require.NotNil(t, current.Spec.AWS.Auth.Static)
	assert.Nil(t, current.Spec.AWS.Auth.ServiceAccount, "switching auth replaces the previous method")
	assert.True(t, current.Status.Ready, "status is controller-owned and kept")
}

func TestDeleteConnectorRefusesWhileInUse(t *testing.T) {
	cp := testCloudProvider("team-a", "aws-prod", nil)
	free := testCloudProvider("team-a", "aws-free", nil)
	argo := testCloudProvider("team-a", "argo-aws", map[string]string{"argocd.argoproj.io/instance": "platform"})
	visible := planUsing("team-a", "nightly",
		hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "aws-prod"},
		hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "aws-prod", Namespace: "team-a"},
	)
	hidden := planUsing("team-b", "batch", hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "aws-prod", Namespace: "team-a"})
	kcOnly := testCloudProvider("team-a", "aws-for-eks", nil)
	kc := &hibernatorv1alpha1.K8SCluster{
		ObjectMeta: metav1.ObjectMeta{Namespace: "team-a", Name: "eks"},
		Spec: hibernatorv1alpha1.K8SClusterSpec{
			ProviderRef: &hibernatorv1alpha1.ProviderRef{Name: "aws-for-eks"},
			EKS:         &hibernatorv1alpha1.EKSConfig{Name: "c", Region: "r"},
		},
	}
	env := newTestEnvWithInterceptor(t, noSecretAccess(t), cp, free, argo, visible, hidden, kcOnly, kc)
	bob := mintToken("github:bob", "group:team-a")

	rec := doReq(t, env.handler, http.MethodDelete, "/api/v1/connectors/CloudProvider/team-a/aws-prod", bob, nil)
	require.Equal(t, http.StatusConflict, rec.Code)
	e := decodeError(t, rec.Body.Bytes())
	assert.Equal(t, "connector_in_use", e.Code)
	require.NotNil(t, e.Usage)
	assert.Equal(t, 1, e.Usage.HiddenCount)
	require.Len(t, e.Usage.References, 1)
	assert.Equal(t, "nightly", e.Usage.References[0].Name)
	assert.Equal(t, []string{"db", "cache"}, e.Usage.References[0].Targets)
	assert.Contains(t, e.Message, "team-a/nightly")
	assert.Contains(t, e.Message, "1 more")
	assert.NotContains(t, rec.Body.String(), "batch")

	rec = doReq(t, env.handler, http.MethodDelete, "/api/v1/connectors/CloudProvider/team-a/aws-for-eks", bob, nil)
	require.Equal(t, http.StatusConflict, rec.Code, "a K8SCluster providerRef also blocks deletion")
	assert.Equal(t, "connector_in_use", decodeError(t, rec.Body.Bytes()).Code)

	rec = doReq(t, env.handler, http.MethodDelete, "/api/v1/connectors/CloudProvider/team-a/argo-aws", bob, nil)
	require.Equal(t, http.StatusConflict, rec.Code)
	assert.Equal(t, "gitops_managed", decodeError(t, rec.Body.Bytes()).Code)

	rec = doReq(t, env.handler, http.MethodDelete, "/api/v1/connectors/CloudProvider/team-a/aws-free", bob, nil)
	require.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
	err := env.client.Get(context.Background(), types.NamespacedName{Namespace: "team-a", Name: "aws-free"}, &hibernatorv1alpha1.CloudProvider{})
	assert.Error(t, err)

	rec = doReq(t, env.handler, http.MethodDelete, "/api/v1/connectors/K8SCluster/team-a/eks", bob, nil)
	require.Equal(t, http.StatusNoContent, rec.Code, "an unreferenced K8SCluster deletes")

	rec = doReq(t, env.handler, http.MethodDelete, "/api/v1/connectors/CloudProvider/team-a/missing", bob, nil)
	assert.Equal(t, http.StatusNotFound, rec.Code)
	rec = doReq(t, env.handler, http.MethodDelete, "/api/v1/connectors/CloudProvider/team-b/anything", bob, nil)
	assert.Equal(t, http.StatusForbidden, rec.Code)
}

// failPlanList makes every HibernatePlan list fail, so the cluster-wide reference scan cannot run.
func failPlanList(t *testing.T) interceptor.Funcs {
	t.Helper()
	funcs := noSecretAccess(t)
	funcs.List = func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
		if _, ok := list.(*hibernatorv1alpha1.HibernatePlanList); ok {
			return apierrors.NewForbidden(schema.GroupResource{Group: "hibernator.ardikabs.com", Resource: "hibernateplans"}, "", errors.New("RBAC: list denied"))
		}
		return c.List(ctx, list, opts...)
	}
	return funcs
}

func TestListConnectorsDegradesWhenReferencesUnavailable(t *testing.T) {
	cp := testCloudProvider("team-a", "aws-prod", nil)
	env := newTestEnvWithInterceptor(t, failPlanList(t), cp)
	bob := mintToken("github:bob", "group:team-a")

	rec := doReq(t, env.handler, http.MethodGet, "/api/v1/connectors", bob, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var list v1.ConnectorListResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &list))
	require.Len(t, list.Items, 1)
	assert.Equal(t, "aws-prod", list.Items[0].Name)
	assert.Nil(t, list.Items[0].UsedByCount, "an unknown usage count is omitted, not reported as zero")
	assert.NotContains(t, rec.Body.String(), "usedByCount")
}

func TestListConnectorsSkipsReferenceScanWhenNothingIsVisible(t *testing.T) {
	hidden := testCloudProvider("team-b", "aws-b", nil)
	funcs := noSecretAccess(t)
	funcs.List = func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
		if _, ok := list.(*hibernatorv1alpha1.HibernatePlanList); ok {
			t.Errorf("the reference scan listed HibernatePlans although no connector is visible")
		}
		return c.List(ctx, list, opts...)
	}
	env := newTestEnvWithInterceptor(t, funcs, hidden)
	bob := mintToken("github:bob", "group:team-a")

	rec := doReq(t, env.handler, http.MethodGet, "/api/v1/connectors", bob, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var list v1.ConnectorListResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &list))
	assert.Empty(t, list.Items)
}

func TestDeleteConnectorFailsClosedWhenReferencesUnavailable(t *testing.T) {
	cp := testCloudProvider("team-a", "aws-free", nil)
	env := newTestEnvWithInterceptor(t, failPlanList(t), cp)
	bob := mintToken("github:bob", "group:team-a")

	rec := doReq(t, env.handler, http.MethodDelete, "/api/v1/connectors/CloudProvider/team-a/aws-free", bob, nil)
	require.Equal(t, http.StatusInternalServerError, rec.Code, rec.Body.String())
	assert.Equal(t, "list_failed", decodeError(t, rec.Body.Bytes()).Code)
	err := env.client.Get(context.Background(), types.NamespacedName{Namespace: "team-a", Name: "aws-free"}, &hibernatorv1alpha1.CloudProvider{})
	assert.NoError(t, err, "the connector survives when its references cannot be checked")
}

// webhookDenial builds the error the API server returns when a validating webhook denies a
// request through controller-runtime's admission.Denied (k8s.io/apiserver ToStatusErr).
func webhookDenial(msg string) error {
	return &apierrors.StatusError{ErrStatus: metav1.Status{
		Status:  metav1.StatusFailure,
		Code:    http.StatusForbidden,
		Reason:  metav1.StatusReasonForbidden,
		Message: `admission webhook "vcloudprovider.hibernator.ardikabs.com" denied the request: ` + msg,
	}}
}

func failWrites(t *testing.T, err error) interceptor.Funcs {
	t.Helper()
	funcs := noSecretAccess(t)
	funcs.Create = func(context.Context, client.WithWatch, client.Object, ...client.CreateOption) error { return err }
	funcs.Update = func(context.Context, client.WithWatch, client.Object, ...client.UpdateOption) error { return err }
	return funcs
}

func TestConnectorWritesMapForbiddenErrors(t *testing.T) {
	rbacDenied := apierrors.NewForbidden(schema.GroupResource{Group: "hibernator.ardikabs.com", Resource: "cloudproviders"}, "aws-new",
		errors.New(`User "system:serviceaccount:hibernator:hibernator" cannot create resource "cloudproviders"`))

	cases := []struct {
		name     string
		err      error
		wantCode int
		wantErr  string
	}{
		{"webhook denial is a validation failure", webhookDenial("spec.aws.accountId must be 12 digits"), http.StatusBadRequest, "validation_failed"},
		{"RBAC denial of the API's own identity is a server error", rbacDenied, http.StatusInternalServerError, "upstream_forbidden"},
		{"a terminating namespace is a conflict", namespaceTerminating("cloudproviders", "team-a"), http.StatusConflict, "namespace_terminating"},
		{"a ResourceQuota denial is a conflict", quotaExceeded("cloudproviders"), http.StatusConflict, "quota_exceeded"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			existing := testCloudProvider("team-a", "aws-prod", nil)
			env := newTestEnvWithInterceptor(t, failWrites(t, tc.err), existing)
			bob := mintToken("github:bob", "group:team-a")

			rec := doReq(t, env.handler, http.MethodPost, "/api/v1/connectors", bob, awsCreateRequest("team-a", "aws-new"))
			require.Equal(t, tc.wantCode, rec.Code, rec.Body.String())
			assert.Equal(t, tc.wantErr, decodeError(t, rec.Body.Bytes()).Code)

			body := v1.UpdateConnectorRequest{Spec: awsCreateRequest("team-a", "x").Spec}
			rec = doReq(t, env.handler, http.MethodPut, "/api/v1/connectors/CloudProvider/team-a/aws-prod", bob, body)
			require.Equal(t, tc.wantCode, rec.Code, rec.Body.String())
			assert.Equal(t, tc.wantErr, decodeError(t, rec.Body.Bytes()).Code)
		})
	}
}

func TestGetConnectorOmitsUsageWhenReferencesUnavailable(t *testing.T) {
	cp := testCloudProvider("team-a", "aws-prod", nil)
	env := newTestEnvWithInterceptor(t, failPlanList(t), cp)
	bob := mintToken("github:bob", "group:team-a")

	rec := doReq(t, env.handler, http.MethodGet, "/api/v1/connectors/CloudProvider/team-a/aws-prod", bob, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var got map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	assert.Contains(t, got, "spec")
	assert.NotContains(t, got, "usage", "an unknown usage is omitted, not reported as unused")
}

func TestConnectorWritesSucceedWhenReferencesUnavailable(t *testing.T) {
	existing := testCloudProvider("team-a", "aws-prod", nil)
	env := newTestEnvWithInterceptor(t, failPlanList(t), existing)
	bob := mintToken("github:bob", "group:team-a")

	rec := doReq(t, env.handler, http.MethodPost, "/api/v1/connectors", bob, awsCreateRequest("team-a", "aws-new"))
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	var got map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	assert.NotContains(t, got, "usage", "create cannot know the usage either")

	body := v1.UpdateConnectorRequest{Spec: awsCreateRequest("team-a", "x").Spec}
	rec = doReq(t, env.handler, http.MethodPut, "/api/v1/connectors/CloudProvider/team-a/aws-prod", bob, body)
	require.Equal(t, http.StatusOK, rec.Code, "the write succeeded, so the update reports success: %s", rec.Body.String())
	got = nil
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	assert.NotContains(t, got, "usage")

	var stored hibernatorv1alpha1.CloudProvider
	require.NoError(t, env.client.Get(context.Background(), types.NamespacedName{Namespace: "team-a", Name: "aws-prod"}, &stored))
	assert.Equal(t, "eu-west-1", stored.Spec.AWS.Region)
}

func TestCreateConnectorReportsExistingReferences(t *testing.T) {
	waiting := planUsing("team-a", "nightly", hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "aws-new"})
	env := newTestEnvWithInterceptor(t, noSecretAccess(t), waiting)
	bob := mintToken("github:bob", "group:team-a")

	rec := doReq(t, env.handler, http.MethodPost, "/api/v1/connectors", bob, awsCreateRequest("team-a", "aws-new"))
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	var created v1.Connector
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &created))
	require.NotNil(t, created.Usage)
	require.Len(t, created.Usage.References, 1, "a plan that already names the new connector is reported")
	assert.Equal(t, "nightly", created.Usage.References[0].Name)
}

func TestListConnectorsPaginationFiltersSummaryFacetsAndRBAC(t *testing.T) {
	cp1 := testCloudProvider("team-a", "aws-alpha", nil)
	cp1.Status.Ready = true
	cp1.Status.Message = "STS verified"

	cp2 := testCloudProvider("team-b", "aws-beta", nil)
	cp2.Status.Ready = false
	cp2.Status.Message = "IAM role denied"

	kc1 := &hibernatorv1alpha1.K8SCluster{
		ObjectMeta: metav1.ObjectMeta{Namespace: "team-a", Name: "cluster-k8s"},
		Spec: hibernatorv1alpha1.K8SClusterSpec{
			K8S: &hibernatorv1alpha1.K8SAccessConfig{InCluster: true},
		},
		Status: hibernatorv1alpha1.K8SClusterStatus{
			Ready:       true,
			ClusterType: hibernatorv1alpha1.ClusterTypeK8S,
			Message:     "api-server reachable",
		},
	}

	var planListCalls int
	funcs := interceptor.Funcs{
		List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
			if _, ok := list.(*hibernatorv1alpha1.HibernatePlanList); ok {
				planListCalls++
			}
			return c.List(ctx, list, opts...)
		},
	}

	env := newTestEnvWithInterceptor(t, funcs, cp1, cp2, kc1)
	admin := mintToken("github:alice")
	bob := mintToken("github:bob", "group:team-a")

	t.Run("paginates and computes pre-filter summary and facets", func(t *testing.T) {
		planListCalls = 0
		rec := doReq(t, env.handler, http.MethodGet, "/api/v1/connectors?limit=2&offset=0", admin, nil)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

		var page1 v1.ConnectorListResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &page1))
		require.Len(t, page1.Items, 2)
		assert.Equal(t, []string{"aws-alpha", "aws-beta"}, []string{page1.Items[0].Name, page1.Items[1].Name})
		assert.Equal(t, v1.PageInfo{Total: 3, Limit: 2, Offset: 0, HasMore: true}, page1.Pagination)
		assert.Equal(t, v1.ConnectorSummaryCounts{Total: 3, Ready: 2, NotReady: 1}, page1.Summary)
		assert.Equal(t, []string{"team-a", "team-b"}, page1.Facets.Namespaces)
		assert.Equal(t, 1, planListCalls, "non-empty page scans connector references")

		rec2 := doReq(t, env.handler, http.MethodGet, "/api/v1/connectors?limit=2&offset=2", admin, nil)
		require.Equal(t, http.StatusOK, rec2.Code)
		var page2 v1.ConnectorListResponse
		require.NoError(t, json.Unmarshal(rec2.Body.Bytes(), &page2))
		require.Len(t, page2.Items, 1)
		assert.Equal(t, "cluster-k8s", page2.Items[0].Name)
		assert.Equal(t, v1.PageInfo{Total: 3, Limit: 2, Offset: 2, HasMore: false}, page2.Pagination)
	})

	t.Run("filters by ready and search including human type label while keeping summary fleet-wide", func(t *testing.T) {
		rec := doReq(t, env.handler, http.MethodGet, "/api/v1/connectors?ready=false", admin, nil)
		require.Equal(t, http.StatusOK, rec.Code)
		var notReady v1.ConnectorListResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &notReady))
		require.Len(t, notReady.Items, 1)
		assert.Equal(t, "aws-beta", notReady.Items[0].Name)
		assert.Equal(t, v1.ConnectorSummaryCounts{Total: 3, Ready: 2, NotReady: 1}, notReady.Summary)
		assert.Equal(t, []string{"team-a", "team-b"}, notReady.Facets.Namespaces)
		assert.Equal(t, 1, notReady.Pagination.Total)

		// Search matches human label "Kubernetes" for ClusterTypeK8S ("k8s").
		recK8s := doReq(t, env.handler, http.MethodGet, "/api/v1/connectors?search=Kubernetes", admin, nil)
		require.Equal(t, http.StatusOK, recK8s.Code)
		var k8sResp v1.ConnectorListResponse
		require.NoError(t, json.Unmarshal(recK8s.Body.Bytes(), &k8sResp))
		require.Len(t, k8sResp.Items, 1)
		assert.Equal(t, "cluster-k8s", k8sResp.Items[0].Name)
	})

	t.Run("skips reference scan when sliced page is empty", func(t *testing.T) {
		planListCalls = 0
		rec := doReq(t, env.handler, http.MethodGet, "/api/v1/connectors?offset=100", admin, nil)
		require.Equal(t, http.StatusOK, rec.Code)
		var empty v1.ConnectorListResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &empty))
		assert.Empty(t, empty.Items)
		assert.Equal(t, 3, empty.Pagination.Total)
		assert.False(t, empty.Pagination.HasMore)
		assert.Equal(t, 0, planListCalls, "empty page must skip collectConnectorReferences")
	})

	t.Run("enforces Casbin tenant isolation", func(t *testing.T) {
		rec := doReq(t, env.handler, http.MethodGet, "/api/v1/connectors", bob, nil)
		require.Equal(t, http.StatusOK, rec.Code)
		var resp v1.ConnectorListResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
		assert.Equal(t, v1.ConnectorSummaryCounts{Total: 2, Ready: 2, NotReady: 0}, resp.Summary)
		assert.Equal(t, []string{"team-a"}, resp.Facets.Namespaces)
		assert.Equal(t, 2, resp.Pagination.Total)
	})
}
