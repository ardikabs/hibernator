/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package cost

import (
	"math"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ardikabs/hibernator/internal/executor"
)

func variantEC2Card() RateCard {
	return RateCard{
		Provider:      "aws",
		Version:       "test",
		DefaultRegion: "us-east-1",
		Services: map[string]ServiceRates{
			"ec2": {
				VariantDimensions: []string{"os"},
				VariantDefaults:   map[string]string{"os": "linux"},
				Variants: map[string]map[string]map[string]float64{
					"os=linux": {
						"us-east-1": {"m5.large": 0.096},
						"eu-west-1": {"m5.large": 0.107},
					},
					"os=windows": {
						"us-east-1": {"m5.large": 0.188},
					},
				},
				SpotDiscountPct: map[string]map[string]map[string]float64{
					"us-east-1": {"linux": {"m5.large": 59}},
				},
			},
		},
	}
}

func ec2Unit(sku string, attrs map[string]string) executor.CostUnit {
	return executor.CostUnit{
		Provider:   executor.CostProviderAWS,
		Service:    executor.CostServiceEC2,
		SKU:        sku,
		Quantity:   1,
		Attributes: attrs,
	}
}

func TestNewStaticPricer_DefaultsAndMetadata(t *testing.T) {
	p := NewStaticPricer(variantEC2Card(), "")
	assert.Equal(t, DefaultBaselineRegion, p.DefaultRegion())
	assert.Equal(t, "USD", p.Currency())
	assert.Equal(t, "test", p.RateCardVersion())
	assert.Equal(t, []string{"eu-west-1", "us-east-1"}, p.SupportedRegions())

	pOverride := NewStaticPricer(RateCard{}, "eu-west-1")
	assert.Equal(t, "eu-west-1", pOverride.DefaultRegion())
	assert.Equal(t, "USD", pOverride.Currency())
	assert.Equal(t, []string{DefaultBaselineRegion}, pOverride.SupportedRegions())
}

func TestStaticPricer_SupportedRegionsReturnsDefensiveCopy(t *testing.T) {
	p := NewStaticPricer(variantEC2Card(), "")

	got := p.SupportedRegions()
	require.Equal(t, []string{"eu-west-1", "us-east-1"}, got)
	got[0] = "mutated-region"

	assert.Equal(t, []string{"eu-west-1", "us-east-1"}, p.SupportedRegions())
}

func TestStaticPricer_ConcurrentReads(t *testing.T) {
	p := NewStaticPricer(variantEC2Card(), "")

	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				res := p.PriceUnit(ec2Unit("m5.large", map[string]string{"capacityType": "spot"}), "us-east-1")
				assert.True(t, res.Matched)
				assert.Equal(t, 0.0394, res.HourlyUSD)
				assert.Equal(t, []string{"eu-west-1", "us-east-1"}, p.SupportedRegions())
			}
		}()
	}
	wg.Wait()
}

func TestPriceUnit_VariantExactRate(t *testing.T) {
	p := NewStaticPricer(variantEC2Card(), "")

	res := p.PriceUnit(ec2Unit("m5.large", map[string]string{"os": "windows"}), "us-east-1")
	require.True(t, res.Matched)
	assert.Equal(t, 0.188, res.HourlyUSD)
	assert.Equal(t, PriceSourceExactRegion, res.Source)
	assert.Equal(t, "us-east-1", res.ResolvedRegion)
	assert.Empty(t, res.FallbackRegion)
	assert.Empty(t, res.RegionDataStatus)
}

func TestPriceUnit_VariantDefaultsApply(t *testing.T) {
	p := NewStaticPricer(variantEC2Card(), "")

	res := p.PriceUnit(ec2Unit("m5.large", nil), "")
	require.True(t, res.Matched)
	assert.Equal(t, 0.096, res.HourlyUSD)
	assert.Equal(t, PriceSourceExactRegion, res.Source)
	assert.Equal(t, "us-east-1", res.ResolvedRegion)
}

func TestPriceUnit_VariantRegionFallback(t *testing.T) {
	p := NewStaticPricer(variantEC2Card(), "")

	res := p.PriceUnit(ec2Unit("m5.large", map[string]string{"os": "windows"}), "eu-west-1")
	require.True(t, res.Matched)
	assert.Equal(t, 0.188, res.HourlyUSD)
	assert.Equal(t, PriceSourceDefaultFallback, res.Source)
	assert.Equal(t, "us-east-1", res.FallbackRegion)
	assert.Equal(t, "us-east-1", res.ResolvedRegion)
}

func TestPriceUnit_UnmatchedInputs(t *testing.T) {
	p := NewStaticPricer(variantEC2Card(), "")

	cases := []struct {
		name string
		unit executor.CostUnit
	}{
		{"unknown SKU", ec2Unit("m5.nonexistent", nil)},
		{"empty SKU", ec2Unit("  ", nil)},
		{"unknown service", executor.CostUnit{Provider: executor.CostProviderAWS, Service: "eks", SKU: "m5.large", Quantity: 1}},
		{"mismatched provider", executor.CostUnit{Provider: "gcp", Service: executor.CostServiceEC2, SKU: "m5.large", Quantity: 1}},
		{"unknown variant", ec2Unit("m5.large", map[string]string{"os": "rhel"})},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := p.PriceUnit(tc.unit, "us-east-1")
			assert.False(t, res.Matched)
			assert.Equal(t, PriceSourceUnknown, res.Source)
		})
	}
}

func TestPriceUnit_RDSEngineMultiAZVariant(t *testing.T) {
	card := RateCard{
		Provider:      "aws",
		DefaultRegion: "us-east-1",
		Services: map[string]ServiceRates{
			"RDS": {
				VariantDimensions: []string{"engine", "multiAZ"},
				VariantDefaults:   map[string]string{"engine": "mysql", "multiAZ": "false"},
				Variants: map[string]map[string]map[string]float64{
					"engine=postgres,multiAZ=true": {
						"us-east-1": {"db.r6g.large": 0.48},
					},
					"engine=postgres,multiAZ=false": {
						"us-east-1": {"db.r6g.large": 0.24},
					},
				},
			},
		},
	}
	p := NewStaticPricer(card, "")

	unit := executor.CostUnit{
		Provider:   executor.CostProviderAWS,
		Service:    executor.CostServiceRDS,
		SKU:        "db.r6g.large",
		Quantity:   1,
		Attributes: map[string]string{"engine": "Postgres", "multiAZ": "true"},
	}
	res := p.PriceUnit(unit, "us-east-1")
	require.True(t, res.Matched)
	assert.Equal(t, 0.48, res.HourlyUSD)
	assert.Equal(t, PriceSourceExactRegion, res.Source)
}

func TestPriceUnit_SpotDiscountApplied(t *testing.T) {
	p := NewStaticPricer(variantEC2Card(), "")

	res := p.PriceUnit(ec2Unit("m5.large", map[string]string{"capacityType": "spot"}), "us-east-1")
	require.True(t, res.Matched)
	assert.Equal(t, 0.0394, res.HourlyUSD)
	assert.Equal(t, 59.0, res.SpotDiscountPct)
	assert.False(t, res.SpotUnavailable)
}

func TestPriceUnit_SpotUnavailableFlagged(t *testing.T) {
	p := NewStaticPricer(variantEC2Card(), "")

	// windows has no advisor entry in the fixture.
	res := p.PriceUnit(ec2Unit("m5.large", map[string]string{"capacityType": "spot", "os": "windows"}), "us-east-1")
	require.True(t, res.Matched)
	assert.Equal(t, 0.188, res.HourlyUSD)
	assert.Zero(t, res.SpotDiscountPct)
	assert.True(t, res.SpotUnavailable)

	card := variantEC2Card()
	svc := card.Services["ec2"]
	svc.SpotDiscountPct = nil
	card.Services["ec2"] = svc
	p2 := NewStaticPricer(card, "")
	res = p2.PriceUnit(ec2Unit("m5.large", map[string]string{"capacityType": "spot"}), "us-east-1")
	require.True(t, res.Matched)
	assert.Equal(t, 0.096, res.HourlyUSD)
	assert.True(t, res.SpotUnavailable)
}

func TestPriceUnit_SpotDiscountRegionFallback(t *testing.T) {
	p := NewStaticPricer(variantEC2Card(), "")

	// ap-south-1 has no rate, so the price falls back to us-east-1; the discount
	// then comes from us-east-1 too because price and discount share a region.
	res := p.PriceUnit(ec2Unit("m5.large", map[string]string{"capacityType": "spot"}), "ap-south-1")
	require.True(t, res.Matched)
	assert.Equal(t, PriceSourceDefaultFallback, res.Source)
	assert.Equal(t, "us-east-1", res.ResolvedRegion)
	assert.Equal(t, 59.0, res.SpotDiscountPct)
	assert.False(t, res.SpotUnavailable)
}

func TestPriceUnit_SpotDiscountNeverBorrowedFromOtherRegion(t *testing.T) {
	p := NewStaticPricer(variantEC2Card(), "")

	// eu-west-1 has a linux rate but no advisor entry while us-east-1 has one.
	// Borrowing us-east-1's discount would present a guess as an exact-region price.
	res := p.PriceUnit(ec2Unit("m5.large", map[string]string{"capacityType": "spot"}), "eu-west-1")
	require.True(t, res.Matched)
	assert.Equal(t, PriceSourceExactRegion, res.Source)
	assert.Equal(t, "eu-west-1", res.ResolvedRegion)
	assert.Equal(t, 0.107, res.HourlyUSD, "on-demand rate is the upper bound")
	assert.Zero(t, res.SpotDiscountPct)
	assert.True(t, res.SpotUnavailable)
}

func TestRoundFloat(t *testing.T) {
	assert.Equal(t, 0.1235, RoundFloat(0.12346, 4))
	assert.Equal(t, 12.35, RoundFloat(12.345, 2))
	assert.Equal(t, 0.0, RoundFloat(math.NaN(), 4))
	assert.Equal(t, 0.0, RoundFloat(math.Inf(1), 4))
	assert.Equal(t, 0.0, RoundFloat(math.Inf(-1), 4))
}
