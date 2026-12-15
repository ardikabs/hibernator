/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package ratesgen

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/ardikabs/hibernator/internal/cost"
)

// offerSpotAdvisor labels the Spot Advisor dataset in the card's source list.
const offerSpotAdvisor = "SpotAdvisor"

// SpotAdvisor holds Spot savings percentages (0-100) indexed
// [region][os][instanceType], with os lowercased ("linux", "windows").
type SpotAdvisor map[string]map[string]map[string]float64

// spotEntry keeps savings as a pointer so a missing "s" is distinguishable
// from a genuine 0% and rejected rather than silently read as no discount.
type spotEntry struct {
	Savings *float64 `json:"s"`
}

type spotDocument struct {
	SpotAdvisor map[string]map[string]map[string]spotEntry `json:"spot_advisor"`
}

// ParseSpotAdvisor reads the public spot-advisor-data.json. The file carries no
// publication date of its own, so the caller supplies the HTTP Last-Modified
// time, which becomes the source's PublishedAt. SourceEntry.URL is left empty
// for the caller to fill, as in the price-list parsers.
func ParseSpotAdvisor(r io.Reader, lastModified time.Time) (SpotAdvisor, cost.SourceEntry, error) {
	var zero cost.SourceEntry
	if lastModified.IsZero() {
		return nil, zero, errors.New("spot advisor: lastModified is required because the file has no date of its own")
	}

	var doc spotDocument
	if err := json.NewDecoder(r).Decode(&doc); err != nil {
		return nil, zero, fmt.Errorf("spot advisor: decode: %w", err)
	}
	if len(doc.SpotAdvisor) == 0 {
		return nil, zero, errors.New("spot advisor: missing or empty spot_advisor section")
	}

	out := make(SpotAdvisor, len(doc.SpotAdvisor))
	for region, byOS := range doc.SpotAdvisor {
		for osName, byType := range byOS {
			osKey := strings.ToLower(osName)
			for instanceType, entry := range byType {
				if entry.Savings == nil {
					return nil, zero, fmt.Errorf("spot advisor: %s/%s/%s: missing savings field \"s\"", region, osName, instanceType)
				}
				pct := *entry.Savings
				if pct < 0 || pct > 100 {
					return nil, zero, fmt.Errorf("spot advisor: %s/%s/%s: savings %v outside 0-100", region, osName, instanceType, pct)
				}
				if out[region] == nil {
					out[region] = map[string]map[string]float64{}
				}
				if out[region][osKey] == nil {
					out[region][osKey] = map[string]float64{}
				}
				out[region][osKey][instanceType] = pct
			}
		}
	}

	return out, cost.SourceEntry{
		Offer:       offerSpotAdvisor,
		PublishedAt: lastModified.UTC().Format("2006-01-02"),
	}, nil
}
