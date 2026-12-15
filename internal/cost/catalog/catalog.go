/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

// Package catalog loads pre-built per-region cost rate cards from local disk
// and serves them lock-free through cost.Pricer.
package catalog

import (
	"errors"
	"fmt"
	"maps"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-logr/logr"

	"github.com/ardikabs/hibernator/internal/cost"
	"github.com/ardikabs/hibernator/internal/executor"
	"github.com/ardikabs/hibernator/internal/metrics"
)

const dateLayout = "2006-01-02"

// RegionStatus says whether a region's rate data can be served.
type RegionStatus = cost.PricingStatus

const (
	// StatusReady means a slice for the region is loaded and priced exactly.
	StatusReady = cost.PricingStatusReady

	// StatusLoading means the region's data has not arrived yet; it is the
	// default state of an unsealed catalog before slices are loaded.
	StatusLoading = cost.PricingStatusLoading

	// StatusUnavailable means no rate data is available for the region.
	StatusUnavailable = cost.PricingStatusUnavailable
)

// catalogSnapshot is an immutable publication of the catalog's loaded per-region
// pricers and metadata. Readers load it lock-free via atomic.Pointer; writers
// copy the small top-level maps under writeMu and swap in a new snapshot.
type catalogSnapshot struct {
	pricers map[string]unitPricer
	sources map[string][]cost.SourceEntry
	regions []string
	version string
	entries []cost.SourceEntry
	status  map[string]RegionStatus // transient states of regions without a pricer
	static  bool                    // when true, unloaded regions report StatusUnavailable
}

func (s *catalogSnapshot) statusOf(region string) RegionStatus {
	if _, ok := s.pricers[region]; ok {
		return StatusReady
	}
	if st, ok := s.status[region]; ok {
		return st
	}
	if s.static {
		return StatusUnavailable
	}
	return StatusLoading
}

// Catalog is a cost.Pricer over per-region slices loaded from a curated cost
// model directory (or populated directly in tests via SetSlice). Requests are
// answered lock-free from immutable per-region pricers; a region whose data is
// missing is reported through PriceResult.RegionDataStatus rather than silently
// priced as another region without notice.
type Catalog struct {
	defaultRegion string

	// writeMu serializes mutations (SetSlice, SetStatus, MarkLoading, sealStatic)
	// so concurrent writers never overwrite each other's snapshot updates.
	writeMu sync.Mutex

	// snap holds the latest immutable catalogSnapshot for lock-free reads.
	snap atomic.Pointer[catalogSnapshot]

	// newPricer builds a per-region pricer; defaults to cost.NewStaticPricer
	// unless a test replaces it (e.g. to simulate a panic).
	newPricer func(cost.RateCard, string) unitPricer
}

var _ cost.Pricer = (*Catalog)(nil)

// unitPricer is the part of a per-region pricer the Catalog needs. It is an
// interface only so a test can substitute a pricer that panics.
type unitPricer interface {
	PriceUnit(unit executor.CostUnit, region string) cost.PriceResult
}

// NewCatalog returns an empty catalog. Nothing is ready until SetSlice or
// LoadFromStore is called; before LoadFromStore seals it as static, unloaded
// regions report StatusLoading.
func NewCatalog(defaultRegion string) *Catalog {
	defaultRegion = strings.TrimSpace(defaultRegion)
	if defaultRegion == "" {
		defaultRegion = cost.DefaultBaselineRegion
	}
	c := &Catalog{defaultRegion: defaultRegion}
	c.snap.Store(&catalogSnapshot{})
	return c
}

// LoadFromStore seals the catalog as static (so any region not loaded from disk
// reports StatusUnavailable rather than StatusLoading) and loads all valid
// per-region rate cards from store. Returns the number of regions loaded.
func (c *Catalog) LoadFromStore(store Store, log logr.Logger) int {
	c.sealStatic()

	if store.Dir == "" {
		log.Info("cost model directory is not set; pricing unavailable")
		return 0
	}

	manifest, hasManifest, err := store.LoadManifest()
	if err != nil {
		log.Error(err, "failed to load cost model manifest; pricing unavailable", "dir", store.Dir)
		return 0
	}

	regions, err := store.Regions()
	if err != nil {
		log.Error(err, "failed to list cost model regions; pricing unavailable", "dir", store.Dir)
		return 0
	}

	loaded := 0
	for _, region := range regions {
		slice, ok, err := store.Load(region)
		if err != nil {
			log.Error(err, "skipping unreadable cost model slice", "region", region)
			continue
		}
		if !ok {
			continue
		}
		if err := c.SetSlice(region, slice); err != nil {
			log.Error(err, "skipping rejected cost model slice", "region", region)
			continue
		}
		loaded++
	}

	version := c.RateCardVersion()
	if version == "" && hasManifest {
		version = manifest.Version
	}
	log.Info("loaded cost model from disk", "regions", loaded, "version", version, "dir", store.Dir)
	return loaded
}

func (c *Catalog) sealStatic() {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()

	cur := c.snap.Load()
	var nextStatus map[string]RegionStatus
	for r, st := range cur.status {
		if st == StatusLoading {
			continue
		}
		if nextStatus == nil {
			nextStatus = make(map[string]RegionStatus)
		}
		nextStatus[r] = st
	}

	next := *cur
	next.static = true
	next.status = nextStatus
	c.snap.Store(&next)
}

// SetSlice makes slice the region's data, replacing any previous slice, and
// marks the region ready. On error the catalog is left exactly as it was.
// The catalog keeps slice's maps without deep-copying them, so the caller must
// not mutate slice afterwards.
// SetSlice recovers from a panic in pricer construction and reports it as an
// error so one malformed slice cannot crash the process.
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
	if slice.Source == nil || len(slice.Source.Entries) == 0 {
		return fmt.Errorf("set slice %s: slice carries no source entries", region)
	}
	if _, err := newestDate(slice.Source.Entries); err != nil {
		return fmt.Errorf("set slice %s: %w", region, err)
	}

	c.writeMu.Lock()
	defer c.writeMu.Unlock()

	cur := c.snap.Load()

	nextSources := make(map[string][]cost.SourceEntry, len(cur.sources)+1)
	maps.Copy(nextSources, cur.sources)
	nextSources[region] = append([]cost.SourceEntry(nil), slice.Source.Entries...)

	entries, version, err := mergeSourceEntries(nextSources)
	if err != nil {
		return fmt.Errorf("set slice %s: %w", region, err)
	}

	slice.DefaultRegion = region
	pricer := c.buildPricer(slice, region)

	nextPricers := make(map[string]unitPricer, len(cur.pricers)+1)
	maps.Copy(nextPricers, cur.pricers)
	nextPricers[region] = pricer

	regions := make([]string, 0, len(nextPricers))
	for r := range nextPricers {
		regions = append(regions, r)
	}
	sort.Strings(regions)

	var nextStatus map[string]RegionStatus
	if len(cur.status) > 0 {
		nextStatus = maps.Clone(cur.status)
		delete(nextStatus, region)
	}

	c.snap.Store(&catalogSnapshot{
		pricers: nextPricers,
		sources: nextSources,
		regions: regions,
		version: version,
		entries: entries,
		status:  nextStatus,
		static:  cur.static,
	})
	return nil
}

func (c *Catalog) buildPricer(slice cost.RateCard, region string) unitPricer {
	if c.newPricer != nil {
		return c.newPricer(slice, region)
	}
	return cost.NewStaticPricer(slice, region)
}

// SetStatus records that a region without data is loading or unavailable. It
// never touches a region that already has a slice: ready only ever comes from
// SetSlice.
func (c *Catalog) SetStatus(region string, s RegionStatus) {
	if s != StatusLoading && s != StatusUnavailable {
		return
	}
	if !ValidRegion(region) {
		return
	}

	c.writeMu.Lock()
	defer c.writeMu.Unlock()

	cur := c.snap.Load()
	if _, ok := cur.pricers[region]; ok {
		return
	}
	if cur.status[region] == s {
		return
	}

	nextStatus := make(map[string]RegionStatus, len(cur.status)+1)
	maps.Copy(nextStatus, cur.status)
	nextStatus[region] = s

	next := *cur
	next.status = nextStatus
	c.snap.Store(&next)
}

// MarkLoading records region as loading only when it is valid and neither
// already ready nor already marked unavailable.
func (c *Catalog) MarkLoading(region string) {
	if !ValidRegion(region) {
		return
	}

	c.writeMu.Lock()
	defer c.writeMu.Unlock()

	cur := c.snap.Load()
	if _, ok := cur.pricers[region]; ok {
		return
	}
	if cur.status[region] == StatusUnavailable || cur.status[region] == StatusLoading {
		return
	}

	nextStatus := make(map[string]RegionStatus, len(cur.status)+1)
	maps.Copy(nextStatus, cur.status)
	nextStatus[region] = StatusLoading

	next := *cur
	next.status = nextStatus
	c.snap.Store(&next)
}

// Status reports the region's state. Before LoadFromStore seals the catalog as
// static, an unmentioned region reports StatusLoading; once sealed, unloaded
// regions report StatusUnavailable.
func (c *Catalog) Status(region string) RegionStatus {
	return c.snap.Load().statusOf(strings.TrimSpace(region))
}

// PriceUnit prices unit in region from loaded data only. Each loaded region has
// its own single-region StaticPricer, so a missing variant or SKU in a ready
// region naturally returns PriceSourceUnknown without borrowing another
// region's rate. When the requested region is not loaded, pricing falls back to
// the configured default region (if loaded) and flags RegionDataStatus.
// PriceUnit runs on API request goroutines and projection snapshots, so a panic
// in the pricer is contained and reported as unavailable instead of failing the
// request or the process.
func (c *Catalog) PriceUnit(unit executor.CostUnit, region string) (result cost.PriceResult) {
	defer func() {
		if p := recover(); p != nil {
			metrics.CostRatesPanicsTotal.WithLabelValues("price").Inc()
			result = cost.PriceResult{
				Source:           cost.PriceSourceUnknown,
				Matched:          false,
				RegionDataStatus: StatusUnavailable,
			}
		}
	}()
	region = strings.TrimSpace(region)
	if region == "" {
		region = c.defaultRegion
	}

	snap := c.snap.Load()
	if p, ok := snap.pricers[region]; ok {
		return p.PriceUnit(unit, region)
	}
	if defPricer, ok := snap.pricers[c.defaultRegion]; ok {
		res := defPricer.PriceUnit(unit, c.defaultRegion)
		// An unmatched unit keeps the pricer's unknown shape: labelling it a
		// default fallback would claim a price source that does not exist. The
		// status stays so callers still learn the requested region is not loaded.
		if res.Matched {
			res.Source = cost.PriceSourceDefaultFallback
			res.FallbackRegion = c.defaultRegion
			res.ResolvedRegion = c.defaultRegion
		}
		res.RegionDataStatus = snap.statusOf(region)
		return res
	}
	return cost.PriceResult{
		ResolvedRegion:   region,
		Source:           cost.PriceSourceUnknown,
		RegionDataStatus: snap.statusOf(c.defaultRegion),
	}
}

// SupportedRegions returns a defensive copy of the sorted ready regions.
func (c *Catalog) SupportedRegions() []string {
	regions := c.snap.Load().regions
	out := make([]string, len(regions))
	copy(out, regions)
	return out
}

// DefaultRegion returns the configured default pricing region.
func (c *Catalog) DefaultRegion() string { return c.defaultRegion }

// Currency returns the currency of every catalog rate.
func (c *Catalog) Currency() string { return "USD" }

// RateCardVersion returns the catalog's newest source date, or "" when nothing
// is loaded.
func (c *Catalog) RateCardVersion() string {
	return c.snap.Load().version
}

// Snapshot returns a copy of the catalog's merged source entries (empty non-nil
// when nothing is loaded).
func (c *Catalog) Snapshot() []cost.SourceEntry {
	return append([]cost.SourceEntry{}, c.snap.Load().entries...)
}

// parseSourceDate extracts and validates the leading YYYY-MM-DD date from a
// source's PublishedAt value (either a bare date or an RFC3339 timestamp).
func parseSourceDate(offer, publishedAt string) (string, error) {
	if len(publishedAt) < len(dateLayout) {
		return "", fmt.Errorf("source %s: publishedAt %q is not a date", offer, publishedAt)
	}
	day := publishedAt[:len(dateLayout)]
	if _, err := time.Parse(dateLayout, day); err != nil {
		return "", fmt.Errorf("source %s: publishedAt %q is not a date: %w", offer, publishedAt, err)
	}
	return day, nil
}

// newestDate returns the latest source publication date as YYYY-MM-DD.
func newestDate(sources []cost.SourceEntry) (string, error) {
	if len(sources) == 0 {
		return "", errors.New("no sources: cannot derive card version")
	}
	newest := ""
	for _, s := range sources {
		day, err := parseSourceDate(s.Offer, s.PublishedAt)
		if err != nil {
			return "", err
		}
		if day > newest {
			newest = day
		}
	}
	return newest, nil
}

// mergeSourceEntries unions per-region source entries. Shared offers (such as
// Spot Advisor) collapse duplicates for the same {offer, url} to the newest
// PublishedAt.
func mergeSourceEntries(byRegion map[string][]cost.SourceEntry) ([]cost.SourceEntry, string, error) {
	regions := make([]string, 0, len(byRegion))
	for r := range byRegion {
		regions = append(regions, r)
	}
	sort.Strings(regions)

	type key struct{ offer, url string }
	byKey := map[key]cost.SourceEntry{}
	for _, r := range regions {
		for _, e := range byRegion[r] {
			if _, err := parseSourceDate(e.Offer, e.PublishedAt); err != nil {
				return nil, "", err
			}
			k := key{e.Offer, e.URL}
			if cur, ok := byKey[k]; !ok || e.PublishedAt > cur.PublishedAt {
				byKey[k] = e
			}
		}
	}
	if len(byKey) == 0 {
		return nil, "", errors.New("slices carry no source entries, cannot derive card version")
	}

	entries := make([]cost.SourceEntry, 0, len(byKey))
	newest := ""
	for _, e := range byKey {
		day, err := parseSourceDate(e.Offer, e.PublishedAt)
		if err != nil {
			return nil, "", err
		}
		entries = append(entries, e)
		if day > newest {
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
