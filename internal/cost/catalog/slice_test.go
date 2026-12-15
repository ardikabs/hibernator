/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package catalog

import (
	"context"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/ardikabs/hibernator/internal/cost"
	"github.com/ardikabs/hibernator/internal/cost/ratesgen"
	"github.com/ardikabs/hibernator/internal/executor"
)

const (
	keyLinux = "os=linux"
	keyMySQL = "engine=mysql,multiAZ=false"
)

var sliceSpotSource = cost.SourceEntry{
	Offer:       OfferSpot,
	URL:         "https://spot.example/spot-advisor-data.json",
	PublishedAt: "2026-12-13",
}

// sliceSpot covers regions beyond the one a slice is built for, as the real
// advisor file does, so tests prove the other regions are dropped.
func sliceSpot() ratesgen.SpotAdvisor {
	return ratesgen.SpotAdvisor{
		"us-east-1":  {"linux": {"m5.large": 60, "m5.xlarge": 50}},
		"eu-west-1":  {"linux": {"m5.large": 70}},
		"ap-south-1": {"linux": {"m5.large": 80}},
	}
}

// sliceData builds n SKUs per set; base differs per region so a merged card can
// be checked for the right region's rate.
func sliceData(region string, base float64, n int) RegionData {
	linux := map[string]float64{}
	mysql := map[string]float64{}
	for i := 0; i < n; i++ {
		linux[fmt.Sprintf("m5.s%d", i)] = base + float64(i)*0.01
		mysql[fmt.Sprintf("db.r5.s%d", i)] = base*2 + float64(i)*0.01
	}
	linux["m5.large"] = base
	linux["m5.xlarge"] = base * 2
	mysql["db.r5.large"] = base * 3
	return RegionData{
		Region: region,
		EC2:    ratesgen.VariantRates{keyLinux: linux},
		RDS:    ratesgen.VariantRates{keyMySQL: mysql},
		Sources: []cost.SourceEntry{
			{Offer: OfferEC2, URL: "https://pricing.example/AmazonEC2/" + region + "/index.json", Version: "e1", PublishedAt: "2026-12-14T21:59:58Z"},
			{Offer: OfferRDS, URL: "https://pricing.example/AmazonRDS/" + region + "/index.json", Version: "r1", PublishedAt: "2026-12-14T21:04:33Z"},
		},
	}
}

func mustSlice(t *testing.T, region string, base float64, n int) cost.RateCard {
	t.Helper()
	slice, err := BuildSlice(region, sliceData(region, base, n), sliceSpot(), sliceSpotSource, nil)
	if err != nil {
		t.Fatalf("BuildSlice(%s): %v", region, err)
	}
	return slice
}

func regionKeys(svc cost.ServiceRates) []string {
	set := map[string]struct{}{}
	for _, byRegion := range svc.Variants {
		for region := range byRegion {
			set[region] = struct{}{}
		}
	}
	for region := range svc.SpotDiscountPct {
		set[region] = struct{}{}
	}
	out := make([]string, 0, len(set))
	for region := range set {
		out = append(out, region)
	}
	sort.Strings(out)
	return out
}

func TestBuildSlice_OnlyRequestedRegion(t *testing.T) {
	slice := mustSlice(t, "eu-west-1", 0.1, 3)

	if slice.Provider != "aws" || slice.Currency != "USD" {
		t.Errorf("provider/currency = %q/%q", slice.Provider, slice.Currency)
	}
	if slice.DefaultRegion != "eu-west-1" {
		t.Errorf("DefaultRegion = %q, want eu-west-1", slice.DefaultRegion)
	}
	for name, svc := range slice.Services {
		if got := regionKeys(svc); !reflect.DeepEqual(got, []string{"eu-west-1"}) {
			t.Errorf("%s region keys = %v, want only eu-west-1", name, got)
		}
	}

	ec2 := slice.Services["ec2"]
	if got := ec2.Variants[keyLinux]["eu-west-1"]["m5.large"]; got != 0.1 {
		t.Errorf("ec2 m5.large = %v, want 0.1", got)
	}
	if got := ec2.SpotDiscountPct["eu-west-1"]["linux"]["m5.large"]; got != 70 {
		t.Errorf("spot m5.large = %v, want 70", got)
	}
	if got := slice.Services["rds"].Variants[keyMySQL]["eu-west-1"]["db.r5.large"]; got != 0.3 {
		t.Errorf("rds db.r5.large = %v, want 0.3", got)
	}

	var offers []string
	for _, e := range slice.Source.Entries {
		offers = append(offers, e.Offer)
	}
	if !reflect.DeepEqual(offers, []string{OfferEC2, OfferRDS, OfferSpot}) {
		t.Errorf("source offers = %v", offers)
	}
	if slice.Version != "2026-12-14" {
		t.Errorf("Version = %q, want 2026-12-14", slice.Version)
	}
}

func TestBuildSlice_WithoutSpotSourceStillShipsOnDemand(t *testing.T) {
	// A zero source means the spot refresh failed this cycle; on-demand rates
	// must not be held back by it, even if stale advisor data is passed in.
	slice, err := BuildSlice("us-east-1", sliceData("us-east-1", 0.1, 3), sliceSpot(), cost.SourceEntry{}, nil)
	if err != nil {
		t.Fatalf("BuildSlice: %v", err)
	}

	if len(slice.Services["ec2"].SpotDiscountPct) != 0 {
		t.Errorf("spot discounts = %v, want none", slice.Services["ec2"].SpotDiscountPct)
	}
	if got := slice.Services["ec2"].Variants[keyLinux]["us-east-1"]["m5.large"]; got != 0.1 {
		t.Errorf("ec2 m5.large = %v, want 0.1", got)
	}
	if len(slice.Source.Entries) != 2 {
		t.Fatalf("sources = %+v, want EC2 and RDS only", slice.Source.Entries)
	}
	for _, e := range slice.Source.Entries {
		if e.Offer == OfferSpot {
			t.Errorf("unexpected spot source %+v", e)
		}
	}
}

func TestBuildSlice_RejectsBadRegionBeforeWork(t *testing.T) {
	cases := []struct {
		name, region string
		data         RegionData
		want         string
	}{
		{"path traversal", "../etc", sliceData("../etc", 0.1, 2), `invalid region "../etc"`},
		{"empty", "", sliceData("", 0.1, 2), "invalid region"},
		{"data for another region", "us-east-1", sliceData("eu-west-1", 0.1, 2), "eu-west-1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := BuildSlice(tc.region, tc.data, sliceSpot(), sliceSpotSource, nil)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want it to contain %q", err, tc.want)
			}
		})
	}
}

func TestBuildSlice_EmptyRateSetsFail(t *testing.T) {
	noEC2 := sliceData("us-east-1", 0.1, 2)
	noEC2.EC2 = nil
	noRDS := sliceData("us-east-1", 0.1, 2)
	noRDS.RDS = ratesgen.VariantRates{}

	for name, data := range map[string]RegionData{"ec2": noEC2, "rds": noRDS} {
		t.Run(name, func(t *testing.T) {
			_, err := BuildSlice("us-east-1", data, sliceSpot(), sliceSpotSource, nil)
			if err == nil || !strings.Contains(err.Error(), name+": no rates for region us-east-1") {
				t.Fatalf("err = %v", err)
			}
		})
	}
}

func TestBuildSlice_RetentionGuardAgainstPrevious(t *testing.T) {
	previous := mustSlice(t, "us-east-1", 0.1, 10)

	// 5 of ~13 SKUs retained: well under the 90% floor.
	_, err := BuildSlice("us-east-1", sliceData("us-east-1", 0.1, 3), sliceSpot(), sliceSpotSource, &previous)
	if err == nil || !strings.Contains(err.Error(), "retention") {
		t.Fatalf("err = %v, want a retention error", err)
	}

	if _, err := BuildSlice("us-east-1", sliceData("us-east-1", 0.1, 10), sliceSpot(), sliceSpotSource, &previous); err != nil {
		t.Fatalf("same SKU count must pass the guard: %v", err)
	}
}

func TestBuildSlice_EnforcesSliceByteBudget(t *testing.T) {
	// ~70k SKUs is comfortably past 2 MiB once pretty-printed.
	_, err := BuildSlice("us-east-1", sliceData("us-east-1", 0.1, 70000), sliceSpot(), sliceSpotSource, nil)
	if err == nil || !strings.Contains(err.Error(), "byte limit") {
		t.Fatalf("err = %v, want the byte limit error", err)
	}
}

func TestBuildSlice_FromFetchedFixtures(t *testing.T) {
	srv := newFakeAWS(t)
	f := srv.fetcher()
	data, err := f.FetchRegion(context.Background(), "eu-west-1", DefaultRDSEngines())
	if err != nil {
		t.Fatalf("FetchRegion: %v", err)
	}
	spot, spotEntry, err := f.FetchSpot(context.Background())
	if err != nil {
		t.Fatalf("FetchSpot: %v", err)
	}

	slice, err := BuildSlice("eu-west-1", data, spot, spotEntry, nil)
	if err != nil {
		t.Fatalf("BuildSlice: %v", err)
	}
	if got := slice.Services["ec2"].Variants[keyLinux]["eu-west-1"]["m5.large"]; got != 0.096 {
		t.Errorf("m5.large = %v, want 0.096", got)
	}
	if got := slice.Services["ec2"].SpotDiscountPct["eu-west-1"]["linux"]["m5.large"]; got != 66 {
		t.Errorf("spot m5.large = %v, want 66", got)
	}
	wantURL := srv.URL + "/offers/v1.0/aws/AmazonEC2/current/eu-west-1/index.json"
	found := false
	for _, e := range slice.Source.Entries {
		found = found || e.URL == wantURL
	}
	if !found {
		t.Errorf("no source entry with the concrete region url %s in %+v", wantURL, slice.Source.Entries)
	}
}

func TestMergeSlices_UnionAndDefault(t *testing.T) {
	us := mustSlice(t, "us-east-1", 0.1, 3)
	eu := mustSlice(t, "eu-west-1", 0.2, 3)
	// The advisor file is shared, so both slices carry it; the newer copy wins.
	eu.Source.Entries = append([]cost.SourceEntry(nil), eu.Source.Entries...)
	for i := range eu.Source.Entries {
		switch eu.Source.Entries[i].Offer {
		case OfferSpot:
			eu.Source.Entries[i].PublishedAt = "2026-12-15"
		case OfferEC2:
			eu.Source.Entries[i].PublishedAt = "2026-12-16T01:00:00Z"
		}
	}
	slices := map[string]cost.RateCard{"us-east-1": us, "eu-west-1": eu}

	merged, err := MergeSlices(slices, "us-east-1")
	if err != nil {
		t.Fatalf("MergeSlices: %v", err)
	}

	if merged.Provider != "aws" || merged.Currency != "USD" || merged.DefaultRegion != "us-east-1" {
		t.Errorf("header = %q/%q/%q", merged.Provider, merged.Currency, merged.DefaultRegion)
	}
	if merged.Version != "2026-12-16" {
		t.Errorf("Version = %q, want newest date 2026-12-16", merged.Version)
	}

	ec2, rds := merged.Services["ec2"], merged.Services["rds"]
	if !reflect.DeepEqual(ec2.VariantDimensions, []string{"os"}) || ec2.VariantDefaults["os"] != "linux" {
		t.Errorf("ec2 dims/defaults = %v/%v", ec2.VariantDimensions, ec2.VariantDefaults)
	}
	if !reflect.DeepEqual(rds.VariantDimensions, []string{"engine", "multiAZ"}) || rds.VariantDefaults["engine"] != "mysql" {
		t.Errorf("rds dims/defaults = %v/%v", rds.VariantDimensions, rds.VariantDefaults)
	}
	for region, want := range map[string][2]float64{"us-east-1": {0.1, 0.3}, "eu-west-1": {0.2, 0.6}} {
		if got := ec2.Variants[keyLinux][region]["m5.large"]; got != want[0] {
			t.Errorf("ec2 %s m5.large = %v, want %v", region, got, want[0])
		}
		if got := rds.Variants[keyMySQL][region]["db.r5.large"]; got != want[1] {
			t.Errorf("rds %s db.r5.large = %v, want %v", region, got, want[1])
		}
	}
	if got := ec2.SpotDiscountPct["us-east-1"]["linux"]["m5.large"]; got != 60 {
		t.Errorf("us spot = %v, want 60", got)
	}
	if got := ec2.SpotDiscountPct["eu-west-1"]["linux"]["m5.large"]; got != 70 {
		t.Errorf("eu spot = %v, want 70", got)
	}

	// Two per-region EC2 and RDS entries plus one shared spot entry.
	var got []string
	for _, e := range merged.Source.Entries {
		got = append(got, e.Offer+"|"+e.URL+"|"+e.PublishedAt)
	}
	want := []string{
		"AmazonEC2|https://pricing.example/AmazonEC2/eu-west-1/index.json|2026-12-16T01:00:00Z",
		"AmazonEC2|https://pricing.example/AmazonEC2/us-east-1/index.json|2026-12-14T21:59:58Z",
		"AmazonRDS|https://pricing.example/AmazonRDS/eu-west-1/index.json|2026-12-14T21:04:33Z",
		"AmazonRDS|https://pricing.example/AmazonRDS/us-east-1/index.json|2026-12-14T21:04:33Z",
		"SpotAdvisor|https://spot.example/spot-advisor-data.json|2026-12-15",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("entries =\n%v\nwant\n%v", got, want)
	}
}

func TestMergeSlices_IsDeterministicAndDoesNotAliasInput(t *testing.T) {
	slices := map[string]cost.RateCard{
		"us-east-1":  mustSlice(t, "us-east-1", 0.1, 3),
		"eu-west-1":  mustSlice(t, "eu-west-1", 0.2, 3),
		"ap-south-1": mustSlice(t, "ap-south-1", 0.3, 3),
	}

	first, err := MergeSlices(slices, "eu-west-1")
	if err != nil {
		t.Fatalf("MergeSlices: %v", err)
	}
	want, err := ratesgen.MarshalCard(first, 0)
	if err != nil {
		t.Fatalf("MarshalCard: %v", err)
	}
	for i := 0; i < 10; i++ {
		again, err := MergeSlices(slices, "eu-west-1")
		if err != nil {
			t.Fatalf("MergeSlices: %v", err)
		}
		got, _ := ratesgen.MarshalCard(again, 0)
		if string(got) != string(want) {
			t.Fatalf("run %d produced different output", i)
		}
	}

	// A later refresh swaps slices while the merged card is in use, so the
	// merged card must own its maps.
	first.Services["ec2"].Variants[keyLinux]["us-east-1"]["m5.large"] = 99
	if got := slices["us-east-1"].Services["ec2"].Variants[keyLinux]["us-east-1"]["m5.large"]; got != 0.1 {
		t.Errorf("merge aliased the input slice: rate = %v", got)
	}
}

func TestMergeSlices_MissingDefaultErrors(t *testing.T) {
	slices := map[string]cost.RateCard{"eu-west-1": mustSlice(t, "eu-west-1", 0.2, 3)}

	_, err := MergeSlices(slices, "us-east-1")
	if err == nil || !strings.Contains(err.Error(), "us-east-1") {
		t.Fatalf("err = %v, want it to name the missing default region", err)
	}
	if _, err := MergeSlices(nil, "us-east-1"); err == nil {
		t.Fatal("empty input must error")
	}
}

func TestMergeSlices_RejectsInvalidRegionKey(t *testing.T) {
	slices := map[string]cost.RateCard{
		"us-east-1": mustSlice(t, "us-east-1", 0.1, 3),
		"../evil":   mustSlice(t, "us-east-1", 0.1, 3),
	}
	_, err := MergeSlices(slices, "us-east-1")
	if err == nil || !strings.Contains(err.Error(), `invalid region "../evil"`) {
		t.Fatalf("err = %v", err)
	}
}

func TestMergeSlices_RejectsSliceHoldingAnotherRegion(t *testing.T) {
	slices := map[string]cost.RateCard{
		"us-east-1": mustSlice(t, "us-east-1", 0.1, 3),
		"eu-west-1": mustSlice(t, "us-east-1", 0.1, 3), // filed under the wrong key
	}
	_, err := MergeSlices(slices, "us-east-1")
	if err == nil || !strings.Contains(err.Error(), "eu-west-1") {
		t.Fatalf("err = %v, want it to name eu-west-1", err)
	}
}

func TestMergeSlices_MismatchedVariantShapeNamesService(t *testing.T) {
	t.Run("dimensions", func(t *testing.T) {
		eu := mustSlice(t, "eu-west-1", 0.2, 3)
		rds := eu.Services["rds"]
		rds.VariantDimensions = []string{"engine"}
		eu.Services["rds"] = rds

		_, err := MergeSlices(map[string]cost.RateCard{"us-east-1": mustSlice(t, "us-east-1", 0.1, 3), "eu-west-1": eu}, "us-east-1")
		if err == nil || !strings.Contains(err.Error(), `"rds"`) || !strings.Contains(err.Error(), "dimensions") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("defaults", func(t *testing.T) {
		eu := mustSlice(t, "eu-west-1", 0.2, 3)
		ec2 := eu.Services["ec2"]
		ec2.VariantDefaults = map[string]string{"os": "windows"}
		eu.Services["ec2"] = ec2

		_, err := MergeSlices(map[string]cost.RateCard{"us-east-1": mustSlice(t, "us-east-1", 0.1, 3), "eu-west-1": eu}, "us-east-1")
		if err == nil || !strings.Contains(err.Error(), `"ec2"`) || !strings.Contains(err.Error(), "defaults") {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestMergedCardLoadsIntoStaticPricer(t *testing.T) {
	merged, err := MergeSlices(map[string]cost.RateCard{
		"us-east-1": mustSlice(t, "us-east-1", 0.1, 3),
		"eu-west-1": mustSlice(t, "eu-west-1", 0.2, 3),
	}, "us-east-1")
	if err != nil {
		t.Fatalf("MergeSlices: %v", err)
	}
	pricer, err := cost.NewStaticPricer(merged, "us-east-1")
	if err != nil {
		t.Fatalf("NewStaticPricer: %v", err)
	}

	ec2 := executor.CostUnit{Provider: "aws", Service: "ec2", SKU: "m5.large", Quantity: 1}
	rds := executor.CostUnit{Provider: "aws", Service: "rds", SKU: "db.r5.large", Quantity: 1,
		Attributes: map[string]string{"engine": "mysql", "multiAZ": "false"}}
	spot := executor.CostUnit{Provider: "aws", Service: "ec2", SKU: "m5.large", Quantity: 1,
		Attributes: map[string]string{"capacityType": "spot"}}

	cases := []struct {
		name   string
		unit   executor.CostUnit
		region string
		want   float64
	}{
		{"ec2 us", ec2, "us-east-1", 0.1},
		{"ec2 eu", ec2, "eu-west-1", 0.2},
		{"rds us", rds, "us-east-1", 0.3},
		{"rds eu", rds, "eu-west-1", 0.6},
		{"spot us", spot, "us-east-1", 0.04}, // 0.1 at 60% off
		{"spot eu", spot, "eu-west-1", 0.06}, // 0.2 at 70% off
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := pricer.PriceUnit(tc.unit, tc.region)
			if !got.Matched || got.Source != cost.PriceSourceExactRegion || got.ResolvedRegion != tc.region {
				t.Fatalf("result = %+v, want an exact %s match", got, tc.region)
			}
			if got.HourlyUSD != tc.want {
				t.Errorf("HourlyUSD = %v, want %v", got.HourlyUSD, tc.want)
			}
		})
	}
}
