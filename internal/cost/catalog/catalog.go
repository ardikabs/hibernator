/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package catalog

import (
	"fmt"
	"maps"
	"sort"
	"strings"
	"sync"

	"github.com/ardikabs/hibernator/internal/cost"
	"github.com/ardikabs/hibernator/internal/executor"
	"github.com/ardikabs/hibernator/internal/metrics"
)

// RegionStatus says whether a region's rate data can be served.
type RegionStatus string

const (
	// StatusReady means a slice for the region is loaded and priced exactly.
	StatusReady RegionStatus = "ready"

	// StatusLoading means the region's data has not arrived yet (or is being
	// fetched); it is also what a region the catalog never heard of reports.
	StatusLoading RegionStatus = "loading"

	// StatusUnavailable means loading the region's data failed and no previous
	// data exists to serve.
	StatusUnavailable RegionStatus = "unavailable"
)

// Catalog is a cost.Pricer over the per-region slices loaded so far. Requests
// are answered from whatever is in memory; a region whose data is missing is
// reported through PriceResult.RegionDataStatus rather than blocking or being
// silently priced as another region.
type Catalog struct {
	defaultRegion string

	// writeMu serializes SetSlice. The merged pricer is built outside mu (a merge
	// can be slow and must not stall requests), so without this two concurrent
	// SetSlice calls would each start from the same old slice set and the later
	// swap would drop the other's region.
	writeMu sync.Mutex

	mu      sync.RWMutex
	slices  map[string]cost.RateCard
	pricer  unitPricer // nil until the first slice is loaded
	version string
	entries []cost.SourceEntry
	status  map[string]RegionStatus // transient states of regions without a slice

	// merge is MergeSlices unless a test replaces it to make SetSlice panic.
	merge func(map[string]cost.RateCard, string) (cost.RateCard, error)
}

var _ cost.Pricer = (*Catalog)(nil)

// unitPricer is the part of the merged pricer the Catalog needs. It is an
// interface only so a test can substitute a pricer that panics.
type unitPricer interface {
	PriceUnit(unit executor.CostUnit, region string) cost.PriceResult
}

// NewCatalog returns an empty catalog. Nothing is ready until SetSlice is
// called, so every price is reported as loading in the meantime.
func NewCatalog(defaultRegion string) *Catalog {
	defaultRegion = strings.TrimSpace(defaultRegion)
	if defaultRegion == "" {
		defaultRegion = cost.DefaultBaselineRegion
	}
	return &Catalog{
		defaultRegion: defaultRegion,
		slices:        map[string]cost.RateCard{},
		status:        map[string]RegionStatus{},
	}
}

// SetSlice makes slice the region's data, replacing any previous slice, and
// marks the region ready. On error the catalog is left exactly as it was.
// The catalog keeps slice without copying it, so the caller must not mutate it
// afterwards.
// SetSlice recovers from a panic in merging or pricer construction and reports it
// as an error: the Runner and its caller must keep the previous data serving
// rather than lose the process over one malformed slice.
func (c *Catalog) SetSlice(region string, slice cost.RateCard) (err error) {
	defer func() {
		if p := recover(); p != nil {
			metrics.CostRatesPanicsTotal.WithLabelValues("set_slice").Inc()
			err = fmt.Errorf("set slice %s: panic: %v", region, p)
		}
	}()
	if !ValidRegion(region) {
		return fmt.Errorf("invalid region %q", region)
	}
	if err := checkSliceRegion(region, slice); err != nil {
		return err
	}

	c.writeMu.Lock()
	defer c.writeMu.Unlock()

	c.mu.RLock()
	next := make(map[string]cost.RateCard, len(c.slices)+1)
	maps.Copy(next, c.slices)
	c.mu.RUnlock()
	next[region] = slice

	// The merged card's default region is internal: the catalog never lets the
	// pricer fall back on its own (see PriceUnit), but MergeSlices requires the
	// default to be present. Until the configured default has loaded, borrow the
	// alphabetically first loaded region so a non-default region can be served
	// already; the choice is stable so the card does not churn between swaps.
	mergeDefault := c.defaultRegion
	if _, ok := next[mergeDefault]; !ok {
		mergeDefault = firstRegion(next)
	}

	card, err := c.mergeFn()(next, mergeDefault)
	if err != nil {
		return fmt.Errorf("set slice %s: %w", region, err)
	}
	pricer, err := cost.NewStaticPricer(card, mergeDefault)
	if err != nil {
		return fmt.Errorf("set slice %s: %w", region, err)
	}
	entries := append([]cost.SourceEntry(nil), card.Source.Entries...)

	c.mu.Lock()
	c.slices = next
	c.pricer = pricer
	c.version = card.Version
	c.entries = entries
	delete(c.status, region)
	c.mu.Unlock()
	return nil
}

func (c *Catalog) mergeFn() func(map[string]cost.RateCard, string) (cost.RateCard, error) {
	if c.merge != nil {
		return c.merge
	}
	return MergeSlices
}

func firstRegion(slices map[string]cost.RateCard) string {
	regions := make([]string, 0, len(slices))
	for r := range slices {
		regions = append(regions, r)
	}
	sort.Strings(regions)
	return regions[0]
}

// SetStatus records that a region without data is loading or unavailable. It
// never touches a region that already has a slice: a failed refresh must keep
// serving the last good data, and ready only ever comes from SetSlice.
func (c *Catalog) SetStatus(region string, s RegionStatus) {
	if s != StatusLoading && s != StatusUnavailable {
		return
	}
	if !ValidRegion(region) {
		return
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.slices[region]; ok {
		return
	}
	c.status[region] = s
}

// Status reports the region's state. A region nobody has mentioned yet is
// loading, because it is the state a wanted region starts in.
func (c *Catalog) Status(region string) RegionStatus {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.statusLocked(strings.TrimSpace(region))
}

func (c *Catalog) statusLocked(region string) RegionStatus {
	if _, ok := c.slices[region]; ok {
		return StatusReady
	}
	if s, ok := c.status[region]; ok {
		return s
	}
	return StatusLoading
}

// PriceUnit prices unit in region from loaded data only. The merged pricer's own
// unknown-region fallback is deliberately not used: it cannot tell "region not
// loaded yet" from "region AWS does not have", and callers need the former
// flagged through RegionDataStatus.
// PriceUnit runs on API request goroutines and projection snapshots, so a panic
// in the pricer is contained and reported as "unavailable" instead of failing the
// request or the process. The Catalog has no logger, so it only counts the panic.
func (c *Catalog) PriceUnit(unit executor.CostUnit, region string) (result cost.PriceResult) {
	defer func() {
		if p := recover(); p != nil {
			metrics.CostRatesPanicsTotal.WithLabelValues("price").Inc()
			result = cost.PriceResult{
				Source:           cost.PriceSourceUnknown,
				Matched:          false,
				RegionDataStatus: string(StatusUnavailable),
			}
		}
	}()
	region = strings.TrimSpace(region)
	if region == "" {
		region = c.defaultRegion
	}

	// Snapshot the decision inputs together so the pricer and the ready set that
	// led to choosing it come from the same SetSlice generation.
	c.mu.RLock()
	pricer := c.pricer
	_, regionReady := c.slices[region]
	_, defaultReady := c.slices[c.defaultRegion]
	regionStatus := c.statusLocked(region)
	defaultStatus := c.statusLocked(c.defaultRegion)
	c.mu.RUnlock()

	switch {
	case regionReady:
		res := pricer.PriceUnit(unit, region)
		// A ready region can still lack one variant (say an RDS engine AWS does
		// not offer there). The merged pricer then quietly prices it from its
		// internal default region, which would present another region's rate as
		// this one's with no flag, and may even name the internal borrowed
		// default. A ready region answers exactly or not at all.
		if res.Source == cost.PriceSourceDefaultFallback {
			return cost.PriceResult{ResolvedRegion: region, Source: cost.PriceSourceUnknown}
		}
		return res
	case defaultReady:
		res := pricer.PriceUnit(unit, c.defaultRegion)
		// An unmatched unit keeps the pricer's unknown shape: labelling it a
		// default fallback would claim a price source that does not exist. The
		// status stays so callers still learn the requested region is not loaded.
		if res.Matched {
			res.Source = cost.PriceSourceDefaultFallback
			res.FallbackRegion = c.defaultRegion
			res.ResolvedRegion = c.defaultRegion
		}
		res.RegionDataStatus = string(regionStatus)
		return res
	default:
		return cost.PriceResult{
			ResolvedRegion:   region,
			Source:           cost.PriceSourceUnknown,
			RegionDataStatus: string(defaultStatus),
		}
	}
}

// SupportedRegions returns the sorted regions that are ready.
func (c *Catalog) SupportedRegions() []string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make([]string, 0, len(c.slices))
	for r := range c.slices {
		out = append(out, r)
	}
	sort.Strings(out)
	return out
}

// DefaultRegion returns the configured default pricing region.
func (c *Catalog) DefaultRegion() string { return c.defaultRegion }

// Currency returns the currency of every catalog rate.
func (c *Catalog) Currency() string { return "USD" }

// RateCardVersion returns the merged card's version, or "" when nothing is loaded.
func (c *Catalog) RateCardVersion() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.version
}

// Snapshot returns a copy of the merged card's source entries (empty when
// nothing is loaded).
func (c *Catalog) Snapshot() []cost.SourceEntry {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return append([]cost.SourceEntry{}, c.entries...)
}
