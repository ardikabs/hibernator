/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package server

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	hibernatorv1alpha1 "github.com/ardikabs/hibernator/api/v1alpha1"
	v1 "github.com/ardikabs/hibernator/internal/api/v1"
	"github.com/ardikabs/hibernator/internal/restore"
	"github.com/ardikabs/hibernator/internal/wellknown"
)

const (
	restoreChangesPath = "/api/v1/plans/team-a/app/restore/changes"
	restoreExportPath  = "/api/v1/plans/team-a/app/restore/export"
	deploymentID       = "default/Deployment/api"
)

var restoreAdminToken = mintToken("github:root", "group:admins")

// restoreChangeEnv is a test env holding one restore ConfigMap, with the admin policy loaded.
type restoreChangeEnv struct {
	*testEnv
}

func newRestoreChangeEnv(t *testing.T, funcs interceptor.Funcs, plan *hibernatorv1alpha1.HibernatePlan, data map[string]string) restoreChangeEnv {
	t.Helper()
	cm := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Namespace: "team-a", Name: restore.GetRestoreConfigMap("app")},
		Data:       data,
	}
	env := newTestEnvWithInterceptor(t, funcs, plan, cm)
	require.NoError(t, env.server.enforcer.Reload(
		"p, role:admin, *, *, */*, allow\np, role:reader, restore, get, team-a/*, allow\ng, group:admins, role:admin\ng, group:readers, role:reader\n", ""))
	return restoreChangeEnv{env}
}

func (e restoreChangeEnv) configMap(t *testing.T) corev1.ConfigMap {
	t.Helper()
	var cm corev1.ConfigMap
	require.NoError(t, e.client.Get(context.Background(),
		types.NamespacedName{Namespace: "team-a", Name: restore.GetRestoreConfigMap("app")}, &cm))
	return cm
}

func (e restoreChangeEnv) entry(t *testing.T, target string) restore.Data {
	t.Helper()
	cm := e.configMap(t)
	d, err := restore.LoadEntry(&cm, target)
	require.NoError(t, err)
	return d
}

// change posts a change request with the ConfigMap's current resourceVersion filled in.
func (e restoreChangeEnv) change(t *testing.T, req v1.RestoreChangeRequest) *jsonRec {
	t.Helper()
	if req.ResourceVersion == "" {
		req.ResourceVersion = e.configMap(t).ResourceVersion
	}
	rec := doReq(t, e.handler, http.MethodPost, restoreChangesPath, restoreAdminToken, req)
	return &jsonRec{code: rec.Code, body: rec.Body.Bytes()}
}

func (r *jsonRec) restore(t *testing.T) v1.PlanRestoreResponse {
	t.Helper()
	require.Equal(t, http.StatusOK, r.code, string(r.body))
	return decodeRestore(t, r.body)
}

func apiEntry(t *testing.T) map[string]string {
	t.Helper()
	return map[string]string{
		"db.json": restoreEntry(t, restore.Data{
			Target:   "db",
			Executor: "workloadscaler",
			Version:  2,
			State: map[string]any{
				deploymentID:           map[string]any{"replicas": float64(3)},
				"default/Deployment/w": map[string]any{"replicas": float64(1)},
			},
			Status: map[string]restore.ResourceStatus{deploymentID: {StaleCount: 1}},
		}),
		"cluster.json": restoreEntry(t, restore.Data{Target: "cluster", Executor: "eks", State: map[string]any{"ng": map[string]any{"size": float64(2)}}}),
	}
}

func findResource(t *testing.T, resp v1.PlanRestoreResponse, target, id string) v1.RestoreResource {
	t.Helper()
	for _, tg := range resp.Targets {
		if tg.Target != target {
			continue
		}
		for _, r := range tg.Resources {
			if r.Id == id {
				return r
			}
		}
	}
	t.Fatalf("resource %s/%s not in response", target, id)
	return v1.RestoreResource{}
}

func TestChangeRestoreExcludeAndInclude(t *testing.T) {
	env := newRestoreChangeEnv(t, interceptor.Funcs{}, restoreTestPlan(), apiEntry(t))

	resp := env.change(t, v1.RestoreChangeRequest{Op: v1.RestoreChangeRequestOpExclude, Target: "db", ResourceIds: []string{deploymentID}}).restore(t)
	assert.True(t, findResource(t, resp, "db", deploymentID).Excluded)
	assert.Equal(t, 1, findResource(t, resp, "db", deploymentID).StaleCount, "other status fields are kept")
	require.NotNil(t, resp.ModifiedBy)
	assert.Equal(t, "github:root", *resp.ModifiedBy)
	require.NotNil(t, resp.ModifiedAt)
	assert.True(t, resp.ModifiedAt.Equal(actionsNow))

	cm := env.configMap(t)
	assert.Equal(t, "github:root", cm.Annotations[wellknown.AnnotationRestoreModifiedBy])
	assert.Equal(t, "2026-11-30T10:00:00Z", cm.Annotations[wellknown.AnnotationRestoreModifiedAt])
	assert.True(t, env.entry(t, "db").Status[deploymentID].Excluded)
	require.NotNil(t, resp.ResourceVersion)
	assert.Equal(t, cm.ResourceVersion, *resp.ResourceVersion, "the response carries the version to send next")

	resp = env.change(t, v1.RestoreChangeRequest{Op: v1.RestoreChangeRequestOpInclude, Target: "db", ResourceIds: []string{deploymentID}}).restore(t)
	assert.False(t, findResource(t, resp, "db", deploymentID).Excluded)
}

func TestChangeRestoreExcludeResourceIDWithSlash(t *testing.T) {
	env := newRestoreChangeEnv(t, interceptor.Funcs{}, restoreTestPlan(), apiEntry(t))

	env.change(t, v1.RestoreChangeRequest{Op: v1.RestoreChangeRequestOpExclude, Target: "db", ResourceIds: []string{deploymentID}}).restore(t)

	d := env.entry(t, "db")
	_, kept := d.State[deploymentID]
	assert.True(t, kept, "the slashed id stays the state key")
	assert.Len(t, d.State, 2)
	assert.Contains(t, env.configMap(t).Data, "db.json")
}

func TestChangeRestoreKeepOnlyIsOneWrite(t *testing.T) {
	var updates int
	env := newRestoreChangeEnv(t, interceptor.Funcs{
		Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
			updates++
			return c.Update(ctx, obj, opts...)
		},
	}, restoreTestPlan(), map[string]string{
		"db.json": restoreEntry(t, restore.Data{Target: "db", Executor: "rds", State: map[string]any{"a": map[string]any{}, "b": map[string]any{}}}),
	})

	resp := env.change(t, v1.RestoreChangeRequest{Op: v1.RestoreChangeRequestOpKeepOnly, Target: "db", ResourceIds: []string{"a"}}).restore(t)

	assert.Equal(t, 1, updates)
	assert.False(t, findResource(t, resp, "db", "a").Excluded)
	assert.True(t, findResource(t, resp, "db", "b").Excluded)
}

func TestChangeRestoreEditStateRequiresObject(t *testing.T) {
	env := newRestoreChangeEnv(t, interceptor.Funcs{}, restoreTestPlan(), apiEntry(t))
	before := env.configMap(t)

	rec := env.change(t, v1.RestoreChangeRequest{Op: v1.RestoreChangeRequestOpEditState, Target: "db", ResourceIds: []string{deploymentID}})
	assert.Equal(t, http.StatusBadRequest, rec.code, string(rec.body))
	assert.Equal(t, "validation_failed", rec.errCode(t))

	rec = env.change(t, v1.RestoreChangeRequest{Op: v1.RestoreChangeRequestOpEditState, Target: "db", ResourceIds: []string{deploymentID, "default/Deployment/w"}, State: map[string]any{"replicas": 5}})
	assert.Equal(t, http.StatusBadRequest, rec.code, "exactly one resource")
	assert.Equal(t, before.ResourceVersion, env.configMap(t).ResourceVersion)

	want := map[string]any{"replicas": float64(5), "paused": true}
	resp := env.change(t, v1.RestoreChangeRequest{Op: v1.RestoreChangeRequestOpEditState, Target: "db", ResourceIds: []string{deploymentID}, State: want}).restore(t)
	assert.Equal(t, want, findResource(t, resp, "db", deploymentID).State)
	assert.Equal(t, want, env.entry(t, "db").State[deploymentID])
}

func TestChangeRestoreRemove(t *testing.T) {
	env := newRestoreChangeEnv(t, interceptor.Funcs{}, restoreTestPlan(), apiEntry(t))

	env.change(t, v1.RestoreChangeRequest{Op: v1.RestoreChangeRequestOpRemove, Target: "db", ResourceIds: []string{deploymentID}}).restore(t)
	d := env.entry(t, "db")
	assert.NotContains(t, d.State, deploymentID)
	assert.NotContains(t, d.Status, deploymentID)

	rec := env.change(t, v1.RestoreChangeRequest{Op: v1.RestoreChangeRequestOpRemove, Target: "db", ResourceIds: []string{"nope"}})
	assert.Equal(t, http.StatusBadRequest, rec.code, string(rec.body))
	assert.Equal(t, "validation_failed", rec.errCode(t))
	assert.Contains(t, string(rec.body), "Resource nope isn't in the saved data for db.")
	assert.NotContains(t, string(rec.body), `\"`)
}

func TestChangeRestoreImportNotAnEntryHasPlainMessage(t *testing.T) {
	env := newRestoreChangeEnv(t, interceptor.Funcs{}, restoreTestPlan(), apiEntry(t))
	for name, entry := range map[string]map[string]any{
		"no target":  {"executor": "rds"},
		"wrong type": {"target": "db", "state": "scalar"},
	} {
		t.Run(name, func(t *testing.T) {
			rec := env.change(t, v1.RestoreChangeRequest{Op: v1.RestoreChangeRequestOpImport, Target: "db", Entry: entry})
			assert.Equal(t, http.StatusBadRequest, rec.code, string(rec.body))
			assert.Contains(t, string(rec.body), "This isn't a restore data export.")
			assert.NotContains(t, string(rec.body), "json:")
			assert.NotContains(t, string(rec.body), "not a restore entry")
		})
	}
}

func TestChangeRestoreImportWithoutStateIsRejected(t *testing.T) {
	for name, entry := range map[string]map[string]any{
		"missing":   {"target": "db", "executor": "workloadscaler"},
		"null":      {"target": "db", "state": nil},
		"not a map": {"target": "db", "state": []any{}},
	} {
		t.Run(name, func(t *testing.T) {
			env := newRestoreChangeEnv(t, interceptor.Funcs{}, restoreTestPlan(), apiEntry(t))
			before := env.configMap(t)

			rec := env.change(t, v1.RestoreChangeRequest{Op: v1.RestoreChangeRequestOpImport, Target: "db", Entry: entry})
			assert.Equal(t, http.StatusBadRequest, rec.code, string(rec.body))
			assert.Equal(t, "validation_failed", rec.errCode(t))
			assert.Equal(t, before.ResourceVersion, env.configMap(t).ResourceVersion)
			assert.Len(t, env.entry(t, "db").State, 2)
		})
	}
}

func TestChangeRestoreImportMissingStateMessage(t *testing.T) {
	env := newRestoreChangeEnv(t, interceptor.Funcs{}, restoreTestPlan(), apiEntry(t))
	rec := env.change(t, v1.RestoreChangeRequest{Op: v1.RestoreChangeRequestOpImport, Target: "db", Entry: map[string]any{"target": "db"}})
	assert.Equal(t, http.StatusBadRequest, rec.code, string(rec.body))
	assert.Contains(t, string(rec.body), "This file has no saved state to import.")
}

func TestChangeRestoreImportEmptyStateObjectIsAllowed(t *testing.T) {
	env := newRestoreChangeEnv(t, interceptor.Funcs{}, restoreTestPlan(), apiEntry(t))
	rec := env.change(t, v1.RestoreChangeRequest{Op: v1.RestoreChangeRequestOpImport, Target: "db", Entry: map[string]any{"target": "db", "state": map[string]any{}}})
	assert.Equal(t, http.StatusOK, rec.code, string(rec.body))
	assert.Empty(t, env.entry(t, "db").State)
}

func TestChangeRestoreRejectsMissingFields(t *testing.T) {
	env := newRestoreChangeEnv(t, interceptor.Funcs{}, restoreTestPlan(), apiEntry(t))
	for name, req := range map[string]v1.RestoreChangeRequest{
		"no ids":       {Op: v1.RestoreChangeRequestOpExclude, Target: "db"},
		"no target":    {Op: v1.RestoreChangeRequestOpExclude, ResourceIds: []string{deploymentID}},
		"unknown op":   {Op: "explode", Target: "db", ResourceIds: []string{deploymentID}},
		"import empty": {Op: v1.RestoreChangeRequestOpImport, Target: "db"},
	} {
		t.Run(name, func(t *testing.T) {
			rec := env.change(t, req)
			assert.Equal(t, http.StatusBadRequest, rec.code, string(rec.body))
		})
	}
}

func TestChangeRestoreUnknownTargetAndPlan(t *testing.T) {
	env := newRestoreChangeEnv(t, interceptor.Funcs{}, restoreTestPlan(), apiEntry(t))
	rec := env.change(t, v1.RestoreChangeRequest{Op: v1.RestoreChangeRequestOpExclude, Target: "ghost", ResourceIds: []string{"a"}})
	assert.Equal(t, http.StatusNotFound, rec.code, string(rec.body))

	rec2 := doReq(t, env.handler, http.MethodPost, "/api/v1/plans/team-a/ghost/restore/changes", restoreAdminToken,
		v1.RestoreChangeRequest{Op: v1.RestoreChangeRequestOpExclude, Target: "db", ResourceIds: []string{"a"}, ResourceVersion: "1"})
	assert.Equal(t, http.StatusNotFound, rec2.Code)
}

func TestChangeRestoreWithoutConfigMapIsNotFound(t *testing.T) {
	env := newTestEnv(t, restoreTestPlan())
	require.NoError(t, env.server.enforcer.Reload("p, role:admin, *, *, */*, allow\ng, group:admins, role:admin\n", ""))
	rec := doReq(t, env.handler, http.MethodPost, restoreChangesPath, restoreAdminToken,
		v1.RestoreChangeRequest{Op: v1.RestoreChangeRequestOpExclude, Target: "db", ResourceIds: []string{"a"}, ResourceVersion: "1"})
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.Contains(t, rec.Body.String(), "This plan has no restore data yet.")
}

func TestChangeRestoreImportRefusesOtherTarget(t *testing.T) {
	env := newRestoreChangeEnv(t, interceptor.Funcs{}, restoreTestPlan(), apiEntry(t))

	rec := env.change(t, v1.RestoreChangeRequest{
		Op: v1.RestoreChangeRequestOpImport, Target: "db",
		Entry: map[string]any{"target": "other", "executor": "rds", "state": map[string]any{"x": map[string]any{}}},
	})
	assert.Equal(t, http.StatusBadRequest, rec.code, string(rec.body))
	assert.Equal(t, "validation_failed", rec.errCode(t))
	assert.Contains(t, string(rec.body), "This file is for another target (other), not db.")
	assert.Contains(t, env.entry(t, "db").State, deploymentID, "nothing was written")

	resp := env.change(t, v1.RestoreChangeRequest{
		Op: v1.RestoreChangeRequestOpImport, Target: "db",
		Entry: map[string]any{"target": "db", "executor": "rds", "version": 9, "state": map[string]any{"x": map[string]any{"k": "v"}}},
	}).restore(t)
	d := env.entry(t, "db")
	assert.Equal(t, map[string]any{"x": map[string]any{"k": "v"}}, d.State)
	assert.Equal(t, "rds", d.Executor)
	assert.Equal(t, "x", findResource(t, resp, "db", "x").Id)
}

func TestChangeRestoreStaleResourceVersionIsConflict(t *testing.T) {
	env := newRestoreChangeEnv(t, interceptor.Funcs{}, restoreTestPlan(), apiEntry(t))
	before := env.configMap(t)

	rec := env.change(t, v1.RestoreChangeRequest{Op: v1.RestoreChangeRequestOpExclude, Target: "db", ResourceIds: []string{deploymentID}, ResourceVersion: "stale"})
	assert.Equal(t, http.StatusConflict, rec.code, string(rec.body))
	assert.Equal(t, "restore_changed", rec.errCode(t))

	after := env.configMap(t)
	assert.Equal(t, before.ResourceVersion, after.ResourceVersion)
	assert.Equal(t, before.Data, after.Data)
	assert.Empty(t, after.Annotations[wellknown.AnnotationRestoreModifiedBy])
}

func TestChangeRestoreWriteConflictIsRestoreChanged(t *testing.T) {
	// Someone writes between our read and our update: the API server rejects the stale update.
	env := newRestoreChangeEnv(t, interceptor.Funcs{
		Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
			cm, ok := obj.(*corev1.ConfigMap)
			if !ok {
				return c.Update(ctx, obj, opts...)
			}
			var live corev1.ConfigMap
			require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(cm), &live))
			live.Annotations = map[string]string{"racer": "1"}
			require.NoError(t, c.Update(ctx, &live))
			return c.Update(ctx, obj, opts...)
		},
	}, restoreTestPlan(), apiEntry(t))

	rec := env.change(t, v1.RestoreChangeRequest{Op: v1.RestoreChangeRequestOpExclude, Target: "db", ResourceIds: []string{deploymentID}})
	assert.Equal(t, http.StatusConflict, rec.code, string(rec.body))
	assert.Equal(t, "restore_changed", rec.errCode(t))
}

func TestChangeRestoreBusyPlanIsConflict(t *testing.T) {
	for _, phase := range []hibernatorv1alpha1.PlanPhase{hibernatorv1alpha1.PhaseHibernating, hibernatorv1alpha1.PhaseWakingUp} {
		t.Run(string(phase), func(t *testing.T) {
			plan := restoreTestPlan()
			plan.Status.Phase = phase
			env := newRestoreChangeEnv(t, interceptor.Funcs{}, plan, apiEntry(t))
			before := env.configMap(t)

			rec := env.change(t, v1.RestoreChangeRequest{Op: v1.RestoreChangeRequestOpExclude, Target: "db", ResourceIds: []string{deploymentID}})
			assert.Equal(t, http.StatusConflict, rec.code, string(rec.body))
			assert.Equal(t, "plan_busy", rec.errCode(t))
			assert.Contains(t, string(rec.body), "Wait until the plan finishes hibernating or waking up.")
			assert.Equal(t, before.ResourceVersion, env.configMap(t).ResourceVersion)
		})
	}
}

// A runner can still be writing after the phase has left Hibernating/WakingUp (a suspension
// deadline skips the drain; an error can end the cycle with jobs in flight).
func TestChangeRestoreRunningExecutionIsBusy(t *testing.T) {
	for _, phase := range []hibernatorv1alpha1.PlanPhase{hibernatorv1alpha1.PhaseSuspended, hibernatorv1alpha1.PhaseError} {
		t.Run(string(phase), func(t *testing.T) {
			plan := restoreTestPlan()
			plan.Status.Phase = phase
			plan.Status.Executions = []hibernatorv1alpha1.ExecutionStatus{
				{Target: "cluster", State: hibernatorv1alpha1.StateCompleted},
				{Target: "db", State: hibernatorv1alpha1.StateRunning},
			}
			env := newRestoreChangeEnv(t, interceptor.Funcs{}, plan, apiEntry(t))
			before := env.configMap(t)

			rec := env.change(t, v1.RestoreChangeRequest{Op: v1.RestoreChangeRequestOpExclude, Target: "db", ResourceIds: []string{deploymentID}})
			assert.Equal(t, http.StatusConflict, rec.code, string(rec.body))
			assert.Equal(t, "plan_busy", rec.errCode(t))
			assert.Contains(t, string(rec.body), "Wait until the runner job for this plan finishes.")
			assert.NotContains(t, string(rec.body), "hibernating or waking up")
			assert.Equal(t, before.ResourceVersion, env.configMap(t).ResourceVersion)
			assert.False(t, env.entry(t, "db").Status[deploymentID].Excluded)
		})
	}
}

func TestChangeRestoreFinishedExecutionsAreNotBusy(t *testing.T) {
	plan := restoreTestPlan()
	plan.Status.Executions = []hibernatorv1alpha1.ExecutionStatus{
		{Target: "cluster", State: hibernatorv1alpha1.StateCompleted},
		{Target: "db", State: hibernatorv1alpha1.StateFailed},
	}
	env := newRestoreChangeEnv(t, interceptor.Funcs{}, plan, apiEntry(t))

	rec := env.change(t, v1.RestoreChangeRequest{Op: v1.RestoreChangeRequestOpExclude, Target: "db", ResourceIds: []string{deploymentID}})
	assert.Equal(t, http.StatusOK, rec.code, string(rec.body))
}

func TestChangeRestoreUnreadableEntryIsRejected(t *testing.T) {
	data := apiEntry(t)
	data["broken.json"] = "not json"
	env := newRestoreChangeEnv(t, interceptor.Funcs{}, restoreTestPlan(), data)

	rec := env.change(t, v1.RestoreChangeRequest{Op: v1.RestoreChangeRequestOpExclude, Target: "broken", ResourceIds: []string{"a"}})
	assert.Equal(t, http.StatusBadRequest, rec.code, string(rec.body))
	assert.Equal(t, "validation_failed", rec.errCode(t))
	assert.Contains(t, string(rec.body), "The saved data for broken can't be read, so it can't be changed here.")

	env.change(t, v1.RestoreChangeRequest{Op: v1.RestoreChangeRequestOpExclude, Target: "db", ResourceIds: []string{deploymentID}}).restore(t)

	// GET still lists the unreadable entry.
	rec2 := doReq(t, env.handler, http.MethodGet, "/api/v1/plans/team-a/app/restore", restoreAdminToken, nil)
	require.Equal(t, http.StatusOK, rec2.Code)
	for _, tg := range decodeRestore(t, rec2.Body.Bytes()).Targets {
		if tg.Target == "broken" {
			assert.NotNil(t, tg.Error)
		}
	}
}

func TestChangeRestoreRequiresUpdatePermission(t *testing.T) {
	env := newRestoreChangeEnv(t, interceptor.Funcs{}, restoreTestPlan(), apiEntry(t))
	token := mintToken("github:carol", "group:readers")

	rec := doReq(t, env.handler, http.MethodGet, "/api/v1/plans/team-a/app/restore", token, nil)
	require.Equal(t, http.StatusOK, rec.Code)

	rec = doReq(t, env.handler, http.MethodPost, restoreChangesPath, token,
		v1.RestoreChangeRequest{Op: v1.RestoreChangeRequestOpExclude, Target: "db", ResourceIds: []string{deploymentID}, ResourceVersion: env.configMap(t).ResourceVersion})
	assert.Equal(t, http.StatusForbidden, rec.Code)
	assert.False(t, env.entry(t, "db").Status[deploymentID].Excluded)
}

// Read-only users can export a target's data but not change it.
func TestRestoreGetOnlyUserCanExportButNotChange(t *testing.T) {
	data := apiEntry(t)
	env := newRestoreChangeEnv(t, interceptor.Funcs{}, restoreTestPlan(), data)
	token := mintToken("github:carol", "group:readers")

	rec := doReq(t, env.handler, http.MethodGet, restoreExportPath+"?target=db", token, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, data["db.json"]+"\n", rec.Body.String())

	before := env.configMap(t)
	rec = doReq(t, env.handler, http.MethodPost, restoreChangesPath, token,
		v1.RestoreChangeRequest{Op: v1.RestoreChangeRequestOpExclude, Target: "db", ResourceIds: []string{deploymentID}, ResourceVersion: before.ResourceVersion})
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	assert.Equal(t, before.ResourceVersion, env.configMap(t).ResourceVersion)
}

func TestChangeRestoreRejectsUnknownFields(t *testing.T) {
	env := newRestoreChangeEnv(t, interceptor.Funcs{}, restoreTestPlan(), apiEntry(t))
	rec := doReq(t, env.handler, http.MethodPost, restoreChangesPath, restoreAdminToken,
		map[string]any{"op": "exclude", "target": "db", "resourceVersion": "1", "bogus": true})
	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestExportPlanRestoreTargetIsRawEntry(t *testing.T) {
	data := apiEntry(t)
	env := newRestoreChangeEnv(t, interceptor.Funcs{}, restoreTestPlan(), data)

	rec := doReq(t, env.handler, http.MethodGet, restoreExportPath+"?target=db", restoreAdminToken, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "application/json", rec.Header().Get("Content-Type"))
	assert.Equal(t, data["db.json"]+"\n", rec.Body.String(), "same bytes as kubectl hibernator restore export")

	rec = doReq(t, env.handler, http.MethodGet, restoreExportPath+"?target=ghost", restoreAdminToken, nil)
	assert.Equal(t, http.StatusNotFound, rec.Code)

	rec = doReq(t, env.handler, http.MethodGet, restoreExportPath, restoreAdminToken, nil)
	assert.Equal(t, http.StatusBadRequest, rec.Code, "target is required")
}

func TestGetPlanRestoreCarriesResourceVersionAndModifier(t *testing.T) {
	cm := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: "team-a", Name: restore.GetRestoreConfigMap("app"),
			Annotations: map[string]string{
				wellknown.AnnotationRestoreModifiedBy: "github:bob",
				wellknown.AnnotationRestoreModifiedAt: "2026-11-29T08:30:00Z",
			},
		},
		Data: map[string]string{"db.json": restoreEntry(t, restore.Data{Target: "db", Executor: "rds"})},
	}
	env := newTestEnv(t, restoreTestPlan(), cm)

	rec := doReq(t, env.handler, http.MethodGet, "/api/v1/plans/team-a/app/restore", mintToken("github:alice"), nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	out := decodeRestore(t, rec.Body.Bytes())

	var live corev1.ConfigMap
	require.NoError(t, env.client.Get(context.Background(), client.ObjectKeyFromObject(cm), &live))
	require.NotNil(t, out.ResourceVersion)
	assert.Equal(t, live.ResourceVersion, *out.ResourceVersion)
	require.NotNil(t, out.ModifiedBy)
	assert.Equal(t, "github:bob", *out.ModifiedBy)
	require.NotNil(t, out.ModifiedAt)
	assert.True(t, out.ModifiedAt.Equal(time.Date(2026, 11, 29, 8, 30, 0, 0, time.UTC)))
}

func TestApplyRestoreChangeIsPure(t *testing.T) {
	d := restore.Data{Target: "db", State: map[string]any{"a": map[string]any{}}}
	require.ErrorIs(t, applyRestoreChange(&d, v1.RestoreChangeRequest{Op: v1.RestoreChangeRequestOpRemove, Target: "db", ResourceIds: []string{"zz"}}), restore.ErrResourceNotFound)
	require.NoError(t, applyRestoreChange(&d, v1.RestoreChangeRequest{Op: v1.RestoreChangeRequestOpExclude, Target: "db", ResourceIds: []string{"a"}}))
	assert.True(t, d.Status["a"].Excluded)

	raw, _ := json.Marshal(map[string]any{"target": "x"})
	var entry map[string]any
	require.NoError(t, json.Unmarshal(raw, &entry))
	require.ErrorIs(t, applyRestoreChange(&d, v1.RestoreChangeRequest{Op: v1.RestoreChangeRequestOpImport, Target: "db", Entry: entry}), restore.ErrCrossTarget)
}
