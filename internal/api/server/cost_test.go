/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package server

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	hibernatorv1alpha1 "github.com/ardikabs/hibernator/api/v1alpha1"
	v1 "github.com/ardikabs/hibernator/internal/api/v1"
	"github.com/ardikabs/hibernator/internal/restore"
	"github.com/ardikabs/hibernator/internal/wellknown"
)

func TestGetPlanCostProjectionAndStatusBoardSummary(t *testing.T) {
	captured := metav1.NewTime(time.Date(2026, 11, 29, 20, 5, 0, 0, time.UTC))

	plan := baseTestPlan("team-a", "app", hibernatorv1alpha1.PhaseActive, nil)
	plan.Spec.Targets = []hibernatorv1alpha1.Target{
		{Name: "ec2-workers", Type: "ec2", ConnectorRef: hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "aws-sg"}},
		{Name: "rds-main", Type: "rds", ConnectorRef: hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "aws-sg"}},
		{Name: "app-workloads", Type: "workloadscaler", ConnectorRef: hibernatorv1alpha1.ConnectorRef{Kind: "K8SCluster", Name: "eks"}},
	}

	cp := &hibernatorv1alpha1.CloudProvider{
		ObjectMeta: metav1.ObjectMeta{Namespace: "team-a", Name: "aws-sg"},
		Spec: hibernatorv1alpha1.CloudProviderSpec{
			Type: hibernatorv1alpha1.CloudProviderAWS,
			AWS: &hibernatorv1alpha1.AWSConfig{
				AccountId: "123456789012",
				Region:    "ap-southeast-1",
			},
		},
	}

	cm := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: "team-a",
			Name:      restore.GetRestoreConfigMap("app"),
			Labels: map[string]string{
				wellknown.LabelPlan: "app",
			},
		},
		Data: map[string]string{
			"ec2-workers.json": restoreEntry(t, restore.Data{
				Target:     "ec2-workers",
				Executor:   "ec2",
				IsLive:     false,
				CapturedAt: &captured,
				State: map[string]any{
					"i-1": map[string]any{"instanceId": "i-1", "wasRunning": true, "instanceType": "m6i.large"},
				},
			}),
			"rds-main.json": restoreEntry(t, restore.Data{
				Target:     "rds-main",
				Executor:   "rds",
				IsLive:     false,
				CapturedAt: &captured,
				State: map[string]any{
					"instance:app-db": map[string]any{
						"instanceId":   "app-db",
						"wasRunning":   true,
						"instanceType": "db.r6g.large",
						"engine":       "postgres",
						"multiAZ":      true,
					},
				},
			}),
		},
	}

	env := newTestEnv(t, plan, cp, cm)

	// 1. Plan cost projection uses connector region (ap-southeast-1, 1.2x multiplier) even while Active.
	rec := doReq(t, env.handler, http.MethodGet, "/api/v1/plans/team-a/app/cost-projection", mintToken("github:alice"), nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var proj v1.PlanCostProjection
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &proj))
	assert.Equal(t, "USD", proj.Currency)
	assert.Equal(t, 2, proj.EstimatedTargets)
	assert.Equal(t, 3, proj.TotalTargets)
	assert.Equal(t, v1.CostDataFreshnessLastCaptured, proj.DataFreshness)
	assert.Nil(t, proj.AppliedRegionOverride)
	assert.InDelta(t, 0.096*1.20+0.215*1.20*2.0, proj.HourlySavingsUSD, 0.001)
	assert.Greater(t, proj.ProjectedMonthlyUSD, 0.0)
	require.Len(t, proj.Targets, 3)
	assert.Equal(t, v1.CostTargetStatusEstimated, proj.Targets[0].Status)
	assert.Equal(t, v1.CostTargetStatusEstimated, proj.Targets[1].Status)
	assert.Equal(t, v1.CostTargetStatusUnsupported, proj.Targets[2].Status)

	// 2. Explicit ?region=us-east-1 overrides connector region on demand.
	recUS := doReq(t, env.handler, http.MethodGet, "/api/v1/plans/team-a/app/cost-projection?region=us-east-1", mintToken("github:alice"), nil)
	require.Equal(t, http.StatusOK, recUS.Code, recUS.Body.String())

	var projUS v1.PlanCostProjection
	require.NoError(t, json.Unmarshal(recUS.Body.Bytes(), &projUS))
	require.NotNil(t, projUS.AppliedRegionOverride)
	assert.Equal(t, "us-east-1", *projUS.AppliedRegionOverride)
	assert.InDelta(t, 0.096+0.215*2.0, projUS.HourlySavingsUSD, 0.001)

	// 3. Status board includes fleet-wide costProjection KPI and per-plan costSummary.
	recSB := doReq(t, env.handler, http.MethodGet, "/api/v1/status-board", mintToken("github:alice"), nil)
	require.Equal(t, http.StatusOK, recSB.Code, recSB.Body.String())

	var sb v1.StatusBoardResponse
	require.NoError(t, json.Unmarshal(recSB.Body.Bytes(), &sb))
	require.NotNil(t, sb.Summary.CostProjection)
	assert.Equal(t, 1, sb.Summary.CostProjection.EstimatedPlans)
	assert.Equal(t, 1, sb.Summary.CostProjection.TotalPlans)
	assert.InDelta(t, proj.HourlySavingsUSD, sb.Summary.CostProjection.HourlySavingsUSD, 0.001)
	assert.InDelta(t, proj.ProjectedMonthlyUSD, sb.Summary.CostProjection.ProjectedMonthlyUSD, 0.05)

	require.Len(t, sb.Items, 1)
	require.NotNil(t, sb.Items[0].CostSummary)
	assert.InDelta(t, proj.ProjectedMonthlyUSD, sb.Items[0].CostSummary.ProjectedMonthlyUSD, 0.05)
	require.NotNil(t, sb.Items[0].CostSummary.Region)
	assert.Equal(t, "ap-southeast-1", *sb.Items[0].CostSummary.Region)

	// 4. Missing plan returns 404.
	rec404 := doReq(t, env.handler, http.MethodGet, "/api/v1/plans/team-a/missing/cost-projection", mintToken("github:alice"), nil)
	assert.Equal(t, http.StatusNotFound, rec404.Code)
}

func TestGetPlanCostProjection_EKSAndKarpenterWithK8SClusterRegion(t *testing.T) {
	captured := metav1.NewTime(time.Date(2026, 12, 12, 20, 5, 0, 0, time.UTC))

	plan := baseTestPlan("team-a", "k8s-fleet", hibernatorv1alpha1.PhaseActive, nil)
	plan.Spec.Targets = []hibernatorv1alpha1.Target{
		{Name: "eks-ng", Type: "eks", ConnectorRef: hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "aws-sg"}},
		{Name: "karpenter-pools", Type: "karpenter", ConnectorRef: hibernatorv1alpha1.ConnectorRef{Kind: "K8SCluster", Name: "staging-eks"}},
		{Name: "app-workloads", Type: "workloadscaler", ConnectorRef: hibernatorv1alpha1.ConnectorRef{Kind: "K8SCluster", Name: "staging-eks"}},
	}

	cp := &hibernatorv1alpha1.CloudProvider{
		ObjectMeta: metav1.ObjectMeta{Namespace: "team-a", Name: "aws-sg"},
		Spec: hibernatorv1alpha1.CloudProviderSpec{
			Type: hibernatorv1alpha1.CloudProviderAWS,
			AWS: &hibernatorv1alpha1.AWSConfig{
				AccountId: "123456789012",
				Region:    "ap-southeast-1",
			},
		},
	}

	cluster := &hibernatorv1alpha1.K8SCluster{
		ObjectMeta: metav1.ObjectMeta{Namespace: "team-a", Name: "staging-eks"},
		Spec: hibernatorv1alpha1.K8SClusterSpec{
			EKS: &hibernatorv1alpha1.EKSConfig{
				Name:   "staging",
				Region: "eu-west-1",
			},
		},
	}

	cm := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: "team-a",
			Name:      restore.GetRestoreConfigMap("k8s-fleet"),
			Labels:    map[string]string{wellknown.LabelPlan: "k8s-fleet"},
		},
		Data: map[string]string{
			"eks-ng.json": restoreEntry(t, restore.Data{
				Target:     "eks-ng",
				Executor:   "eks",
				IsLive:     false,
				CapturedAt: &captured,
				State: map[string]any{
					"general": map[string]any{
						"desired":       3,
						"min":           1,
						"max":           5,
						"wasScaled":     true,
						"instanceTypes": []string{"m6i.large"},
						"capacityType":  "on-demand",
						"os":            "linux",
					},
				},
			}),
			"karpenter-pools.json": restoreEntry(t, restore.Data{
				Target:     "karpenter-pools",
				Executor:   "karpenter",
				IsLive:     false,
				CapturedAt: &captured,
				State: map[string]any{
					"spot-pool": map[string]any{
						"name": "spot-pool",
						"capturedNodes": []map[string]any{
							{"instanceType": "c6i.xlarge", "capacityType": "spot", "os": "linux", "count": 4},
						},
					},
				},
			}),
		},
	}

	env := newTestEnv(t, plan, cp, cluster, cm)

	rec := doReq(t, env.handler, http.MethodGet, "/api/v1/plans/team-a/k8s-fleet/cost-projection", mintToken("github:alice"), nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var proj v1.PlanCostProjection
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &proj))
	assert.Equal(t, 2, proj.EstimatedTargets)
	assert.Equal(t, 3, proj.TotalTargets)
	require.Len(t, proj.Targets, 3)

	// EKS target resolves ap-southeast-1 (1.20x): 3 * (0.096 * 1.20) = 0.3456
	assert.Equal(t, v1.CostTargetStatusEstimated, proj.Targets[0].Status)
	require.NotNil(t, proj.Targets[0].Region)
	assert.Equal(t, "ap-southeast-1", *proj.Targets[0].Region)
	assert.InDelta(t, 3*0.096*1.20, proj.Targets[0].HourlySavingsUSD, 0.002)

	// Karpenter target resolves K8SCluster.spec.eks.region eu-west-1 (1.09x) * Spot (0.35x): 4 * (0.17 * 1.09 * 0.35)
	assert.Equal(t, v1.CostTargetStatusEstimated, proj.Targets[1].Status)
	require.NotNil(t, proj.Targets[1].Region)
	assert.Equal(t, "eu-west-1", *proj.Targets[1].Region)
	assert.InDelta(t, 4*0.17*1.09*0.35, proj.Targets[1].HourlySavingsUSD, 0.002)

	// WorkloadScaler stays unsupported (no double-counting)
	assert.Equal(t, v1.CostTargetStatusUnsupported, proj.Targets[2].Status)

	// Status Board fleet KPI picks up both targets via cached K8SClusters + CloudProviders
	recSB := doReq(t, env.handler, http.MethodGet, "/api/v1/status-board", mintToken("github:alice"), nil)
	require.Equal(t, http.StatusOK, recSB.Code, recSB.Body.String())
	var sb v1.StatusBoardResponse
	require.NoError(t, json.Unmarshal(recSB.Body.Bytes(), &sb))
	require.NotNil(t, sb.Summary.CostProjection)
	assert.Equal(t, 1, sb.Summary.CostProjection.EstimatedPlans)
	assert.InDelta(t, proj.HourlySavingsUSD, sb.Summary.CostProjection.HourlySavingsUSD, 0.002)
}

func TestGetPlanCostProjection_RedactsResourceKeysWithoutRestorePermission(t *testing.T) {
	captured := metav1.NewTime(time.Date(2026, 12, 12, 20, 5, 0, 0, time.UTC))

	plan := baseTestPlan("team-a", "secret-ids", hibernatorv1alpha1.PhaseActive, nil)
	plan.Spec.Targets = []hibernatorv1alpha1.Target{
		{Name: "ec2-workers", Type: "ec2", ConnectorRef: hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "aws"}},
	}

	cm := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: "team-a",
			Name:      restore.GetRestoreConfigMap("secret-ids"),
			Labels:    map[string]string{wellknown.LabelPlan: "secret-ids"},
		},
		Data: map[string]string{
			"ec2-workers.json": restoreEntry(t, restore.Data{
				Target:     "ec2-workers",
				Executor:   "ec2",
				IsLive:     false,
				CapturedAt: &captured,
				State: map[string]any{
					"i-0secret999": map[string]any{"instanceId": "i-0secret999", "wasRunning": true, "instanceType": "m6i.large"},
				},
			}),
		},
	}

	env := newTestEnv(t, plan, cm)
	require.NoError(t, env.server.enforcer.Reload(`
p, role:plan-only, plans, get, team-a/*, allow
p, role:plan-only, restore, get, team-a/*, deny
g, github:planonly, role:plan-only
`, ""))

	rec := doReq(t, env.handler, http.MethodGet, "/api/v1/plans/team-a/secret-ids/cost-projection", mintToken("github:planonly"), nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var proj v1.PlanCostProjection
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &proj))
	require.Len(t, proj.Targets, 1)
	require.Len(t, proj.Targets[0].Units, 1)
	assert.Equal(t, "m6i.large", proj.Targets[0].Units[0].Sku)
	assert.Equal(t, "resource-1", proj.Targets[0].Units[0].ResourceKey)
}

func TestStatusBoard_CachedPlanCostsRespectTenantIsolation(t *testing.T) {
	captured := metav1.NewTime(time.Date(2026, 12, 12, 20, 5, 0, 0, time.UTC))

	planA := baseTestPlan("team-a", "app-a", hibernatorv1alpha1.PhaseActive, nil)
	planA.Spec.Targets = []hibernatorv1alpha1.Target{
		{Name: "ec2-a", Type: "ec2", ConnectorRef: hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "aws-a"}},
	}
	cmA := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: "team-a",
			Name:      restore.GetRestoreConfigMap("app-a"),
			Labels:    map[string]string{wellknown.LabelPlan: "app-a"},
		},
		Data: map[string]string{
			"ec2-a.json": restoreEntry(t, restore.Data{
				Target: "ec2-a", Executor: "ec2", IsLive: false, CapturedAt: &captured,
				State: map[string]any{
					"i-a": map[string]any{"instanceId": "i-a", "wasRunning": true, "instanceType": "m6i.large"},
				},
			}),
		},
	}

	planB := baseTestPlan("team-b", "app-b", hibernatorv1alpha1.PhaseActive, nil)
	planB.Spec.Targets = []hibernatorv1alpha1.Target{
		{Name: "ec2-b", Type: "ec2", ConnectorRef: hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "aws-b"}},
	}
	cmB := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: "team-b",
			Name:      restore.GetRestoreConfigMap("app-b"),
			Labels:    map[string]string{wellknown.LabelPlan: "app-b"},
		},
		Data: map[string]string{
			"ec2-b.json": restoreEntry(t, restore.Data{
				Target: "ec2-b", Executor: "ec2", IsLive: false, CapturedAt: &captured,
				State: map[string]any{
					"i-b": map[string]any{"instanceId": "i-b", "wasRunning": true, "instanceType": "m6i.4xlarge"},
				},
			}),
		},
	}

	env := newTestEnv(t, planA, cmA, planB, cmB)
	require.NoError(t, env.server.enforcer.Reload(`
p, role:admin, statusboard, get, */*, allow
p, role:team-a, statusboard, get, team-a/*, allow
g, github:admin, role:admin
g, github:user-a, role:team-a
`, ""))

	// First request (admin) populates the shared status-board:raw cache with PlanCosts for both plans.
	recAdmin := doReq(t, env.handler, http.MethodGet, "/api/v1/status-board", mintToken("github:admin"), nil)
	require.Equal(t, http.StatusOK, recAdmin.Code, recAdmin.Body.String())
	assert.Equal(t, int64(1), env.cache.sets.Load())

	var sbAdmin v1.StatusBoardResponse
	require.NoError(t, json.Unmarshal(recAdmin.Body.Bytes(), &sbAdmin))
	require.NotNil(t, sbAdmin.Summary.CostProjection)
	assert.Equal(t, 2, sbAdmin.Summary.CostProjection.EstimatedPlans)
	assert.InDelta(t, 0.096+0.768, sbAdmin.Summary.CostProjection.HourlySavingsUSD, 0.001)

	// Second request (team-a user) hits the Valkey cache (no second Set) and only sums team-a's cached PlanCost!
	recA := doReq(t, env.handler, http.MethodGet, "/api/v1/status-board", mintToken("github:user-a"), nil)
	require.Equal(t, http.StatusOK, recA.Code, recA.Body.String())
	assert.Equal(t, int64(1), env.cache.sets.Load(), "expected status-board cache hit")

	var sbA v1.StatusBoardResponse
	require.NoError(t, json.Unmarshal(recA.Body.Bytes(), &sbA))
	require.NotNil(t, sbA.Summary.CostProjection)
	assert.Equal(t, 1, sbA.Summary.CostProjection.EstimatedPlans)
	assert.Equal(t, 1, sbA.Summary.CostProjection.TotalPlans)
	assert.InDelta(t, 0.096, sbA.Summary.CostProjection.HourlySavingsUSD, 0.001)
}
