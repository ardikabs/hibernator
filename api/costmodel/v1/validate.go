/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package v1

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
)

const dateLayout = "2006-01-02"

// ValidateRateCard verifies that card is a valid v1 per-region rate card slice
// for region and fits within MaxSliceBytes when serialized.
func ValidateRateCard(region string, card RateCard) error {
	if card.SchemaVersion != SchemaVersion {
		return fmt.Errorf("unsupported schemaVersion %q (expected %q)", card.SchemaVersion, SchemaVersion)
	}
	if !ValidRegion(region) {
		return fmt.Errorf("invalid region %q", region)
	}
	if strings.TrimSpace(card.Provider) == "" {
		return errors.New("provider must not be empty")
	}
	if strings.TrimSpace(card.Version) == "" {
		return errors.New("version must not be empty")
	}
	if card.Currency != "USD" {
		return fmt.Errorf("unsupported currency %q (expected \"USD\")", card.Currency)
	}
	if card.DefaultRegion != region {
		return fmt.Errorf("defaultRegion %q does not match slice region %q", card.DefaultRegion, region)
	}
	if len(card.Services) == 0 {
		return errors.New("services must not be empty")
	}

	for svcName, svc := range card.Services {
		if err := validateServiceRates(region, svcName, svc); err != nil {
			return err
		}
	}

	if card.Source == nil || len(card.Source.Entries) == 0 {
		return errors.New("source entries must not be empty")
	}
	if err := validateSourceEntries(card.Source.Entries); err != nil {
		return err
	}

	if _, err := MarshalJSON(card, MaxSliceBytes); err != nil {
		return fmt.Errorf("rate card serialization: %w", err)
	}
	return nil
}

// ValidateManifest verifies that m is a valid v1 cost model manifest.
func ValidateManifest(m Manifest) error {
	if m.SchemaVersion != SchemaVersion {
		return fmt.Errorf("unsupported schemaVersion %q (expected %q)", m.SchemaVersion, SchemaVersion)
	}
	if strings.TrimSpace(m.Version) == "" {
		return errors.New("version must not be empty")
	}
	if _, err := time.Parse(time.RFC3339, m.GeneratedAt); err != nil {
		return fmt.Errorf("invalid generatedAt %q: %w", m.GeneratedAt, err)
	}
	if len(m.Providers) == 0 {
		return errors.New("providers must not be empty")
	}

	for provider, pm := range m.Providers {
		if strings.TrimSpace(provider) == "" {
			return errors.New("provider name must not be empty")
		}
		if err := validateProviderRegions(provider, pm.Regions); err != nil {
			return err
		}
		if err := validateSourceEntries(pm.Sources); err != nil {
			return fmt.Errorf("provider %s: %w", provider, err)
		}
	}
	return nil
}

func validateServiceRates(region, svcName string, svc ServiceRates) error {
	if strings.TrimSpace(svcName) == "" {
		return errors.New("service name must not be empty")
	}

	hasRates := false
	for variantKey, byRegion := range svc.Variants {
		for r, skus := range byRegion {
			if r != region {
				return fmt.Errorf("service %s variant %q holds %s data (expected %s)", svcName, variantKey, r, region)
			}
			for sku, rate := range skus {
				if strings.TrimSpace(sku) == "" {
					return fmt.Errorf("service %s variant %q contains empty sku", svcName, variantKey)
				}
				if math.IsNaN(rate) || math.IsInf(rate, 0) || rate <= 0 {
					return fmt.Errorf("service %s variant %q sku %s has non-positive rate %v", svcName, variantKey, sku, rate)
				}
				hasRates = true
			}
		}
	}
	if !hasRates {
		return fmt.Errorf("service %s has no positive rates for region %s", svcName, region)
	}

	for r, byOS := range svc.SpotDiscountPct {
		if r != region {
			return fmt.Errorf("service %s holds %s spot data (expected %s)", svcName, r, region)
		}
		for osName, skus := range byOS {
			if strings.TrimSpace(osName) == "" {
				return fmt.Errorf("service %s spot data contains empty os key", svcName)
			}
			for sku, pct := range skus {
				if strings.TrimSpace(sku) == "" {
					return fmt.Errorf("service %s spot data for os %q contains empty sku", svcName, osName)
				}
				if math.IsNaN(pct) || math.IsInf(pct, 0) || pct < 0 || pct > 100 {
					return fmt.Errorf("service %s spot discount for os %q sku %s out of [0, 100]: %v", svcName, osName, sku, pct)
				}
			}
		}
	}
	return nil
}

func validateProviderRegions(provider string, regions []string) error {
	for i, r := range regions {
		if !ValidRegion(r) {
			return fmt.Errorf("provider %s has invalid region %q", provider, r)
		}
		if i > 0 {
			if r == regions[i-1] {
				return fmt.Errorf("provider %s has duplicate region %q", provider, r)
			}
			if r < regions[i-1] {
				return fmt.Errorf("provider %s regions are not sorted (%q before %q)", provider, regions[i-1], r)
			}
		}
	}
	return nil
}

func validateSourceEntries(entries []SourceEntry) error {
	for i, e := range entries {
		if strings.TrimSpace(e.Offer) == "" {
			return fmt.Errorf("source entry[%d]: offer must not be empty", i)
		}
		if strings.TrimSpace(e.URL) == "" {
			return fmt.Errorf("source entry[%d] (%s): url must not be empty", i, e.Offer)
		}
		if err := validatePublishedAt(e.Offer, e.PublishedAt); err != nil {
			return err
		}
	}
	return nil
}

func validatePublishedAt(offer, publishedAt string) error {
	if len(publishedAt) < len(dateLayout) {
		return fmt.Errorf("source %s: publishedAt %q is not a valid YYYY-MM-DD date", offer, publishedAt)
	}
	if _, err := time.Parse(dateLayout, publishedAt[:len(dateLayout)]); err != nil {
		return fmt.Errorf("source %s: publishedAt %q is not a valid YYYY-MM-DD date: %w", offer, publishedAt, err)
	}
	return nil
}
