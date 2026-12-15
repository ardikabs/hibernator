/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

// Package cost provides best-effort on-demand compute cost projections derived
// from Hibernator restore metadata and plan schedules.
package cost

import (
	"math"
	"sort"
	"strings"
	"sync"

	"github.com/ardikabs/hibernator/internal/executor"
)

// DefaultBaselineRegion is the fallback AWS pricing region when no region is
// supplied or a requested region is not present in the rate card.
const DefaultBaselineRegion = "us-east-1"

// PriceSource explains how a PriceResult hourly rate was resolved.
type PriceSource string

const (
	// PriceSourceExactRegion indicates an exact per-region SKU rate was used
	// (either a regionOverrides entry or the baseline defaultRegion itself).
	PriceSourceExactRegion PriceSource = "exact-region"

	// PriceSourceRegionMultiplier indicates the baseline rate was scaled by the
	// target region's multiplier.
	PriceSourceRegionMultiplier PriceSource = "region-multiplier"

	// PriceSourceDefaultFallback indicates the requested region was unknown, so
	// pricing fell back to the rate card's defaultRegion (us-east-1).
	PriceSourceDefaultFallback PriceSource = "default-region-fallback"

	// PriceSourceUnknown indicates the SKU or service was not found in the rate card.
	PriceSourceUnknown PriceSource = "unknown"
)

// ServiceRates defines pricing rules for one cloud service (e.g. ec2, rds).
type ServiceRates struct {
	// BaseRates maps SKU -> hourly on-demand USD rate in the rate card's defaultRegion.
	BaseRates map[string]float64 `json:"baseRates,omitempty"`

	// AttributeMultipliers maps "attrKey:attrValue" -> multiplicative factor
	// (e.g. "multiAZ:true": 2.0, "os:windows": 1.85).
	AttributeMultipliers map[string]float64 `json:"attributeMultipliers,omitempty"`

	// RegionOverrides maps region -> SKU -> exact hourly USD rate in that region.
	// Checked before BaseRates * RegionMultipliers, enabling drop-in per-region
	// SKU pricing without changing lookup code.
	RegionOverrides map[string]map[string]float64 `json:"regionOverrides,omitempty"`

	// VariantDimensions lists the unit attribute names that select a price
	// variant, in key order (e.g. ["engine", "multiAZ"]). Names are used exactly
	// as spelled when reading unit attributes.
	VariantDimensions []string `json:"variantDimensions,omitempty"`

	// VariantDefaults supplies the dimension value used when a unit omits the
	// attribute (e.g. {"os": "linux"}).
	VariantDefaults map[string]string `json:"variantDefaults,omitempty"`

	// Variants holds exact official rates indexed [variantKey][region][sku].
	// variantKey is "dim=value" pairs joined by "," in VariantDimensions order,
	// lowercased (e.g. "engine=postgres,multiaz=false"). When non-empty the
	// service is priced from here and multipliers are not applied.
	Variants map[string]map[string]map[string]float64 `json:"variants,omitempty"`

	// SpotDiscountPct holds the Spot discount percentage (0-100) indexed
	// [region][os][sku].
	SpotDiscountPct map[string]map[string]map[string]float64 `json:"spotDiscountPct,omitempty"`
}

// RateCardSource records the official data a generated rate card came from.
type RateCardSource struct {
	Entries []SourceEntry `json:"entries"`
}

// SourceEntry describes one upstream dataset behind a generated rate card.
type SourceEntry struct {
	Offer       string `json:"offer"`
	URL         string `json:"url"`
	Version     string `json:"version"`
	PublishedAt string `json:"publishedAt"`
}

// RateCard is the serializable pricing table for a cloud provider.
type RateCard struct {
	Provider          string                  `json:"provider"`
	Version           string                  `json:"version"`
	Currency          string                  `json:"currency"`
	DefaultRegion     string                  `json:"defaultRegion"`
	RegionMultipliers map[string]float64      `json:"regionMultipliers,omitempty"`
	Services          map[string]ServiceRates `json:"services"`
	Source            *RateCardSource         `json:"source,omitempty"`
}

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
	// "loading" or "unavailable" means the unit was priced from the default
	// region (or not priced at all) because the requested region's data is not
	// available yet, so callers can say why a region looks missing instead of
	// presenting the fallback price as that region's.
	RegionDataStatus string
}

// Pricer resolves best-effort on-demand hourly compute rates for CostUnits.
type Pricer interface {
	PriceUnit(unit executor.CostUnit, region string) PriceResult
	SupportedRegions() []string
	DefaultRegion() string
	Currency() string
	RateCardVersion() string
}

// StaticPricer implements Pricer over an in-memory RateCard.
// It is safe for concurrent use by PriceUnit/SupportedRegions and MergeOverlay.
type StaticPricer struct {
	mu            sync.RWMutex
	card          RateCard
	defaultRegion string
	regions       []string
}

var _ Pricer = (*StaticPricer)(nil)

// NewStaticPricer constructs a StaticPricer from card and defaultRegion.
func NewStaticPricer(card RateCard, defaultRegion string) (*StaticPricer, error) {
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

	// Normalize service names and attribute multiplier keys to lowercase so lookups
	// are case-insensitive across both service names and attribute names/values.
	if len(card.Services) > 0 {
		normalizedServices := make(map[string]ServiceRates, len(card.Services))
		for svcName, svc := range card.Services {
			key := strings.ToLower(strings.TrimSpace(svcName))
			if key == "" {
				continue
			}
			if len(svc.AttributeMultipliers) > 0 {
				normalized := make(map[string]float64, len(svc.AttributeMultipliers))
				for k, mult := range svc.AttributeMultipliers {
					nk := normalizeAttrMultiplierKey(k)
					if nk != "" && mult > 0 {
						normalized[nk] = mult
					}
				}
				svc.AttributeMultipliers = normalized
			}
			svc.Variants = normalizeVariants(svc.Variants)
			svc.SpotDiscountPct = normalizeSpotDiscounts(svc.SpotDiscountPct)
			normalizedServices[key] = svc
		}
		card.Services = normalizedServices
	}

	p := &StaticPricer{
		card:          card,
		defaultRegion: defRegion,
	}
	p.rebuildRegionList()
	return p, nil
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

func normalizeAttrMultiplierKey(raw string) string {
	key, val, ok := strings.Cut(raw, ":")
	if !ok {
		return strings.ToLower(strings.TrimSpace(raw))
	}
	return strings.ToLower(strings.TrimSpace(key)) + ":" + strings.ToLower(strings.TrimSpace(val))
}

// MergeOverlay merges per-region SKU overrides, region multipliers, and/or
// additional base rates on top of the current rate card. This enables drop-in
// extension with exact per-region pricing tables or custom rate overlays.
func (p *StaticPricer) MergeOverlay(overlay RateCard) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.card.RegionMultipliers == nil {
		p.card.RegionMultipliers = make(map[string]float64)
	}
	for r, mult := range overlay.RegionMultipliers {
		if r != "" && mult > 0 {
			p.card.RegionMultipliers[r] = mult
		}
	}

	if p.card.Services == nil {
		p.card.Services = make(map[string]ServiceRates)
	}
	for rawSvcName, ovSvc := range overlay.Services {
		svcName := strings.ToLower(strings.TrimSpace(rawSvcName))
		if svcName == "" {
			continue
		}
		cur := p.card.Services[svcName]
		if cur.BaseRates == nil {
			cur.BaseRates = make(map[string]float64)
		}
		for sku, rate := range ovSvc.BaseRates {
			if sku != "" && rate > 0 {
				cur.BaseRates[sku] = rate
			}
		}
		if cur.AttributeMultipliers == nil {
			cur.AttributeMultipliers = make(map[string]float64)
		}
		for attr, mult := range ovSvc.AttributeMultipliers {
			nk := normalizeAttrMultiplierKey(attr)
			if nk != "" && mult > 0 {
				cur.AttributeMultipliers[nk] = mult
			}
		}
		if cur.RegionOverrides == nil {
			cur.RegionOverrides = make(map[string]map[string]float64)
		}
		for reg, skuMap := range ovSvc.RegionOverrides {
			if reg == "" {
				continue
			}
			if cur.RegionOverrides[reg] == nil {
				cur.RegionOverrides[reg] = make(map[string]float64)
			}
			for sku, rate := range skuMap {
				if sku != "" && rate > 0 {
					cur.RegionOverrides[reg][sku] = rate
				}
			}
		}
		p.card.Services[svcName] = cur
	}
	p.rebuildRegionList()
}

func (p *StaticPricer) rebuildRegionList() {
	seen := make(map[string]struct{}, len(p.card.RegionMultipliers)+1)
	seen[p.card.DefaultRegion] = struct{}{}
	for r := range p.card.RegionMultipliers {
		if r != "" {
			seen[r] = struct{}{}
		}
	}
	for _, svc := range p.card.Services {
		for r := range svc.RegionOverrides {
			if r != "" {
				seen[r] = struct{}{}
			}
		}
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
	p.regions = out
}

// DefaultRegion returns the configured default pricing region.
func (p *StaticPricer) DefaultRegion() string { return p.defaultRegion }

// Currency returns the rate card currency code (e.g. "USD").
func (p *StaticPricer) Currency() string { return p.card.Currency }

// RateCardVersion returns the rate card version identifier.
func (p *StaticPricer) RateCardVersion() string { return p.card.Version }

// SupportedRegions returns the sorted list of known pricing regions.
func (p *StaticPricer) SupportedRegions() []string {
	p.mu.RLock()
	defer p.mu.RUnlock()
	out := make([]string, len(p.regions))
	copy(out, p.regions)
	return out
}

// PriceUnit resolves the hourly USD rate for a single unit (quantity=1) in region.
// Lookup precedence:
//  1. Exact per-region SKU override (services[svc].regionOverrides[region][sku])
//  2. Baseline SKU * regionMultipliers[region] (or exact-region when region == card.DefaultRegion)
//  3. Baseline SKU fallback to card.DefaultRegion (us-east-1) when region is unknown
//  4. Matching attribute multipliers (e.g. multiAZ:true, os:windows, licensed RDS engines)
func (p *StaticPricer) PriceUnit(unit executor.CostUnit, region string) PriceResult {
	p.mu.RLock()
	defer p.mu.RUnlock()

	reqRegion := strings.TrimSpace(region)
	if reqRegion == "" {
		reqRegion = p.defaultRegion
	}

	if p.card.Provider != "" && unit.Provider != "" && !strings.EqualFold(unit.Provider, p.card.Provider) {
		return PriceResult{ResolvedRegion: reqRegion, Source: PriceSourceUnknown, Matched: false}
	}

	svc, ok := p.card.Services[strings.ToLower(unit.Service)]
	if !ok {
		return PriceResult{ResolvedRegion: reqRegion, Source: PriceSourceUnknown, Matched: false}
	}

	sku := strings.TrimSpace(unit.SKU)
	if sku == "" {
		return PriceResult{ResolvedRegion: reqRegion, Source: PriceSourceUnknown, Matched: false}
	}

	if len(svc.Variants) > 0 {
		return p.priceVariantUnit(svc, unit, sku, reqRegion)
	}

	var (
		hourly         float64
		resolvedRegion = reqRegion
		fallbackRegion string
		source         PriceSource
		found          bool
	)

	// 1. Exact per-region SKU override.
	if regMap, hasReg := svc.RegionOverrides[reqRegion]; hasReg {
		if r, hasSKU := regMap[sku]; hasSKU && r > 0 {
			hourly = r
			source = PriceSourceExactRegion
			found = true
		}
	}

	// 2 & 3. Baseline SKU + regional multiplier or baseline fallback.
	if !found {
		baseRate, hasBase := svc.BaseRates[sku]
		if !hasBase || baseRate <= 0 {
			return PriceResult{ResolvedRegion: reqRegion, Source: PriceSourceUnknown, Matched: false}
		}

		if mult, hasMult := p.card.RegionMultipliers[reqRegion]; hasMult && mult > 0 {
			hourly = baseRate * mult
			if reqRegion == p.card.DefaultRegion && mult == 1.0 {
				source = PriceSourceExactRegion
			} else {
				source = PriceSourceRegionMultiplier
			}
		} else {
			hourly = baseRate
			resolvedRegion = p.card.DefaultRegion
			fallbackRegion = p.card.DefaultRegion
			source = PriceSourceDefaultFallback
		}
	}

	// 4. Attribute multipliers in deterministic key order.
	if len(unit.Attributes) > 0 && len(svc.AttributeMultipliers) > 0 {
		keys := make([]string, 0, len(unit.Attributes))
		for k := range unit.Attributes {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			attrKey := strings.ToLower(strings.TrimSpace(k)) + ":" + strings.ToLower(strings.TrimSpace(unit.Attributes[k]))
			if mult, ok := svc.AttributeMultipliers[attrKey]; ok && mult > 0 {
				hourly *= mult
			}
		}
	}

	return PriceResult{
		HourlyUSD:      roundFloat(hourly, 4),
		ResolvedRegion: resolvedRegion,
		FallbackRegion: fallbackRegion,
		Source:         source,
		Matched:        true,
	}
}

// priceVariantUnit prices a unit from a generated card's exact per-variant
// rates. Multipliers are skipped because each variant rate already embeds the
// OS/engine/multi-AZ surcharge and the regional price.
func (p *StaticPricer) priceVariantUnit(svc ServiceRates, unit executor.CostUnit, sku, reqRegion string) PriceResult {
	unmatched := PriceResult{ResolvedRegion: reqRegion, Source: PriceSourceUnknown, Matched: false}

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

	res.HourlyUSD = roundFloat(hourly, 4)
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

func roundFloat(v float64, decimals int) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	pow := math.Pow10(decimals)
	return math.Round(v*pow) / pow
}
