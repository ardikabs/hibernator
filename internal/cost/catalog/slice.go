/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package catalog

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"

	"github.com/ardikabs/hibernator/internal/cost"
	"github.com/ardikabs/hibernator/internal/cost/ratesgen"
)

const (
	// minSKURetention is the share of a region's previous SKUs a refresh must
	// keep; a bigger drop means AWS changed its file shape, not its catalog.
	minSKURetention = 0.9

	dateLen = len("2006-01-02")
)

// BuildSlice builds the single-region card for region. It shares ratesgen's
// builder, so a runtime slice obeys the same validation as any generated card.
//
// A zero spotSource means spot data was unavailable this cycle. The slice then
// ships without spot discounts rather than failing, because on-demand rates are
// the part users depend on and spot is an optional refinement.
func BuildSlice(region string, data RegionData, spot ratesgen.SpotAdvisor, spotSource cost.SourceEntry, previous *cost.RateCard) (cost.RateCard, error) {
	if !ValidRegion(region) {
		return cost.RateCard{}, fmt.Errorf("invalid region %q", region)
	}
	if data.Region != region {
		return cost.RateCard{}, fmt.Errorf("data is for region %q, not %q", data.Region, region)
	}

	sources := append([]cost.SourceEntry(nil), data.Sources...)
	if spotSource.Offer != "" {
		sources = append(sources, spotSource)
	} else {
		spot = nil
	}

	card, err := ratesgen.BuildCard(ratesgen.Inputs{
		EC2:      map[string]ratesgen.VariantRates{region: data.EC2},
		RDS:      map[string]ratesgen.VariantRates{region: data.RDS},
		Spot:     spot,
		Sources:  sources,
		Previous: previous,
	}, ratesgen.Config{
		Regions:         []string{region},
		DefaultRegion:   region,
		RDSEngines:      DefaultRDSEngines(),
		MinSKURetention: minSKURetention,
		MaxBytes:        maxSliceBytes,
	})
	if err != nil {
		return cost.RateCard{}, fmt.Errorf("build slice %s: %w", region, err)
	}

	// BuildCard does not enforce the byte budget itself; check it here so an
	// oversized slice fails at build time and not at Save.
	if _, err := ratesgen.MarshalCard(card, maxSliceBytes); err != nil {
		return cost.RateCard{}, fmt.Errorf("build slice %s: %w", region, err)
	}
	return card, nil
}

// MergeSlices combines per-region slices into one card for the pricer.
// defaultRegion becomes the card's fallback region and must be present, since
// the pricer prices unknown regions from it.
//
// The output owns its maps: slices are replaced on every refresh while a merged
// card is still serving requests.
func MergeSlices(perRegion map[string]cost.RateCard, defaultRegion string) (cost.RateCard, error) {
	regions := make([]string, 0, len(perRegion))
	for region, slice := range perRegion {
		if !ValidRegion(region) {
			return cost.RateCard{}, fmt.Errorf("invalid region %q", region)
		}
		if err := checkSliceRegion(region, slice); err != nil {
			return cost.RateCard{}, fmt.Errorf("merge: %w", err)
		}
		regions = append(regions, region)
	}
	sort.Strings(regions)

	if _, ok := perRegion[defaultRegion]; !ok {
		return cost.RateCard{}, fmt.Errorf("merge: default region %q has no slice", defaultRegion)
	}

	services := map[string]cost.ServiceRates{}
	// First region (in sorted order) to define a service is the shape reference;
	// the others must match, naming both in the error so the odd one is findable.
	shapeFrom := map[string]string{}
	for _, region := range regions {
		for name, svc := range perRegion[region].Services {
			out, seen := services[name]
			if !seen {
				out = cost.ServiceRates{
					VariantDimensions: append([]string(nil), svc.VariantDimensions...),
					VariantDefaults:   maps.Clone(svc.VariantDefaults),
				}
				shapeFrom[name] = region
			} else if err := sameShape(name, shapeFrom[name], region, out, svc); err != nil {
				return cost.RateCard{}, err
			}
			mergeService(&out, svc)
			services[name] = out
		}
	}

	entries, version, err := mergeSources(perRegion, regions)
	if err != nil {
		return cost.RateCard{}, err
	}

	return cost.RateCard{
		Provider:      "aws",
		Version:       version,
		Currency:      "USD",
		DefaultRegion: defaultRegion,
		Services:      services,
		Source:        &cost.RateCardSource{Entries: entries},
	}, nil
}

func sameShape(service, refRegion, region string, ref, got cost.ServiceRates) error {
	if !slices.Equal(ref.VariantDimensions, got.VariantDimensions) {
		return fmt.Errorf("merge: service %q variant dimensions differ between %s (%v) and %s (%v)",
			service, refRegion, ref.VariantDimensions, region, got.VariantDimensions)
	}
	if !maps.Equal(ref.VariantDefaults, got.VariantDefaults) {
		return fmt.Errorf("merge: service %q variant defaults differ between %s (%v) and %s (%v)",
			service, refRegion, ref.VariantDefaults, region, got.VariantDefaults)
	}
	return nil
}

// mergeService copies, never aliases, so the caller can keep mutating its slice.
func mergeService(dst *cost.ServiceRates, src cost.ServiceRates) {
	for variant, byRegion := range src.Variants {
		for region, skus := range byRegion {
			if dst.Variants == nil {
				dst.Variants = map[string]map[string]map[string]float64{}
			}
			if dst.Variants[variant] == nil {
				dst.Variants[variant] = map[string]map[string]float64{}
			}
			dst.Variants[variant][region] = maps.Clone(skus)
		}
	}
	for region, byOS := range src.SpotDiscountPct {
		for osName, skus := range byOS {
			if dst.SpotDiscountPct == nil {
				dst.SpotDiscountPct = map[string]map[string]map[string]float64{}
			}
			if dst.SpotDiscountPct[region] == nil {
				dst.SpotDiscountPct[region] = map[string]map[string]float64{}
			}
			dst.SpotDiscountPct[region][osName] = maps.Clone(skus)
		}
	}
}

// mergeSources unions the slices' source entries. The Spot Advisor entry is
// shared by every slice but each slice records the date it saw, so duplicates
// collapse to the newest.
func mergeSources(perRegion map[string]cost.RateCard, regions []string) ([]cost.SourceEntry, string, error) {
	type key struct{ offer, url string }
	byKey := map[key]cost.SourceEntry{}
	for _, region := range regions {
		src := perRegion[region].Source
		if src == nil {
			continue
		}
		for _, e := range src.Entries {
			k := key{e.Offer, e.URL}
			if cur, ok := byKey[k]; !ok || e.PublishedAt > cur.PublishedAt {
				byKey[k] = e
			}
		}
	}
	if len(byKey) == 0 {
		return nil, "", errors.New("merge: slices carry no source entries, cannot derive card version")
	}

	entries := make([]cost.SourceEntry, 0, len(byKey))
	newest := ""
	for _, e := range byKey {
		if len(e.PublishedAt) < dateLen {
			return nil, "", fmt.Errorf("merge: source %s: publishedAt %q is not a date", e.Offer, e.PublishedAt)
		}
		entries = append(entries, e)
		if day := e.PublishedAt[:dateLen]; day > newest {
			newest = day
		}
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].Offer != entries[j].Offer {
			return entries[i].Offer < entries[j].Offer
		}
		return entries[i].URL < entries[j].URL
	})
	return entries, newest, nil
}
