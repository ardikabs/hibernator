/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

// These tests live in the external package because the pricing fixture imports
// package cost; an in-package test could not import it without a cycle.
package cost_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	hibernatorv1alpha1 "github.com/ardikabs/hibernator/api/v1alpha1"
	"github.com/ardikabs/hibernator/internal/cost"
	"github.com/ardikabs/hibernator/internal/cost/catalog"
	"github.com/ardikabs/hibernator/internal/cost/costtest"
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
	proj := cost.NewProjector(costtest.FixturePricer(t, "ap-southeast-1"), newTestRegistry())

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

	connectors := cost.ConnectorLookup{
		CloudProviderRegions: map[string]string{
			"default/aws-sg": "ap-southeast-1",
		},
	}

	// Hibernated + connector region ap-southeast-1 (fixture: 1.2x us-east-1 prices)
	res := proj.ProjectPlan(plan, cm, connectors, nil, now, "")
	assert.Equal(t, 3, res.TotalTargets)
	assert.Equal(t, 2, res.EstimatedTargets)
	assert.Equal(t, cost.DataFreshnessLive, res.DataFreshness)
	// Friday 20:00 -> Monday 06:00 stays hibernated across the weekend in Hibernator's scheduler:
	// Mon-Thu (4 * 10h) + Fri 20:00 -> Mon 06:00 (58h) = 98h/week.
	assert.InDelta(t, 98.0, res.ScheduledOffHoursPerWeek, 0.1)

	// Fixture ap-southeast-1: m6i.large 0.12, postgres multi-AZ db.r6g.large 0.25 * 1.2 * 2 = 0.60.
	// 2 * 0.12 + 0.60 = 0.84 / hr
	assert.InDelta(t, 0.84, res.HourlySavingsUSD, 0.001)
	// 0.84 * 98h/week * 30/7 = 352.8
	assert.InDelta(t, 352.8, res.ProjectedMonthlyUSD, 0.5)

	// Current cycle populated while Hibernated + live (Friday 20:00 -> Monday 06:00 = 58h)
	require.NotNil(t, res.CurrentCycle)
	assert.InDelta(t, 2.0, res.CurrentCycle.ElapsedHours, 0.01)
	assert.InDelta(t, 0.84*2.0, res.CurrentCycle.SavedSoFarUSD, 0.02)
	require.NotNil(t, res.CurrentCycle.ProjectedCycleHours)
	assert.InDelta(t, 58.0, *res.CurrentCycle.ProjectedCycleHours, 0.1)

	// WorkloadScaler target reported as unsupported
	assert.Equal(t, cost.TargetStatusUnsupported, res.Targets[2].Status)

	// Connector reference is exposed for every target, with the namespace defaulted to the plan's.
	require.NotNil(t, res.Targets[0].Connector)
	assert.Equal(t, cost.ConnectorRef{Kind: "CloudProvider", Name: "aws-sg", Namespace: "default"}, *res.Targets[0].Connector)
	require.NotNil(t, res.Targets[2].Connector)
	assert.Equal(t, cost.ConnectorRef{Kind: "K8SCluster", Name: "staging-eks", Namespace: "default"}, *res.Targets[2].Connector)

	// Region override to us-east-1 recalculates immediately (fixture: m6i.large 0.10, postgres multi-AZ 0.25 * 2)
	resUS := proj.ProjectPlan(plan, cm, connectors, nil, now, "us-east-1")
	assert.Equal(t, "us-east-1", resUS.AppliedRegionOverride)
	assert.InDelta(t, 2*0.10+0.25*2, resUS.HourlySavingsUSD, 0.001)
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
	assert.Equal(t, cost.DataFreshnessLastCaptured, resActive.DataFreshness)
	assert.Nil(t, resActive.CurrentCycle)
	assert.Equal(t, 1, resActive.EstimatedTargets)
	assert.Equal(t, cost.TargetStatusEstimated, resActive.Targets[0].Status)
	assert.Equal(t, cost.TargetStatusNoData, resActive.Targets[1].Status)
	assert.InDelta(t, 0.12, resActive.HourlySavingsUSD, 0.001)
}

func TestProjectPlan_AllUnmatchedSKUsNotCountedAsEstimated(t *testing.T) {
	proj := cost.NewProjector(costtest.FixturePricer(t), newTestRegistry())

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

	res := proj.ProjectPlan(plan, cm, cost.ConnectorLookup{}, nil, now, "")
	assert.Equal(t, 0, res.EstimatedTargets)
	assert.Equal(t, 0.0, res.HourlySavingsUSD)
	require.Len(t, res.Targets, 1)
	assert.Equal(t, cost.TargetStatusPartial, res.Targets[0].Status)
	assert.Contains(t, res.Targets[0].Note, "missing from rate card")
}

func TestPricingData_NothingLoadedHasNoEstimate(t *testing.T) {
	// A catalog that has loaded no region at all: units cannot even be priced
	// from the default region, so the plan must say "loading" and show no amount.
	proj := cost.NewProjector(catalog.NewCatalog("us-east-1"), newTestRegistry())

	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	capturedAt := metav1.NewTime(now)
	plan := &hibernatorv1alpha1.HibernatePlan{
		ObjectMeta: metav1.ObjectMeta{Name: "fresh", Namespace: "default"},
		Spec: hibernatorv1alpha1.HibernatePlanSpec{
			Schedule: hibernatorv1alpha1.Schedule{
				Timezone: "UTC",
				OffHours: []hibernatorv1alpha1.OffHourWindow{
					{Start: "20:00", End: "06:00", DaysOfWeek: []string{"MON", "TUE", "WED", "THU", "FRI"}},
				},
			},
			Targets: []hibernatorv1alpha1.Target{
				{Name: "app-ec2", Type: "ec2", ConnectorRef: hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "aws-eu"}},
			},
		},
	}
	cm := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: restore.GetRestoreConfigMap("fresh"), Namespace: "default"},
		Data: map[string]string{
			"app-ec2.json": mustMarshalRestoreData(t, restore.Data{
				Target:     "app-ec2",
				Executor:   "ec2",
				CapturedAt: &capturedAt,
				State: map[string]any{
					"i-1": map[string]any{"instanceId": "i-1", "wasRunning": true, "instanceType": "m6i.large"},
				},
			}),
		},
	}
	connectors := cost.ConnectorLookup{CloudProviderRegions: map[string]string{"default/aws-eu": "eu-west-1"}}

	res := proj.ProjectPlan(plan, cm, connectors, nil, now, "")

	assert.Equal(t, cost.PricingStatusLoading, res.PricingData.Status)
	assert.Equal(t, []string{"eu-west-1"}, res.PricingData.LoadingRegions)
	assert.Empty(t, res.PricingData.FallbackRegion)
	assert.Equal(t, 0, res.EstimatedTargets)
	assert.Zero(t, res.HourlySavingsUSD)
	assert.Zero(t, res.ProjectedMonthlyUSD)
	assert.Empty(t, res.SupportedRegions)

	sum := cost.SummarizePlan(res)
	require.NotNil(t, sum)
	assert.True(t, sum.PricingPartial)
}
