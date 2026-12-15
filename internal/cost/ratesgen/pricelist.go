/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

// Package ratesgen parses the official AWS Price List files and the Spot Advisor
// data and assembles them into rate cards; package catalog feeds it downloaded
// bytes and stores the per-region results.
package ratesgen

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/ardikabs/hibernator/internal/cost"
)

const (
	offerEC2 = "AmazonEC2"
	offerRDS = "AmazonRDS"

	// hourlyUnit is the only unit accepted for an on-demand price dimension: any
	// other unit (GB-month, Quantity, ...) would be a misread of a non-instance row.
	hourlyUnit = "Hrs"
)

// VariantRates holds hourly USD rates for one region, indexed [variantKey][sku].
type VariantRates map[string]map[string]float64

// EngineMapping ties an RDS API engine identifier to the price-list rows that
// price it. DatabaseEngine and LicenseModel must match the price list verbatim.
//
// DatabaseEdition is optional: engines such as SQL Server and Oracle publish
// several editions under one databaseEngine at different prices, so those need
// it to pick one. When empty, edition is not filtered.
type EngineMapping struct {
	APIEngine       string
	DatabaseEngine  string
	DatabaseEdition string
	LicenseModel    string
}

// attributes lists only the price-list attributes the parsers read. Decoding
// into a fixed struct (rather than map[string]string) keeps per-product
// allocation low across the ~hundreds of thousands of EC2 products.
type attributes struct {
	InstanceType     string `json:"instanceType"`
	OperatingSystem  string `json:"operatingSystem"`
	Tenancy          string `json:"tenancy"`
	PreInstalledSw   string `json:"preInstalledSw"`
	CapacityStatus   string `json:"capacitystatus"`
	Operation        string `json:"operation"`
	LicenseModel     string `json:"licenseModel"`
	DatabaseEngine   string `json:"databaseEngine"`
	DatabaseEdition  string `json:"databaseEdition"`
	DeploymentOption string `json:"deploymentOption"`
	UsageType        string `json:"usagetype"`
}

type product struct {
	ProductFamily string     `json:"productFamily"`
	Attributes    attributes `json:"attributes"`
}

type priceDimension struct {
	Unit         string            `json:"unit"`
	PricePerUnit map[string]string `json:"pricePerUnit"`
}

type onDemandTerm struct {
	PriceDimensions map[string]priceDimension `json:"priceDimensions"`
}

// candidate is everything retained about a product that passed the filter;
// holding only this (not the product) is what keeps memory flat on huge files.
type candidate struct {
	variant      string
	instanceType string
}

// classifier decides whether a product contributes a rate. ok=false skips the
// product silently; an error aborts the parse.
type classifier func(sku string, p *product) (c candidate, ok bool, err error)

// ParseEC2PriceList streams an AmazonEC2 regional price list and returns the
// on-demand hourly rate per instance type for Linux (os=linux) and Windows
// (os=windows). SourceEntry.URL is left empty because only the caller knows
// which regional URL it fetched.
func ParseEC2PriceList(r io.Reader) (VariantRates, cost.SourceEntry, error) {
	return parsePriceList(r, offerEC2, classifyEC2)
}

// ParseRDSPriceList streams an AmazonRDS regional price list and returns the
// on-demand hourly rate per instance class for each mapped engine, keyed
// engine=<APIEngine>,multiAZ=<bool>. Engines absent from engines are omitted
// rather than defaulted, so an unmapped engine can never borrow another's rate.
func ParseRDSPriceList(r io.Reader, engines []EngineMapping) (VariantRates, cost.SourceEntry, error) {
	if err := checkMappingOverlap(engines); err != nil {
		return nil, cost.SourceEntry{}, err
	}
	type rowKey struct{ engine, edition, license string }
	byRow := make(map[rowKey]string, len(engines))
	for _, m := range engines {
		byRow[rowKey{m.DatabaseEngine, m.DatabaseEdition, m.LicenseModel}] = m.APIEngine
	}

	classify := func(sku string, p *product) (candidate, bool, error) {
		if p.ProductFamily != "Database Instance" {
			return candidate{}, false, nil
		}
		a := p.Attributes
		if name := firstEmpty(
			"databaseEngine", a.DatabaseEngine,
			"licenseModel", a.LicenseModel,
			"deploymentOption", a.DeploymentOption,
			"instanceType", a.InstanceType,
		); name != "" {
			return candidate{}, false, fmt.Errorf("sku %s: database instance row missing attribute %q", sku, name)
		}

		// checkMappingOverlap guarantees at most one of these two lookups can hit.
		apiEngine, mapped := byRow[rowKey{a.DatabaseEngine, a.DatabaseEdition, a.LicenseModel}]
		if !mapped {
			apiEngine, mapped = byRow[rowKey{a.DatabaseEngine, "", a.LicenseModel}]
		}
		if !mapped {
			return candidate{}, false, nil
		}

		// The price list repeats each instance class as a capacity-reservation
		// "UnusedBox" row and, for Aurora, an IO-Optimized row at a higher rate.
		// Neither is the standard on-demand price the card represents.
		if strings.Contains(a.UsageType, "UnusedBox") || strings.Contains(a.UsageType, "IOOptimized") {
			return candidate{}, false, nil
		}

		var multiAZ bool
		switch a.DeploymentOption {
		case "Single-AZ":
		case "Multi-AZ":
			multiAZ = true
		default:
			// "Multi-AZ (readable standbys)" is a different cluster topology with
			// its own price; folding it into multiAZ=true would misprice both.
			return candidate{}, false, nil
		}

		return candidate{
			variant:      fmt.Sprintf("engine=%s,multiAZ=%t", apiEngine, multiAZ),
			instanceType: a.InstanceType,
		}, true, nil
	}

	return parsePriceList(r, offerRDS, classify)
}

// checkMappingOverlap rejects mappings that could select the same row, since a
// row priced under two API engines would silently pick whichever came first.
func checkMappingOverlap(engines []EngineMapping) error {
	for i, a := range engines {
		for _, b := range engines[i+1:] {
			if a.DatabaseEngine != b.DatabaseEngine || a.LicenseModel != b.LicenseModel {
				continue
			}
			if a.DatabaseEdition == b.DatabaseEdition || a.DatabaseEdition == "" || b.DatabaseEdition == "" {
				return fmt.Errorf("engine mappings %q and %q both select databaseEngine=%q licenseModel=%q databaseEdition=%q/%q",
					a.APIEngine, b.APIEngine, a.DatabaseEngine, a.LicenseModel, a.DatabaseEdition, b.DatabaseEdition)
			}
		}
	}
	return nil
}

// classifyEC2 keeps shared-tenancy, on-demand, pre-installed-software-free
// Linux and Windows compute rows.
//
// The operation filter is per OS rather than a blanket "RunInstances*" prefix:
// Windows base rows are operation "RunInstances:0002", but BYOL Windows
// ("RunInstances:0800") and infrastructure-license rows ("RunInstances:0002:box")
// share tenancy/capacity/software values and carry different prices, so a
// prefix match would collide with the base row. Pairing the exact operation with
// licenseModel "No License required" selects exactly the base rate.
func classifyEC2(sku string, p *product) (candidate, bool, error) {
	if p.ProductFamily != "Compute Instance" {
		return candidate{}, false, nil
	}
	a := p.Attributes
	if name := firstEmpty(
		"tenancy", a.Tenancy,
		"operatingSystem", a.OperatingSystem,
		"preInstalledSw", a.PreInstalledSw,
		"capacitystatus", a.CapacityStatus,
		"operation", a.Operation,
		"licenseModel", a.LicenseModel,
	); name != "" {
		return candidate{}, false, fmt.Errorf("sku %s: compute instance row missing attribute %q", sku, name)
	}

	if a.Tenancy != "Shared" || a.PreInstalledSw != "NA" || a.CapacityStatus != "Used" || a.LicenseModel != "No License required" {
		return candidate{}, false, nil
	}

	var variant string
	switch {
	case a.OperatingSystem == "Linux" && a.Operation == "RunInstances":
		variant = "os=linux"
	case a.OperatingSystem == "Windows" && a.Operation == "RunInstances:0002":
		variant = "os=windows"
	default:
		return candidate{}, false, nil
	}

	if a.InstanceType == "" {
		return candidate{}, false, fmt.Errorf("sku %s: compute instance row missing attribute %q", sku, "instanceType")
	}
	return candidate{variant: variant, instanceType: a.InstanceType}, true, nil
}

// firstEmpty takes name/value pairs and returns the first name whose value is empty.
func firstEmpty(pairs ...string) string {
	for i := 0; i+1 < len(pairs); i += 2 {
		if pairs[i+1] == "" {
			return pairs[i]
		}
	}
	return ""
}

// parsePriceList walks the document with json.Decoder tokens. Real EC2 files
// are ~485 MB, so only products that pass classify and only their on-demand
// terms are ever materialized.
func parsePriceList(r io.Reader, offer string, classify classifier) (VariantRates, cost.SourceEntry, error) {
	dec := json.NewDecoder(r)
	if err := expectDelim(dec, '{'); err != nil {
		return nil, cost.SourceEntry{}, err
	}

	var (
		offerCode, version, published string
		candidates                    map[string]candidate
		rates                         = VariantRates{}
		sawTerms                      bool
	)

	for dec.More() {
		key, err := readKey(dec)
		if err != nil {
			return nil, cost.SourceEntry{}, err
		}

		switch key {
		case "offerCode":
			err = dec.Decode(&offerCode)
		case "version":
			err = dec.Decode(&version)
		case "publicationDate":
			err = dec.Decode(&published)
		case "products":
			if offerCode != offer {
				return nil, cost.SourceEntry{}, fmt.Errorf("offerCode %q before products, want %q", offerCode, offer)
			}
			candidates, err = readProducts(dec, classify)
		case "terms":
			if candidates == nil {
				// Without products first there is nothing to look SKUs up in, and
				// buffering terms would defeat streaming.
				return nil, cost.SourceEntry{}, errors.New("terms precede products; streaming parse requires products first")
			}
			sawTerms = true
			err = readTerms(dec, candidates, rates)
		default:
			err = skipValue(dec)
		}
		if err != nil {
			return nil, cost.SourceEntry{}, err
		}
	}
	if err := expectDelim(dec, '}'); err != nil {
		return nil, cost.SourceEntry{}, err
	}

	switch {
	case offerCode != offer:
		return nil, cost.SourceEntry{}, fmt.Errorf("offerCode %q, want %q", offerCode, offer)
	case candidates == nil:
		return nil, cost.SourceEntry{}, errors.New("price list has no products section")
	case !sawTerms:
		return nil, cost.SourceEntry{}, errors.New("price list has no terms section")
	case version == "" || published == "":
		return nil, cost.SourceEntry{}, errors.New("price list is missing version or publicationDate")
	}

	return rates, cost.SourceEntry{Offer: offer, Version: version, PublishedAt: published}, nil
}

func readProducts(dec *json.Decoder, classify classifier) (map[string]candidate, error) {
	if err := expectDelim(dec, '{'); err != nil {
		return nil, fmt.Errorf("products: %w", err)
	}
	candidates := make(map[string]candidate)
	for dec.More() {
		sku, err := readKey(dec)
		if err != nil {
			return nil, fmt.Errorf("products: %w", err)
		}
		var p product
		if err := dec.Decode(&p); err != nil {
			return nil, fmt.Errorf("products: sku %s: %w", sku, wrapEOF(err))
		}
		c, ok, err := classify(sku, &p)
		if err != nil {
			return nil, err
		}
		if ok {
			candidates[sku] = c
		}
	}
	if err := expectDelim(dec, '}'); err != nil {
		return nil, fmt.Errorf("products: %w", err)
	}
	return candidates, nil
}

func readTerms(dec *json.Decoder, candidates map[string]candidate, rates VariantRates) error {
	if err := expectDelim(dec, '{'); err != nil {
		return fmt.Errorf("terms: %w", err)
	}
	for dec.More() {
		kind, err := readKey(dec)
		if err != nil {
			return fmt.Errorf("terms: %w", err)
		}
		if kind != "OnDemand" {
			// Reserved dominates the file size and is irrelevant to on-demand rates.
			if err := skipEntries(dec); err != nil {
				return fmt.Errorf("terms.%s: %w", kind, err)
			}
			continue
		}
		if err := readOnDemand(dec, candidates, rates); err != nil {
			return err
		}
	}
	if err := expectDelim(dec, '}'); err != nil {
		return fmt.Errorf("terms: %w", err)
	}
	return nil
}

func readOnDemand(dec *json.Decoder, candidates map[string]candidate, rates VariantRates) error {
	if err := expectDelim(dec, '{'); err != nil {
		return fmt.Errorf("terms.OnDemand: %w", err)
	}

	// owners remembers which SKU set each rate so a conflict can name both.
	owners := make(map[[2]string]string)

	for dec.More() {
		sku, err := readKey(dec)
		if err != nil {
			return fmt.Errorf("terms.OnDemand: %w", err)
		}
		c, wanted := candidates[sku]
		if !wanted {
			var skip json.RawMessage
			if err := dec.Decode(&skip); err != nil {
				return fmt.Errorf("terms.OnDemand: sku %s: %w", sku, wrapEOF(err))
			}
			continue
		}

		var terms map[string]onDemandTerm
		if err := dec.Decode(&terms); err != nil {
			return fmt.Errorf("terms.OnDemand: sku %s: %w", sku, wrapEOF(err))
		}
		rate, ok, err := hourlyRate(sku, terms)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}

		slot := [2]string{c.variant, c.instanceType}
		bucket := rates[c.variant]
		if prev, exists := bucket[c.instanceType]; exists {
			if prev != rate {
				return fmt.Errorf("sku %s: conflicting on-demand rate %v for %s %s (sku %s has %v)",
					sku, rate, c.variant, c.instanceType, owners[slot], prev)
			}
			continue
		}
		if bucket == nil {
			bucket = make(map[string]float64)
			rates[c.variant] = bucket
		}
		bucket[c.instanceType] = rate
		owners[slot] = sku
	}
	if err := expectDelim(dec, '}'); err != nil {
		return fmt.Errorf("terms.OnDemand: %w", err)
	}
	return nil
}

// hourlyRate extracts the single USD hourly price of a SKU. ok=false means the
// SKU has no usable positive rate (no term, or $0 placeholder rows such as
// capacity reservations), which callers treat as "unpriced".
func hourlyRate(sku string, terms map[string]onDemandTerm) (rate float64, ok bool, err error) {
	if len(terms) == 0 {
		return 0, false, nil
	}
	if len(terms) > 1 {
		return 0, false, fmt.Errorf("sku %s: %d on-demand terms, want exactly 1", sku, len(terms))
	}

	var dims map[string]priceDimension
	for _, t := range terms {
		dims = t.PriceDimensions
	}
	if len(dims) == 0 {
		return 0, false, nil
	}
	if len(dims) > 1 {
		return 0, false, fmt.Errorf("sku %s: %d on-demand price dimensions, want exactly 1", sku, len(dims))
	}

	for _, d := range dims {
		if d.Unit != hourlyUnit {
			return 0, false, fmt.Errorf("sku %s: price unit %q, want %q", sku, d.Unit, hourlyUnit)
		}
		usd, found := d.PricePerUnit["USD"]
		if !found {
			return 0, false, fmt.Errorf("sku %s: no USD price", sku)
		}
		v, perr := strconv.ParseFloat(usd, 64)
		if perr != nil {
			return 0, false, fmt.Errorf("sku %s: parse USD price %q: %w", sku, usd, perr)
		}
		if v < 0 {
			return 0, false, fmt.Errorf("sku %s: negative USD price %q", sku, usd)
		}
		if v == 0 {
			return 0, false, nil
		}
		return v, true, nil
	}
	return 0, false, nil
}

func expectDelim(dec *json.Decoder, want json.Delim) error {
	tok, err := dec.Token()
	if err != nil {
		return wrapEOF(err)
	}
	if d, ok := tok.(json.Delim); !ok || d != want {
		return fmt.Errorf("unexpected token %v, want %q", tok, want)
	}
	return nil
}

func readKey(dec *json.Decoder) (string, error) {
	tok, err := dec.Token()
	if err != nil {
		return "", wrapEOF(err)
	}
	key, ok := tok.(string)
	if !ok {
		return "", fmt.Errorf("unexpected token %v, want object key", tok)
	}
	return key, nil
}

// wrapEOF turns the decoder's bare io.EOF into ErrUnexpectedEOF: the decoder
// only reports plain EOF at a token boundary, which for a half-downloaded file
// is still a failure.
func wrapEOF(err error) error {
	if errors.Is(err, io.EOF) {
		return io.ErrUnexpectedEOF
	}
	return err
}

// skipEntries discards one JSON value. Objects are consumed entry by entry so
// that a single huge object (terms.Reserved) is never held in memory at once.
func skipEntries(dec *json.Decoder) error {
	tok, err := dec.Token()
	if err != nil {
		return wrapEOF(err)
	}
	d, isDelim := tok.(json.Delim)
	if !isDelim {
		return nil
	}
	if d != '{' {
		return skipRemainder(dec, 1)
	}
	for dec.More() {
		if _, err := readKey(dec); err != nil {
			return err
		}
		var skip json.RawMessage
		if err := dec.Decode(&skip); err != nil {
			return wrapEOF(err)
		}
	}
	return expectDelim(dec, '}')
}

// skipValue discards the next value without materializing it.
func skipValue(dec *json.Decoder) error {
	tok, err := dec.Token()
	if err != nil {
		return wrapEOF(err)
	}
	if _, isDelim := tok.(json.Delim); !isDelim {
		return nil
	}
	return skipRemainder(dec, 1)
}

// skipRemainder consumes tokens until the open containers (depth of them) close.
func skipRemainder(dec *json.Decoder, depth int) error {
	for depth > 0 {
		tok, err := dec.Token()
		if err != nil {
			return wrapEOF(err)
		}
		if d, ok := tok.(json.Delim); ok {
			switch d {
			case '{', '[':
				depth++
			case '}', ']':
				depth--
			}
		}
	}
	return nil
}
