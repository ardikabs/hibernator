/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

// Package cost provides best-effort on-demand compute cost projections derived
// from Hibernator restore metadata and plan schedules.
package cost

import (
	"sort"
	"strings"

	costmodelv1 "github.com/ardikabs/hibernator/api/costmodel/v1"
	"github.com/ardikabs/hibernator/internal/executor"
)

// DefaultBaselineRegion is the fallback AWS pricing region when no region is
// supplied or a requested region is not present in the rate card.
const DefaultBaselineRegion = "us-east-1"

// CostModelSchemaVersion is the current schema version for pre-built cost model
// manifests and per-region rate card files.
const CostModelSchemaVersion = costmodelv1.SchemaVersion

// Manifest describes a curated, pre-built cost model directory (manifest.json).
type Manifest = costmodelv1.Manifest

// ProviderManifest lists the available regions and upstream data sources for
// one cloud provider in a cost model Manifest.
type ProviderManifest = costmodelv1.ProviderManifest

// PricingStatus describes whether a region's (or plan's) rate data is ready.
type PricingStatus string

const (
	PricingStatusReady       PricingStatus = "ready"
	PricingStatusLoading     PricingStatus = "loading"
	PricingStatusUnavailable PricingStatus = "unavailable"
)

// PriceSource explains how a PriceResult hourly rate was resolved.
type PriceSource string

const (
	// PriceSourceExactRegion indicates an exact per-region SKU rate was used.
	PriceSourceExactRegion PriceSource = "exact-region"

	// PriceSourceRegionMultiplier is retained for OpenAPI enum compatibility.
	PriceSourceRegionMultiplier PriceSource = "region-multiplier"

	// PriceSourceDefaultFallback indicates the requested region was unknown, so
	// pricing fell back to the rate card's defaultRegion (us-east-1).
	PriceSourceDefaultFallback PriceSource = "default-region-fallback"

	// PriceSourceUnknown indicates the SKU or service was not found in the rate card.
	PriceSourceUnknown PriceSource = "unknown"
)

// ServiceRates defines pricing rules for one cloud service (e.g. ec2, rds).
type ServiceRates = costmodelv1.ServiceRates

// RateCardSource records the official data a generated rate card came from.
type RateCardSource = costmodelv1.RateCardSource

// SourceEntry describes one upstream dataset behind a generated rate card.
type SourceEntry = costmodelv1.SourceEntry

// RateCard is the serializable pricing table for a cloud provider.
type RateCard = costmodelv1.RateCard

// PriceResult reports a resolved hourly rate for a single CostUnit (per unit, before Quantity).
type PriceResult struct {
	HourlyUSD      float64
	ResolvedRegion string
	FallbackRegion string
	Source         PriceSource
	Matched        bool

	// SpotDiscountPct is the discount (0-100) applied to the on-demand rate for
	// Spot units; zero when none was applied.
	SpotDiscountPct float64

	// SpotUnavailable is set when a Spot unit had no advisor entry and was
	// priced at the on-demand rate instead.
	SpotUnavailable bool

	// RegionDataStatus is empty when the requested region's rate data is ready.
	// PricingStatusLoading or PricingStatusUnavailable means the unit was priced
	// from the default region (or not priced at all) because the requested
	// region's data is not available yet, so callers can say why a region looks
	// missing instead of presenting the fallback price as that region's.
	RegionDataStatus PricingStatus
}

// Pricer resolves best-effort on-demand hourly compute rates for CostUnits.
type Pricer interface {
	PriceUnit(unit executor.CostUnit, region string) PriceResult
	SupportedRegions() []string
	DefaultRegion() string
	Currency() string
	RateCardVersion() string
}

// StaticPricer implements Pricer over an immutable in-memory RateCard.
// It is safe for concurrent use without locking.
type StaticPricer struct {
	card          RateCard
	defaultRegion string
	regions       []string
}

var _ Pricer = (*StaticPricer)(nil)

// NewStaticPricer constructs an immutable StaticPricer from card and defaultRegion.
func NewStaticPricer(card RateCard, defaultRegion string) *StaticPricer {
	if card.DefaultRegion == "" {
		card.DefaultRegion = DefaultBaselineRegion
	}
	if card.Currency == "" {
		card.Currency = "USD"
	}
	defRegion := strings.TrimSpace(defaultRegion)
	if defRegion == "" {
		defRegion = card.DefaultRegion
	}

	// Normalize service names, variant keys, and spot OS keys to lowercase so
	// lookups are case-insensitive.
	if len(card.Services) > 0 {
		normalizedServices := make(map[string]ServiceRates, len(card.Services))
		for svcName, svc := range card.Services {
			key := strings.ToLower(strings.TrimSpace(svcName))
			if key == "" {
				continue
			}
			svc.Variants = normalizeVariants(svc.Variants)
			svc.SpotDiscountPct = normalizeSpotDiscounts(svc.SpotDiscountPct)
			normalizedServices[key] = svc
		}
		card.Services = normalizedServices
	}

	return &StaticPricer{
		card:          card,
		defaultRegion: defRegion,
		regions:       collectRegions(card),
	}
}

// normalizeVariants lowercases whole variant keys so lookups match regardless of
// how the generator or an attribute spelled dimension names and values.
func normalizeVariants(in map[string]map[string]map[string]float64) map[string]map[string]map[string]float64 {
	if len(in) == 0 {
		return in
	}
	out := make(map[string]map[string]map[string]float64, len(in))
	for k, v := range in {
		nk := strings.ToLower(strings.TrimSpace(k))
		if nk == "" {
			continue
		}
		out[nk] = v
	}
	return out
}

// normalizeSpotDiscounts lowercases the OS level, which unit attributes supply
// in arbitrary case.
func normalizeSpotDiscounts(in map[string]map[string]map[string]float64) map[string]map[string]map[string]float64 {
	if len(in) == 0 {
		return in
	}
	out := make(map[string]map[string]map[string]float64, len(in))
	for region, byOS := range in {
		n := make(map[string]map[string]float64, len(byOS))
		for os, skus := range byOS {
			n[strings.ToLower(strings.TrimSpace(os))] = skus
		}
		out[region] = n
	}
	return out
}

func collectRegions(card RateCard) []string {
	seen := map[string]struct{}{
		card.DefaultRegion: {},
	}
	for _, svc := range card.Services {
		for _, byRegion := range svc.Variants {
			for r := range byRegion {
				if r != "" {
					seen[r] = struct{}{}
				}
			}
		}
	}
	out := make([]string, 0, len(seen))
	for r := range seen {
		out = append(out, r)
	}
	sort.Strings(out)
	return out
}

// DefaultRegion returns the configured default pricing region.
func (p *StaticPricer) DefaultRegion() string { return p.defaultRegion }

// Currency returns the rate card currency code (e.g. "USD").
func (p *StaticPricer) Currency() string { return p.card.Currency }

// RateCardVersion returns the rate card version identifier.
func (p *StaticPricer) RateCardVersion() string { return p.card.Version }

// SupportedRegions returns a sorted copy of the known pricing regions.
func (p *StaticPricer) SupportedRegions() []string {
	out := make([]string, len(p.regions))
	copy(out, p.regions)
	return out
}

// PriceUnit resolves the hourly USD rate for a single unit (quantity=1) in region
// from exact per-variant rates, applying any matching Spot Advisor discount.
// If the requested region is absent for the unit's variant, pricing falls back
// to card.DefaultRegion.
func (p *StaticPricer) PriceUnit(unit executor.CostUnit, region string) PriceResult {
	reqRegion := strings.TrimSpace(region)
	if reqRegion == "" {
		reqRegion = p.defaultRegion
	}

	unmatched := PriceResult{ResolvedRegion: reqRegion, Source: PriceSourceUnknown, Matched: false}

	if p.card.Provider != "" && unit.Provider != "" && !strings.EqualFold(unit.Provider, p.card.Provider) {
		return unmatched
	}

	svc, ok := p.card.Services[strings.ToLower(unit.Service)]
	if !ok {
		return unmatched
	}

	sku := strings.TrimSpace(unit.SKU)
	if sku == "" {
		return unmatched
	}

	byRegion, ok := svc.Variants[variantKey(svc, unit)]
	if !ok {
		return unmatched
	}

	var (
		hourly         float64
		resolvedRegion = reqRegion
		fallbackRegion string
		source         PriceSource
	)
	if regRates, hasRegion := byRegion[reqRegion]; hasRegion {
		hourly = regRates[sku]
		source = PriceSourceExactRegion
	} else {
		hourly = byRegion[p.card.DefaultRegion][sku]
		resolvedRegion = p.card.DefaultRegion
		fallbackRegion = p.card.DefaultRegion
		source = PriceSourceDefaultFallback
	}
	if hourly <= 0 {
		return unmatched
	}

	res := PriceResult{
		ResolvedRegion: resolvedRegion,
		FallbackRegion: fallbackRegion,
		Source:         source,
		Matched:        true,
	}

	if strings.EqualFold(strings.TrimSpace(unit.Attributes["capacityType"]), "spot") {
		if pct, found := p.spotDiscount(svc, unit, sku, resolvedRegion); found {
			hourly *= 1 - pct/100
			res.SpotDiscountPct = pct
		} else {
			res.SpotUnavailable = true
		}
	}

	res.HourlyUSD = RoundFloat(hourly, 4)
	return res
}

// spotDiscount looks up the advisor discount for the region the rate was
// resolved to and no other: a discount borrowed from a different region would
// be presented as that region's price. A missing entry reports not-found so the
// caller flags the on-demand rate as an upper bound.
func (p *StaticPricer) spotDiscount(svc ServiceRates, unit executor.CostUnit, sku, region string) (float64, bool) {
	byOS := svc.SpotDiscountPct[region]
	osName := strings.ToLower(strings.TrimSpace(unit.Attributes["os"]))
	if osName == "" {
		osName = "linux"
	}
	pct, found := byOS[osName][sku]
	if !found || pct < 0 || pct > 100 {
		return 0, false
	}
	return pct, true
}

// variantKey builds the lowercased "dim=value,..." key for a unit. Dimension
// names are read from attributes exactly as spelled in VariantDimensions (the
// RDS executor emits "multiAZ"); only the key as a whole is lowercased.
func variantKey(svc ServiceRates, unit executor.CostUnit) string {
	parts := make([]string, 0, len(svc.VariantDimensions))
	for _, dim := range svc.VariantDimensions {
		val := strings.TrimSpace(unit.Attributes[dim])
		if val == "" {
			val = svc.VariantDefaults[dim]
		}
		parts = append(parts, dim+"="+val)
	}
	return strings.ToLower(strings.Join(parts, ","))
}

// RoundFloat rounds v to the specified number of decimal places, returning 0
// for NaN or infinite values.
func RoundFloat(v float64, decimals int) float64 {
	return costmodelv1.RoundFloat(v, decimals)
}
