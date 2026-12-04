/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package server

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"

	hibernatorv1alpha1 "github.com/ardikabs/hibernator/api/v1alpha1"
	v1 "github.com/ardikabs/hibernator/internal/api/v1"
)

// writeRejectionCases are the API-server rejections every create/update handler must map the
// same way: a webhook denial is about the request, an RBAC denial is about the API's identity,
// and anything else stays the handler's generic failure.
type writeRejectionCase struct {
	name                   string
	err                    error
	wantCode               int
	wantCreate, wantUpdate string
}

func writeRejectionCases(resource, genericCreate, genericUpdate string) []writeRejectionCase {
	rbacDenied := apierrors.NewForbidden(schema.GroupResource{Group: "hibernator.ardikabs.com", Resource: resource}, "x",
		errors.New(`User "system:serviceaccount:hibernator:hibernator" cannot create resource "`+resource+`"`))
	return []writeRejectionCase{
		{"webhook denial is a validation failure", webhookDenial("spec is invalid"), http.StatusBadRequest, "validation_failed", "validation_failed"},
		{"RBAC denial of the API's own identity is a server error", rbacDenied, http.StatusInternalServerError, "upstream_forbidden", "upstream_forbidden"},
		{"a terminating namespace is a conflict the caller can resolve", namespaceTerminating(resource, "team-a"), http.StatusConflict, "namespace_terminating", "namespace_terminating"},
		{"a ResourceQuota denial is a conflict the caller can resolve", quotaExceeded(resource), http.StatusConflict, "quota_exceeded", "quota_exceeded"},
		{"other errors keep the generic failure", errors.New("etcd unavailable"), http.StatusInternalServerError, genericCreate, genericUpdate},
	}
}

// namespaceTerminating builds the error the NamespaceLifecycle admission plugin returns for a
// write into a namespace that is being deleted (k8s.io/apiserver plugin/namespace/lifecycle).
func namespaceTerminating(resource, ns string) error {
	err := apierrors.NewForbidden(schema.GroupResource{Group: "hibernator.ardikabs.com", Resource: resource}, "x",
		fmt.Errorf("unable to create new content in namespace %s because it is being terminated", ns))
	err.ErrStatus.Details.Causes = append(err.ErrStatus.Details.Causes, metav1.StatusCause{
		Type:    corev1.NamespaceTerminatingCause,
		Message: fmt.Sprintf("namespace %s is being terminated", ns),
		Field:   "metadata.namespace",
	})
	return err
}

// quotaExceeded builds the error the ResourceQuota admission plugin returns when an object-count
// quota is used up (k8s.io/apiserver pkg/admission/plugin/resourcequota).
func quotaExceeded(resource string) error {
	return apierrors.NewForbidden(schema.GroupResource{Group: "hibernator.ardikabs.com", Resource: resource}, "x",
		fmt.Errorf("exceeded quota: team-a-quota, requested: count/%[1]s.hibernator.ardikabs.com=1, used: count/%[1]s.hibernator.ardikabs.com=10, limited: count/%[1]s.hibernator.ardikabs.com=10", resource))
}

func TestWriteKubeRejectionClassifiesForbidden(t *testing.T) {
	gr := schema.GroupResource{Group: "hibernator.ardikabs.com", Resource: "hibernateplans"}
	cases := []struct {
		name     string
		err      error
		wantCode int
		wantErr  string
	}{
		{"terminating namespace via status cause", namespaceTerminating("hibernateplans", "team-a"), http.StatusConflict, "namespace_terminating"},
		{"terminating namespace via message only", apierrors.NewForbidden(gr, "x", errors.New("unable to create new content in namespace team-a because it is being terminated")), http.StatusConflict, "namespace_terminating"},
		{"quota exceeded", quotaExceeded("hibernateplans"), http.StatusConflict, "quota_exceeded"},
		{"wrapped quota exceeded", fmt.Errorf("create: %w", quotaExceeded("hibernateplans")), http.StatusConflict, "quota_exceeded"},
		{"RBAC forbidden", apierrors.NewForbidden(gr, "x", errors.New(`User "system:serviceaccount:hibernator:hibernator" cannot create resource "hibernateplans"`)), http.StatusInternalServerError, "upstream_forbidden"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			require.True(t, writeKubeRejection(rec, tc.err))
			assert.Equal(t, tc.wantCode, rec.Code)
			assert.Equal(t, tc.wantErr, decodeError(t, rec.Body.Bytes()).Code)
		})
	}
}

func TestPlanWritesMapForbiddenErrors(t *testing.T) {
	for _, tc := range writeRejectionCases("hibernateplans", "create_failed", "update_failed") {
		t.Run(tc.name, func(t *testing.T) {
			existing := baseTestPlan("team-a", "naked-plan", hibernatorv1alpha1.PhaseActive, nil)
			env := newTestEnvWithInterceptor(t, failWrites(t, tc.err), existing)
			bob := mintToken("github:bob", "group:team-a")
			spec := toV1PlanSpec(existing.Spec)

			create := v1.CreatePlanRequest{Metadata: v1.CreateObjectMetadata{Namespace: "team-a", Name: "new-plan"}, Spec: spec}
			rec := doReq(t, env.handler, http.MethodPost, "/api/v1/plans", bob, create)
			require.Equal(t, tc.wantCode, rec.Code, rec.Body.String())
			assert.Equal(t, tc.wantCreate, decodeError(t, rec.Body.Bytes()).Code)

			rec = doReq(t, env.handler, http.MethodPut, "/api/v1/plans/team-a/naked-plan", bob, v1.UpdatePlanRequest{Spec: spec})
			require.Equal(t, tc.wantCode, rec.Code, rec.Body.String())
			assert.Equal(t, tc.wantUpdate, decodeError(t, rec.Body.Bytes()).Code)
		})
	}
}

func TestExceptionWritesMapForbiddenErrors(t *testing.T) {
	for _, tc := range writeRejectionCases("scheduleexceptions", "create_failed", "update_failed") {
		t.Run(tc.name, func(t *testing.T) {
			existing := testException("naked-exc", "nightly", nil)
			env := newTestEnvWithInterceptor(t, failWrites(t, tc.err), existing)
			bob := mintToken("github:bob", "group:team-a")
			spec := toV1Exception(existing, env.clock.Now()).Spec

			create := v1.CreateExceptionRequest{Metadata: v1.CreateObjectMetadata{Namespace: "team-a", Name: "new-exc"}, Spec: spec}
			rec := doReq(t, env.handler, http.MethodPost, "/api/v1/exceptions", bob, create)
			require.Equal(t, tc.wantCode, rec.Code, rec.Body.String())
			assert.Equal(t, tc.wantCreate, decodeError(t, rec.Body.Bytes()).Code)

			rec = doReq(t, env.handler, http.MethodPut, "/api/v1/exceptions/team-a/naked-exc", bob, v1.UpdateExceptionRequest{Spec: spec})
			require.Equal(t, tc.wantCode, rec.Code, rec.Body.String())
			assert.Equal(t, tc.wantUpdate, decodeError(t, rec.Body.Bytes()).Code)
		})
	}
}
