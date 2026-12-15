/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package cost

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ardikabs/hibernator/internal/executor"
)

// legacyMultiplierCard is a card in the multiplier shape (base rates scaled by
// region and attribute multipliers) that StaticPricer still supports for overlays
// and custom cards. The numbers are invented test data, not AWS prices.
func legacyMultiplierCard() RateCard {
	return RateCard{
		Provider:      "aws",
		Version:       "test",
		Currency:      "USD",
		DefaultRegion: "us-east-1",
		RegionMultipliers: map[string]float64{
			"us-east-1":      1.00,
			"ap-southeast-1": 1.20,
		},
		Services: map[string]ServiceRates{
			"ec2": {
				BaseRates:            map[string]float64{"m6i.large": 0.096},
				AttributeMultipliers: map[string]float64{"capacityType:spot": 0.35},
			},
			"rds": {
				BaseRates:            map[string]float64{"db.r6g.large": 0.215},
				AttributeMultipliers: map[string]float64{"multiAZ:true": 2.0},
			},
		},
	}
}

func TestStaticPricer_LegacyPrecedenceAndAttributes(t *testing.T) {
	pricer, err := NewStaticPricer(legacyMultiplierCard(), "")
	require.NoError(t, err)
	assert.Equal(t, DefaultBaselineRegion, pricer.DefaultRegion())
	assert.Equal(t, "USD", pricer.Currency())
	assert.NotEmpty(t, pricer.SupportedRegions())

	ec2Unit := executor.CostUnit{
		ResourceKey: "i-1",
		Provider:    executor.CostProviderAWS,
		Service:     executor.CostServiceEC2,
		SKU:         "m6i.large",
		Quantity:    1,
		Attributes:  map[string]string{"os": "linux"},
	}

	// 1. Baseline us-east-1 uses exact-region rate (0.096).
	resUS := pricer.PriceUnit(ec2Unit, "us-east-1")
	require.True(t, resUS.Matched)
	assert.Equal(t, PriceSourceExactRegion, resUS.Source)
	assert.Equal(t, "us-east-1", resUS.ResolvedRegion)
	assert.Empty(t, resUS.FallbackRegion)
	assert.InDelta(t, 0.096, resUS.HourlyUSD, 0.0001)

	// 2. Known non-baseline region applies region multiplier (ap-southeast-1 = 1.20x).
	resSG := pricer.PriceUnit(ec2Unit, "ap-southeast-1")
	require.True(t, resSG.Matched)
	assert.Equal(t, PriceSourceRegionMultiplier, resSG.Source)
	assert.Equal(t, "ap-southeast-1", resSG.ResolvedRegion)
	assert.Empty(t, resSG.FallbackRegion)
	assert.InDelta(t, 0.096*1.20, resSG.HourlyUSD, 0.0001)

	// 3. Unknown region falls back to us-east-1 and discloses fallbackRegion.
	resUnknownReg := pricer.PriceUnit(ec2Unit, "af-south-99")
	require.True(t, resUnknownReg.Matched)
	assert.Equal(t, PriceSourceDefaultFallback, resUnknownReg.Source)
	assert.Equal(t, "us-east-1", resUnknownReg.ResolvedRegion)
	assert.Equal(t, "us-east-1", resUnknownReg.FallbackRegion)
	assert.InDelta(t, 0.096, resUnknownReg.HourlyUSD, 0.0001)

	// 4. Attribute multipliers (EC2 Spot + RDS Multi-AZ).
	spotUnit := executor.CostUnit{
		ResourceKey: "np-spot",
		Provider:    executor.CostProviderAWS,
		Service:     executor.CostServiceEC2,
		SKU:         "m6i.large",
		Quantity:    1,
		Attributes:  map[string]string{"os": "linux", "capacityType": "spot"},
	}
	resSpot := pricer.PriceUnit(spotUnit, "us-east-1")
	require.True(t, resSpot.Matched)
	assert.InDelta(t, 0.096*0.35, resSpot.HourlyUSD, 0.0001)

	rdsUnit := executor.CostUnit{
		ResourceKey: "instance:db1",
		Provider:    executor.CostProviderAWS,
		Service:     executor.CostServiceRDS,
		SKU:         "db.r6g.large",
		Quantity:    1,
		Attributes:  map[string]string{"engine": "postgres", "multiAZ": "true"},
	}
	resRDS := pricer.PriceUnit(rdsUnit, "us-east-1")
	require.True(t, resRDS.Matched)
	assert.InDelta(t, 0.215*2.0, resRDS.HourlyUSD, 0.0001)

	// 4b. Attribute matching is case-insensitive on both attribute key and value.
	resMixedCase := pricer.PriceUnit(executor.CostUnit{
		ResourceKey: "instance:db2",
		Provider:    executor.CostProviderAWS,
		Service:     executor.CostServiceRDS,
		SKU:         "db.r6g.large",
		Quantity:    1,
		Attributes:  map[string]string{"MULTIAZ": "TRUE"},
	}, "us-east-1")
	require.True(t, resMixedCase.Matched)
	assert.InDelta(t, 0.215*2.0, resMixedCase.HourlyUSD, 0.0001)

	// 5. Unknown SKU returns Matched=false.
	resMissing := pricer.PriceUnit(executor.CostUnit{
		Provider: executor.CostProviderAWS,
		Service:  executor.CostServiceEC2,
		SKU:      "x99.megalodon",
		Quantity: 1,
	}, "us-east-1")
	assert.False(t, resMissing.Matched)
	assert.Equal(t, PriceSourceUnknown, resMissing.Source)
}

func TestStaticPricer_MergeOverlayPerRegionSKU(t *testing.T) {
	pricer, err := NewStaticPricer(legacyMultiplierCard(), "us-east-1")
	require.NoError(t, err)

	pricer.MergeOverlay(RateCard{
		Services: map[string]ServiceRates{
			"EC2": {
				RegionOverrides: map[string]map[string]float64{
					"ap-southeast-1": {
						"m6i.large": 0.1234,
					},
				},
			},
		},
	})

	res := pricer.PriceUnit(executor.CostUnit{
		Provider:   executor.CostProviderAWS,
		Service:    executor.CostServiceEC2,
		SKU:        "m6i.large",
		Quantity:   1,
		Attributes: map[string]string{"os": "linux"},
	}, "ap-southeast-1")

	require.True(t, res.Matched)
	assert.Equal(t, PriceSourceExactRegion, res.Source)
	assert.Equal(t, "ap-southeast-1", res.ResolvedRegion)
	assert.InDelta(t, 0.1234, res.HourlyUSD, 0.0001)
}

func variantEC2Card() RateCard {
	return RateCard{
		Provider:          "aws",
		Version:           "test",
		DefaultRegion:     "us-east-1",
		RegionMultipliers: map[string]float64{"us-east-1": 1.0},
		Services: map[string]ServiceRates{
			"ec2": {
				BaseRates:            map[string]float64{"m5.large": 0.096},
				AttributeMultipliers: map[string]float64{"os:windows": 1.85},
				VariantDimensions:    []string{"os"},
				VariantDefaults:      map[string]string{"os": "linux"},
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

func TestPriceUnit_VariantExactRate(t *testing.T) {
	p, err := NewStaticPricer(variantEC2Card(), "")
	require.NoError(t, err)

	res := p.PriceUnit(ec2Unit("m5.large", map[string]string{"os": "windows"}), "us-east-1")
	require.True(t, res.Matched)
	assert.Equal(t, 0.188, res.HourlyUSD)
	assert.Equal(t, PriceSourceExactRegion, res.Source)
}

func TestPriceUnit_VariantDefaultsApply(t *testing.T) {
	p, err := NewStaticPricer(variantEC2Card(), "")
	require.NoError(t, err)

	res := p.PriceUnit(ec2Unit("m5.large", nil), "us-east-1")
	require.True(t, res.Matched)
	assert.Equal(t, 0.096, res.HourlyUSD)
	assert.Equal(t, PriceSourceExactRegion, res.Source)
}

func TestPriceUnit_VariantRegionFallback(t *testing.T) {
	p, err := NewStaticPricer(variantEC2Card(), "")
	require.NoError(t, err)

	res := p.PriceUnit(ec2Unit("m5.large", map[string]string{"os": "windows"}), "eu-west-1")
	require.True(t, res.Matched)
	assert.Equal(t, 0.188, res.HourlyUSD)
	assert.Equal(t, PriceSourceDefaultFallback, res.Source)
	assert.Equal(t, "us-east-1", res.FallbackRegion)
	assert.Equal(t, "us-east-1", res.ResolvedRegion)
}

func TestPriceUnit_VariantMissingSKUUnmatched(t *testing.T) {
	p, err := NewStaticPricer(variantEC2Card(), "")
	require.NoError(t, err)

	res := p.PriceUnit(ec2Unit("m5.nonexistent", nil), "us-east-1")
	assert.False(t, res.Matched)
	assert.Equal(t, PriceSourceUnknown, res.Source)
}

func TestPriceUnit_RDSEngineMultiAZVariant(t *testing.T) {
	card := RateCard{
		Provider:      "aws",
		DefaultRegion: "us-east-1",
		Services: map[string]ServiceRates{
			"rds": {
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
	p, err := NewStaticPricer(card, "")
	require.NoError(t, err)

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
	p, err := NewStaticPricer(variantEC2Card(), "")
	require.NoError(t, err)

	res := p.PriceUnit(ec2Unit("m5.large", map[string]string{"capacityType": "spot"}), "us-east-1")
	require.True(t, res.Matched)
	assert.Equal(t, 0.0394, res.HourlyUSD)
	assert.Equal(t, 59.0, res.SpotDiscountPct)
	assert.False(t, res.SpotUnavailable)
}

func TestPriceUnit_SpotUnavailableFlagged(t *testing.T) {
	p, err := NewStaticPricer(variantEC2Card(), "")
	require.NoError(t, err)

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
	p2, err := NewStaticPricer(card, "")
	require.NoError(t, err)
	res = p2.PriceUnit(ec2Unit("m5.large", map[string]string{"capacityType": "spot"}), "us-east-1")
	require.True(t, res.Matched)
	assert.Equal(t, 0.096, res.HourlyUSD)
	assert.True(t, res.SpotUnavailable)
}

func TestPriceUnit_SpotDiscountRegionFallback(t *testing.T) {
	p, err := NewStaticPricer(variantEC2Card(), "")
	require.NoError(t, err)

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
	p, err := NewStaticPricer(variantEC2Card(), "")
	require.NoError(t, err)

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

func TestPriceUnit_LegacyCardUnchanged(t *testing.T) {
	card := RateCard{
		Provider:          "aws",
		DefaultRegion:     "us-east-1",
		RegionMultipliers: map[string]float64{"us-east-1": 1.0, "eu-west-1": 1.1},
		Services: map[string]ServiceRates{
			"ec2": {
				BaseRates:            map[string]float64{"m5.large": 0.1},
				AttributeMultipliers: map[string]float64{"os:windows": 2.0},
			},
		},
	}
	p, err := NewStaticPricer(card, "")
	require.NoError(t, err)

	res := p.PriceUnit(ec2Unit("m5.large", map[string]string{"os": "windows", "capacityType": "spot"}), "eu-west-1")
	require.True(t, res.Matched)
	assert.Equal(t, PriceSourceRegionMultiplier, res.Source)
	assert.Equal(t, 0.22, res.HourlyUSD)
	assert.Zero(t, res.SpotDiscountPct)
	assert.False(t, res.SpotUnavailable)
}

func TestMergeOverlay_OnVariantCardDoesNotPanic(t *testing.T) {
	p, err := NewStaticPricer(variantEC2Card(), "")
	require.NoError(t, err)

	require.NotPanics(t, func() {
		p.MergeOverlay(RateCard{
			Services: map[string]ServiceRates{
				"ec2": {BaseRates: map[string]float64{"c5.large": 0.085}},
			},
		})
	})

	// Variants are untouched by the overlay and still win for variant-priced SKUs.
	res := p.PriceUnit(ec2Unit("m5.large", map[string]string{"os": "windows"}), "us-east-1")
	require.True(t, res.Matched)
	assert.Equal(t, 0.188, res.HourlyUSD)
	assert.Contains(t, p.SupportedRegions(), "eu-west-1")
}
