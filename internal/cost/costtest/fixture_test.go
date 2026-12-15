/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package costtest_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ardikabs/hibernator/internal/cost"
	"github.com/ardikabs/hibernator/internal/cost/costtest"
	"github.com/ardikabs/hibernator/internal/executor"
)

func unit(service, sku string, attrs map[string]string) executor.CostUnit {
	return executor.CostUnit{
		Provider:   executor.CostProviderAWS,
		Service:    service,
		SKU:        sku,
		Quantity:   1,
		Attributes: attrs,
	}
}

// The fixture is what every migrated pricing test builds its expectations on, so
// its own numbers and behaviours are pinned here once.
func TestFixturePricer(t *testing.T) {
	pricer := costtest.FixturePricer(t, "ap-southeast-1", "eu-west-1")

	assert.Equal(t, "us-east-1", pricer.DefaultRegion())
	assert.Equal(t, "USD", pricer.Currency())
	assert.Equal(t, []string{"ap-southeast-1", "eu-west-1", "us-east-1"}, pricer.SupportedRegions())
	assert.Equal(t, "2026-12-01", pricer.RateCardVersion())

	linux := map[string]string{"os": "linux"}

	t.Run("exact region", func(t *testing.T) {
		res := pricer.PriceUnit(unit("ec2", "m6i.large", linux), "us-east-1")
		require.True(t, res.Matched)
		assert.Equal(t, cost.PriceSourceExactRegion, res.Source)
		assert.Equal(t, "us-east-1", res.ResolvedRegion)
		assert.Empty(t, res.FallbackRegion)
		assert.Empty(t, res.RegionDataStatus)
		assert.InDelta(t, 0.10, res.HourlyUSD, 1e-9)

		res = pricer.PriceUnit(unit("ec2", "m6i.large", linux), "ap-southeast-1")
		require.True(t, res.Matched)
		assert.Equal(t, cost.PriceSourceExactRegion, res.Source)
		assert.InDelta(t, 0.12, res.HourlyUSD, 1e-9)

		res = pricer.PriceUnit(unit("ec2", "m6i.large", linux), "eu-west-1")
		assert.InDelta(t, 0.11, res.HourlyUSD, 1e-9)
	})

	t.Run("a region that is not loaded falls back to the default and says it is loading", func(t *testing.T) {
		res := pricer.PriceUnit(unit("ec2", "m6i.large", linux), "sa-east-1")
		require.True(t, res.Matched)
		assert.Equal(t, cost.PriceSourceDefaultFallback, res.Source)
		assert.Equal(t, "us-east-1", res.ResolvedRegion)
		assert.Equal(t, "us-east-1", res.FallbackRegion)
		assert.Equal(t, cost.PricingStatusLoading, res.RegionDataStatus)
		assert.InDelta(t, 0.10, res.HourlyUSD, 1e-9)
	})

	t.Run("os variants", func(t *testing.T) {
		res := pricer.PriceUnit(unit("ec2", "m6i.large", map[string]string{"os": "windows"}), "us-east-1")
		require.True(t, res.Matched)
		assert.InDelta(t, 0.20, res.HourlyUSD, 1e-9)

		res = pricer.PriceUnit(unit("ec2", "m6i.large", nil), "us-east-1")
		require.True(t, res.Matched, "the OS defaults to linux")
		assert.InDelta(t, 0.10, res.HourlyUSD, 1e-9)
	})

	t.Run("spot", func(t *testing.T) {
		res := pricer.PriceUnit(unit("ec2", "m6i.large", map[string]string{"os": "linux", "capacityType": "spot"}), "us-east-1")
		require.True(t, res.Matched)
		assert.InDelta(t, 60.0, res.SpotDiscountPct, 1e-9)
		assert.False(t, res.SpotUnavailable)
		assert.InDelta(t, 0.04, res.HourlyUSD, 1e-9)

		res = pricer.PriceUnit(unit("ec2", "c6i.xlarge", map[string]string{"capacityType": "spot"}), "ap-southeast-1")
		assert.InDelta(t, 70.0, res.SpotDiscountPct, 1e-9)
		assert.InDelta(t, 0.2*1.2*0.3, res.HourlyUSD, 1e-9)

		// No advisor entry (Windows): priced on-demand and flagged.
		res = pricer.PriceUnit(unit("ec2", "m6i.large", map[string]string{"os": "windows", "capacityType": "spot"}), "us-east-1")
		require.True(t, res.Matched)
		assert.True(t, res.SpotUnavailable)
		assert.InDelta(t, 0.20, res.HourlyUSD, 1e-9)
	})

	t.Run("rds engine and multi-AZ", func(t *testing.T) {
		res := pricer.PriceUnit(unit("rds", "db.r6g.large", map[string]string{"engine": "postgres", "multiAZ": "false"}), "us-east-1")
		require.True(t, res.Matched)
		assert.InDelta(t, 0.25, res.HourlyUSD, 1e-9)

		res = pricer.PriceUnit(unit("rds", "db.r6g.large", map[string]string{"engine": "postgres", "multiAZ": "true"}), "us-east-1")
		assert.InDelta(t, 0.50, res.HourlyUSD, 1e-9)

		res = pricer.PriceUnit(unit("rds", "db.r6g.large", map[string]string{"engine": "Postgres", "multiAZ": "true"}), "ap-southeast-1")
		assert.InDelta(t, 0.60, res.HourlyUSD, 1e-9, "engine matching ignores case")

		res = pricer.PriceUnit(unit("rds", "db.r6g.large", nil), "us-east-1")
		require.True(t, res.Matched, "engine and multi-AZ default to mysql and single-AZ")
		assert.InDelta(t, 0.20, res.HourlyUSD, 1e-9)
	})

	t.Run("an unknown SKU is unmatched", func(t *testing.T) {
		res := pricer.PriceUnit(unit("ec2", "x99.megalodon", linux), "us-east-1")
		assert.False(t, res.Matched)
		assert.Equal(t, cost.PriceSourceUnknown, res.Source)
	})
}

func TestFixturePricer_DefaultRegionOnly(t *testing.T) {
	pricer := costtest.FixturePricer(t)
	assert.Equal(t, []string{"us-east-1"}, pricer.SupportedRegions())
}
