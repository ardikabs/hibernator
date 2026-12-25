/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	hibernatorv1alpha1 "github.com/ardikabs/hibernator/api/v1alpha1"
	v1 "github.com/ardikabs/hibernator/internal/api/v1"
	"github.com/ardikabs/hibernator/internal/wellknown"
)

const argoInstanceLabel = "argocd.argoproj.io/instance"

func TestMergeMetadata(t *testing.T) {
	existing := map[string]string{
		"team":                               "a",
		"stale":                              "x",
		wellknown.AnnotationSuspendedAtPhase: "Hibernated",
	}

	assert.Equal(t, existing, mergeMetadata(existing, nil, isReservedAnnotation),
		"nil request keeps the existing map")

	assert.Equal(t, map[string]string{
		wellknown.AnnotationSuspendedAtPhase: "Hibernated",
	}, mergeMetadata(existing, map[string]string{}, isReservedAnnotation),
		"empty request clears non-reserved keys only")

	assert.Equal(t, map[string]string{
		"team":                               "b",
		wellknown.AnnotationPurpose:          "freeze",
		wellknown.AnnotationReference:        "https://slack.example/archives/C1/p123",
		wellknown.AnnotationSuspendedAtPhase: "Hibernated",
	}, mergeMetadata(existing, map[string]string{
		"team":                               "b",
		wellknown.AnnotationPurpose:          "freeze",
		wellknown.AnnotationReference:        "https://slack.example/archives/C1/p123",
		wellknown.AnnotationSuspendedAtPhase: "Active",
	}, isReservedAnnotation), "reserved keys keep their existing value; purpose and reference are user-editable")
}

func TestValidateProtectedMetadata(t *testing.T) {
	tests := []struct {
		name                string
		labels, annotations map[string]string
		existingAnnotations map[string]string
		wantErr             string
	}{
		{name: "plain keys", labels: map[string]string{"team": "a"}, annotations: map[string]string{"note": "x"}},
		{name: "gitops label", labels: map[string]string{argoInstanceLabel: "apps"}, wantErr: "GitOps ownership marker"},
		{name: "gitops annotation", annotations: map[string]string{"kustomize.toolkit.fluxcd.io/name": "infra"}, wantErr: "GitOps ownership marker"},
		{name: "new privileged annotation", annotations: map[string]string{wellknown.AnnotationRetryNow: "true"}, wantErr: "privileged control annotation"},
		{
			name:                "changed privileged annotation",
			annotations:         map[string]string{wellknown.AnnotationOverrideAction: "false"},
			existingAnnotations: map[string]string{wellknown.AnnotationOverrideAction: "true"},
			wantErr:             "privileged control annotation",
		},
		{
			name:                "echoed privileged annotation",
			annotations:         map[string]string{wellknown.AnnotationOverrideAction: "true"},
			existingAnnotations: map[string]string{wellknown.AnnotationOverrideAction: "true"},
		},
		{name: "controller-internal annotation is not rejected", annotations: map[string]string{wellknown.AnnotationSuspendedAtPhase: "Active"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := validateProtectedMetadata(tc.labels, tc.annotations, nil, tc.existingAnnotations)
			if tc.wantErr == "" {
				assert.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantErr)
		})
	}
}

func TestUpdatePlanMergesMetadataAndPreservesReservedKeys(t *testing.T) {
	plan := baseTestPlan("team-a", "cli-plan", hibernatorv1alpha1.PhaseHibernated, map[string]string{
		wellknown.LabelManagedBy: "hibernator-cli",
		"team":                   "payments",
		"tier":                   "gold",
	})
	plan.Annotations = map[string]string{
		wellknown.AnnotationSuspendedAtPhase: "Hibernated",
		wellknown.AnnotationRetryAt:          "2026-11-30T11:00:00Z",
		wellknown.AnnotationOverrideAction:   "true",
		"note":                               "old",
	}
	env := newTestEnv(t, plan)
	token := mintToken("github:bob", "group:team-a")
	spec := toV1PlanSpec(plan.Spec)

	// Omitting metadata keeps labels and annotations exactly as they are.
	rec := doReq(t, env.handler, http.MethodPut, "/api/v1/plans/team-a/cli-plan", token, v1.UpdatePlanRequest{Spec: spec})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	stored := getPlan(t, env, "cli-plan")
	assert.Equal(t, plan.Labels, stored.Labels)
	assert.Equal(t, plan.Annotations, stored.Annotations)

	// Sent maps replace non-reserved keys; reserved keys keep their values.
	rec = doReq(t, env.handler, http.MethodPut, "/api/v1/plans/team-a/cli-plan", token, v1.UpdatePlanRequest{
		Metadata: &v1.UpdateObjectMetadata{
			Labels: map[string]string{
				"team":                   "billing",
				wellknown.LabelManagedBy: wellknown.AppName,
				wellknown.LabelPartOf:    wellknown.AppName,
			},
			Annotations: map[string]string{
				"owner":                              "sre",
				wellknown.AnnotationSuspendedAtPhase: "Active",
				wellknown.AnnotationOverrideAction:   "true",
			},
		},
		Spec: spec,
	})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	stored = getPlan(t, env, "cli-plan")
	assert.Equal(t, map[string]string{
		wellknown.LabelManagedBy: "hibernator-cli",
		"team":                   "billing",
	}, stored.Labels, "managed-by stays hibernator-cli, part-of is not invented, tier is removed")
	assert.Equal(t, map[string]string{
		wellknown.AnnotationSuspendedAtPhase: "Hibernated",
		wellknown.AnnotationRetryAt:          "2026-11-30T11:00:00Z",
		wellknown.AnnotationOverrideAction:   "true",
		"owner":                              "sre",
	}, stored.Annotations)
}

func TestPlanMutationsRejectProtectedMetadata(t *testing.T) {
	plan := baseTestPlan("team-a", "naked-plan", hibernatorv1alpha1.PhaseActive, nil)
	env := newTestEnv(t, plan)
	token := mintToken("github:bob", "group:team-a")
	spec := toV1PlanSpec(plan.Spec)

	for name, meta := range map[string]v1.UpdateObjectMetadata{
		"gitops label":          {Labels: map[string]string{argoInstanceLabel: "apps"}},
		"privileged annotation": {Annotations: map[string]string{wellknown.AnnotationRestart: "true"}},
	} {
		t.Run("update "+name, func(t *testing.T) {
			rec := doReq(t, env.handler, http.MethodPut, "/api/v1/plans/team-a/naked-plan", token, v1.UpdatePlanRequest{Metadata: &meta, Spec: spec})
			require.Equal(t, http.StatusBadRequest, rec.Code)
			assert.Equal(t, "protected_metadata", decodeError(t, rec.Body.Bytes()).Code)
		})
	}

	create := v1.CreatePlanRequest{
		Metadata: v1.CreateObjectMetadata{Namespace: "team-a", Name: "new-plan"},
		Spec:     spec,
	}
	create.Metadata.Annotations = map[string]string{wellknown.AnnotationOverrideAction: "true"}
	rec := doReq(t, env.handler, http.MethodPost, "/api/v1/plans", token, create)
	require.Equal(t, http.StatusBadRequest, rec.Code)

	create.Metadata.Annotations = nil
	create.Metadata.Labels = map[string]string{"helm.toolkit.fluxcd.io/name": "release"}
	rec = doReq(t, env.handler, http.MethodPost, "/api/v1/plans", token, create)
	require.Equal(t, http.StatusBadRequest, rec.Code)

	// Controller-internal annotations are dropped on create; purpose survives.
	create.Metadata.Labels = nil
	create.Metadata.Annotations = map[string]string{
		wellknown.AnnotationSuspendedAtPhase: "Hibernated",
		wellknown.AnnotationPurpose:          "freeze",
	}
	rec = doReq(t, env.handler, http.MethodPost, "/api/v1/plans", token, create)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	assert.Equal(t, map[string]string{wellknown.AnnotationPurpose: "freeze"}, getPlan(t, env, "new-plan").Annotations)
}

func TestUpdatePlanOptimisticConcurrency(t *testing.T) {
	plan := baseTestPlan("team-a", "naked-plan", hibernatorv1alpha1.PhaseActive, nil)
	var concurrentWrite bool
	env := newTestEnvWithInterceptor(t, interceptor.Funcs{
		Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
			if concurrentWrite {
				// Another writer lands between our read and our write.
				var live hibernatorv1alpha1.HibernatePlan
				require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(obj), &live))
				live.Labels = map[string]string{"edited-by": "someone-else"}
				require.NoError(t, c.Update(ctx, &live))
			}
			return c.Update(ctx, obj, opts...)
		},
	}, plan)
	token := mintToken("github:bob", "group:team-a")
	spec := toV1PlanSpec(plan.Spec)
	loadedRV := getPlan(t, env, "naked-plan").ResourceVersion

	rec := doReq(t, env.handler, http.MethodPut, "/api/v1/plans/team-a/naked-plan", token, v1.UpdatePlanRequest{
		Metadata: &v1.UpdateObjectMetadata{ResourceVersion: ptr.To("1")},
		Spec:     spec,
	})
	require.Equal(t, http.StatusConflict, rec.Code, "stale resourceVersion must be refused")
	assert.Equal(t, "conflict", decodeError(t, rec.Body.Bytes()).Code)

	concurrentWrite = true
	rec = doReq(t, env.handler, http.MethodPut, "/api/v1/plans/team-a/naked-plan", token, v1.UpdatePlanRequest{
		Metadata: &v1.UpdateObjectMetadata{ResourceVersion: ptr.To(loadedRV)},
		Spec:     spec,
	})
	require.Equal(t, http.StatusConflict, rec.Code, "write racing the read must be refused by the API server")
	assert.Equal(t, map[string]string{"edited-by": "someone-else"}, getPlan(t, env, "naked-plan").Labels)

	concurrentWrite = false
	liveRV := getPlan(t, env, "naked-plan").ResourceVersion
	rec = doReq(t, env.handler, http.MethodPut, "/api/v1/plans/team-a/naked-plan", token, v1.UpdatePlanRequest{
		Metadata: &v1.UpdateObjectMetadata{ResourceVersion: ptr.To(liveRV)},
		Spec:     spec,
	})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
}

func TestDeleteUsesPreconditionsAgainstCacheLag(t *testing.T) {
	plan := baseTestPlan("team-a", "naked-plan", hibernatorv1alpha1.PhaseActive, nil)
	exc := testException("naked-exc", "naked-plan", nil)
	var sawPreconditions bool
	env := newTestEnvWithInterceptor(t, interceptor.Funcs{
		Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
			deleteOpts := (&client.DeleteOptions{}).ApplyOptions(opts)
			sawPreconditions = deleteOpts.Preconditions != nil &&
				deleteOpts.Preconditions.UID != nil && deleteOpts.Preconditions.ResourceVersion != nil

			// GitOps adopts the object after the handler read it from the cache.
			live := obj.DeepCopyObject().(client.Object)
			require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(obj), live))
			live.SetLabels(map[string]string{argoInstanceLabel: "apps"})
			require.NoError(t, c.Update(ctx, live))
			return c.Delete(ctx, obj, opts...)
		},
	}, plan, exc)
	token := mintToken("github:bob", "group:team-a")

	rec := doReq(t, env.handler, http.MethodDelete, "/api/v1/plans/team-a/naked-plan", token, nil)
	require.Equal(t, http.StatusConflict, rec.Code)
	assert.True(t, sawPreconditions)
	assert.Equal(t, "apps", getPlan(t, env, "naked-plan").Labels[argoInstanceLabel], "plan must survive")

	sawPreconditions = false
	rec = doReq(t, env.handler, http.MethodDelete, "/api/v1/exceptions/team-a/naked-exc", token, nil)
	require.Equal(t, http.StatusConflict, rec.Code)
	assert.True(t, sawPreconditions)
	var stored hibernatorv1alpha1.ScheduleException
	require.NoError(t, env.client.Get(context.Background(), types.NamespacedName{Namespace: "team-a", Name: "naked-exc"}, &stored))
}

func TestUpdateExceptionSyncsPlanLabelAndPreservesMetadata(t *testing.T) {
	exc := testException("cli-exc", "old-plan", map[string]string{
		wellknown.LabelManagedBy: "hibernator-cli",
		wellknown.LabelPlan:      "old-plan",
	})
	exc.Annotations = map[string]string{wellknown.AnnotationPurpose: "freeze"}
	env := newTestEnv(t, exc)
	token := mintToken("github:bob", "group:team-a")

	spec := toV1Exception(exc, env.clock.Now()).Spec
	spec.PlanRef.Name = "new-plan"
	rec := doReq(t, env.handler, http.MethodPut, "/api/v1/exceptions/team-a/cli-exc", token, v1.UpdateExceptionRequest{Spec: spec})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var stored hibernatorv1alpha1.ScheduleException
	require.NoError(t, env.client.Get(context.Background(), types.NamespacedName{Namespace: "team-a", Name: "cli-exc"}, &stored))
	assert.Equal(t, map[string]string{
		wellknown.LabelManagedBy: "hibernator-cli",
		wellknown.LabelPlan:      "new-plan",
	}, stored.Labels)
	assert.Equal(t, exc.Annotations, stored.Annotations)
}

func TestExceptionReferenceAnnotationCreateUpdateAndClear(t *testing.T) {
	plan := baseTestPlan("team-a", "app-plan", hibernatorv1alpha1.PhaseActive, nil)
	env := newTestEnv(t, plan)
	token := mintToken("github:bob", "group:team-a")

	from := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
	spec := v1.ScheduleExceptionSpec{
		PlanRef:    v1.PlanReference{Name: "app-plan"},
		Type:       v1.ExceptionTypeAwake,
		ValidFrom:  from,
		ValidUntil: from.Add(48 * time.Hour),
		Windows:    []v1.OffHourWindow{{Start: "20:00", End: "06:00", DaysOfWeek: []v1.DayOfWeek{v1.DayOfWeekMON}}},
	}

	// Create preserves AnnotationPurpose, AnnotationReference, and unrelated user annotations,
	// while stripping controller-owned hibernator annotations.
	createReq := v1.CreateExceptionRequest{
		Metadata: v1.CreateObjectMetadata{
			Namespace: "team-a",
			Name:      "exception-20261130-ab12",
			Annotations: map[string]string{
				wellknown.AnnotationPurpose:          "Release freeze",
				wellknown.AnnotationReference:        "https://slack.example/archives/C1/p999",
				wellknown.AnnotationSuspendedAtPhase: "Hibernated",
				"custom/note":                        "keep-me",
			},
		},
		Spec: spec,
	}
	rec := doReq(t, env.handler, http.MethodPost, "/api/v1/exceptions", token, createReq)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	var stored hibernatorv1alpha1.ScheduleException
	require.NoError(t, env.client.Get(context.Background(), types.NamespacedName{Namespace: "team-a", Name: "exception-20261130-ab12"}, &stored))
	assert.Equal(t, map[string]string{
		wellknown.AnnotationPurpose:   "Release freeze",
		wellknown.AnnotationReference: "https://slack.example/archives/C1/p999",
		"custom/note":                 "keep-me",
	}, stored.Annotations)

	// Update modifies purpose & reference while preserving unrelated user annotations.
	rec = doReq(t, env.handler, http.MethodPut, "/api/v1/exceptions/team-a/exception-20261130-ab12", token, v1.UpdateExceptionRequest{
		Metadata: &v1.UpdateObjectMetadata{
			Annotations: map[string]string{
				wellknown.AnnotationPurpose:   "Extended freeze",
				wellknown.AnnotationReference: "Email: Q4 Freeze Approval",
				"custom/note":                 "keep-me",
			},
		},
		Spec: spec,
	})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.NoError(t, env.client.Get(context.Background(), types.NamespacedName{Namespace: "team-a", Name: "exception-20261130-ab12"}, &stored))
	assert.Equal(t, map[string]string{
		wellknown.AnnotationPurpose:   "Extended freeze",
		wellknown.AnnotationReference: "Email: Q4 Freeze Approval",
		"custom/note":                 "keep-me",
	}, stored.Annotations)

	// Clearing reference on PUT removes AnnotationReference while keeping purpose and custom/note.
	rec = doReq(t, env.handler, http.MethodPut, "/api/v1/exceptions/team-a/exception-20261130-ab12", token, v1.UpdateExceptionRequest{
		Metadata: &v1.UpdateObjectMetadata{
			Annotations: map[string]string{
				wellknown.AnnotationPurpose: "Extended freeze",
				"custom/note":               "keep-me",
			},
		},
		Spec: spec,
	})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.NoError(t, env.client.Get(context.Background(), types.NamespacedName{Namespace: "team-a", Name: "exception-20261130-ab12"}, &stored))
	assert.Equal(t, map[string]string{
		wellknown.AnnotationPurpose: "Extended freeze",
		"custom/note":               "keep-me",
	}, stored.Annotations)
	_, hasRef := stored.Annotations[wellknown.AnnotationReference]
	assert.False(t, hasRef, "AnnotationReference should be cleared when omitted from PUT annotations map")

	// Seed a controller-reserved annotation alongside purpose & reference, then send a raw-JSON
	// PUT with {"metadata":{"annotations":{}}} to verify user annotations are cleared while
	// reserved annotations survive JSON decoding (non-nil empty map vs omitted).
	stored.Annotations = map[string]string{
		wellknown.AnnotationPurpose:          "Extended freeze",
		wellknown.AnnotationReference:        "https://slack.example/archives/C1/p999",
		wellknown.AnnotationSuspendedAtPhase: "Hibernated",
	}
	require.NoError(t, env.client.Update(context.Background(), &stored))

	specJSON, err := json.Marshal(spec)
	require.NoError(t, err)
	rawBody := []byte(`{"metadata":{"annotations":{}},"spec":` + string(specJSON) + `}`)
	rawReq := httptest.NewRequest(http.MethodPut, "/api/v1/exceptions/team-a/exception-20261130-ab12", bytes.NewReader(rawBody))
	rawReq.Header.Set("Content-Type", "application/json")
	rawReq.Header.Set("Authorization", "Bearer "+token)
	rawRec := httptest.NewRecorder()
	env.handler.ServeHTTP(rawRec, rawReq)
	require.Equal(t, http.StatusOK, rawRec.Code, rawRec.Body.String())

	require.NoError(t, env.client.Get(context.Background(), types.NamespacedName{Namespace: "team-a", Name: "exception-20261130-ab12"}, &stored))
	assert.Equal(t, map[string]string{
		wellknown.AnnotationSuspendedAtPhase: "Hibernated",
	}, stored.Annotations, "empty annotations object clears purpose and reference while preserving reserved annotations")
}

func testException(name, planName string, labels map[string]string) *hibernatorv1alpha1.ScheduleException {
	from := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
	return &hibernatorv1alpha1.ScheduleException{
		ObjectMeta: metav1.ObjectMeta{Namespace: "team-a", Name: name, Labels: labels},
		Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
			PlanRef:    hibernatorv1alpha1.PlanReference{Name: planName},
			Type:       hibernatorv1alpha1.ExceptionReplace,
			ValidFrom:  metav1.NewTime(from),
			ValidUntil: metav1.NewTime(from.Add(48 * time.Hour)),
			Windows:    []hibernatorv1alpha1.OffHourWindow{{Start: "20:00", End: "06:00", DaysOfWeek: []string{"MON"}}},
		},
	}
}

func getPlan(t *testing.T, env *testEnv, name string) hibernatorv1alpha1.HibernatePlan {
	t.Helper()
	var plan hibernatorv1alpha1.HibernatePlan
	require.NoError(t, env.client.Get(context.Background(), types.NamespacedName{Namespace: "team-a", Name: name}, &plan))
	return plan
}

func decodeError(t *testing.T, body []byte) v1.ErrorResponse {
	t.Helper()
	var resp v1.ErrorResponse
	require.NoError(t, json.Unmarshal(body, &resp))
	return resp
}
