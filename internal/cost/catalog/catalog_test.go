/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package catalog

import (
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/go-logr/logr"
	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"

	"github.com/ardikabs/hibernator/internal/cost"
	"github.com/ardikabs/hibernator/internal/executor"
	"github.com/ardikabs/hibernator/internal/metrics"
)

const (
	regUS = "us-east-1"
	regEU = "eu-west-1"
	regAP = "ap-south-1"

	keyLinux = "os=linux"
	keyMySQL = "engine=mysql,multiAZ=false"
)

func mustSlice(t *testing.T, region string, base float64, n int) cost.RateCard {
	t.Helper()
	linux := map[string]float64{
		"m5.large":  cost.RoundFloat(base, 4),
		"m5.xlarge": cost.RoundFloat(base*2, 4),
	}
	mysql := map[string]float64{
		"db.r5.large": cost.RoundFloat(base*3, 4),
	}
	for i := 0; i < n; i++ {
		linux[fmt.Sprintf("m5.s%d", i)] = cost.RoundFloat(base+float64(i)*0.01, 4)
		mysql[fmt.Sprintf("db.r5.s%d", i)] = cost.RoundFloat(base*2+float64(i)*0.01, 4)
	}
	spotPct := 60.0
	switch region {
	case regEU:
		spotPct = 70.0
	case regAP:
		spotPct = 80.0
	}
	return cost.RateCard{
		SchemaVersion: cost.CostModelSchemaVersion,
		Provider:      "aws",
		Version:       "2026-12-14",
		Currency:      "USD",
		DefaultRegion: region,
		Services: map[string]cost.ServiceRates{
			"ec2": {
				VariantDimensions: []string{"os"},
				VariantDefaults:   map[string]string{"os": "linux"},
				Variants: map[string]map[string]map[string]float64{
					keyLinux: {region: linux},
				},
				SpotDiscountPct: map[string]map[string]map[string]float64{
					region: {"linux": {"m5.large": spotPct}},
				},
			},
			"rds": {
				VariantDimensions: []string{"engine", "multiAZ"},
				VariantDefaults:   map[string]string{"engine": "mysql", "multiAZ": "false"},
				Variants: map[string]map[string]map[string]float64{
					keyMySQL: {region: mysql},
				},
			},
		},
		Source: &cost.RateCardSource{Entries: []cost.SourceEntry{
			{Offer: OfferEC2, URL: "https://pricing.example/AmazonEC2/" + region + "/index.json", Version: "e1", PublishedAt: "2026-12-14T21:59:58Z"},
			{Offer: OfferRDS, URL: "https://pricing.example/AmazonRDS/" + region + "/index.json", Version: "r1", PublishedAt: "2026-12-14T21:04:33Z"},
			{Offer: OfferSpot, URL: "https://spot.example/spot-advisor-data.json", PublishedAt: "2026-12-13"},
		}},
	}
}

func metricValue(t *testing.T, m prometheus.Metric) float64 {
	t.Helper()
	var out dto.Metric
	if err := m.Write(&out); err != nil {
		t.Fatal(err)
	}
	if out.Counter != nil {
		return out.Counter.GetValue()
	}
	return out.Gauge.GetValue()
}

var (
	catEC2 = executor.CostUnit{Provider: "aws", Service: "ec2", SKU: "m5.large", Quantity: 1}
	catRDS = executor.CostUnit{Provider: "aws", Service: "rds", SKU: "db.r5.large", Quantity: 1,
		Attributes: map[string]string{"engine": "mysql", "multiAZ": "false"}}
)

func setSlice(t *testing.T, c *Catalog, region string, base float64) {
	t.Helper()
	if err := c.SetSlice(region, mustSlice(t, region, base, 3)); err != nil {
		t.Fatalf("SetSlice(%s): %v", region, err)
	}
}

func TestCatalog_NothingLoadedReportsLoading(t *testing.T) {
	c := NewCatalog(regUS)

	got := c.PriceUnit(catEC2, regEU)
	want := cost.PriceResult{ResolvedRegion: regEU, Source: cost.PriceSourceUnknown, RegionDataStatus: StatusLoading}
	if got != want {
		t.Errorf("PriceUnit(eu) = %+v, want %+v", got, want)
	}

	// A blank region means "the default", and that is what the caller must be told is missing.
	got = c.PriceUnit(catEC2, "  ")
	want = cost.PriceResult{ResolvedRegion: regUS, Source: cost.PriceSourceUnknown, RegionDataStatus: StatusLoading}
	if got != want {
		t.Errorf("PriceUnit(blank) = %+v, want %+v", got, want)
	}

	if regions := c.SupportedRegions(); len(regions) != 0 {
		t.Errorf("SupportedRegions = %v, want none", regions)
	}
	if v := c.RateCardVersion(); v != "" {
		t.Errorf("RateCardVersion = %q, want empty", v)
	}
	if snap := c.Snapshot(); snap == nil || len(snap) != 0 {
		t.Errorf("Snapshot = %#v, want empty non-nil", snap)
	}
	if s := c.Status(regUS); s != StatusLoading {
		t.Errorf("Status(default) = %q, want loading", s)
	}
	if c.DefaultRegion() != regUS || c.Currency() != "USD" {
		t.Errorf("DefaultRegion/Currency = %q/%q", c.DefaultRegion(), c.Currency())
	}

	c.SetStatus(regUS, StatusUnavailable)
	got = c.PriceUnit(catEC2, regEU)
	if got.Matched || got.RegionDataStatus != StatusUnavailable || got.Source != cost.PriceSourceUnknown {
		t.Errorf("after default unavailable = %+v, want unmatched/unavailable", got)
	}
}

func TestCatalog_FallbackToDefaultFlagsLoading(t *testing.T) {
	c := NewCatalog(regUS)
	setSlice(t, c, regUS, 0.1)

	got := c.PriceUnit(catEC2, regEU)
	want := cost.PriceResult{
		HourlyUSD:        0.1,
		ResolvedRegion:   regUS,
		FallbackRegion:   regUS,
		Source:           cost.PriceSourceDefaultFallback,
		Matched:          true,
		RegionDataStatus: StatusLoading,
	}
	if got != want {
		t.Errorf("PriceUnit(eu) = %+v, want %+v", got, want)
	}
}

func TestCatalog_FallbackFlagsUnavailableAfterSetStatus(t *testing.T) {
	c := NewCatalog(regUS)
	setSlice(t, c, regUS, 0.1)
	c.SetStatus(regEU, StatusUnavailable)

	got := c.PriceUnit(catRDS, regEU)
	want := cost.PriceResult{
		HourlyUSD:        0.3,
		ResolvedRegion:   regUS,
		FallbackRegion:   regUS,
		Source:           cost.PriceSourceDefaultFallback,
		Matched:          true,
		RegionDataStatus: StatusUnavailable,
	}
	if got != want {
		t.Errorf("PriceUnit(eu) = %+v, want %+v", got, want)
	}
	if s := c.Status(regEU); s != StatusUnavailable {
		t.Errorf("Status(eu) = %q, want unavailable", s)
	}

	// Going back to loading (a retry started) must be reflected too.
	c.SetStatus(regEU, StatusLoading)
	if got := c.PriceUnit(catRDS, regEU); got.RegionDataStatus != StatusLoading {
		t.Errorf("RegionDataStatus = %q, want loading", got.RegionDataStatus)
	}
}

func TestCatalog_ReadyRegionIsExact(t *testing.T) {
	c := NewCatalog(regUS)
	setSlice(t, c, regUS, 0.1)
	setSlice(t, c, regEU, 0.2)

	cases := []struct {
		name   string
		unit   executor.CostUnit
		region string
		want   float64
		wantIn string
	}{
		{"ec2 eu", catEC2, regEU, 0.2, regEU},
		{"rds eu", catRDS, regEU, 0.6, regEU},
		{"ec2 us", catEC2, regUS, 0.1, regUS},
		{"blank is default", catEC2, "", 0.1, regUS},
		{"whitespace trimmed", catEC2, " " + regEU + " ", 0.2, regEU},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := c.PriceUnit(tc.unit, tc.region)
			want := cost.PriceResult{
				HourlyUSD:      tc.want,
				ResolvedRegion: tc.wantIn,
				Source:         cost.PriceSourceExactRegion,
				Matched:        true,
			}
			if got != want {
				t.Errorf("PriceUnit = %+v, want %+v", got, want)
			}
			if got.RegionDataStatus != "" {
				t.Errorf("RegionDataStatus = %q, want empty", got.RegionDataStatus)
			}
		})
	}

	spot := executor.CostUnit{Provider: "aws", Service: "ec2", SKU: "m5.large", Quantity: 1,
		Attributes: map[string]string{"capacityType": "spot"}}
	if got := c.PriceUnit(spot, regEU); got.HourlyUSD != 0.06 || got.SpotDiscountPct != 70 {
		t.Errorf("spot eu = %+v, want 0.06 at 70%% off", got)
	}
}

func TestCatalog_ReadyRegionWithUnknownSKUIsUnmatchedNotFlagged(t *testing.T) {
	c := NewCatalog(regUS)
	setSlice(t, c, regUS, 0.1)
	setSlice(t, c, regEU, 0.2)

	unit := catEC2
	unit.SKU = "nope.large"
	got := c.PriceUnit(unit, regEU)
	if got.Matched || got.Source != cost.PriceSourceUnknown || got.RegionDataStatus != "" {
		t.Errorf("PriceUnit = %+v, want unmatched with empty RegionDataStatus", got)
	}
}

func TestCatalog_SupportedRegionsOnlyReady(t *testing.T) {
	c := NewCatalog(regUS)
	c.SetStatus(regAP, StatusLoading)
	c.SetStatus(regEU, StatusUnavailable)
	if got := c.SupportedRegions(); len(got) != 0 {
		t.Fatalf("SupportedRegions = %v, want none before any slice", got)
	}

	setSlice(t, c, regUS, 0.1)
	setSlice(t, c, "ca-central-1", 0.3)
	setSlice(t, c, regAP, 0.4)

	want := []string{regAP, "ca-central-1", regUS}
	if got := c.SupportedRegions(); !reflect.DeepEqual(got, want) {
		t.Errorf("SupportedRegions = %v, want %v", got, want)
	}
	if s := c.Status(regEU); s != StatusUnavailable {
		t.Errorf("Status(eu) = %q, want unavailable", s)
	}
	if s := c.Status(regAP); s != StatusReady {
		t.Errorf("Status(ap) = %q, want ready", s)
	}
}

func TestCatalog_VersionAndSnapshotTrackMergedCard(t *testing.T) {
	c := NewCatalog(regUS)
	setSlice(t, c, regUS, 0.1)
	if v := c.RateCardVersion(); v != "2026-12-14" {
		t.Errorf("RateCardVersion = %q, want 2026-12-14", v)
	}
	one := len(c.Snapshot())
	setSlice(t, c, regEU, 0.2)
	if two := len(c.Snapshot()); two <= one {
		t.Errorf("Snapshot entries = %d after second region, want more than %d", two, one)
	}

	// Callers get a copy: scribbling on it must not corrupt the catalog.
	snap := c.Snapshot()
	snap[0].Offer = "tampered"
	if c.Snapshot()[0].Offer == "tampered" {
		t.Error("Snapshot aliases the catalog's merged source entries")
	}
}

func TestCatalog_SetStatusNeverDowngradesReadyRegion(t *testing.T) {
	c := NewCatalog(regUS)
	setSlice(t, c, regUS, 0.1)
	setSlice(t, c, regEU, 0.2)

	// A failed refresh reports unavailable/loading; last-good data must keep serving.
	c.SetStatus(regEU, StatusUnavailable)
	c.SetStatus(regEU, StatusLoading)
	c.SetStatus(regUS, StatusUnavailable)

	for _, region := range []string{regUS, regEU} {
		if s := c.Status(region); s != StatusReady {
			t.Errorf("Status(%s) = %q, want ready", region, s)
		}
	}
	got := c.PriceUnit(catEC2, regEU)
	if !got.Matched || got.HourlyUSD != 0.2 || got.Source != cost.PriceSourceExactRegion || got.RegionDataStatus != "" {
		t.Errorf("PriceUnit(eu) = %+v, want exact 0.2 with no status", got)
	}

	// Ready only ever comes from SetSlice.
	c.SetStatus(regAP, StatusReady)
	if s := c.Status(regAP); s != StatusLoading {
		t.Errorf("Status(ap) after SetStatus(ready) = %q, want loading", s)
	}
	c.SetStatus(regAP, StatusUnavailable)
	c.SetStatus(regAP, StatusReady)
	if s := c.Status(regAP); s != StatusUnavailable {
		t.Errorf("Status(ap) after SetStatus(ready) = %q, want unavailable unchanged", s)
	}
	if got := c.SupportedRegions(); !reflect.DeepEqual(got, []string{regEU, regUS}) {
		t.Errorf("SupportedRegions = %v", got)
	}
}

func TestCatalog_SetSliceClearsTransientStatus(t *testing.T) {
	c := NewCatalog(regUS)
	setSlice(t, c, regUS, 0.1)
	c.SetStatus(regEU, StatusUnavailable)
	setSlice(t, c, regEU, 0.2)
	if s := c.Status(regEU); s != StatusReady {
		t.Errorf("Status(eu) = %q, want ready", s)
	}
}

func TestCatalog_SetSliceReplacesRegionData(t *testing.T) {
	c := NewCatalog(regUS)
	setSlice(t, c, regUS, 0.1)
	setSlice(t, c, regUS, 0.5)
	if got := c.PriceUnit(catEC2, regUS); got.HourlyUSD != 0.5 {
		t.Errorf("HourlyUSD = %v, want 0.5 after refresh", got.HourlyUSD)
	}
}

func TestCatalog_DefaultReadyAfterOtherRegion(t *testing.T) {
	c := NewCatalog(regUS)
	// The merge needs a present default region, so the non-default slice must
	// still be servable before the default arrives.
	setSlice(t, c, regEU, 0.2)

	if got := c.SupportedRegions(); !reflect.DeepEqual(got, []string{regEU}) {
		t.Errorf("SupportedRegions = %v, want [eu-west-1]", got)
	}
	if c.DefaultRegion() != regUS {
		t.Errorf("DefaultRegion = %q, want %q", c.DefaultRegion(), regUS)
	}

	got := c.PriceUnit(catEC2, regEU)
	want := cost.PriceResult{HourlyUSD: 0.2, ResolvedRegion: regEU, Source: cost.PriceSourceExactRegion, Matched: true}
	if got != want {
		t.Errorf("PriceUnit(eu) = %+v, want %+v", got, want)
	}

	// No default data: a region without data cannot be estimated from anything.
	got = c.PriceUnit(catEC2, regAP)
	want = cost.PriceResult{ResolvedRegion: regAP, Source: cost.PriceSourceUnknown, RegionDataStatus: StatusLoading}
	if got != want {
		t.Errorf("PriceUnit(ap) = %+v, want %+v", got, want)
	}
	got = c.PriceUnit(catEC2, "")
	want = cost.PriceResult{ResolvedRegion: regUS, Source: cost.PriceSourceUnknown, RegionDataStatus: StatusLoading}
	if got != want {
		t.Errorf("PriceUnit(blank) = %+v, want %+v", got, want)
	}

	// Once the default arrives, fallback pricing starts working.
	setSlice(t, c, regUS, 0.1)
	got = c.PriceUnit(catEC2, regAP)
	want = cost.PriceResult{
		HourlyUSD:        0.1,
		ResolvedRegion:   regUS,
		FallbackRegion:   regUS,
		Source:           cost.PriceSourceDefaultFallback,
		Matched:          true,
		RegionDataStatus: StatusLoading,
	}
	if got != want {
		t.Errorf("PriceUnit(ap) after default = %+v, want %+v", got, want)
	}
	if got := c.PriceUnit(catEC2, regEU); got.HourlyUSD != 0.2 || got.RegionDataStatus != "" {
		t.Errorf("PriceUnit(eu) after default = %+v", got)
	}
}

func TestCatalog_InvalidRegionRejected(t *testing.T) {
	c := NewCatalog(regUS)
	us := mustSlice(t, regUS, 0.1, 3)
	eu := mustSlice(t, regEU, 0.2, 3)

	for _, region := range []string{"", "../etc/passwd", "US-EAST-1", "us-east", "us-east-1/x"} {
		if err := c.SetSlice(region, us); err == nil {
			t.Errorf("SetSlice(%q) = nil, want an error", region)
		}
		c.SetStatus(region, StatusUnavailable)
		if s := c.Status(region); s != StatusLoading {
			t.Errorf("Status(%q) = %q, want loading (never recorded)", region, s)
		}
	}

	// A slice holding another region's data must not be filed under this one.
	if err := c.SetSlice(regUS, eu); err == nil {
		t.Error("SetSlice(us, eu slice) = nil, want an error")
	}
	if err := c.SetSlice(regUS, cost.RateCard{}); err == nil {
		t.Error("SetSlice(us, empty slice) = nil, want an error")
	}

	// A slice without valid source metadata must be rejected cleanly.
	noSource := mustSlice(t, regUS, 0.1, 3)
	noSource.Source = nil
	if err := c.SetSlice(regUS, noSource); err == nil {
		t.Error("SetSlice(us, nil source) = nil, want an error")
	}
	badDate := mustSlice(t, regUS, 0.1, 3)
	badDate.Source = &cost.RateCardSource{Entries: []cost.SourceEntry{
		{Offer: OfferEC2, URL: "https://ec2", PublishedAt: "not-a-date"},
	}}
	if err := c.SetSlice(regUS, badDate); err == nil {
		t.Error("SetSlice(us, bad publishedAt) = nil, want an error")
	}

	if got := c.SupportedRegions(); len(got) != 0 {
		t.Errorf("SupportedRegions = %v, want none after only rejected input", got)
	}
	if got := c.PriceUnit(catEC2, regUS); got.Matched || got.RegionDataStatus != StatusLoading {
		t.Errorf("PriceUnit = %+v, want unmatched/loading", got)
	}
}

func TestCatalog_FailedSetSliceKeepsPreviousData(t *testing.T) {
	c := NewCatalog(regUS)
	setSlice(t, c, regUS, 0.1)
	if err := c.SetSlice(regUS, mustSlice(t, regEU, 0.2, 3)); err == nil {
		t.Fatal("SetSlice with wrong-region slice = nil, want an error")
	}
	if got := c.PriceUnit(catEC2, regUS); got.HourlyUSD != 0.1 || got.RegionDataStatus != "" {
		t.Errorf("PriceUnit = %+v, want last-good 0.1", got)
	}
}

func TestCatalog_BlankDefaultRegionUsesBaseline(t *testing.T) {
	if got := NewCatalog("  ").DefaultRegion(); got != cost.DefaultBaselineRegion {
		t.Errorf("DefaultRegion = %q, want %q", got, cost.DefaultBaselineRegion)
	}
}

func TestCatalog_ConcurrentReadsDuringSwap(t *testing.T) {
	c := NewCatalog(regUS)
	setSlice(t, c, regUS, 0.1)

	slices := map[string]cost.RateCard{
		regEU:          mustSlice(t, regEU, 0.2, 3),
		regAP:          mustSlice(t, regAP, 0.4, 3),
		"ca-central-1": mustSlice(t, "ca-central-1", 0.3, 3),
	}

	stop := make(chan struct{})
	var readers sync.WaitGroup
	for i := 0; i < 8; i++ {
		readers.Add(1)
		go func() {
			defer readers.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				// The default region is ready from the start, so every answer must
				// be a matched price, whichever merged card is current.
				got := c.PriceUnit(catEC2, regEU)
				if !got.Matched {
					t.Errorf("PriceUnit(eu) unmatched mid-swap: %+v", got)
					return
				}
				switch got.RegionDataStatus {
				case "":
					if got.HourlyUSD != 0.2 {
						t.Errorf("exact eu price = %v, want 0.2", got.HourlyUSD)
						return
					}
				case StatusLoading:
					if got.HourlyUSD != 0.1 || got.FallbackRegion != regUS {
						t.Errorf("fallback = %+v, want 0.1 from us-east-1", got)
						return
					}
				default:
					t.Errorf("unexpected RegionDataStatus %q", got.RegionDataStatus)
					return
				}
				_ = c.SupportedRegions()
				_ = c.Status(regAP)
				_ = c.Snapshot()
				_ = c.RateCardVersion()
			}
		}()
	}

	// Concurrent writers must not lose each other's slices.
	var writers sync.WaitGroup
	for region, slice := range slices {
		writers.Add(1)
		go func() {
			defer writers.Done()
			for i := 0; i < 20; i++ {
				if err := c.SetSlice(region, slice); err != nil {
					t.Errorf("SetSlice(%s): %v", region, err)
					return
				}
				c.SetStatus(region, StatusUnavailable)
			}
		}()
	}
	writers.Wait()
	close(stop)
	readers.Wait()

	want := []string{regAP, "ca-central-1", regEU, regUS}
	if got := c.SupportedRegions(); !reflect.DeepEqual(got, want) {
		t.Errorf("SupportedRegions = %v, want %v", got, want)
	}
}

// pgUnit is an RDS variant that only some test slices carry.
var pgUnit = executor.CostUnit{Provider: "aws", Service: "rds", SKU: "db.r5.large", Quantity: 1,
	Attributes: map[string]string{"engine": "postgres", "multiAZ": "false"}}

// withPostgres adds a postgres variant to the slice's RDS service, which
// mustSlice does not generate.
func withPostgres(slice cost.RateCard, region string, rate float64) cost.RateCard {
	slice.Services["rds"].Variants["engine=postgres,multiAZ=false"] = map[string]map[string]float64{
		region: {"db.r5.large": rate},
	}
	return slice
}

func TestCatalog_ReadyRegionMissingVariantIsUnmatchedNotFallback(t *testing.T) {
	c := NewCatalog(regUS)
	if err := c.SetSlice(regUS, withPostgres(mustSlice(t, regUS, 0.1, 3), regUS, 0.9)); err != nil {
		t.Fatalf("SetSlice(us): %v", err)
	}
	setSlice(t, c, regEU, 0.2) // ready, but no postgres variant

	got := c.PriceUnit(pgUnit, regEU)
	want := cost.PriceResult{ResolvedRegion: regEU, Source: cost.PriceSourceUnknown}
	if got != want {
		t.Errorf("PriceUnit(postgres, eu) = %+v, want %+v", got, want)
	}

	// The default region itself still prices the variant exactly.
	got = c.PriceUnit(pgUnit, regUS)
	want = cost.PriceResult{HourlyUSD: 0.9, ResolvedRegion: regUS, Source: cost.PriceSourceExactRegion, Matched: true}
	if got != want {
		t.Errorf("PriceUnit(postgres, us) = %+v, want %+v", got, want)
	}
}

func TestCatalog_ReadyRegionMissingVariantDoesNotLeakInternalDefault(t *testing.T) {
	c := NewCatalog(regUS) // configured default never loads in this test
	if err := c.SetSlice(regAP, withPostgres(mustSlice(t, regAP, 0.4, 3), regAP, 0.8)); err != nil {
		t.Fatalf("SetSlice(ap): %v", err)
	}
	setSlice(t, c, regEU, 0.2)

	// ap-south-1 is the merged card's borrowed default; it must not show up as a fallback.
	got := c.PriceUnit(pgUnit, regEU)
	want := cost.PriceResult{ResolvedRegion: regEU, Source: cost.PriceSourceUnknown}
	if got != want {
		t.Errorf("PriceUnit(postgres, eu) = %+v, want %+v", got, want)
	}
	if got.FallbackRegion != "" {
		t.Errorf("FallbackRegion = %q, want empty", got.FallbackRegion)
	}
}

func TestCatalog_UnmatchedUnitInDefaultRegionKeepsUnknownShape(t *testing.T) {
	c := NewCatalog(regUS)
	setSlice(t, c, regUS, 0.1)

	unit := catEC2
	unit.SKU = "nope.large"
	got := c.PriceUnit(unit, regEU)
	want := cost.PriceResult{ResolvedRegion: regUS, Source: cost.PriceSourceUnknown, RegionDataStatus: StatusLoading}
	if got != want {
		t.Errorf("PriceUnit(unknown sku, eu) = %+v, want %+v", got, want)
	}

	c.SetStatus(regEU, StatusUnavailable)
	unit = catEC2
	unit.Service = "s3"
	got = c.PriceUnit(unit, regEU)
	want = cost.PriceResult{ResolvedRegion: regUS, Source: cost.PriceSourceUnknown, RegionDataStatus: StatusUnavailable}
	if got != want {
		t.Errorf("PriceUnit(unknown service, eu) = %+v, want %+v", got, want)
	}
}

func TestCatalog_MarkLoading(t *testing.T) {
	c := NewCatalog(regUS)
	setSlice(t, c, regUS, 0.1)
	c.SetStatus(regEU, StatusUnavailable)

	// MarkLoading never downgrades a ready region or clobbers unavailable.
	c.MarkLoading(regUS)
	c.MarkLoading(regEU)
	c.MarkLoading(regAP)
	c.MarkLoading("../bad")

	if got := c.Status(regUS); got != StatusReady {
		t.Errorf("Status(us) = %q, want ready", got)
	}
	if got := c.Status(regEU); got != StatusUnavailable {
		t.Errorf("Status(eu) = %q, want unavailable (must not flap to loading)", got)
	}
	if got := c.Status(regAP); got != StatusLoading {
		t.Errorf("Status(ap) = %q, want loading", got)
	}
	if _, recorded := c.snap.Load().status["../bad"]; recorded {
		t.Error("invalid region must not be recorded in status map")
	}
}

type panickingPricer struct{}

func (panickingPricer) PriceUnit(executor.CostUnit, string) cost.PriceResult {
	panic("pricer exploded")
}

func panicCount(t *testing.T, routine string) float64 {
	t.Helper()
	return metricValue(t, metrics.CostRatesPanicsTotal.WithLabelValues(routine))
}

func TestCatalog_PriceUnitPanicReturnsUnavailable(t *testing.T) {
	c := NewCatalog(regUS)
	c.newPricer = func(cost.RateCard, string) unitPricer {
		return panickingPricer{}
	}
	setSlice(t, c, regUS, 0.1)
	before := panicCount(t, "price")

	var got cost.PriceResult
	func() {
		defer func() {
			if r := recover(); r != nil {
				t.Fatalf("PriceUnit let a panic escape: %v", r)
			}
		}()
		got = c.PriceUnit(catEC2, regUS)
	}()

	want := cost.PriceResult{Source: cost.PriceSourceUnknown, Matched: false, RegionDataStatus: StatusUnavailable}
	if got != want {
		t.Errorf("PriceUnit after panic = %+v, want %+v", got, want)
	}
	if d := panicCount(t, "price") - before; d != 1 {
		t.Errorf("price panics counter delta = %v, want 1", d)
	}

	// The same panic through the default-fallback branch is contained too.
	if got := c.PriceUnit(catEC2, regEU); got != want {
		t.Errorf("fallback PriceUnit after panic = %+v, want %+v", got, want)
	}
}

func TestCatalog_SetSlicePanicReturnsError(t *testing.T) {
	c := NewCatalog(regUS)
	setSlice(t, c, regUS, 0.1)
	versionBefore := c.RateCardVersion()
	before := panicCount(t, "set_slice")

	c.newPricer = func(cost.RateCard, string) unitPricer {
		panic("pricer exploded")
	}
	var err error
	func() {
		defer func() {
			if r := recover(); r != nil {
				t.Fatalf("SetSlice let a panic escape: %v", r)
			}
		}()
		err = c.SetSlice(regEU, mustSlice(t, regEU, 0.2, 3))
	}()

	if err == nil || !strings.Contains(err.Error(), "pricer exploded") || !strings.Contains(err.Error(), regEU) {
		t.Errorf("SetSlice error = %v, want one naming the region and the panic", err)
	}
	if d := panicCount(t, "set_slice") - before; d != 1 {
		t.Errorf("set_slice panics counter delta = %v, want 1", d)
	}
	// The failed swap must leave the previous data serving and the lock free.
	if got := c.SupportedRegions(); !reflect.DeepEqual(got, []string{regUS}) {
		t.Errorf("SupportedRegions = %v, want only %s", got, regUS)
	}
	if c.RateCardVersion() != versionBefore {
		t.Error("a panicking SetSlice changed the served version")
	}
	c.newPricer = nil
	if err := c.SetSlice(regEU, mustSlice(t, regEU, 0.2, 3)); err != nil {
		t.Errorf("SetSlice after a recovered panic = %v, want nil (a lock was left held?)", err)
	}
}

func TestCatalog_LoadFromStore(t *testing.T) {
	t.Run("loads valid directory and seals missing regions as unavailable", func(t *testing.T) {
		store := newStore(t)
		manifest := cost.Manifest{
			SchemaVersion: cost.CostModelSchemaVersion,
			Version:       "2026-12-15",
			GeneratedAt:   "2026-12-15T12:00:00Z",
			Providers: map[string]cost.ProviderManifest{
				"aws": {Regions: []string{regEU, regUS}},
			},
		}
		writeManifestFile(t, store, marshalJSON(t, manifest))
		writeSliceFile(t, store, regUS, marshalJSON(t, mustSlice(t, regUS, 0.1, 3)))
		writeSliceFile(t, store, regEU, marshalJSON(t, mustSlice(t, regEU, 0.2, 3)))

		c := NewCatalog(regUS)
		c.MarkLoading(regAP) // must be cleared once LoadFromStore seals the catalog
		loaded := c.LoadFromStore(store, logr.Discard())
		if loaded != 2 {
			t.Fatalf("LoadFromStore = %d, want 2", loaded)
		}

		if got := c.SupportedRegions(); !reflect.DeepEqual(got, []string{regEU, regUS}) {
			t.Errorf("SupportedRegions = %v, want [%s %s]", got, regEU, regUS)
		}
		if got := c.Status(regUS); got != StatusReady {
			t.Errorf("Status(us) = %q, want ready", got)
		}
		if got := c.Status(regEU); got != StatusReady {
			t.Errorf("Status(eu) = %q, want ready", got)
		}
		if got := c.Status(regAP); got != StatusUnavailable {
			t.Errorf("Status(ap) = %q, want unavailable (not stuck in loading)", got)
		}

		// Exact loaded region prices cleanly.
		if got := c.PriceUnit(catEC2, regEU); !got.Matched || got.HourlyUSD != 0.2 || got.RegionDataStatus != "" {
			t.Errorf("PriceUnit(eu) = %+v, want matched 0.2 with empty status", got)
		}
		// Unloaded region falls back to default with StatusUnavailable.
		got := c.PriceUnit(catEC2, regAP)
		want := cost.PriceResult{
			HourlyUSD:        0.1,
			ResolvedRegion:   regUS,
			FallbackRegion:   regUS,
			Source:           cost.PriceSourceDefaultFallback,
			Matched:          true,
			RegionDataStatus: StatusUnavailable,
		}
		if got != want {
			t.Errorf("PriceUnit(ap) = %+v, want %+v", got, want)
		}
	})

	t.Run("missing dir degrades cleanly to unavailable", func(t *testing.T) {
		store := Store{Dir: filepath.Join(t.TempDir(), "does-not-exist")}
		c := NewCatalog(regUS)
		if loaded := c.LoadFromStore(store, logr.Discard()); loaded != 0 {
			t.Fatalf("LoadFromStore = %d, want 0", loaded)
		}
		if got := c.Status(regUS); got != StatusUnavailable {
			t.Errorf("Status(us) = %q, want unavailable", got)
		}
		if got := c.PriceUnit(catEC2, regEU); got.Matched || got.RegionDataStatus != StatusUnavailable {
			t.Errorf("PriceUnit(eu) = %+v, want unmatched/unavailable", got)
		}
	})

	t.Run("empty dir degrades cleanly to unavailable", func(t *testing.T) {
		c := NewCatalog(regUS)
		if loaded := c.LoadFromStore(Store{}, logr.Discard()); loaded != 0 {
			t.Fatalf("LoadFromStore = %d, want 0", loaded)
		}
		if got := c.Status(regUS); got != StatusUnavailable {
			t.Errorf("Status(us) = %q, want unavailable", got)
		}
	})

	t.Run("incompatible manifest schemaVersion rejects entire directory", func(t *testing.T) {
		store := newStore(t)
		manifest := cost.Manifest{
			SchemaVersion: "v99",
			Version:       "2026-12-15",
			GeneratedAt:   "2026-12-15T12:00:00Z",
		}
		writeManifestFile(t, store, marshalJSON(t, manifest))
		writeSliceFile(t, store, regUS, marshalJSON(t, mustSlice(t, regUS, 0.1, 3)))

		c := NewCatalog(regUS)
		if loaded := c.LoadFromStore(store, logr.Discard()); loaded != 0 {
			t.Fatalf("LoadFromStore = %d, want 0", loaded)
		}
		if got := c.SupportedRegions(); len(got) != 0 {
			t.Errorf("SupportedRegions = %v, want empty", got)
		}
		if got := c.Status(regUS); got != StatusUnavailable {
			t.Errorf("Status(us) = %q, want unavailable", got)
		}
	})

	t.Run("missing manifest still loads valid region slices", func(t *testing.T) {
		store := newStore(t)
		writeSliceFile(t, store, regUS, marshalJSON(t, mustSlice(t, regUS, 0.1, 3)))

		c := NewCatalog(regUS)
		if loaded := c.LoadFromStore(store, logr.Discard()); loaded != 1 {
			t.Fatalf("LoadFromStore = %d, want 1", loaded)
		}
		if got := c.Status(regUS); got != StatusReady {
			t.Errorf("Status(us) = %q, want ready", got)
		}
		if got := c.Status(regEU); got != StatusUnavailable {
			t.Errorf("Status(eu) = %q, want unavailable", got)
		}
	})

	t.Run("skips corrupt and rejected slices without aborting valid ones", func(t *testing.T) {
		store := newStore(t)
		writeManifestFile(t, store, marshalJSON(t, cost.Manifest{
			SchemaVersion: cost.CostModelSchemaVersion,
			Version:       "2026-12-15",
			GeneratedAt:   "2026-12-15T12:00:00Z",
		}))
		writeSliceFile(t, store, regUS, marshalJSON(t, mustSlice(t, regUS, 0.1, 3)))
		writeSliceFile(t, store, regEU, []byte("{corrupt json"))

		noSource := mustSlice(t, regAP, 0.4, 3)
		noSource.Source = nil
		writeSliceFile(t, store, regAP, marshalJSON(t, noSource))

		c := NewCatalog(regUS)
		if loaded := c.LoadFromStore(store, logr.Discard()); loaded != 1 {
			t.Fatalf("LoadFromStore = %d, want 1", loaded)
		}
		if got := c.SupportedRegions(); !reflect.DeepEqual(got, []string{regUS}) {
			t.Errorf("SupportedRegions = %v, want [%s]", got, regUS)
		}
		if got := c.Status(regEU); got != StatusUnavailable {
			t.Errorf("Status(eu) = %q, want unavailable", got)
		}
		if got := c.Status(regAP); got != StatusUnavailable {
			t.Errorf("Status(ap) = %q, want unavailable", got)
		}
	})
}
