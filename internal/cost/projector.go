/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package cost

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/clock"

	hibernatorv1alpha1 "github.com/ardikabs/hibernator/api/v1alpha1"
	"github.com/ardikabs/hibernator/internal/executor"
	"github.com/ardikabs/hibernator/internal/restore"
	"github.com/ardikabs/hibernator/internal/scheduler"
)

// TargetStatus classifies cost-projection coverage for a single HibernatePlan target.
type TargetStatus string

const (
	TargetStatusEstimated   TargetStatus = "estimated"
	TargetStatusPartial     TargetStatus = "partial"
	TargetStatusNoData      TargetStatus = "no_data"
	TargetStatusUnsupported TargetStatus = "unsupported"
)

// DataFreshness describes how recent the RestoreData backing a plan projection is.
type DataFreshness string

const (
	DataFreshnessLive         DataFreshness = "live"
	DataFreshnessLastCaptured DataFreshness = "last_captured"
	DataFreshnessNone         DataFreshness = "none"
)

const daysPerMonth = 30.0

// Pricing data states reported on PlanProjection. The loading and unavailable
// values equal PriceResult.RegionDataStatus so the pricer's word passes through.
const (
	PricingStatusReady       = "ready"
	PricingStatusLoading     = "loading"
	PricingStatusUnavailable = "unavailable"
)

// PricingData tells the caller whether the plan's regions were priced from their
// own rate data. Region lists hold the regions the plan REQUESTED, not the
// region a unit was priced from: on fallback that is the default region and
// would name the wrong one.
type PricingData struct {
	Status             string   `json:"status"`
	LoadingRegions     []string `json:"loadingRegions,omitempty"`
	UnavailableRegions []string `json:"unavailableRegions,omitempty"`
	// FallbackRegion is the region standing in for the missing ones; empty when
	// nothing could be priced at all.
	FallbackRegion string `json:"fallbackRegion,omitempty"`
}

// UnitEstimate is one priced (or unpriced) billable unit inside a target.
type UnitEstimate struct {
	ResourceKey    string            `json:"resourceKey"`
	Service        string            `json:"service"`
	SKU            string            `json:"sku"`
	Quantity       int               `json:"quantity"`
	UnitHourlyUSD  float64           `json:"unitHourlyUSD"`
	TotalHourlyUSD float64           `json:"totalHourlyUSD"`
	PriceSource    PriceSource       `json:"priceSource"`
	Matched        bool              `json:"matched"`
	Attributes     map[string]string `json:"attributes,omitempty"`

	// SpotDiscountPct is the Spot Advisor discount (0-100) already applied to
	// UnitHourlyUSD; zero for on-demand units.
	SpotDiscountPct float64 `json:"spotDiscountPct,omitempty"`

	// SpotUnavailable marks a Spot unit priced at the on-demand rate because the
	// advisor had no entry, so the figure is an upper bound.
	SpotUnavailable bool `json:"spotUnavailable,omitempty"`
}

// ConnectorRef identifies the connector a target is bound to. Namespace is always
// resolved (defaults to the plan namespace when the target omits it).
type ConnectorRef struct {
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	Namespace string `json:"namespace"`
}

// TargetProjection is the best-effort projection for a single target in a HibernatePlan.
type TargetProjection struct {
	Target              string         `json:"target"`
	Executor            string         `json:"executor"`
	Status              TargetStatus   `json:"status"`
	Region              string         `json:"region,omitempty"`
	FallbackRegion      string         `json:"fallbackRegion,omitempty"`
	Connector           *ConnectorRef  `json:"connector,omitempty"`
	HourlySavingsUSD    float64        `json:"hourlySavingsUSD"`
	ProjectedWeeklyUSD  float64        `json:"projectedWeeklyUSD"`
	ProjectedMonthlyUSD float64        `json:"projectedMonthlyUSD"`
	Units               []UnitEstimate `json:"units,omitempty"`
	Note                string         `json:"note,omitempty"`

	// regionData and regionDataFallback aggregate the units' RegionDataStatus
	// and fallback region for PricingData. Unexported so they never reach the
	// unit or target JSON.
	regionData         string
	regionDataFallback string
}

// CycleProgress describes live savings progress for an actively hibernated plan.
type CycleProgress struct {
	HibernatedSince     time.Time  `json:"hibernatedSince"`
	NextWakeUpAt        *time.Time `json:"nextWakeUpAt,omitempty"`
	ElapsedHours        float64    `json:"elapsedHours"`
	SavedSoFarUSD       float64    `json:"savedSoFarUSD"`
	ProjectedCycleHours *float64   `json:"projectedCycleHours,omitempty"`
	ProjectedCycleUSD   *float64   `json:"projectedCycleUSD,omitempty"`
}

// PlanProjection is the complete best-effort cost projection for one HibernatePlan.
type PlanProjection struct {
	Currency                 string             `json:"currency"`
	RateCardVersion          string             `json:"rateCardVersion"`
	DefaultRegion            string             `json:"defaultRegion"`
	AppliedRegionOverride    string             `json:"appliedRegionOverride,omitempty"`
	SupportedRegions         []string           `json:"supportedRegions"`
	HourlySavingsUSD         float64            `json:"hourlySavingsUSD"`
	ProjectedWeeklyUSD       float64            `json:"projectedWeeklyUSD"`
	ProjectedMonthlyUSD      float64            `json:"projectedMonthlyUSD"`
	ScheduledOffHoursPerWeek float64            `json:"scheduledOffHoursPerWeek"`
	CurrentCycle             *CycleProgress     `json:"currentCycle,omitempty"`
	EstimatedTargets         int                `json:"estimatedTargets"`
	TotalTargets             int                `json:"totalTargets"`
	DataFreshness            DataFreshness      `json:"dataFreshness"`
	CapturedAt               *time.Time         `json:"capturedAt,omitempty"`
	PricingData              PricingData        `json:"pricingData"`
	Targets                  []TargetProjection `json:"targets"`
}

// FleetSummary aggregates projected savings opportunity across authorized plans.
type FleetSummary struct {
	Currency            string  `json:"currency"`
	HourlySavingsUSD    float64 `json:"hourlySavingsUSD"`
	ProjectedMonthlyUSD float64 `json:"projectedMonthlyUSD"`
	EstimatedPlans      int     `json:"estimatedPlans"`
	TotalPlans          int     `json:"totalPlans"`
	DefaultRegion       string  `json:"defaultRegion"`

	// PricingPartial is true when any plan is priced from a fallback region or
	// not priced because its region data is not loaded yet.
	PricingPartial bool `json:"pricingPartial,omitempty"`
}

// PlanSummary is a compact per-plan summary suitable for Status Board rows.
type PlanSummary struct {
	HourlySavingsUSD    float64       `json:"hourlySavingsUSD"`
	ProjectedMonthlyUSD float64       `json:"projectedMonthlyUSD"`
	Region              string        `json:"region,omitempty"`
	EstimatedTargets    int           `json:"estimatedTargets"`
	TotalTargets        int           `json:"totalTargets"`
	DataFreshness       DataFreshness `json:"dataFreshness"`

	// PricingPartial is true when the plan's PricingData status is not ready.
	PricingPartial bool `json:"pricingPartial,omitempty"`
}

// K8SClusterRegionRef holds only the minimal region/provider fields needed from
// a K8SCluster to resolve target pricing regions without caching full K8s objects.
type K8SClusterRegionRef struct {
	Region               string `json:"region,omitempty"`
	ProviderRefNamespace string `json:"providerRefNamespace,omitempty"`
	ProviderRefName      string `json:"providerRefName,omitempty"`
}

// ConnectorLookup holds minimal connector region metadata indexed by
// "<namespace>/<name>" so the projector can resolve target regions without
// performing Kubernetes API calls or bloating view caches.
type ConnectorLookup struct {
	CloudProviderRegions map[string]string              `json:"cloudProviderRegions,omitempty"`
	K8SClusters          map[string]K8SClusterRegionRef `json:"k8sClusters,omitempty"`
}

// K8SClusterRegionFromCRD extracts a minimal K8SClusterRegionRef from a K8SCluster object.
func K8SClusterRegionFromCRD(cluster *hibernatorv1alpha1.K8SCluster) K8SClusterRegionRef {
	if cluster == nil {
		return K8SClusterRegionRef{}
	}
	var ref K8SClusterRegionRef
	if cluster.Spec.EKS != nil && cluster.Spec.EKS.Region != "" {
		ref.Region = cluster.Spec.EKS.Region
	} else if cluster.Spec.GKE != nil && cluster.Spec.GKE.Location != "" {
		ref.Region = cluster.Spec.GKE.Location
	}
	if cluster.Spec.ProviderRef != nil && cluster.Spec.ProviderRef.Name != "" {
		ref.ProviderRefName = cluster.Spec.ProviderRef.Name
		ref.ProviderRefNamespace = cluster.Spec.ProviderRef.Namespace
		if ref.ProviderRefNamespace == "" {
			ref.ProviderRefNamespace = cluster.Namespace
		}
	}
	return ref
}

// Projector computes stateless cost projections from RestoreData, connectors,
// and HibernatePlan schedules.
type Projector struct {
	pricer   Pricer
	registry *executor.Registry
}

// NewProjector constructs a Projector with the given Pricer and executor Registry.
func NewProjector(pricer Pricer, registry *executor.Registry) *Projector {
	return &Projector{
		pricer:   pricer,
		registry: registry,
	}
}

// Currency returns the underlying rate card currency code (e.g. "USD").
func (p *Projector) Currency() string { return p.pricer.Currency() }

// DefaultRegion returns the configured default pricing region (e.g. "us-east-1").
func (p *Projector) DefaultRegion() string { return p.pricer.DefaultRegion() }

// ProjectPlan computes a full best-effort cost projection for plan.
// Works in both Active (last captured snapshot) and Hibernated (live snapshot) phases.
func (p *Projector) ProjectPlan(
	plan *hibernatorv1alpha1.HibernatePlan,
	cm *corev1.ConfigMap,
	connectors ConnectorLookup,
	activeExceptions []*scheduler.Exception,
	now time.Time,
	regionOverride string,
) PlanProjection {
	proj := PlanProjection{
		Currency:              p.pricer.Currency(),
		RateCardVersion:       p.pricer.RateCardVersion(),
		DefaultRegion:         p.pricer.DefaultRegion(),
		AppliedRegionOverride: strings.TrimSpace(regionOverride),
		SupportedRegions:      p.pricer.SupportedRegions(),
		DataFreshness:         DataFreshnessNone,
		PricingData:           PricingData{Status: PricingStatusReady},
		Targets:               make([]TargetProjection, 0),
	}
	if plan == nil {
		return proj
	}

	proj.TotalTargets = len(plan.Spec.Targets)
	monthlyFactor := daysPerMonth / 7.0

	var (
		hasLive         bool
		hasLastCaptured bool
		latestCaptured  *time.Time
		totalHourly     float64
	)

	for _, target := range plan.Spec.Targets {
		tp, targetFreshness, targetCaptured := p.projectTarget(
			plan.Namespace,
			target,
			cm,
			connectors,
			proj.AppliedRegionOverride,
		)
		proj.Targets = append(proj.Targets, tp)

		// Only count a target as estimated when at least one unit matched the rate card
		// (HourlySavingsUSD > 0). Targets whose SKUs are all unknown report status="partial"
		// with $0 so they do not inflate EstimatedTargets or show a misleading "$0/mo" badge.
		if (tp.Status == TargetStatusEstimated || tp.Status == TargetStatusPartial) && tp.HourlySavingsUSD > 0 {
			proj.EstimatedTargets++
			totalHourly += tp.HourlySavingsUSD
		}
		switch targetFreshness {
		case DataFreshnessLive:
			hasLive = true
		case DataFreshnessLastCaptured:
			hasLastCaptured = true
		}
		if targetCaptured != nil && (latestCaptured == nil || targetCaptured.After(*latestCaptured)) {
			tCopy := *targetCaptured
			latestCaptured = &tCopy
		}
	}

	weeklyOffHours := computeScheduledOffHoursPerWeek(plan.Spec.Schedule, now)
	proj.ScheduledOffHoursPerWeek = roundFloat(weeklyOffHours, 2)
	for i := range proj.Targets {
		if proj.Targets[i].HourlySavingsUSD > 0 {
			proj.Targets[i].ProjectedWeeklyUSD = roundFloat(proj.Targets[i].HourlySavingsUSD*weeklyOffHours, 2)
			proj.Targets[i].ProjectedMonthlyUSD = roundFloat(proj.Targets[i].HourlySavingsUSD*weeklyOffHours*monthlyFactor, 2)
		}
	}

	switch {
	case hasLive:
		proj.DataFreshness = DataFreshnessLive
	case hasLastCaptured:
		proj.DataFreshness = DataFreshnessLastCaptured
	default:
		proj.DataFreshness = DataFreshnessNone
	}
	proj.CapturedAt = latestCaptured
	proj.PricingData = aggregatePricingData(proj.Targets)
	proj.HourlySavingsUSD = roundFloat(totalHourly, 4)
	proj.ProjectedWeeklyUSD = roundFloat(totalHourly*weeklyOffHours, 2)
	proj.ProjectedMonthlyUSD = roundFloat(totalHourly*weeklyOffHours*monthlyFactor, 2)

	if plan.Status.Phase == hibernatorv1alpha1.PhaseHibernated &&
		proj.DataFreshness == DataFreshnessLive &&
		totalHourly > 0 {
		proj.CurrentCycle = computeCycleProgress(plan, activeExceptions, totalHourly, now)
	}

	return proj
}

// ProjectPlanSummary computes a compact, tenant-independent PlanSummary suitable
// for caching in the Status Board snapshot. Unlike ProjectPlan, it skips the
// 7-day schedule timeline walk completely when a plan has no estimable hourly
// savings (e.g. awaiting first hibernation or unsupported executors).
func (p *Projector) ProjectPlanSummary(
	plan *hibernatorv1alpha1.HibernatePlan,
	cm *corev1.ConfigMap,
	connectors ConnectorLookup,
	now time.Time,
) *PlanSummary {
	if plan == nil || len(plan.Spec.Targets) == 0 {
		return nil
	}

	var (
		hasLive          bool
		hasLastCaptured  bool
		estimatedTargets int
		totalHourly      float64
		primaryRegion    string
		targets          = make([]TargetProjection, 0, len(plan.Spec.Targets))
	)

	for _, target := range plan.Spec.Targets {
		tp, targetFreshness, _ := p.projectTarget(plan.Namespace, target, cm, connectors, "")
		targets = append(targets, tp)
		if (tp.Status == TargetStatusEstimated || tp.Status == TargetStatusPartial) && tp.HourlySavingsUSD > 0 {
			estimatedTargets++
			totalHourly += tp.HourlySavingsUSD
			if primaryRegion == "" && tp.Region != "" {
				primaryRegion = tp.Region
			}
		}
		switch targetFreshness {
		case DataFreshnessLive:
			hasLive = true
		case DataFreshnessLastCaptured:
			hasLastCaptured = true
		}
	}

	freshness := DataFreshnessNone
	switch {
	case hasLive:
		freshness = DataFreshnessLive
	case hasLastCaptured:
		freshness = DataFreshnessLastCaptured
	}

	var projectedMonthly float64
	if totalHourly > 0 {
		weeklyOffHours := computeScheduledOffHoursPerWeek(plan.Spec.Schedule, now)
		projectedMonthly = roundFloat(totalHourly*weeklyOffHours*(daysPerMonth/7.0), 2)
	}

	return &PlanSummary{
		HourlySavingsUSD:    roundFloat(totalHourly, 4),
		ProjectedMonthlyUSD: projectedMonthly,
		Region:              primaryRegion,
		EstimatedTargets:    estimatedTargets,
		TotalTargets:        len(plan.Spec.Targets),
		DataFreshness:       freshness,
		PricingPartial:      aggregatePricingData(targets).Status != PricingStatusReady,
	}
}

// SummarizePlan extracts a compact Status Board summary from a PlanProjection.
func SummarizePlan(proj PlanProjection) *PlanSummary {
	if proj.TotalTargets == 0 {
		return nil
	}
	var primaryRegion string
	for _, t := range proj.Targets {
		if t.Region != "" && (t.Status == TargetStatusEstimated || t.Status == TargetStatusPartial) && t.HourlySavingsUSD > 0 {
			primaryRegion = t.Region
			break
		}
	}
	return &PlanSummary{
		HourlySavingsUSD:    proj.HourlySavingsUSD,
		ProjectedMonthlyUSD: proj.ProjectedMonthlyUSD,
		Region:              primaryRegion,
		EstimatedTargets:    proj.EstimatedTargets,
		TotalTargets:        proj.TotalTargets,
		DataFreshness:       proj.DataFreshness,
		PricingPartial:      proj.PricingData.Status != PricingStatusReady,
	}
}

// aggregatePricingData folds the per-target region data states into one plan
// status: unavailable if any target is, else loading if any is, else ready.
func aggregatePricingData(targets []TargetProjection) PricingData {
	data := PricingData{Status: PricingStatusReady}
	loading := map[string]struct{}{}
	unavailable := map[string]struct{}{}
	for _, t := range targets {
		switch t.regionData {
		case PricingStatusLoading:
			if t.Region != "" {
				loading[t.Region] = struct{}{}
			}
		case PricingStatusUnavailable:
			if t.Region != "" {
				unavailable[t.Region] = struct{}{}
			}
		default:
			continue
		}
		if data.FallbackRegion == "" {
			data.FallbackRegion = t.regionDataFallback
		}
		if t.regionData == PricingStatusUnavailable {
			data.Status = PricingStatusUnavailable
		} else if data.Status == PricingStatusReady {
			data.Status = PricingStatusLoading
		}
	}
	data.LoadingRegions = sortedKeys(loading)
	data.UnavailableRegions = sortedKeys(unavailable)
	return data
}

func sortedKeys(set map[string]struct{}) []string {
	if len(set) == 0 {
		return nil
	}
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func (p *Projector) projectTarget(
	planNamespace string,
	target hibernatorv1alpha1.Target,
	cm *corev1.ConfigMap,
	connectors ConnectorLookup,
	regionOverride string,
) (TargetProjection, DataFreshness, *time.Time) {
	connectorNS := target.ConnectorRef.Namespace
	if connectorNS == "" {
		connectorNS = planNamespace
	}
	tp := TargetProjection{
		Target:   target.Name,
		Executor: target.Type,
		Connector: &ConnectorRef{
			Kind:      target.ConnectorRef.Kind,
			Name:      target.ConnectorRef.Name,
			Namespace: connectorNS,
		},
	}

	var fp executor.CostFootprinter
	if p.registry != nil {
		if exec, ok := p.registry.Get(target.Type); ok {
			fp, _ = exec.(executor.CostFootprinter)
		}
	}
	if fp == nil {
		tp.Status = TargetStatusUnsupported
		tp.Note = fmt.Sprintf("executor %q does not expose billable compute parameters", target.Type)
		return tp, DataFreshnessNone, nil
	}

	resolvedRegion := p.resolveTargetRegion(planNamespace, target, connectors, regionOverride)
	tp.Region = resolvedRegion

	rd, ok := parseTargetRestoreData(cm, target.Name)
	if !ok || len(rd.State) == 0 {
		tp.Status = TargetStatusNoData
		tp.Note = "awaiting first hibernation restore snapshot"
		return tp, DataFreshnessNone, nil
	}

	freshness := DataFreshnessLastCaptured
	if rd.IsLive {
		freshness = DataFreshnessLive
	}
	var capturedAt *time.Time
	if rd.CapturedAt != nil {
		t := rd.CapturedAt.UTC()
		capturedAt = &t
	}

	execRD := toExecutorRestoreData(rd)
	units := fp.ExtractCostUnits(execRD)
	if len(units) == 0 {
		tp.Status = TargetStatusNoData
		tp.Note = "no running billable instances with instance type found in restore snapshot"
		return tp, freshness, capturedAt
	}

	var (
		targetHourly   float64
		matchedCount   int
		unmatchedCount int
		fallbackRegion string
		regionData     string
		regionDataFB   string
	)

	tp.Units = make([]UnitEstimate, 0, len(units))
	for _, u := range units {
		qty := u.Quantity
		if qty <= 0 {
			qty = 1
		}
		pr := p.pricer.PriceUnit(u, resolvedRegion)
		switch pr.RegionDataStatus {
		case PricingStatusUnavailable:
			regionData = PricingStatusUnavailable
		case PricingStatusLoading:
			if regionData == "" {
				regionData = PricingStatusLoading
			}
		}
		if pr.RegionDataStatus != "" && regionDataFB == "" {
			regionDataFB = pr.FallbackRegion
		}
		totalUnitHourly := 0.0
		if pr.Matched {
			matchedCount++
			totalUnitHourly = roundFloat(pr.HourlyUSD*float64(qty), 4)
			targetHourly += pr.HourlyUSD * float64(qty)
			if pr.FallbackRegion != "" && fallbackRegion == "" {
				fallbackRegion = pr.FallbackRegion
			}
		} else {
			unmatchedCount++
		}

		tp.Units = append(tp.Units, UnitEstimate{
			ResourceKey:    u.ResourceKey,
			Service:        u.Service,
			SKU:            u.SKU,
			Quantity:       qty,
			UnitHourlyUSD:  pr.HourlyUSD,
			TotalHourlyUSD: totalUnitHourly,
			PriceSource:    pr.Source,
			Matched:        pr.Matched,
			Attributes:     u.Attributes,

			SpotDiscountPct: pr.SpotDiscountPct,
			SpotUnavailable: pr.SpotUnavailable,
		})
	}

	tp.FallbackRegion = fallbackRegion
	tp.regionData = regionData
	tp.regionDataFallback = regionDataFB
	tp.HourlySavingsUSD = roundFloat(targetHourly, 4)

	switch {
	case matchedCount > 0 && unmatchedCount == 0:
		tp.Status = TargetStatusEstimated
	case matchedCount > 0 && unmatchedCount > 0:
		tp.Status = TargetStatusPartial
		tp.Note = fmt.Sprintf("%d unit(s) missing from rate card", unmatchedCount)
	default:
		tp.Status = TargetStatusPartial
		tp.Note = fmt.Sprintf("all %d unit(s) missing from rate card", unmatchedCount)
	}

	return tp, freshness, capturedAt
}

func (p *Projector) resolveTargetRegion(
	planNamespace string,
	target hibernatorv1alpha1.Target,
	connectors ConnectorLookup,
	regionOverride string,
) string {
	return ResolveRegion(planNamespace, target, connectors, regionOverride, p.pricer.DefaultRegion())
}

// ResolveRegion picks the pricing region of one target: the explicit override,
// else the region of the connector it is bound to, else defaultRegion. It is
// exported so the catalog's demand tracking resolves regions with exactly the
// precedence the projector uses to price them; a second copy could drift and
// leave a region priced but never downloaded.
func ResolveRegion(
	planNamespace string,
	target hibernatorv1alpha1.Target,
	connectors ConnectorLookup,
	regionOverride, defaultRegion string,
) string {
	if regionOverride != "" {
		return regionOverride
	}
	ns := target.ConnectorRef.Namespace
	if ns == "" {
		ns = planNamespace
	}
	switch target.ConnectorRef.Kind {
	case "CloudProvider":
		if region := connectors.CloudProviderRegions[ns+"/"+target.ConnectorRef.Name]; region != "" {
			return region
		}
	case "K8SCluster":
		if cluster, ok := connectors.K8SClusters[ns+"/"+target.ConnectorRef.Name]; ok {
			if cluster.Region != "" {
				return cluster.Region
			}
			if cluster.ProviderRefName != "" {
				cpNS := cluster.ProviderRefNamespace
				if cpNS == "" {
					cpNS = ns
				}
				if region := connectors.CloudProviderRegions[cpNS+"/"+cluster.ProviderRefName]; region != "" {
					return region
				}
			}
		}
	}
	return defaultRegion
}

// rawRestoreData mirrors restore.Data while keeping State values as json.RawMessage
// so cost extraction avoids an extra map[string]any -> json.Marshal round-trip.
type rawRestoreData struct {
	Executor   string                            `json:"executor"`
	IsLive     bool                              `json:"isLive"`
	CapturedAt *metav1.Time                      `json:"capturedAt,omitempty"`
	State      map[string]json.RawMessage        `json:"state,omitempty"`
	Status     map[string]restore.ResourceStatus `json:"status,omitempty"`
}

func parseTargetRestoreData(cm *corev1.ConfigMap, targetName string) (*rawRestoreData, bool) {
	if cm == nil || len(cm.Data) == 0 {
		return nil, false
	}
	raw, ok := cm.Data[targetName+".json"]
	if !ok || raw == "" {
		return nil, false
	}
	var rd rawRestoreData
	if err := json.Unmarshal([]byte(raw), &rd); err != nil {
		return nil, false
	}
	return &rd, true
}

func toExecutorRestoreData(rd *rawRestoreData) executor.RestoreData {
	out := executor.RestoreData{
		Type:   rd.Executor,
		Data:   make(map[string]json.RawMessage, len(rd.State)),
		IsLive: rd.IsLive,
	}
	for key, rawVal := range rd.State {
		if st, hasStatus := rd.Status[key]; hasStatus && st.Excluded {
			if out.Skipped == nil {
				out.Skipped = make(map[string]string)
			}
			out.Skipped[key] = executor.SkipReasonExcluded
			continue
		}
		out.Data[key] = rawVal
	}
	return out
}

func computeScheduledOffHoursPerWeek(schedule hibernatorv1alpha1.Schedule, now time.Time) float64 {
	if len(schedule.OffHours) == 0 {
		return 0
	}
	baseWindows := scheduler.ConvertAPIWindows(schedule.OffHours)
	start := now.UTC().Truncate(time.Hour)
	end := start.Add(7 * 24 * time.Hour)

	segments, err := scheduler.ComputeTimeline(start, end, baseWindows, schedule.Timezone, nil)
	if err != nil {
		return 0
	}
	var total time.Duration
	for _, seg := range segments {
		if seg.EffectiveState == scheduler.TimelineStateHibernated {
			total += seg.End.Sub(seg.Start)
		}
	}
	hours := total.Hours()
	if hours < 0 {
		return 0
	}
	if hours > 168 {
		return 168
	}
	return hours
}

func computeCycleProgress(
	plan *hibernatorv1alpha1.HibernatePlan,
	activeExceptions []*scheduler.Exception,
	hourlySavingsUSD float64,
	now time.Time,
) *CycleProgress {
	hibernatedSince := resolveHibernatedSince(plan)
	if hibernatedSince == nil {
		return nil
	}

	elapsed := now.Sub(*hibernatedSince).Hours()
	if elapsed < 0 {
		elapsed = 0
	}

	cp := &CycleProgress{
		HibernatedSince: hibernatedSince.UTC(),
		ElapsedHours:    roundFloat(elapsed, 2),
		SavedSoFarUSD:   roundFloat(hourlySavingsUSD*elapsed, 2),
	}

	if len(plan.Spec.Schedule.OffHours) > 0 {
		clk := fixedProjectorClock{t: now}
		if ev, err := scheduler.ComputeNextEvent(clk, plan.Spec.Schedule, activeExceptions); err == nil &&
			ev != nil && ev.Operation == "WakeUp" && ev.Time.After(*hibernatedSince) {
			wake := ev.Time.UTC()
			cp.NextWakeUpAt = &wake
			totalHours := wake.Sub(*hibernatedSince).Hours()
			if totalHours < elapsed {
				totalHours = elapsed
			}
			roundedHours := roundFloat(totalHours, 2)
			projectedUSD := roundFloat(hourlySavingsUSD*totalHours, 2)
			cp.ProjectedCycleHours = &roundedHours
			cp.ProjectedCycleUSD = &projectedUSD
		}
	}

	return cp
}

func resolveHibernatedSince(plan *hibernatorv1alpha1.HibernatePlan) *time.Time {
	var latest *time.Time
	for _, ex := range plan.Status.Executions {
		if ex.FinishedAt != nil {
			t := ex.FinishedAt.Time
			if latest == nil || t.After(*latest) {
				tCopy := t
				latest = &tCopy
			}
		}
	}
	if latest != nil {
		return latest
	}
	if plan.Status.LastTransitionTime != nil {
		t := plan.Status.LastTransitionTime.Time
		return &t
	}
	return nil
}

type fixedProjectorClock struct {
	clock.RealClock
	t time.Time
}

func (c fixedProjectorClock) Now() time.Time                  { return c.t }
func (c fixedProjectorClock) Since(t time.Time) time.Duration { return c.t.Sub(t) }
