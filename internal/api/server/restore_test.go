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

func restoreEntry(t *testing.T, d restore.Data) string {
	t.Helper()
	raw, err := json.Marshal(d)
	require.NoError(t, err)
	return string(raw)
}

func restoreTestPlan() *hibernatorv1alpha1.HibernatePlan {
	plan := baseTestPlan("team-a", "app", hibernatorv1alpha1.PhaseHibernated, nil)
	plan.Spec.Targets = []hibernatorv1alpha1.Target{
		{Name: "db", Type: "rds", ConnectorRef: hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "aws"}},
		{Name: "cluster", Type: "eks", ConnectorRef: hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "aws"}},
	}
	return plan
}

func decodeRestore(t *testing.T, body []byte) v1.PlanRestoreResponse {
	t.Helper()
	var out v1.PlanRestoreResponse
	require.NoError(t, json.Unmarshal(body, &out))
	return out
}

func TestGetPlanRestoreReturnsTargetsInPlanOrderWithResourceState(t *testing.T) {
	created := metav1.NewTime(time.Date(2026, 11, 29, 20, 0, 0, 0, time.UTC))
	captured := metav1.NewTime(time.Date(2026, 11, 29, 20, 5, 0, 0, time.UTC))
	reported := metav1.NewTime(time.Date(2026, 11, 29, 20, 4, 0, 0, time.UTC))

	cm := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: "team-a",
			Name:      restore.GetRestoreConfigMap("app"),
			Annotations: map[string]string{
				wellknown.AnnotationRestoredPrefix + "db": "true",
				wellknown.AnnotationPreviousRestoreState:  `{"db.json":"{}"}`,
			},
		},
		Data: map[string]string{
			"db.json": restoreEntry(t, restore.Data{
				Target:     "db",
				Executor:   "rds",
				Version:    3,
				IsLive:     false,
				CycleID:    "cyc-1",
				CreatedAt:  created,
				CapturedAt: &captured,
				State: map[string]any{
					"instance:prod-db": map[string]any{"wasRunning": true, "instanceClass": "db.r6g.large"},
					"cluster:aurora":   map[string]any{"wasRunning": false},
				},
				Status: map[string]restore.ResourceStatus{
					"instance:prod-db": {LastReportedAt: &reported},
					"cluster:aurora":   {StaleCount: 2, Excluded: true},
				},
			}),
			"cluster.json": restoreEntry(t, restore.Data{
				Target:     "cluster",
				Executor:   "eks",
				Version:    1,
				IsLive:     true,
				CreatedAt:  created,
				CapturedAt: &captured,
				State:      map[string]any{"nodegroup:workers": map[string]any{"desiredSize": float64(3)}},
			}),
			"removed.json": restoreEntry(t, restore.Data{Target: "removed", Executor: "ec2", CreatedAt: created}),
			"broken.json":  "{not json",
		},
	}

	env := newTestEnv(t, restoreTestPlan(), cm)
	rec := doReq(t, env.handler, http.MethodGet, "/api/v1/plans/team-a/app/restore", mintToken("github:alice"), nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	out := decodeRestore(t, rec.Body.Bytes())
	assert.Equal(t, "team-a", out.Namespace)
	assert.Equal(t, "app", out.Plan)
	require.Len(t, out.Targets, 4)

	// Targets the plan defines come first, in spec order; leftovers follow by name.
	names := []string{out.Targets[0].Target, out.Targets[1].Target, out.Targets[2].Target, out.Targets[3].Target}
	assert.Equal(t, []string{"db", "cluster", "broken", "removed"}, names)

	db := out.Targets[0]
	assert.Equal(t, "rds", db.Executor)
	assert.True(t, db.InPlan)
	assert.True(t, db.Restored)
	assert.False(t, db.IsLive)
	assert.Equal(t, int64(3), db.Version)
	require.NotNil(t, db.CycleId)
	assert.Equal(t, "cyc-1", *db.CycleId)
	require.NotNil(t, db.CreatedAt)
	assert.True(t, db.CreatedAt.Equal(created.Time))
	require.NotNil(t, db.CapturedAt)
	assert.True(t, db.CapturedAt.Equal(captured.Time))
	assert.Nil(t, db.Error)

	require.Len(t, db.Resources, 2)
	assert.Equal(t, "cluster:aurora", db.Resources[0].Id, "resources sort by id")
	assert.Equal(t, 2, db.Resources[0].StaleCount)
	assert.True(t, db.Resources[0].Excluded)
	assert.Nil(t, db.Resources[0].LastReportedAt)
	assert.Equal(t, map[string]any{"wasRunning": false}, db.Resources[0].State)

	assert.Equal(t, "instance:prod-db", db.Resources[1].Id)
	assert.Equal(t, map[string]any{"wasRunning": true, "instanceClass": "db.r6g.large"}, db.Resources[1].State)
	require.NotNil(t, db.Resources[1].LastReportedAt)
	assert.True(t, db.Resources[1].LastReportedAt.Equal(reported.Time))

	cluster := out.Targets[1]
	assert.True(t, cluster.IsLive)
	assert.False(t, cluster.Restored)
	assert.Nil(t, cluster.CycleId)
	require.Len(t, cluster.Resources, 1)
	assert.Equal(t, map[string]any{"desiredSize": float64(3)}, cluster.Resources[0].State)

	broken := out.Targets[2]
	assert.False(t, broken.InPlan)
	require.NotNil(t, broken.Error, "an unreadable entry is reported, not dropped")
	assert.Empty(t, broken.Resources)

	removed := out.Targets[3]
	assert.False(t, removed.InPlan)
	assert.Equal(t, "ec2", removed.Executor)
	assert.Nil(t, removed.CapturedAt)
	assert.Empty(t, removed.Resources)

	// The previous-state snapshot annotation is controller bookkeeping, not part of the view.
	assert.NotContains(t, rec.Body.String(), "restore-previous-state")
}

func TestGetPlanRestoreWrapsNonObjectState(t *testing.T) {
	cm := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Namespace: "team-a", Name: restore.GetRestoreConfigMap("app")},
		Data: map[string]string{
			"db.json": `{"target":"db","executor":"rds","version":1,"isLive":true,"createdAt":null,"state":{"odd":"scalar"}}`,
		},
	}
	env := newTestEnv(t, restoreTestPlan(), cm)
	rec := doReq(t, env.handler, http.MethodGet, "/api/v1/plans/team-a/app/restore", mintToken("github:alice"), nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	out := decodeRestore(t, rec.Body.Bytes())
	require.Len(t, out.Targets, 1)
	assert.Nil(t, out.Targets[0].CreatedAt, "a zero createdAt is omitted")
	require.Len(t, out.Targets[0].Resources, 1)
	assert.Equal(t, map[string]any{"value": "scalar"}, out.Targets[0].Resources[0].State)
}

func TestGetPlanRestoreWithoutConfigMapReturnsEmptyTargets(t *testing.T) {
	env := newTestEnv(t, restoreTestPlan())
	rec := doReq(t, env.handler, http.MethodGet, "/api/v1/plans/team-a/app/restore", mintToken("github:alice"), nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"namespace":"team-a","plan":"app","targets":[]}`, rec.Body.String())
}

func TestGetPlanRestoreUnknownPlanIsNotFound(t *testing.T) {
	// A restore ConfigMap without its plan is not served: the endpoint reads plan restore data only.
	cm := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Namespace: "team-a", Name: restore.GetRestoreConfigMap("ghost")},
		Data:       map[string]string{"db.json": `{"target":"db","executor":"rds"}`},
	}
	env := newTestEnv(t, cm)
	rec := doReq(t, env.handler, http.MethodGet, "/api/v1/plans/team-a/ghost/restore", mintToken("github:alice"), nil)
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.Equal(t, "not_found", decodeError(t, rec.Body.Bytes()).Code)
}

func TestGetPlanRestoreConfigMapReadFailureIsInternalError(t *testing.T) {
	env := newTestEnvWithInterceptor(t, interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			if _, ok := obj.(*corev1.ConfigMap); ok {
				return errors.New("etcd unavailable")
			}
			return c.Get(ctx, key, obj, opts...)
		},
	}, restoreTestPlan())
	rec := doReq(t, env.handler, http.MethodGet, "/api/v1/plans/team-a/app/restore", mintToken("github:alice"), nil)
	assert.Equal(t, http.StatusInternalServerError, rec.Code)
}

func TestGetPlanRestoreRequiresRestorePermission(t *testing.T) {
	env := newTestEnv(t, restoreTestPlan(), baseTestPlan("team-b", "other", hibernatorv1alpha1.PhaseActive, nil))

	// team-a-rw may read plans in team-a but holds no restore permission there.
	planOnly := mintToken("github:bob", "group:team-a")
	rec := doReq(t, env.handler, http.MethodGet, "/api/v1/plans/team-a/app", planOnly, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	rec = doReq(t, env.handler, http.MethodGet, "/api/v1/plans/team-a/app/restore", planOnly, nil)
	assert.Equal(t, http.StatusForbidden, rec.Code)

	// team-a-restore may read restore data in team-a only.
	restoreReader := mintToken("github:carol", "group:team-a-restore")
	rec = doReq(t, env.handler, http.MethodGet, "/api/v1/plans/team-a/app/restore", restoreReader, nil)
	assert.Equal(t, http.StatusOK, rec.Code)
	rec = doReq(t, env.handler, http.MethodGet, "/api/v1/plans/team-b/other/restore", restoreReader, nil)
	assert.Equal(t, http.StatusForbidden, rec.Code)

	rec = doReq(t, env.handler, http.MethodPut, "/api/v1/plans/team-a/app/restore", mintToken("github:alice"), map[string]any{})
	assert.Equal(t, http.StatusMethodNotAllowed, rec.Code, "restore data is read-only: the router has no PUT route")
}

func TestCurrentUserAdvertisesRestorePermission(t *testing.T) {
	env := newTestEnv(t)
	rec := doReq(t, env.handler, http.MethodGet, "/api/v1/me", mintToken("github:carol", "group:team-a-restore"), nil)
	require.Equal(t, http.StatusOK, rec.Code)
	var me v1.CurrentUserResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &me))
	var found *v1.PermissionRule
	for i := range me.Permissions.Rules {
		if me.Permissions.Rules[i].Resource == "restore" {
			found = &me.Permissions.Rules[i]
		}
	}
	require.NotNil(t, found, "restore must be listed among the user's permissions")
	assert.Equal(t, []string{"get"}, found.Actions)
}

// The restore ConfigMap's resourceVersion guards the next change, so GET must read it from the
// API server: a lagging informer cache would hand back the data from before the last change.
func TestGetPlanRestoreReadsThroughAPIReader(t *testing.T) {
	cm := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Namespace: "team-a", Name: restore.GetRestoreConfigMap("app")},
		Data:       map[string]string{"db.json": restoreEntry(t, restore.Data{Target: "db", Executor: "rds"})},
	}
	stale := &staleCache{}
	env := newTestEnvWithCache(t, interceptor.Funcs{}, stale.wrap, restoreTestPlan(), cm)
	stale.freeze(t, env.client, cm.DeepCopy())

	var fresh corev1.ConfigMap
	key := types.NamespacedName{Namespace: "team-a", Name: restore.GetRestoreConfigMap("app")}
	require.NoError(t, env.client.Get(context.Background(), key, &fresh))
	staleVersion := fresh.ResourceVersion
	fresh.Data["db.json"] = restoreEntry(t, restore.Data{Target: "db", Executor: "rds", Version: 2})
	require.NoError(t, env.client.Update(context.Background(), &fresh))
	require.NotEqual(t, staleVersion, fresh.ResourceVersion)

	// The cached client still serves the old object.
	var cached corev1.ConfigMap
	require.NoError(t, env.server.client.Get(context.Background(), key, &cached))
	require.Equal(t, staleVersion, cached.ResourceVersion)

	rec := doReq(t, env.handler, http.MethodGet, "/api/v1/plans/team-a/app/restore", mintToken("github:alice"), nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	resp := decodeRestore(t, rec.Body.Bytes())
	require.NotNil(t, resp.ResourceVersion)
	assert.Equal(t, fresh.ResourceVersion, *resp.ResourceVersion)
	require.Len(t, resp.Targets, 1)
	assert.EqualValues(t, 2, resp.Targets[0].Version)
}

func TestGetPlanRestoreMarksConsumedActiveTargetsRestored(t *testing.T) {
	plan := restoreTestPlan()
	plan.Status.Phase = hibernatorv1alpha1.PhaseActive

	cm := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: "team-a",
			Name:      restore.GetRestoreConfigMap("app"),
		},
		Data: map[string]string{
			"db.json": restoreEntry(t, restore.Data{
				Target:   "db",
				Executor: "rds",
				IsLive:   false,
				State:    map[string]any{"instance:prod-db": map[string]any{"wasRunning": true}},
			}),
			"removed.json": restoreEntry(t, restore.Data{
				Target:   "removed",
				Executor: "ec2",
				IsLive:   false,
				State:    map[string]any{"i-1": map[string]any{"wasRunning": true}},
			}),
		},
	}

	env := newTestEnv(t, plan, cm)
	rec := doReq(t, env.handler, http.MethodGet, "/api/v1/plans/team-a/app/restore", mintToken("github:alice"), nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	out := decodeRestore(t, rec.Body.Bytes())
	require.Len(t, out.Targets, 2)
	assert.Equal(t, "db", out.Targets[0].Target)
	assert.True(t, out.Targets[0].Restored, "consumed snapshot on an active plan should report restored=true")
	assert.False(t, out.Targets[0].IsLive)

	assert.Equal(t, "removed", out.Targets[1].Target)
	assert.False(t, out.Targets[1].InPlan)
	assert.False(t, out.Targets[1].Restored, "leftover targets not in the plan should not be inferred restored")
}

func TestGetPlanRestoreIgnoresStaleRestoredAnnotationWhenLive(t *testing.T) {
	cm := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: "team-a",
			Name:      restore.GetRestoreConfigMap("app"),
			Annotations: map[string]string{
				wellknown.AnnotationRestoredPrefix + "db": "true",
			},
		},
		Data: map[string]string{
			"db.json": restoreEntry(t, restore.Data{
				Target:   "db",
				Executor: "rds",
				IsLive:   true,
				CycleID:  "cyc-1",
				State:    map[string]any{"instance:prod-db": map[string]any{"wasRunning": true}},
			}),
		},
	}

	env := newTestEnv(t, restoreTestPlan(), cm)
	rec := doReq(t, env.handler, http.MethodGet, "/api/v1/plans/team-a/app/restore", mintToken("github:alice"), nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	out := decodeRestore(t, rec.Body.Bytes())
	require.Len(t, out.Targets, 1)
	assert.Equal(t, "db", out.Targets[0].Target)
	assert.True(t, out.Targets[0].IsLive)
	assert.False(t, out.Targets[0].Restored, "live restore data must not be reported as restored despite a stale annotation")
}
