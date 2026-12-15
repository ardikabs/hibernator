/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package ratesgen

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"github.com/ardikabs/hibernator/internal/cost"
)

const (
	keyLinux   = "os=linux"
	keyWindows = "os=windows"
	keyMySQL   = "engine=mysql,multiAZ=false"
)

var testRegions = []string{"us-east-1", "eu-west-1"}

func testConfig() Config {
	return Config{
		Regions:         testRegions,
		DefaultRegion:   "us-east-1",
		MinSKURetention: 0.9,
		MaxBytes:        1 << 20,
	}
}

func testSources() []cost.SourceEntry {
	return []cost.SourceEntry{
		{Offer: "SpotAdvisor", URL: "https://spot/x.json", PublishedAt: "2026-12-14"},
		{Offer: "AmazonRDS", URL: "https://rds/us-east-1", Version: "r1", PublishedAt: "2026-12-10T22:26:53Z"},
		{Offer: "AmazonEC2", URL: "https://ec2/us-east-1", Version: "e1", PublishedAt: "2026-12-11T01:02:03Z"},
	}
}

// ec2Set builds n SKUs (m5.s0..) priced linearly so tests can scale counts.
func ec2Set(n int, base float64) VariantRates {
	linux := map[string]float64{}
	for i := 0; i < n; i++ {
		linux[fmt.Sprintf("m5.s%d", i)] = base + float64(i)*0.01
	}
	return VariantRates{keyLinux: linux, keyWindows: {"m5.s0": base * 2}}
}

func rdsSet(n int, base float64) VariantRates {
	m := map[string]float64{}
	for i := 0; i < n; i++ {
		m[fmt.Sprintf("db.r5.s%d", i)] = base + float64(i)*0.01
	}
	return VariantRates{keyMySQL: m}
}

func testInputs(n int) Inputs {
	return Inputs{
		EC2: map[string]VariantRates{"us-east-1": ec2Set(n, 0.1), "eu-west-1": ec2Set(n, 0.12)},
		RDS: map[string]VariantRates{"us-east-1": rdsSet(n, 0.2), "eu-west-1": rdsSet(n, 0.22)},
		Spot: SpotAdvisor{
			"us-east-1":  {"linux": {"m5.s0": 60, "m5.s1": 0, "ghost.large": 50}, "windows": {"m5.s0": 30}},
			"eu-west-1":  {"linux": {"m5.s0": 70}},
			"ap-south-1": {"linux": {"m5.s0": 80}},
		},
		Sources: testSources(),
	}
}

func mustBuild(t *testing.T, in Inputs, cfg Config) cost.RateCard {
	t.Helper()
	card, err := BuildCard(in, cfg)
	if err != nil {
		t.Fatalf("BuildCard: %v", err)
	}
	return card
}

func TestBuildCard_Layout(t *testing.T) {
	card := mustBuild(t, testInputs(3), testConfig())

	if card.Provider != "aws" || card.Currency != "USD" || card.DefaultRegion != "us-east-1" {
		t.Errorf("header = %s/%s/%s", card.Provider, card.Currency, card.DefaultRegion)
	}
	if len(card.RegionMultipliers) != 0 {
		t.Errorf("regionMultipliers must not be emitted: %v", card.RegionMultipliers)
	}

	ec2 := card.Services["ec2"]
	if len(ec2.BaseRates)+len(ec2.AttributeMultipliers)+len(ec2.RegionOverrides) != 0 {
		t.Error("legacy fields must not be emitted for ec2")
	}
	if fmt.Sprint(ec2.VariantDimensions) != "[os]" || ec2.VariantDefaults["os"] != "linux" {
		t.Errorf("ec2 dims/defaults = %v %v", ec2.VariantDimensions, ec2.VariantDefaults)
	}
	if got := ec2.Variants[keyLinux]["eu-west-1"]["m5.s2"]; got != 0.14 {
		t.Errorf("eu-west-1 m5.s2 = %v, want 0.14", got)
	}
	if got := ec2.Variants[keyWindows]["us-east-1"]["m5.s0"]; got != 0.2 {
		t.Errorf("windows m5.s0 = %v, want 0.2", got)
	}

	rds := card.Services["rds"]
	if fmt.Sprint(rds.VariantDimensions) != "[engine multiAZ]" ||
		rds.VariantDefaults["engine"] != "mysql" || rds.VariantDefaults["multiAZ"] != "false" {
		t.Errorf("rds dims/defaults = %v %v", rds.VariantDimensions, rds.VariantDefaults)
	}
	if got := rds.Variants[keyMySQL]["us-east-1"]["db.r5.s1"]; got != 0.21 {
		t.Errorf("rds rate = %v, want 0.21", got)
	}
	if len(rds.SpotDiscountPct) != 0 {
		t.Error("spot must only be emitted for ec2")
	}
}

func TestBuildCard_SpotRestrictedAndZeroDropped(t *testing.T) {
	card := mustBuild(t, testInputs(3), testConfig())
	spot := card.Services["ec2"].SpotDiscountPct

	if spot["us-east-1"]["linux"]["m5.s0"] != 60 || spot["us-east-1"]["windows"]["m5.s0"] != 30 || spot["eu-west-1"]["linux"]["m5.s0"] != 70 {
		t.Errorf("spot = %v", spot)
	}
	if _, ok := spot["us-east-1"]["linux"]["m5.s1"]; ok {
		t.Error("0% discount must be dropped")
	}
	if _, ok := spot["us-east-1"]["linux"]["ghost.large"]; ok {
		t.Error("spot for SKU without on-demand rate must be dropped")
	}
	if _, ok := spot["ap-south-1"]; ok {
		t.Error("spot for region outside cfg.Regions must be dropped")
	}
}

func TestBuildCard_RoundsToFourDecimals(t *testing.T) {
	in := testInputs(1)
	in.EC2["us-east-1"][keyLinux]["m5.s0"] = 0.1234567
	card := mustBuild(t, in, testConfig())
	if got := card.Services["ec2"].Variants[keyLinux]["us-east-1"]["m5.s0"]; got != 0.1235 {
		t.Errorf("rate = %v, want 0.1235", got)
	}
}

func TestBuildCard_Deterministic(t *testing.T) {
	var outs [2][]byte
	for i := range outs {
		card := mustBuild(t, testInputs(20), testConfig())
		b, err := MarshalCard(card, 1<<20)
		if err != nil {
			t.Fatalf("MarshalCard: %v", err)
		}
		outs[i] = b
	}
	if !bytes.Equal(outs[0], outs[1]) {
		t.Error("two builds of the same inputs differ")
	}
	if !bytes.HasSuffix(outs[0], []byte("}\n")) {
		t.Error("output must end with a trailing newline")
	}
	if !bytes.Contains(outs[0], []byte("\n  \"currency\": \"USD\"")) {
		t.Error("expected 2-space indent")
	}
}

func TestBuildCard_RejectsSKUDrop(t *testing.T) {
	prev := mustBuild(t, testInputs(10), testConfig())
	in := testInputs(8)
	in.Previous = &prev

	_, err := BuildCard(in, testConfig())
	if err == nil || !strings.Contains(err.Error(), "retention") {
		t.Fatalf("expected retention error, got %v", err)
	}
}

func TestBuildCard_AcceptsSKUDropWithinRetention(t *testing.T) {
	prev := mustBuild(t, testInputs(10), testConfig())
	in := testInputs(9)
	in.Previous = &prev
	if _, err := BuildCard(in, testConfig()); err != nil {
		t.Fatalf("9 of 10 should pass at 0.9: %v", err)
	}
}

func TestBuildCard_RetentionAgainstLegacyBaseRates(t *testing.T) {
	prev := cost.RateCard{Services: map[string]cost.ServiceRates{
		"ec2": {BaseRates: map[string]float64{"a": 1, "b": 1, "c": 1, "d": 1, "e": 1, "f": 1, "g": 1, "h": 1, "i": 1, "j": 1}},
	}}
	in := testInputs(2) // linux has 2 SKUs plus windows m5.s0, so 2 distinct
	in.Previous = &prev
	if _, err := BuildCard(in, testConfig()); err == nil || !strings.Contains(err.Error(), "retention") {
		t.Fatalf("expected retention error against legacy baseRates, got %v", err)
	}
}

func TestBuildCard_RejectsMissingRegion(t *testing.T) {
	in := testInputs(3)
	delete(in.EC2, "eu-west-1")
	_, err := BuildCard(in, testConfig())
	if err == nil || !strings.Contains(err.Error(), "eu-west-1") {
		t.Fatalf("expected error naming eu-west-1, got %v", err)
	}

	in = testInputs(3)
	in.RDS["eu-west-1"] = VariantRates{}
	_, err = BuildCard(in, testConfig())
	if err == nil || !strings.Contains(err.Error(), "eu-west-1") {
		t.Fatalf("expected rds error naming eu-west-1, got %v", err)
	}
}

func TestBuildCard_VersionFromNewestSource(t *testing.T) {
	card := mustBuild(t, testInputs(3), testConfig())
	if card.Version != "2026-12-14" {
		t.Errorf("version = %q, want 2026-12-14", card.Version)
	}

	in := testInputs(3)
	in.Sources[0].PublishedAt = "2026-12-01"
	card = mustBuild(t, in, testConfig())
	if card.Version != "2026-12-11" {
		t.Errorf("version = %q, want 2026-12-11 (RFC3339 truncated)", card.Version)
	}

	in = testInputs(3)
	in.Sources[0].PublishedAt = "yesterday"
	if _, err := BuildCard(in, testConfig()); err == nil {
		t.Error("expected error for unparsable publishedAt")
	}
	in = testInputs(3)
	in.Sources = nil
	if _, err := BuildCard(in, testConfig()); err == nil {
		t.Error("expected error without sources")
	}
}

func TestBuildCard_SourcesSortedCopy(t *testing.T) {
	in := testInputs(3)
	card := mustBuild(t, in, testConfig())
	offers := []string{}
	for _, e := range card.Source.Entries {
		offers = append(offers, e.Offer)
	}
	if fmt.Sprint(offers) != "[AmazonEC2 AmazonRDS SpotAdvisor]" {
		t.Errorf("offers = %v", offers)
	}
	if in.Sources[0].Offer != "SpotAdvisor" {
		t.Error("BuildCard must not reorder the caller's sources")
	}
}

func TestMarshalCard_RejectsOversize(t *testing.T) {
	card := mustBuild(t, testInputs(50), testConfig())
	_, err := MarshalCard(card, 100)
	if err == nil || !strings.Contains(err.Error(), "100") {
		t.Fatalf("expected size error mentioning limit, got %v", err)
	}
}

func TestMarshalCard_OmitsLegacyEmptyFields(t *testing.T) {
	card := mustBuild(t, testInputs(3), testConfig())
	out, err := MarshalCard(card, 1<<20)
	if err != nil {
		t.Fatalf("MarshalCard: %v", err)
	}
	for _, banned := range []string{"regionMultipliers", "baseRates", "attributeMultipliers", "regionOverrides", "null"} {
		if bytes.Contains(out, []byte(banned)) {
			t.Errorf("generated card must not contain %q", banned)
		}
	}
}
