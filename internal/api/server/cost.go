/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package server

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	hibernatorv1alpha1 "github.com/ardikabs/hibernator/api/v1alpha1"
	"github.com/ardikabs/hibernator/internal/api/auth"
	v1 "github.com/ardikabs/hibernator/internal/api/v1"
	"github.com/ardikabs/hibernator/internal/cost"
	"github.com/ardikabs/hibernator/internal/executor"
	"github.com/ardikabs/hibernator/internal/executor/ec2"
	"github.com/ardikabs/hibernator/internal/executor/eks"
	"github.com/ardikabs/hibernator/internal/executor/karpenter"
	"github.com/ardikabs/hibernator/internal/executor/noop"
	"github.com/ardikabs/hibernator/internal/executor/rds"
	"github.com/ardikabs/hibernator/internal/executor/workloadscaler"
	"github.com/ardikabs/hibernator/internal/restore"
	"github.com/ardikabs/hibernator/internal/wellknown"
)

func defaultCostExecutorRegistry() *executor.Registry {
	reg := executor.NewRegistry()
	reg.Register(ec2.New())
	reg.Register(rds.New())
	reg.Register(eks.New())
	reg.Register(karpenter.New())
	reg.Register(workloadscaler.New())
	reg.Register(noop.New())
	return reg
}

// GetPlanCostProjection computes a best-effort AWS On-Demand cost savings projection
// for a single HibernatePlan from its RestoreData, connectors, and schedule.
func (s *Server) GetPlanCostProjection(
	w http.ResponseWriter,
	r *http.Request,
	namespace string,
	name string,
	params v1.GetPlanCostProjectionParams,
) {
	ctx := r.Context()

	var plan hibernatorv1alpha1.HibernatePlan
	if err := s.client.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, &plan); err != nil {
		if apierrors.IsNotFound(err) {
			writeError(w, http.StatusNotFound, "not_found", "HibernatePlan not found", nil)
			return
		}
		writeError(w, http.StatusInternalServerError, "plan_get_failed", err.Error(), nil)
		return
	}

	var cm *corev1.ConfigMap
	var rawCM corev1.ConfigMap
	err := s.client.Get(ctx, types.NamespacedName{
		Namespace: namespace,
		Name:      restore.GetRestoreConfigMap(name),
	}, &rawCM)
	if err == nil {
		cm = &rawCM
	} else if !apierrors.IsNotFound(err) {
		writeError(w, http.StatusInternalServerError, "restore_get_failed", err.Error(), nil)
		return
	}

	connectors := s.loadPlanConnectors(ctx, &plan)

	var excList hibernatorv1alpha1.ScheduleExceptionList
	if err := s.client.List(ctx, &excList,
		client.InNamespace(namespace),
		client.MatchingLabels{wellknown.LabelPlan: name},
	); err != nil {
		s.log.V(1).Info("failed to list plan exceptions for cost projection", "plan", namespace+"/"+name, "error", err.Error())
	}

	now := s.clock.Now().UTC()
	_, schedExcs := summarizeActivePlanExceptions(&plan, excList.Items, now)

	regionOverride := ""
	if params.Region != nil {
		regionOverride = strings.TrimSpace(*params.Region)
	}

	proj := s.costProjector.ProjectPlan(&plan, cm, connectors, schedExcs, now, regionOverride)

	// Redact underlying cloud resource identifiers (e.g. EC2 instance IDs, RDS DB names)
	// unless the caller is explicitly authorized for restore:get on this plan (fail-closed).
	redactResourceKeys := true
	if principal, ok := auth.PrincipalFromContext(ctx); ok && s.enforcer != nil {
		if s.enforcer.Enforce(principal, auth.ResourceRestore, auth.ActionGet, namespace+"/"+name) {
			redactResourceKeys = false
		}
	}

	writeJSON(w, http.StatusOK, toV1PlanCostProjection(proj, redactResourceKeys))
}

func (s *Server) loadPlanConnectors(ctx context.Context, plan *hibernatorv1alpha1.HibernatePlan) cost.ConnectorLookup {
	lookup := cost.ConnectorLookup{
		CloudProviderRegions: make(map[string]string),
		K8SClusters:          make(map[string]cost.K8SClusterRegionRef),
	}
	loadCP := func(ns, name string) {
		if name == "" {
			return
		}
		key := ns + "/" + name
		if _, loaded := lookup.CloudProviderRegions[key]; loaded {
			return
		}
		var cp hibernatorv1alpha1.CloudProvider
		if err := s.client.Get(ctx, types.NamespacedName{Namespace: ns, Name: name}, &cp); err == nil {
			if cp.Spec.AWS != nil && cp.Spec.AWS.Region != "" {
				lookup.CloudProviderRegions[key] = cp.Spec.AWS.Region
			} else {
				lookup.CloudProviderRegions[key] = ""
			}
		}
	}

	for _, t := range plan.Spec.Targets {
		if t.ConnectorRef.Name == "" {
			continue
		}
		ns := t.ConnectorRef.Namespace
		if ns == "" {
			ns = plan.Namespace
		}
		switch t.ConnectorRef.Kind {
		case "CloudProvider":
			loadCP(ns, t.ConnectorRef.Name)
		case "K8SCluster":
			key := ns + "/" + t.ConnectorRef.Name
			if _, loaded := lookup.K8SClusters[key]; loaded {
				continue
			}
			var cluster hibernatorv1alpha1.K8SCluster
			if err := s.client.Get(ctx, types.NamespacedName{Namespace: ns, Name: t.ConnectorRef.Name}, &cluster); err == nil {
				ref := cost.K8SClusterRegionFromCRD(&cluster)
				lookup.K8SClusters[key] = ref
				if ref.ProviderRefName != "" {
					loadCP(ref.ProviderRefNamespace, ref.ProviderRefName)
				}
			}
		}
	}
	return lookup
}

// optFloat64 and optBool omit zero values so on-demand units serialize exactly
// as they did before the spot fields existed.
func optFloat64(v float64) *float64 {
	if v == 0 {
		return nil
	}
	return &v
}

func optBool(v bool) *bool {
	if !v {
		return nil
	}
	return &v
}

func toV1PlanCostProjection(proj cost.PlanProjection, redactResourceKeys bool) v1.PlanCostProjection {
	targets := make([]v1.TargetCostProjection, 0, len(proj.Targets))
	for _, t := range proj.Targets {
		var units []v1.CostUnitEstimate
		if len(t.Units) > 0 {
			units = make([]v1.CostUnitEstimate, 0, len(t.Units))
			for idx, u := range t.Units {
				var attrs map[string]string
				if len(u.Attributes) > 0 {
					attrs = make(map[string]string, len(u.Attributes))
					for k, val := range u.Attributes {
						attrs[k] = val
					}
				}
				resKey := u.ResourceKey
				if redactResourceKeys {
					resKey = fmt.Sprintf("resource-%d", idx+1)
				}
				units = append(units, v1.CostUnitEstimate{
					ResourceKey:    resKey,
					Service:        u.Service,
					Sku:            u.SKU,
					Quantity:       u.Quantity,
					UnitHourlyUSD:  u.UnitHourlyUSD,
					TotalHourlyUSD: u.TotalHourlyUSD,
					PriceSource:    v1.CostPriceSource(u.PriceSource),
					Matched:        u.Matched,
					Attributes:     attrs,

					SpotDiscountPct: optFloat64(u.SpotDiscountPct),
					SpotUnavailable: optBool(u.SpotUnavailable),
				})
			}
		}
		var connector *v1.ConnectorRef
		if t.Connector != nil {
			connector = &v1.ConnectorRef{
				Kind:      v1.ConnectorKind(t.Connector.Kind),
				Name:      t.Connector.Name,
				Namespace: optString(t.Connector.Namespace),
			}
		}
		targets = append(targets, v1.TargetCostProjection{
			Target:              t.Target,
			Connector:           connector,
			Executor:            t.Executor,
			Status:              v1.CostTargetStatus(t.Status),
			Region:              optString(t.Region),
			FallbackRegion:      optString(t.FallbackRegion),
			HourlySavingsUSD:    t.HourlySavingsUSD,
			ProjectedWeeklyUSD:  t.ProjectedWeeklyUSD,
			ProjectedMonthlyUSD: t.ProjectedMonthlyUSD,
			Units:               units,
			Note:                optString(t.Note),
		})
	}

	var cycle *v1.CostCycleProgress
	if proj.CurrentCycle != nil {
		cycle = &v1.CostCycleProgress{
			HibernatedSince:     proj.CurrentCycle.HibernatedSince,
			NextWakeUpAt:        proj.CurrentCycle.NextWakeUpAt,
			ElapsedHours:        proj.CurrentCycle.ElapsedHours,
			SavedSoFarUSD:       proj.CurrentCycle.SavedSoFarUSD,
			ProjectedCycleHours: proj.CurrentCycle.ProjectedCycleHours,
			ProjectedCycleUSD:   proj.CurrentCycle.ProjectedCycleUSD,
		}
	}

	return v1.PlanCostProjection{
		Currency:                 proj.Currency,
		RateCardVersion:          proj.RateCardVersion,
		DefaultRegion:            proj.DefaultRegion,
		AppliedRegionOverride:    optString(proj.AppliedRegionOverride),
		SupportedRegions:         proj.SupportedRegions,
		HourlySavingsUSD:         proj.HourlySavingsUSD,
		ProjectedWeeklyUSD:       proj.ProjectedWeeklyUSD,
		ProjectedMonthlyUSD:      proj.ProjectedMonthlyUSD,
		ScheduledOffHoursPerWeek: proj.ScheduledOffHoursPerWeek,
		CurrentCycle:             cycle,
		EstimatedTargets:         proj.EstimatedTargets,
		TotalTargets:             proj.TotalTargets,
		DataFreshness:            v1.CostDataFreshness(proj.DataFreshness),
		CapturedAt:               proj.CapturedAt,
		PricingData: v1.PricingData{
			Status:             v1.PricingDataStatus(proj.PricingData.Status),
			LoadingRegions:     proj.PricingData.LoadingRegions,
			UnavailableRegions: proj.PricingData.UnavailableRegions,
			FallbackRegion:     optString(proj.PricingData.FallbackRegion),
		},
		Targets: targets,
	}
}

func toV1PlanCostSummary(sum *cost.PlanSummary) *v1.PlanCostSummary {
	if sum == nil {
		return nil
	}
	return &v1.PlanCostSummary{
		HourlySavingsUSD:    sum.HourlySavingsUSD,
		ProjectedMonthlyUSD: sum.ProjectedMonthlyUSD,
		Region:              optString(sum.Region),
		EstimatedTargets:    sum.EstimatedTargets,
		TotalTargets:        sum.TotalTargets,
		DataFreshness:       v1.CostDataFreshness(sum.DataFreshness),
		PricingPartial:      optBool(sum.PricingPartial),
	}
}

func toV1FleetCostSummary(sum cost.FleetSummary) *v1.FleetCostSummary {
	return &v1.FleetCostSummary{
		Currency:            sum.Currency,
		HourlySavingsUSD:    sum.HourlySavingsUSD,
		ProjectedMonthlyUSD: sum.ProjectedMonthlyUSD,
		EstimatedPlans:      sum.EstimatedPlans,
		TotalPlans:          sum.TotalPlans,
		DefaultRegion:       sum.DefaultRegion,
		PricingPartial:      optBool(sum.PricingPartial),
	}
}

func roundCostFloat(v float64, decimals int) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	pow := math.Pow10(decimals)
	return math.Round(v*pow) / pow
}
