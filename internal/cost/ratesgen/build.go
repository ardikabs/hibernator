/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package ratesgen

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/ardikabs/hibernator/internal/cost"
)

const (
	serviceEC2 = "ec2"
	serviceRDS = "rds"

	// ratePrecision is the decimal places kept per rate; it matches the pricer's
	// own rounding so the file holds nothing the pricer would discard anyway.
	ratePrecision = 4

	dateLayout = "2006-01-02"
)

// Config controls what BuildCard emits and which guards it enforces.
type Config struct {
	Regions       []string
	DefaultRegion string
	RDSEngines    []EngineMapping

	// MinSKURetention is the minimum fraction of the previous card's SKUs (per
	// service) the new card must keep, guarding against a truncated download.
	MinSKURetention float64

	// MaxBytes is the size budget callers apply with MarshalCard; BuildCard does
	// not enforce it. catalog.BuildSlice sets it and checks the result against
	// the same limit that Store.Save enforces.
	MaxBytes int
}

// Inputs is everything BuildCard needs; EC2 and RDS are keyed by region.
type Inputs struct {
	EC2, RDS map[string]VariantRates
	Spot     SpotAdvisor
	Sources  []cost.SourceEntry
	Previous *cost.RateCard
}

// BuildCard assembles the generated card. It returns an error instead of a
// partial card whenever a guard trips, so a bad upstream day never overwrites
// a good card.
func BuildCard(in Inputs, cfg Config) (cost.RateCard, error) {
	if len(cfg.Regions) == 0 {
		return cost.RateCard{}, errors.New("config has no regions")
	}
	if cfg.DefaultRegion == "" || !containsString(cfg.Regions, cfg.DefaultRegion) {
		return cost.RateCard{}, fmt.Errorf("default region %q is not in the configured regions", cfg.DefaultRegion)
	}

	version, err := newestDate(in.Sources)
	if err != nil {
		return cost.RateCard{}, err
	}

	ec2, err := buildVariants(serviceEC2, in.EC2, cfg.Regions)
	if err != nil {
		return cost.RateCard{}, err
	}
	rds, err := buildVariants(serviceRDS, in.RDS, cfg.Regions)
	if err != nil {
		return cost.RateCard{}, err
	}

	spot, err := buildSpot(in.Spot, ec2, cfg.Regions)
	if err != nil {
		return cost.RateCard{}, err
	}

	card := cost.RateCard{
		Provider:      "aws",
		Version:       version,
		Currency:      "USD",
		DefaultRegion: cfg.DefaultRegion,
		Services: map[string]cost.ServiceRates{
			serviceEC2: {
				VariantDimensions: []string{"os"},
				VariantDefaults:   map[string]string{"os": "linux"},
				Variants:          ec2,
				SpotDiscountPct:   spot,
			},
			serviceRDS: {
				VariantDimensions: []string{"engine", "multiAZ"},
				VariantDefaults:   map[string]string{"engine": "mysql", "multiAZ": "false"},
				Variants:          rds,
			},
		},
		Source: &cost.RateCardSource{Entries: sortedSources(in.Sources)},
	}

	if err := checkRetention(in.Previous, card, cfg.MinSKURetention); err != nil {
		return cost.RateCard{}, err
	}
	return card, nil
}

// buildVariants pivots per-region [variantKey][sku] input into the card's
// [variantKey][region][sku] layout, rounding rates on the way.
func buildVariants(service string, byRegion map[string]VariantRates, regions []string) (map[string]map[string]map[string]float64, error) {
	out := map[string]map[string]map[string]float64{}
	for _, region := range regions {
		kept := 0
		for key, skus := range byRegion[region] {
			for sku, rate := range skus {
				rate = roundRate(rate)
				// A rate that rounds to zero would be unusable to the pricer.
				if rate <= 0 {
					continue
				}
				if out[key] == nil {
					out[key] = map[string]map[string]float64{}
				}
				if out[key][region] == nil {
					out[key][region] = map[string]float64{}
				}
				out[key][region][sku] = rate
				kept++
			}
		}
		if kept == 0 {
			return nil, fmt.Errorf("%s: no rates for region %s", service, region)
		}
	}
	return out, nil
}

// buildSpot keeps only discounts the pricer can use: configured regions, SKUs
// with an on-demand rate for that region and OS, and a non-zero percentage
// (0 is indistinguishable from "no discount" in the card, and the pricer then
// correctly flags the unit as an on-demand upper bound).
func buildSpot(adv SpotAdvisor, ec2 map[string]map[string]map[string]float64, regions []string) (map[string]map[string]map[string]float64, error) {
	var out map[string]map[string]map[string]float64
	for _, region := range regions {
		for osName, byType := range adv[region] {
			onDemand := ec2["os="+osName][region]
			for sku, pct := range byType {
				if pct < 0 || pct > 100 {
					return nil, fmt.Errorf("spot advisor: %s/%s/%s: savings %v outside 0-100", region, osName, sku, pct)
				}
				pct = roundRate(pct)
				if pct == 0 {
					continue
				}
				if _, ok := onDemand[sku]; !ok {
					continue
				}
				if out == nil {
					out = map[string]map[string]map[string]float64{}
				}
				if out[region] == nil {
					out[region] = map[string]map[string]float64{}
				}
				if out[region][osName] == nil {
					out[region][osName] = map[string]float64{}
				}
				out[region][osName][sku] = pct
			}
		}
	}
	return out, nil
}

// newestDate returns the latest source publication date as YYYY-MM-DD. Sources
// publish either a bare date or an RFC3339 timestamp; both start with the date.
func newestDate(sources []cost.SourceEntry) (string, error) {
	if len(sources) == 0 {
		return "", errors.New("no sources: cannot derive card version")
	}
	newest := ""
	for _, s := range sources {
		if len(s.PublishedAt) < len(dateLayout) {
			return "", fmt.Errorf("source %s: publishedAt %q is not a date", s.Offer, s.PublishedAt)
		}
		day := s.PublishedAt[:len(dateLayout)]
		if _, err := time.Parse(dateLayout, day); err != nil {
			return "", fmt.Errorf("source %s: publishedAt %q is not a date: %w", s.Offer, s.PublishedAt, err)
		}
		if day > newest {
			newest = day
		}
	}
	return newest, nil
}

func sortedSources(in []cost.SourceEntry) []cost.SourceEntry {
	out := append([]cost.SourceEntry(nil), in...)
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Offer != out[j].Offer {
			return out[i].Offer < out[j].Offer
		}
		return out[i].URL < out[j].URL
	})
	return out
}

// checkRetention fails when a service lost more SKUs than the allowed fraction
// versus the previous card; a partial price-list download shows up this way.
func checkRetention(prev *cost.RateCard, next cost.RateCard, minRetention float64) error {
	if prev == nil {
		return nil
	}
	for _, service := range []string{serviceEC2, serviceRDS} {
		prevSvc, ok := prev.Services[service]
		if !ok {
			continue
		}
		before := len(serviceSKUs(prevSvc))
		after := len(serviceSKUs(next.Services[service]))
		if before > 0 && float64(after) < minRetention*float64(before) {
			return fmt.Errorf("%s: SKU count fell from %d to %d, below the %.0f%% retention floor", service, before, after, minRetention*100)
		}
	}
	return nil
}

// serviceSKUs is the set of distinct SKUs a service prices. Generated cards
// hold them in Variants; legacy cards only in BaseRates.
func serviceSKUs(svc cost.ServiceRates) map[string]struct{} {
	set := map[string]struct{}{}
	if len(svc.Variants) == 0 {
		for sku := range svc.BaseRates {
			set[sku] = struct{}{}
		}
		return set
	}
	for _, byRegion := range svc.Variants {
		for _, skus := range byRegion {
			for sku := range skus {
				set[sku] = struct{}{}
			}
		}
	}
	return set
}

func roundRate(v float64) float64 {
	return math.Round(v*math.Pow10(ratePrecision)) / math.Pow10(ratePrecision)
}

func containsString(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// MarshalCard renders the card deterministically: encoding/json sorts map keys,
// so identical cards give identical bytes. It errors above maxBytes because the
// size budget (per-region slice files) is a hard limit.
func MarshalCard(card cost.RateCard, maxBytes int) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetIndent("", "  ")
	// HTML escaping would rewrite '&' in source URLs as \u0026, making the
	// committed file differ from the upstream spelling.
	enc.SetEscapeHTML(false)
	if err := enc.Encode(card); err != nil {
		return nil, fmt.Errorf("marshal rate card: %w", err)
	}
	if maxBytes > 0 && buf.Len() > maxBytes {
		return nil, fmt.Errorf("rate card is %d bytes, over the %d byte limit", buf.Len(), maxBytes)
	}
	return buf.Bytes(), nil
}
