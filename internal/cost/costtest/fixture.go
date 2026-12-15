/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

// Package costtest holds pricing fixtures for tests of code that consumes a
// cost.Pricer.
//
// EVERYTHING HERE IS TEST DATA. The prices are invented round numbers chosen so
// expected totals can be worked out by hand; they are not AWS prices and must
// never be used outside tests. Real rates only ever come from the official AWS
// price lists, downloaded at runtime by the catalog runner.
package costtest

import (
	"math"
	"testing"

	"github.com/ardikabs/hibernator/internal/cost"
	"github.com/ardikabs/hibernator/internal/cost/catalog"
)

// FixtureDefaultRegion is the default region of every fixture pricer.
const FixtureDefaultRegion = "us-east-1"

// regionFactor scales the synthetic us-east-1 prices so tests can tell regions
// apart. Regions not listed use otherRegionFactor.
var regionFactor = map[string]float64{
	"us-east-1":      1.0,
	"eu-west-1":      1.1,
	"ap-southeast-1": 1.2,
}

const otherRegionFactor = 1.5

// Synthetic us-east-1 hourly prices, by variant then SKU.
var (
	ec2Linux = map[string]float64{
		"m6i.large":  0.100,
		"c6i.xlarge": 0.200,
	}
	ec2Windows = map[string]float64{
		"m6i.large": 0.200,
	}

	rdsMySQL = map[string]float64{
		"db.r6g.large": 0.200,
	}
	rdsPostgres = map[string]float64{
		"db.r6g.large": 0.250,
	}
)

// Synthetic Spot Advisor discounts (percent off on-demand), Linux only, so a
// Spot unit on Windows exercises the "no advisor entry" path.
var spotLinux = map[string]float64{
	"m6i.large":  60,
	"c6i.xlarge": 70,
}

// FixturePricer returns a pricer over synthetic rates for us-east-1 plus each
// region given, loaded as per-region slices exactly as the runtime catalog holds
// them. A region that is not loaded behaves as in production: it is reported
// loading and priced from the default region.
//
// Prices: us-east-1 is the base, eu-west-1 costs 1.1x, ap-southeast-1 1.2x and
// any other region 1.5x. EC2 is offered as Linux (and Windows for m6i.large at
// twice the Linux price); RDS as MySQL and PostgreSQL, where Multi-AZ doubles the
// single-AZ price. Spot discounts are 60% (m6i.large) and 70% (c6i.xlarge) on
// Linux.
func FixturePricer(t testing.TB, regions ...string) cost.Pricer {
	t.Helper()

	c := catalog.NewCatalog(FixtureDefaultRegion)
	loaded := map[string]bool{}
	for _, region := range append([]string{FixtureDefaultRegion}, regions...) {
		if loaded[region] {
			continue
		}
		loaded[region] = true
		if err := c.SetSlice(region, fixtureSlice(region)); err != nil {
			t.Fatalf("costtest: load fixture region %q: %v", region, err)
		}
	}
	return c
}

func fixtureSlice(region string) cost.RateCard {
	factor, ok := regionFactor[region]
	if !ok {
		factor = otherRegionFactor
	}

	scale := func(in map[string]float64, mult float64) map[string]map[string]float64 {
		out := make(map[string]float64, len(in))
		for sku, price := range in {
			// Rounded so 0.100 * 1.2 is 0.12, not 0.12000000000000001.
			out[sku] = math.Round(price*factor*mult*1e4) / 1e4
		}
		return map[string]map[string]float64{region: out}
	}

	return cost.RateCard{
		Provider:      "aws",
		Currency:      "USD",
		DefaultRegion: region,
		Services: map[string]cost.ServiceRates{
			"ec2": {
				VariantDimensions: []string{"os"},
				VariantDefaults:   map[string]string{"os": "linux"},
				Variants: map[string]map[string]map[string]float64{
					"os=linux":   scale(ec2Linux, 1),
					"os=windows": scale(ec2Windows, 1),
				},
				SpotDiscountPct: map[string]map[string]map[string]float64{
					region: {"linux": spotLinux},
				},
			},
			"rds": {
				VariantDimensions: []string{"engine", "multiAZ"},
				VariantDefaults:   map[string]string{"engine": "mysql", "multiAZ": "false"},
				Variants: map[string]map[string]map[string]float64{
					"engine=mysql,multiaz=false":    scale(rdsMySQL, 1),
					"engine=mysql,multiaz=true":     scale(rdsMySQL, 2),
					"engine=postgres,multiaz=false": scale(rdsPostgres, 1),
					"engine=postgres,multiaz=true":  scale(rdsPostgres, 2),
				},
			},
		},
		Source: &cost.RateCardSource{Entries: []cost.SourceEntry{
			{Offer: catalog.OfferEC2, URL: "test-data://ec2", Version: "fixture", PublishedAt: "2026-12-01T00:00:00Z"},
			{Offer: catalog.OfferRDS, URL: "test-data://rds", Version: "fixture", PublishedAt: "2026-12-01T00:00:00Z"},
			{Offer: catalog.OfferSpot, URL: "test-data://spot", PublishedAt: "2026-12-01"},
		}},
	}
}
