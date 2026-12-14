/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package cost

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	hibernatorv1alpha1 "github.com/ardikabs/hibernator/api/v1alpha1"
	"github.com/ardikabs/hibernator/internal/executor"
	"github.com/ardikabs/hibernator/internal/executor/ec2"
	"github.com/ardikabs/hibernator/internal/executor/rds"
	"github.com/ardikabs/hibernator/internal/executor/workloadscaler"
	"github.com/ardikabs/hibernator/internal/restore"
)

func newTestRegistry() *executor.Registry {
	reg := executor.NewRegistry()
	reg.Register(ec2.New())
	reg.Register(rds.New())
	reg.Register(workloadscaler.New())
	return reg
}

func mustMarshalRestoreData(t *testing.T, data restore.Data) string {
	t.Helper()
	b, err := json.Marshal(data)
	require.NoError(t, err)
	return string(b)
}

func TestProjectPlan_ActiveAndHibernated(t *testing.T) {
	pricer, err := NewEmbeddedAWSPricer("us-east-1")
	require.NoError(t, err)
	proj := NewProjector(pricer, newTestRegistry())

	now := time.Date(2026, 12, 11, 22, 0, 0, 0, time.UTC) // Friday 22:00 UTC
	capturedAt := metav1.NewTime(now.Add(-2 * time.Hour))

	plan := &hibernatorv1alpha1.HibernatePlan{
		ObjectMeta: metav1.ObjectMeta{Name: "staging", Namespace: "default"},
		Spec: hibernatorv1alpha1.HibernatePlanSpec{
			Schedule: hibernatorv1alpha1.Schedule{
				Timezone: "UTC",
				OffHours: []hibernatorv1alpha1.OffHourWindow{
					{Start: "20:00", End: "06:00", DaysOfWeek: []string{"MON", "TUE", "WED", "THU", "FRI"}},
				},
			},
			Targets: []hibernatorv1alpha1.Target{
				{
					Name: "app-ec2",
					Type: "ec2",
					ConnectorRef: hibernatorv1alpha1.ConnectorRef{
						Kind: "CloudProvider",
						Name: "aws-sg",
					},
				},
				{
					Name: "app-rds",
					Type: "rds",
					ConnectorRef: hibernatorv1alpha1.ConnectorRef{
						Kind: "CloudProvider",
						Name: "aws-sg",
					},
				},
				{
					Name: "app-workloads",
					Type: "workloadscaler",
					ConnectorRef: hibernatorv1alpha1.ConnectorRef{
						Kind: "K8SCluster",
						Name: "staging-eks",
					},
				},
			},
		},
		Status: hibernatorv1alpha1.HibernatePlanStatus{
			Phase: hibernatorv1alpha1.PhaseHibernated,
			Executions: []hibernatorv1alpha1.ExecutionStatus{
				{Target: "app-ec2", FinishedAt: &capturedAt},
			},
		},
	}

	cm := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:      restore.GetRestoreConfigMap("staging"),
			Namespace: "default",
		},
		Data: map[string]string{
			"app-ec2.json": mustMarshalRestoreData(t, restore.Data{
				Target:     "app-ec2",
				Executor:   "ec2",
				IsLive:     true,
				CapturedAt: &capturedAt,
				State: map[string]any{
					"i-1": map[string]any{"instanceId": "i-1", "wasRunning": true, "instanceType": "m6i.large"},
					"i-2": map[string]any{"instanceId": "i-2", "wasRunning": true, "instanceType": "m6i.large"},
				},
			}),
			"app-rds.json": mustMarshalRestoreData(t, restore.Data{
				Target:     "app-rds",
				Executor:   "rds",
				IsLive:     true,
				CapturedAt: &capturedAt,
				State: map[string]any{
					"instance:staging-db": map[string]any{
						"instanceId":   "staging-db",
						"wasRunning":   true,
						"instanceType": "db.r6g.large",
						"engine":       "postgres",
						"multiAZ":      true,
					},
				},
			}),
		},
	}

	connectors := ConnectorLookup{
		CloudProviderRegions: map[string]string{
			"default/aws-sg": "ap-southeast-1",
		},
	}

	// Hibernated + connector region ap-southeast-1 (1.20x multiplier)
	res := proj.ProjectPlan(plan, cm, connectors, nil, now, "")
	assert.Equal(t, 3, res.TotalTargets)
	assert.Equal(t, 2, res.EstimatedTargets)
	assert.Equal(t, DataFreshnessLive, res.DataFreshness)
	// Friday 20:00 -> Monday 06:00 stays hibernated across the weekend in Hibernator's scheduler:
	// Mon-Thu (4 * 10h) + Fri 20:00 -> Mon 06:00 (58h) = 98h/week.
	assert.InDelta(t, 98.0, res.ScheduledOffHoursPerWeek, 0.1)

	// 2 * (0.096 * 1.2) + (0.215 * 1.2 * 2) = 0.2304 + 0.516 = 0.7464 / hr
	assert.InDelta(t, 0.7464, res.HourlySavingsUSD, 0.001)
	assert.Greater(t, res.ProjectedMonthlyUSD, 300.0)

	// Current cycle populated while Hibernated + live (Friday 20:00 -> Monday 06:00 = 58h)
	require.NotNil(t, res.CurrentCycle)
	assert.InDelta(t, 2.0, res.CurrentCycle.ElapsedHours, 0.01)
	assert.InDelta(t, 0.7464*2.0, res.CurrentCycle.SavedSoFarUSD, 0.02)
	require.NotNil(t, res.CurrentCycle.ProjectedCycleHours)
	assert.InDelta(t, 58.0, *res.CurrentCycle.ProjectedCycleHours, 0.1)

	// WorkloadScaler target reported as unsupported
	assert.Equal(t, TargetStatusUnsupported, res.Targets[2].Status)

	// Connector reference is exposed for every target, with the namespace defaulted to the plan's.
	require.NotNil(t, res.Targets[0].Connector)
	assert.Equal(t, ConnectorRef{Kind: "CloudProvider", Name: "aws-sg", Namespace: "default"}, *res.Targets[0].Connector)
	require.NotNil(t, res.Targets[2].Connector)
	assert.Equal(t, ConnectorRef{Kind: "K8SCluster", Name: "staging-eks", Namespace: "default"}, *res.Targets[2].Connector)

	// Region override to us-east-1 recalculates immediately (1.0x)
	resUS := proj.ProjectPlan(plan, cm, connectors, nil, now, "us-east-1")
	assert.Equal(t, "us-east-1", resUS.AppliedRegionOverride)
	assert.InDelta(t, 2*0.096+0.215*2, resUS.HourlySavingsUSD, 0.001)
	require.NotNil(t, resUS.Targets[0].Connector, "connector is kept when a region override is applied")
	assert.Equal(t, "aws-sg", resUS.Targets[0].Connector.Name)

	// When Active with IsLive=false (consumed after wakeup), projection still works!
	planActive := plan.DeepCopy()
	planActive.Status.Phase = hibernatorv1alpha1.PhaseActive
	cmConsumed := cm.DeepCopy()
	cmConsumed.Data["app-ec2.json"] = mustMarshalRestoreData(t, restore.Data{
		Target:     "app-ec2",
		Executor:   "ec2",
		IsLive:     false,
		CapturedAt: &capturedAt,
		State: map[string]any{
			"i-1": map[string]any{"instanceId": "i-1", "wasRunning": true, "instanceType": "m6i.large"},
		},
	})
	delete(cmConsumed.Data, "app-rds.json")

	resActive := proj.ProjectPlan(planActive, cmConsumed, connectors, nil, now, "")
	assert.Equal(t, DataFreshnessLastCaptured, resActive.DataFreshness)
	assert.Nil(t, resActive.CurrentCycle)
	assert.Equal(t, 1, resActive.EstimatedTargets)
	assert.Equal(t, TargetStatusEstimated, resActive.Targets[0].Status)
	assert.Equal(t, TargetStatusNoData, resActive.Targets[1].Status)
	assert.InDelta(t, 0.096*1.20, resActive.HourlySavingsUSD, 0.001)
}

func TestResolveTargetRegion_K8SCluster(t *testing.T) {
	pricer, err := NewEmbeddedAWSPricer("us-east-1")
	require.NoError(t, err)
	proj := NewProjector(pricer, newTestRegistry())

	connectors := ConnectorLookup{
		CloudProviderRegions: map[string]string{
			"infra/aws-eu": "eu-west-1",
		},
		K8SClusters: map[string]K8SClusterRegionRef{
			"default/eks-direct": K8SClusterRegionFromCRD(&hibernatorv1alpha1.K8SCluster{
				ObjectMeta: metav1.ObjectMeta{Name: "eks-direct", Namespace: "default"},
				Spec: hibernatorv1alpha1.K8SClusterSpec{
					EKS: &hibernatorv1alpha1.EKSConfig{Name: "staging", Region: "ap-southeast-1"},
				},
			}),
			"default/eks-via-provider": K8SClusterRegionFromCRD(&hibernatorv1alpha1.K8SCluster{
				ObjectMeta: metav1.ObjectMeta{Name: "eks-via-provider", Namespace: "default"},
				Spec: hibernatorv1alpha1.K8SClusterSpec{
					ProviderRef: &hibernatorv1alpha1.ProviderRef{Name: "aws-eu", Namespace: "infra"},
				},
			}),
		},
	}

	assert.Equal(t, "ap-southeast-1", proj.resolveTargetRegion("default", hibernatorv1alpha1.Target{
		ConnectorRef: hibernatorv1alpha1.ConnectorRef{Kind: "K8SCluster", Name: "eks-direct"},
	}, connectors, ""))

	assert.Equal(t, "eu-west-1", proj.resolveTargetRegion("default", hibernatorv1alpha1.Target{
		ConnectorRef: hibernatorv1alpha1.ConnectorRef{Kind: "K8SCluster", Name: "eks-via-provider"},
	}, connectors, ""))

	assert.Equal(t, "us-west-2", proj.resolveTargetRegion("default", hibernatorv1alpha1.Target{
		ConnectorRef: hibernatorv1alpha1.ConnectorRef{Kind: "K8SCluster", Name: "eks-direct"},
	}, connectors, "us-west-2"))
}

func TestProjectPlan_AllUnmatchedSKUsNotCountedAsEstimated(t *testing.T) {
	pricer, err := NewEmbeddedAWSPricer("us-east-1")
	require.NoError(t, err)
	proj := NewProjector(pricer, newTestRegistry())

	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	capturedAt := metav1.NewTime(now)

	plan := &hibernatorv1alpha1.HibernatePlan{
		ObjectMeta: metav1.ObjectMeta{Name: "exotic", Namespace: "default"},
		Spec: hibernatorv1alpha1.HibernatePlanSpec{
			Schedule: hibernatorv1alpha1.Schedule{
				Timezone: "UTC",
				OffHours: []hibernatorv1alpha1.OffHourWindow{
					{Start: "20:00", End: "06:00", DaysOfWeek: []string{"MON", "TUE", "WED", "THU", "FRI"}},
				},
			},
			Targets: []hibernatorv1alpha1.Target{
				{Name: "gpu-box", Type: "ec2", ConnectorRef: hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "aws"}},
			},
		},
	}

	cm := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: restore.GetRestoreConfigMap("exotic"), Namespace: "default"},
		Data: map[string]string{
			"gpu-box.json": mustMarshalRestoreData(t, restore.Data{
				Target:     "gpu-box",
				Executor:   "ec2",
				IsLive:     false,
				CapturedAt: &capturedAt,
				State: map[string]any{
					"i-exotic": map[string]any{"instanceId": "i-exotic", "wasRunning": true, "instanceType": "p99.unknown"},
				},
			}),
		},
	}

	res := proj.ProjectPlan(plan, cm, ConnectorLookup{}, nil, now, "")
	assert.Equal(t, 0, res.EstimatedTargets)
	assert.Equal(t, 0.0, res.HourlySavingsUSD)
	require.Len(t, res.Targets, 1)
	assert.Equal(t, TargetStatusPartial, res.Targets[0].Status)
	assert.Contains(t, res.Targets[0].Note, "missing from rate card")
}
