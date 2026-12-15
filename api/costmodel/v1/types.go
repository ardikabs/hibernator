/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

// Package v1 defines the wire types, JSON schemas, and validators for the v1
// Hibernator cost model format (manifest.json and per-region <region>.json).
//
// This package uses only the Go standard library so external generators and
// tools can import it without pulling Kubernetes or controller dependencies.
package v1

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
)

const (
	// SchemaVersion is the current schema version for pre-built cost model
	// manifests and per-region rate card files.
	SchemaVersion = "v1"

	// MaxSliceBytes is the maximum serialized size (2 MiB) for a single
	// per-region rate card slice file.
	MaxSliceBytes = 2097152

	// maxRegionLen bounds the longest real region name with headroom; anything
	// longer is not a region and is rejected before it can reach a file path.
	maxRegionLen = 25
)

//go:embed manifest.schema.json
var ManifestSchemaJSON []byte

//go:embed ratecard.schema.json
var RateCardSchemaJSON []byte

// regionPattern is the shape of every cloud region code. Region strings may
// come from user-controlled fields or filenames, so this keeps path separators,
// dots, and query characters out of file paths.
var regionPattern = regexp.MustCompile(`^[a-z]{2}(-[a-z]+)+-[0-9]+$`)

// Manifest describes a curated, pre-built cost model directory (manifest.json).
type Manifest struct {
	SchemaVersion string                      `json:"schemaVersion"`
	Version       string                      `json:"version"`
	GeneratedAt   string                      `json:"generatedAt"`
	Providers     map[string]ProviderManifest `json:"providers"`
}

// ProviderManifest lists the available regions and upstream data sources for
// one cloud provider in a cost model Manifest.
type ProviderManifest struct {
	Regions []string      `json:"regions"`
	Sources []SourceEntry `json:"sources"`
}

// RateCard is the serializable pricing table for a cloud provider.
type RateCard struct {
	SchemaVersion string                  `json:"schemaVersion,omitempty"`
	Provider      string                  `json:"provider"`
	Version       string                  `json:"version"`
	Currency      string                  `json:"currency"`
	DefaultRegion string                  `json:"defaultRegion"`
	Services      map[string]ServiceRates `json:"services"`
	Source        *RateCardSource         `json:"source,omitempty"`
}

// ServiceRates defines pricing rules for one cloud service (e.g. ec2, rds).
type ServiceRates struct {
	// VariantDimensions lists the unit attribute names that select a price
	// variant, in key order (e.g. ["engine", "multiAZ"]). Names are used exactly
	// as spelled when reading unit attributes.
	VariantDimensions []string `json:"variantDimensions,omitempty"`

	// VariantDefaults supplies the dimension value used when a unit omits the
	// attribute (e.g. {"os": "linux"}).
	VariantDefaults map[string]string `json:"variantDefaults,omitempty"`

	// Variants holds exact official rates indexed [variantKey][region][sku].
	// variantKey is "dim=value" pairs joined by "," in VariantDimensions order,
	// lowercased (e.g. "engine=postgres,multiaz=false").
	Variants map[string]map[string]map[string]float64 `json:"variants,omitempty"`

	// SpotDiscountPct holds the Spot discount percentage (0-100) indexed
	// [region][os][sku].
	SpotDiscountPct map[string]map[string]map[string]float64 `json:"spotDiscountPct,omitempty"`
}

// RateCardSource records the official data a generated rate card came from.
type RateCardSource struct {
	Entries []SourceEntry `json:"entries"`
}

// SourceEntry describes one upstream dataset behind a generated rate card.
type SourceEntry struct {
	Offer       string `json:"offer"`
	URL         string `json:"url"`
	Version     string `json:"version"`
	PublishedAt string `json:"publishedAt"`
}

// ValidRegion reports whether region is a valid cloud region code safe to use
// in a file path.
func ValidRegion(region string) bool {
	return len(region) <= maxRegionLen && regionPattern.MatchString(region)
}

// RoundFloat rounds v to the specified number of decimal places, returning 0
// for NaN or infinite values.
func RoundFloat(v float64, decimals int) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	pow := math.Pow10(decimals)
	return math.Round(v*pow) / pow
}

// MarshalJSON encodes v as 2-space indented JSON without HTML escaping.
// When maxBytes > 0, it returns an error if the encoded output exceeds maxBytes.
func MarshalJSON(v any, maxBytes int) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	out := buf.Bytes()
	if maxBytes > 0 && len(out) > maxBytes {
		return nil, fmt.Errorf("marshaled JSON size %d bytes exceeds limit %d bytes", len(out), maxBytes)
	}
	return out, nil
}
