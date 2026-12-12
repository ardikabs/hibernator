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

func TestEmbeddedAWSPricer_PrecedenceAndAttributes(t *testing.T) {
	pricer, err := NewEmbeddedAWSPricer("")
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
	pricer, err := NewEmbeddedAWSPricer("us-east-1")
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
