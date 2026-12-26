/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package cost

import (
	"encoding/json"
	"sort"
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

func TestResolveTargetRegion_K8SCluster(t *testing.T) {
	pricer := NewStaticPricer(RateCard{}, "us-east-1")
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

// spotFlagPricer returns fixed spot flags so the projector's pass-through can be
// checked without depending on any rate data's spot coverage.
type spotFlagPricer struct {
	Pricer
	result PriceResult
}

func (f spotFlagPricer) PriceUnit(executor.CostUnit, string) PriceResult { return f.result }

func TestProjectTarget_SpotFieldsPropagate(t *testing.T) {
	base := NewStaticPricer(RateCard{}, "us-east-1")

	cases := []struct {
		name        string
		result      PriceResult
		wantPct     float64
		wantMissing bool
	}{
		{
			name:    "discount applied",
			result:  PriceResult{HourlyUSD: 0.04, Matched: true, Source: PriceSourceExactRegion, SpotDiscountPct: 59},
			wantPct: 59,
		},
		{
			name:        "advisor entry missing",
			result:      PriceResult{HourlyUSD: 0.096, Matched: true, Source: PriceSourceExactRegion, SpotUnavailable: true},
			wantMissing: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			proj := NewProjector(spotFlagPricer{Pricer: base, result: tc.result}, newTestRegistry())
			capturedAt := metav1.NewTime(time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC))
			target := hibernatorv1alpha1.Target{
				Name:         "workers",
				Type:         "ec2",
				ConnectorRef: hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "aws"},
			}
			cm := &corev1.ConfigMap{
				ObjectMeta: metav1.ObjectMeta{Name: restore.GetRestoreConfigMap("p"), Namespace: "default"},
				Data: map[string]string{
					"workers.json": mustMarshalRestoreData(t, restore.Data{
						Target:     "workers",
						Executor:   "ec2",
						CapturedAt: &capturedAt,
						State: map[string]any{
							"i-1": map[string]any{"instanceId": "i-1", "wasRunning": true, "instanceType": "m6i.large"},
						},
					}),
				},
			}

			tp, _, _ := proj.projectTarget("default", target, cm, ConnectorLookup{}, "")
			require.Len(t, tp.Units, 1)
			assert.Equal(t, tc.wantPct, tp.Units[0].SpotDiscountPct)
			assert.Equal(t, tc.wantMissing, tp.Units[0].SpotUnavailable)
		})
	}
}

func TestResolveRegion_PrecedenceMatchesProjector(t *testing.T) {
	pricer := NewStaticPricer(RateCard{}, "us-east-1")
	proj := NewProjector(pricer, newTestRegistry())

	connectors := ConnectorLookup{
		CloudProviderRegions: map[string]string{
			"default/aws-sg": "ap-southeast-1",
			"infra/aws-eu":   "eu-west-1",
			"default/no-reg": "",
		},
		K8SClusters: map[string]K8SClusterRegionRef{
			"default/eks-direct": {Region: "ap-northeast-1"},
			"default/eks-via":    {ProviderRefName: "aws-eu", ProviderRefNamespace: "infra"},
			"default/eks-bare":   {},
		},
	}
	target := func(kind, name, ns string) hibernatorv1alpha1.Target {
		return hibernatorv1alpha1.Target{ConnectorRef: hibernatorv1alpha1.ConnectorRef{Kind: kind, Name: name, Namespace: ns}}
	}

	cases := []struct {
		name     string
		target   hibernatorv1alpha1.Target
		override string
		want     string
	}{
		{"override wins over connector", target("CloudProvider", "aws-sg", ""), "us-west-2", "us-west-2"},
		{"cloudprovider region", target("CloudProvider", "aws-sg", ""), "", "ap-southeast-1"},
		{"cloudprovider explicit namespace", target("CloudProvider", "aws-eu", "infra"), "", "eu-west-1"},
		{"cloudprovider without region uses default", target("CloudProvider", "no-reg", ""), "", "us-east-1"},
		{"unknown connector uses default", target("CloudProvider", "missing", ""), "", "us-east-1"},
		{"k8scluster direct region", target("K8SCluster", "eks-direct", ""), "", "ap-northeast-1"},
		{"k8scluster via providerRef", target("K8SCluster", "eks-via", ""), "", "eu-west-1"},
		{"k8scluster without region uses default", target("K8SCluster", "eks-bare", ""), "", "us-east-1"},
		{"unknown kind uses default", target("Other", "x", ""), "", "us-east-1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ResolveRegion("default", tc.target, connectors, tc.override, "us-east-1")
			assert.Equal(t, tc.want, got)
			assert.Equal(t, got, proj.resolveTargetRegion("default", tc.target, connectors, tc.override),
				"the exported function and the projector method must agree")
		})
	}

	assert.Equal(t, "eu-central-1", ResolveRegion("default", target("Other", "x", ""), connectors, "", "eu-central-1"),
		"the default region is a parameter, not the projector's")
}

// regionStatusPricer answers per requested region so a test can make one
// region ready, another loading and a third unavailable in the same plan.
type regionStatusPricer struct {
	Pricer
	byRegion map[string]PriceResult
}

func (f regionStatusPricer) PriceUnit(_ executor.CostUnit, region string) PriceResult {
	return f.byRegion[region]
}

func pricingDataPlan(t *testing.T, targets map[string]string) (*hibernatorv1alpha1.HibernatePlan, *corev1.ConfigMap, ConnectorLookup) {
	t.Helper()
	capturedAt := metav1.NewTime(time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC))
	plan := &hibernatorv1alpha1.HibernatePlan{
		ObjectMeta: metav1.ObjectMeta{Name: "p", Namespace: "default"},
		Spec: hibernatorv1alpha1.HibernatePlanSpec{
			Schedule: hibernatorv1alpha1.Schedule{
				Timezone: "UTC",
				OffHours: []hibernatorv1alpha1.OffHourWindow{
					{Start: "20:00", End: "06:00", DaysOfWeek: []string{"MON", "TUE", "WED", "THU", "FRI"}},
				},
			},
		},
	}
	cm := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: restore.GetRestoreConfigMap("p"), Namespace: "default"},
		Data:       map[string]string{},
	}
	lookup := ConnectorLookup{CloudProviderRegions: map[string]string{}}
	// Sorted so target order, and therefore assertions, are deterministic.
	names := make([]string, 0, len(targets))
	for name := range targets {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		lookup.CloudProviderRegions["default/cp-"+name] = targets[name]
		plan.Spec.Targets = append(plan.Spec.Targets, hibernatorv1alpha1.Target{
			Name:         name,
			Type:         "ec2",
			ConnectorRef: hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "cp-" + name},
		})
		cm.Data[name+".json"] = mustMarshalRestoreData(t, restore.Data{
			Target:     name,
			Executor:   "ec2",
			CapturedAt: &capturedAt,
			State: map[string]any{
				"i-" + name: map[string]any{"instanceId": "i-" + name, "wasRunning": true, "instanceType": "m6i.large"},
			},
		})
	}
	return plan, cm, lookup
}

func TestProjectPlan_PricingData(t *testing.T) {
	base := NewStaticPricer(RateCard{}, "us-east-1")

	ready := PriceResult{HourlyUSD: 0.10, Matched: true, Source: PriceSourceExactRegion}
	loading := PriceResult{
		HourlyUSD: 0.20, Matched: true, Source: PriceSourceDefaultFallback,
		ResolvedRegion: "us-east-1", FallbackRegion: "us-east-1", RegionDataStatus: PricingStatusLoading,
	}
	unavailable := loading
	unavailable.RegionDataStatus = PricingStatusUnavailable
	nothingLoaded := PriceResult{Source: PriceSourceUnknown, RegionDataStatus: PricingStatusLoading}

	cases := []struct {
		name            string
		targets         map[string]string // target name -> requested region
		results         map[string]PriceResult
		wantStatus      PricingStatus
		wantLoading     []string
		wantUnavailable []string
		wantFallback    string
		wantHourly      float64
	}{
		{
			name:       "all ready",
			targets:    map[string]string{"a": "eu-west-1", "b": "ap-southeast-1"},
			results:    map[string]PriceResult{"eu-west-1": ready, "ap-southeast-1": ready},
			wantStatus: PricingStatusReady,
			wantHourly: 0.20,
		},
		{
			name:         "one region loading names the requested region, not the fallback",
			targets:      map[string]string{"a": "eu-west-1", "b": "us-east-1"},
			results:      map[string]PriceResult{"eu-west-1": loading, "us-east-1": ready},
			wantStatus:   PricingStatusLoading,
			wantLoading:  []string{"eu-west-1"},
			wantFallback: "us-east-1",
			wantHourly:   0.30,
		},
		{
			name:            "unavailable wins over loading and both lists are filled",
			targets:         map[string]string{"a": "eu-west-1", "b": "ap-southeast-1", "c": "us-east-1"},
			results:         map[string]PriceResult{"eu-west-1": loading, "ap-southeast-1": unavailable, "us-east-1": ready},
			wantStatus:      PricingStatusUnavailable,
			wantLoading:     []string{"eu-west-1"},
			wantUnavailable: []string{"ap-southeast-1"},
			wantFallback:    "us-east-1",
			wantHourly:      0.50,
		},
		{
			name:         "regions are unique and sorted",
			targets:      map[string]string{"a": "eu-west-1", "b": "ap-southeast-1", "c": "eu-west-1"},
			results:      map[string]PriceResult{"eu-west-1": loading, "ap-southeast-1": loading},
			wantStatus:   PricingStatusLoading,
			wantLoading:  []string{"ap-southeast-1", "eu-west-1"},
			wantFallback: "us-east-1",
			wantHourly:   0.60,
		},
		{
			name:        "nothing loaded: no fallback region and no priced amount",
			targets:     map[string]string{"a": "eu-west-1"},
			results:     map[string]PriceResult{"eu-west-1": nothingLoaded},
			wantStatus:  PricingStatusLoading,
			wantLoading: []string{"eu-west-1"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			plan, cm, lookup := pricingDataPlan(t, tc.targets)
			p := NewProjector(regionStatusPricer{Pricer: base, byRegion: tc.results}, newTestRegistry())
			now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)

			res := p.ProjectPlan(plan, cm, lookup, nil, now, "")

			assert.Equal(t, tc.wantStatus, res.PricingData.Status)
			assert.Equal(t, tc.wantLoading, res.PricingData.LoadingRegions)
			assert.Equal(t, tc.wantUnavailable, res.PricingData.UnavailableRegions)
			assert.Equal(t, tc.wantFallback, res.PricingData.FallbackRegion)
			// Fallback-priced amounts stay in the totals; the UI marks them.
			assert.InDelta(t, tc.wantHourly, res.HourlySavingsUSD, 1e-9)

			sum := SummarizePlan(res)
			require.NotNil(t, sum)
			assert.Equal(t, tc.wantStatus != PricingStatusReady, sum.PricingPartial)
			live := p.ProjectPlanSummary(plan, cm, lookup, now)
			require.NotNil(t, live)
			assert.Equal(t, sum, live)
		})
	}
}

func TestProjectPlan_PricingDataReadyWithoutTargets(t *testing.T) {
	base := NewStaticPricer(RateCard{}, "us-east-1")
	p := NewProjector(base, newTestRegistry())

	res := p.ProjectPlan(&hibernatorv1alpha1.HibernatePlan{}, nil, ConnectorLookup{}, nil, time.Now(), "")
	assert.Equal(t, PricingStatusReady, res.PricingData.Status)
	assert.Empty(t, res.PricingData.LoadingRegions)

	nilPlan := p.ProjectPlan(nil, nil, ConnectorLookup{}, nil, time.Now(), "")
	assert.Equal(t, PricingStatusReady, nilPlan.PricingData.Status)
}

func TestProjectProgress(t *testing.T) {
	base := NewStaticPricer(RateCard{}, "us-east-1")
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	ready10 := PriceResult{HourlyUSD: 0.10, Matched: true, Source: PriceSourceExactRegion}
	ready20 := PriceResult{HourlyUSD: 0.20, Matched: true, Source: PriceSourceExactRegion}
	loading := PriceResult{
		HourlyUSD: 0.10, Matched: true, Source: PriceSourceDefaultFallback,
		ResolvedRegion: "us-east-1", FallbackRegion: "us-east-1", RegionDataStatus: PricingStatusLoading,
	}

	plan, cm, lookup := pricingDataPlan(t, map[string]string{
		"a": "us-east-1",
		"b": "eu-west-1",
	})
	p := NewProjector(regionStatusPricer{
		Pricer: base,
		byRegion: map[string]PriceResult{
			"us-east-1": ready10,
			"eu-west-1": ready20,
		},
	}, newTestRegistry())

	// 0 completed -> nil
	assert.Nil(t, p.ProjectProgress(plan, cm, lookup, map[string]struct{}{}, now))

	// nil plan / empty targets -> nil
	assert.Nil(t, p.ProjectProgress(nil, cm, lookup, nil, now))
	assert.Nil(t, p.ProjectProgress(&hibernatorv1alpha1.HibernatePlan{}, cm, lookup, nil, now))

	// 1 of 2 completed -> progressive accumulation
	one := p.ProjectProgress(plan, cm, lookup, map[string]struct{}{"a": {}}, now)
	require.NotNil(t, one)
	assert.Equal(t, OperationCostKindProjection, one.Kind)
	assert.Equal(t, "USD", one.Currency)
	assert.Equal(t, 0.10, one.HourlySavingsUSD)
	assert.Equal(t, 1, one.CompletedTargets)
	assert.Equal(t, 1, one.EstimatedTargets)
	assert.Equal(t, 2, one.TotalTargets)
	assert.False(t, one.Partial)
	weeklyOffHours := computeScheduledOffHoursPerWeek(plan.Spec.Schedule, now)
	assert.Greater(t, weeklyOffHours, 0.0)
	assert.Equal(t, RoundFloat(0.10*weeklyOffHours, 2), one.ProjectedWeeklyUSD)
	assert.Equal(t, RoundFloat(0.10*weeklyOffHours*(daysPerMonth/7.0), 2), one.ProjectedMonthlyUSD)
	assert.Len(t, one.Targets, 1)
	assert.Equal(t, TargetCostSummary{
		Target:              "a",
		Status:              TargetStatusEstimated,
		HourlySavingsUSD:    0.10,
		ProjectedMonthlyUSD: RoundFloat(0.10*weeklyOffHours*(daysPerMonth/7.0), 2),
	}, one.Targets["a"])
	assert.NotContains(t, one.Targets, "b")

	// all completed
	both := p.ProjectProgress(plan, cm, lookup, map[string]struct{}{"a": {}, "b": {}}, now)
	require.NotNil(t, both)
	assert.Equal(t, 0.30, both.HourlySavingsUSD)
	assert.Equal(t, 2, both.CompletedTargets)
	assert.Equal(t, 2, both.EstimatedTargets)
	assert.Equal(t, 2, both.TotalTargets)
	assert.False(t, both.Partial)
	assert.Len(t, both.Targets, 2)
	assert.Equal(t, TargetCostSummary{
		Target:              "a",
		Status:              TargetStatusEstimated,
		HourlySavingsUSD:    0.10,
		ProjectedMonthlyUSD: RoundFloat(0.10*weeklyOffHours*(daysPerMonth/7.0), 2),
	}, both.Targets["a"])
	assert.Equal(t, TargetCostSummary{
		Target:              "b",
		Status:              TargetStatusEstimated,
		HourlySavingsUSD:    0.20,
		ProjectedMonthlyUSD: RoundFloat(0.20*weeklyOffHours*(daysPerMonth/7.0), 2),
	}, both.Targets["b"])

	// nil completedTargets includes all targets
	allNil := p.ProjectProgress(plan, cm, lookup, nil, now)
	require.NotNil(t, allNil)
	assert.Equal(t, both, allNil)

	// missing restore ConfigMap -> nil
	assert.Nil(t, p.ProjectProgress(plan, nil, lookup, nil, now))

	// unsupported target mix -> Partial: true
	planMix := plan.DeepCopy()
	planMix.Spec.Targets = append(planMix.Spec.Targets, hibernatorv1alpha1.Target{
		Name:         "c",
		Type:         "noop",
		ConnectorRef: hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "cp-a"},
	})
	mix := p.ProjectProgress(planMix, cm, lookup, map[string]struct{}{"a": {}, "c": {}}, now)
	require.NotNil(t, mix)
	assert.Equal(t, 0.10, mix.HourlySavingsUSD)
	assert.Equal(t, 2, mix.CompletedTargets)
	assert.Equal(t, 1, mix.EstimatedTargets)
	assert.Equal(t, 3, mix.TotalTargets)
	assert.True(t, mix.Partial)
	assert.Len(t, mix.Targets, 2)
	assert.Equal(t, TargetCostSummary{
		Target:              "a",
		Status:              TargetStatusEstimated,
		HourlySavingsUSD:    0.10,
		ProjectedMonthlyUSD: RoundFloat(0.10*weeklyOffHours*(daysPerMonth/7.0), 2),
	}, mix.Targets["a"])
	assert.Equal(t, TargetCostSummary{
		Target:              "c",
		Status:              TargetStatusUnsupported,
		HourlySavingsUSD:    0,
		ProjectedMonthlyUSD: 0,
	}, mix.Targets["c"])
	assert.NotContains(t, mix.Targets, "b")

	// loading pricing data -> Partial: true
	pLoading := NewProjector(regionStatusPricer{
		Pricer: base,
		byRegion: map[string]PriceResult{
			"us-east-1": loading,
			"eu-west-1": ready20,
		},
	}, newTestRegistry())
	loadSum := pLoading.ProjectProgress(plan, cm, lookup, map[string]struct{}{"a": {}}, now)
	require.NotNil(t, loadSum)
	assert.True(t, loadSum.Partial)
}

func TestProjectCycleRealization(t *testing.T) {
	base := NewStaticPricer(RateCard{}, "us-east-1")
	now := time.Date(2026, 12, 14, 18, 0, 0, 0, time.UTC)
	ready := PriceResult{HourlyUSD: 0.50, Matched: true, Source: PriceSourceExactRegion}

	plan, cm, lookup := pricingDataPlan(t, map[string]string{
		"a": "us-east-1",
	})
	p := NewProjector(regionStatusPricer{
		Pricer:   base,
		byRegion: map[string]PriceResult{"us-east-1": ready},
	}, newTestRegistry())

	shutStart := metav1.NewTime(time.Date(2026, 12, 14, 6, 0, 0, 0, time.UTC))
	shutEnd := metav1.NewTime(time.Date(2026, 12, 14, 6, 30, 0, 0, time.UTC))
	wakeStart := metav1.NewTime(time.Date(2026, 12, 14, 16, 30, 0, 0, time.UTC))
	wakeEnd := metav1.NewTime(time.Date(2026, 12, 14, 17, 0, 0, 0, time.UTC))

	// missing history / ShutdownExecution -> nil
	assert.Nil(t, p.ProjectCycleRealization(plan, cm, lookup, "c1", now))
	planNoShut := plan.DeepCopy()
	planNoShut.Status.ExecutionHistory = []hibernatorv1alpha1.ExecutionCycle{{CycleID: "c1"}}
	assert.Nil(t, p.ProjectCycleRealization(planNoShut, cm, lookup, "c1", now))

	// nil plan / no restore data -> nil
	assert.Nil(t, p.ProjectCycleRealization(nil, cm, lookup, "c1", now))
	assert.Nil(t, p.ProjectCycleRealization(plan, nil, lookup, "c1", now))

	// normal ShutdownEnd -> WakeupStart (10.0 hours)
	planNormal := plan.DeepCopy()
	planNormal.Status.ExecutionHistory = []hibernatorv1alpha1.ExecutionCycle{
		{
			CycleID: "c1",
			ShutdownExecution: &hibernatorv1alpha1.ExecutionOperationSummary{
				Operation: hibernatorv1alpha1.OperationHibernate,
				StartTime: shutStart,
				EndTime:   &shutEnd,
			},
			WakeupExecution: &hibernatorv1alpha1.ExecutionOperationSummary{
				Operation: hibernatorv1alpha1.OperationWakeUp,
				StartTime: wakeStart,
				EndTime:   &wakeEnd,
			},
		},
	}
	res := p.ProjectCycleRealization(planNormal, cm, lookup, "c1", now)
	require.NotNil(t, res)
	assert.Equal(t, OperationCostKindRealization, res.Kind)
	assert.Equal(t, "USD", res.Currency)
	assert.Equal(t, 0.50, res.HourlySavingsUSD)
	assert.Equal(t, 1, res.EstimatedTargets)
	assert.Equal(t, 1, res.TotalTargets)
	assert.Equal(t, 10.0, res.HibernatedHours)
	assert.Equal(t, 5.0, res.RealizedSavingsUSD)
	assert.False(t, res.Partial)
	assert.Len(t, res.Targets, 1)
	assert.Equal(t, TargetCostSummary{
		Target:             "a",
		Status:             TargetStatusEstimated,
		HourlySavingsUSD:   0.50,
		RealizedSavingsUSD: 5.0,
	}, res.Targets["a"])

	// empty cycleID selects latest entry
	resLatest := p.ProjectCycleRealization(planNormal, cm, lookup, "", now)
	assert.Equal(t, res, resLatest)

	// unknown cycleID -> nil
	assert.Nil(t, p.ProjectCycleRealization(planNormal, cm, lookup, "missing", now))

	// fallback to ShutdownStart and now (18:00 - 06:00 = 12.0 hours)
	planFallback := plan.DeepCopy()
	planFallback.Status.ExecutionHistory = []hibernatorv1alpha1.ExecutionCycle{
		{
			CycleID: "c2",
			ShutdownExecution: &hibernatorv1alpha1.ExecutionOperationSummary{
				Operation: hibernatorv1alpha1.OperationHibernate,
				StartTime: shutStart,
			},
		},
	}
	resFB := p.ProjectCycleRealization(planFallback, cm, lookup, "c2", now)
	require.NotNil(t, resFB)
	assert.Equal(t, 12.0, resFB.HibernatedHours)
	assert.Equal(t, 6.0, resFB.RealizedSavingsUSD)

	// negative duration clamped to 0
	earlyNow := time.Date(2026, 12, 14, 5, 0, 0, 0, time.UTC)
	resClamp := p.ProjectCycleRealization(planFallback, cm, lookup, "c2", earlyNow)
	require.NotNil(t, resClamp)
	assert.Equal(t, 0.0, resClamp.HibernatedHours)
	assert.Equal(t, 0.0, resClamp.RealizedSavingsUSD)

	// partial flag when unsupported target is present
	planPartial := planNormal.DeepCopy()
	planPartial.Spec.Targets = append(planPartial.Spec.Targets, hibernatorv1alpha1.Target{
		Name:         "u",
		Type:         "noop",
		ConnectorRef: hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "cp-a"},
	})
	resPartial := p.ProjectCycleRealization(planPartial, cm, lookup, "c1", now)
	require.NotNil(t, resPartial)
	assert.True(t, resPartial.Partial)
	assert.Equal(t, 1, resPartial.EstimatedTargets)
	assert.Equal(t, 2, resPartial.TotalTargets)
	assert.Len(t, resPartial.Targets, 2)
	assert.Equal(t, TargetCostSummary{
		Target:             "a",
		Status:             TargetStatusEstimated,
		HourlySavingsUSD:   0.50,
		RealizedSavingsUSD: 5.0,
	}, resPartial.Targets["a"])
	assert.Equal(t, TargetCostSummary{
		Target:             "u",
		Status:             TargetStatusUnsupported,
		HourlySavingsUSD:   0,
		RealizedSavingsUSD: 0,
	}, resPartial.Targets["u"])
}
