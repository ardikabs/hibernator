/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package server

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/utils/ptr"

	hibernatorv1alpha1 "github.com/ardikabs/hibernator/api/v1alpha1"
	v1 "github.com/ardikabs/hibernator/internal/api/v1"
)

// Cross-namespace references: a connector may only name Secrets in its own namespace, and a
// providerRef or plan connectorRef into another namespace needs connectors get on the target.

func awsStaticRequest(ns, name string, secretNS *string) v1.CreateConnectorRequest {
	req := awsCreateRequest(ns, name)
	req.Spec.CloudProvider.Aws.Auth.Static.SecretRef.Namespace = secretNS
	return req
}

func kubeconfigRequest(ns, name string, secretNS *string) v1.CreateConnectorRequest {
	return v1.CreateConnectorRequest{
		Kind:     v1.ConnectorKindK8SCluster,
		Metadata: v1.CreateObjectMetadata{Namespace: ns, Name: name},
		Spec: v1.ConnectorSpec{K8sCluster: &v1.K8SClusterSpec{
			K8s: &v1.K8SAccessConfig{KubeconfigRef: &v1.SecretReference{Name: "kubeconfig", Namespace: secretNS}},
		}},
	}
}

func eksRequest(ns, name string, providerNS *string) v1.CreateConnectorRequest {
	return v1.CreateConnectorRequest{
		Kind:     v1.ConnectorKindK8SCluster,
		Metadata: v1.CreateObjectMetadata{Namespace: ns, Name: name},
		Spec: v1.ConnectorSpec{K8sCluster: &v1.K8SClusterSpec{
			ProviderRef: &v1.ProviderRef{Name: "aws-shared", Namespace: providerNS},
			Eks:         &v1.EKSConfig{Name: "prod", Region: "us-east-1"},
		}},
	}
}

func TestConnectorSecretRefsMustStayInConnectorNamespace(t *testing.T) {
	cases := []struct {
		name     string
		req      v1.CreateConnectorRequest
		wantCode int
	}{
		{"aws secret without namespace", awsStaticRequest("team-a", "aws-1", nil), http.StatusCreated},
		{"aws secret in own namespace", awsStaticRequest("team-a", "aws-2", ptr.To("team-a")), http.StatusCreated},
		{"aws secret in another namespace", awsStaticRequest("team-a", "aws-3", ptr.To("team-b")), http.StatusBadRequest},
		{"kubeconfig without namespace", kubeconfigRequest("team-a", "k8s-1", nil), http.StatusCreated},
		{"kubeconfig in own namespace", kubeconfigRequest("team-a", "k8s-2", ptr.To("team-a")), http.StatusCreated},
		{"kubeconfig in another namespace", kubeconfigRequest("team-a", "k8s-3", ptr.To("kube-system")), http.StatusBadRequest},
	}
	// Even an admin may not borrow Secrets: Secrets are outside the Casbin model.
	for _, who := range []string{mintToken("github:bob", "group:team-a"), mintToken("github:alice")} {
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				env := newTestEnvWithInterceptor(t, noSecretAccess(t))
				rec := doReq(t, env.handler, http.MethodPost, "/api/v1/connectors", who, tc.req)
				require.Equal(t, tc.wantCode, rec.Code, rec.Body.String())
				if tc.wantCode == http.StatusBadRequest {
					e := decodeError(t, rec.Body.Bytes())
					assert.Equal(t, "validation_failed", e.Code)
					assert.Contains(t, e.Message, "must be in the connector's namespace")
				}
			})
		}
	}

	t.Run("update is checked too", func(t *testing.T) {
		existing := testCloudProvider("team-a", "naked-aws", nil)
		env := newTestEnvWithInterceptor(t, noSecretAccess(t), existing)
		bob := mintToken("github:bob", "group:team-a")

		body := v1.UpdateConnectorRequest{Spec: awsStaticRequest("team-a", "x", ptr.To("team-b")).Spec}
		rec := doReq(t, env.handler, http.MethodPut, "/api/v1/connectors/CloudProvider/team-a/naked-aws", bob, body)
		require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
		assert.Equal(t, "validation_failed", decodeError(t, rec.Body.Bytes()).Code)

		kc := &hibernatorv1alpha1.K8SCluster{}
		kc.Namespace, kc.Name = "team-a", "k8s"
		kc.Spec.K8S = &hibernatorv1alpha1.K8SAccessConfig{InCluster: true}
		env = newTestEnvWithInterceptor(t, noSecretAccess(t), kc)
		kbody := v1.UpdateConnectorRequest{Spec: kubeconfigRequest("team-a", "x", ptr.To("team-b")).Spec}
		rec = doReq(t, env.handler, http.MethodPut, "/api/v1/connectors/K8SCluster/team-a/k8s", bob, kbody)
		require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
		assert.Equal(t, "validation_failed", decodeError(t, rec.Body.Bytes()).Code)
	})
}

func TestConnectorProviderRefAcrossNamespacesNeedsConnectorRead(t *testing.T) {
	bob := mintToken("github:bob", "group:team-a")
	carol := mintToken("github:carol", "group:team-a", "group:shared-readers")

	cases := []struct {
		name     string
		who      string
		req      v1.CreateConnectorRequest
		wantCode int
	}{
		{"same namespace, implicit", bob, eksRequest("team-a", "eks-1", nil), http.StatusCreated},
		{"same namespace, explicit", bob, eksRequest("team-a", "eks-2", ptr.To("team-a")), http.StatusCreated},
		{"other namespace without read access", bob, eksRequest("team-a", "eks-3", ptr.To("shared")), http.StatusForbidden},
		{"other namespace with read access", carol, eksRequest("team-a", "eks-4", ptr.To("shared")), http.StatusCreated},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := newTestEnvWithInterceptor(t, noSecretAccess(t))
			rec := doReq(t, env.handler, http.MethodPost, "/api/v1/connectors", tc.who, tc.req)
			require.Equal(t, tc.wantCode, rec.Code, rec.Body.String())
			if tc.wantCode == http.StatusForbidden {
				e := decodeError(t, rec.Body.Bytes())
				assert.Equal(t, "reference_forbidden", e.Code)
				assert.Contains(t, e.Message, "shared/aws-shared")
			}
		})
	}

	t.Run("update is checked too", func(t *testing.T) {
		kc := &hibernatorv1alpha1.K8SCluster{}
		kc.Namespace, kc.Name = "team-a", "eks"
		kc.Spec.ProviderRef = &hibernatorv1alpha1.ProviderRef{Name: "aws-shared", Namespace: "shared"}
		kc.Spec.EKS = &hibernatorv1alpha1.EKSConfig{Name: "prod", Region: "us-east-1"}
		env := newTestEnvWithInterceptor(t, noSecretAccess(t), kc)

		// Every write rechecks every reference, even one that did not change.
		body := v1.UpdateConnectorRequest{Spec: eksRequest("team-a", "x", ptr.To("shared")).Spec}
		rec := doReq(t, env.handler, http.MethodPut, "/api/v1/connectors/K8SCluster/team-a/eks", bob, body)
		require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
		assert.Equal(t, "reference_forbidden", decodeError(t, rec.Body.Bytes()).Code)

		rec = doReq(t, env.handler, http.MethodPut, "/api/v1/connectors/K8SCluster/team-a/eks", carol, body)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	})
}

func planRequestWithConnectorNS(ns string, connectorNS *string) v1.HibernatePlanSpec {
	p := baseTestPlan(ns, "x", hibernatorv1alpha1.PhaseActive, nil)
	spec := toV1PlanSpec(p.Spec)
	spec.Targets[0].ConnectorRef.Namespace = connectorNS
	return spec
}

func TestPlanConnectorRefAcrossNamespacesNeedsConnectorRead(t *testing.T) {
	bob := mintToken("github:bob", "group:team-a")
	carol := mintToken("github:carol", "group:team-a", "group:shared-readers")

	cases := []struct {
		name        string
		who         string
		connectorNS *string
		wantCode    int
	}{
		{"same namespace, implicit", bob, nil, http.StatusCreated},
		{"same namespace, explicit", bob, ptr.To("team-a"), http.StatusCreated},
		{"other namespace without read access", bob, ptr.To("shared"), http.StatusForbidden},
		{"other namespace with read access", carol, ptr.To("shared"), http.StatusCreated},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := newTestEnv(t)
			req := v1.CreatePlanRequest{
				Metadata: v1.CreateObjectMetadata{Namespace: "team-a", Name: "nightly"},
				Spec:     planRequestWithConnectorNS("team-a", tc.connectorNS),
			}
			rec := doReq(t, env.handler, http.MethodPost, "/api/v1/plans", tc.who, req)
			require.Equal(t, tc.wantCode, rec.Code, rec.Body.String())
			if tc.wantCode == http.StatusForbidden {
				e := decodeError(t, rec.Body.Bytes())
				assert.Equal(t, "reference_forbidden", e.Code)
				assert.Contains(t, e.Message, "shared/aws-prod")
			}
		})
	}

	t.Run("update is checked too", func(t *testing.T) {
		existing := baseTestPlan("team-a", "naked-plan", hibernatorv1alpha1.PhaseActive, nil)
		existing.Spec.Targets[0].ConnectorRef.Namespace = "shared"
		env := newTestEnv(t, existing)

		body := v1.UpdatePlanRequest{Spec: planRequestWithConnectorNS("team-a", ptr.To("shared"))}
		rec := doReq(t, env.handler, http.MethodPut, "/api/v1/plans/team-a/naked-plan", bob, body)
		require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
		assert.Equal(t, "reference_forbidden", decodeError(t, rec.Body.Bytes()).Code)

		rec = doReq(t, env.handler, http.MethodPut, "/api/v1/plans/team-a/naked-plan", carol, body)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	})
}
