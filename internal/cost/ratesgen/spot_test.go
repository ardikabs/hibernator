/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package ratesgen

import (
	"strings"
	"testing"
	"time"
)

var spotModified = time.Date(2026, 12, 14, 8, 30, 0, 0, time.UTC)

func TestParseSpotAdvisor_LowercasesOSAndReadsSavings(t *testing.T) {
	adv, src, err := ParseSpotAdvisor(openTestdata(t, "spot-excerpt.json"), spotModified)
	if err != nil {
		t.Fatalf("ParseSpotAdvisor: %v", err)
	}
	if got := adv["us-east-1"]["linux"]["m5.large"]; got != 59 {
		t.Errorf("us-east-1 linux m5.large = %v, want 59", got)
	}
	if got := adv["us-east-1"]["windows"]["m5.large"]; got != 31 {
		t.Errorf("us-east-1 windows m5.large = %v, want 31", got)
	}
	if got := adv["eu-west-1"]["linux"]["m5.large"]; got != 66 {
		t.Errorf("eu-west-1 linux m5.large = %v, want 66", got)
	}
	if _, ok := adv["us-east-1"]["Linux"]; ok {
		t.Error("OS key must be lowercased, found Linux")
	}
	if src.Offer != "SpotAdvisor" || src.PublishedAt != "2026-12-14" || src.URL != "" || src.Version != "" {
		t.Errorf("source = %+v", src)
	}
}

func TestParseSpotAdvisor_AcceptsBounds(t *testing.T) {
	doc := `{"spot_advisor":{"us-east-1":{"Linux":{"a.large":{"s":0,"r":0},"b.large":{"s":100,"r":0}}}}}`
	adv, _, err := ParseSpotAdvisor(strings.NewReader(doc), spotModified)
	if err != nil {
		t.Fatalf("ParseSpotAdvisor: %v", err)
	}
	if adv["us-east-1"]["linux"]["a.large"] != 0 || adv["us-east-1"]["linux"]["b.large"] != 100 {
		t.Errorf("bounds not preserved: %v", adv)
	}
}

func TestParseSpotAdvisor_RejectsOutOfRange(t *testing.T) {
	for _, s := range []string{"120", "-1"} {
		doc := `{"spot_advisor":{"us-east-1":{"Linux":{"m5.large":{"s":` + s + `,"r":1}}}}}`
		if _, _, err := ParseSpotAdvisor(strings.NewReader(doc), spotModified); err == nil {
			t.Errorf("s=%s: expected error", s)
		}
	}
}

func TestParseSpotAdvisor_RejectsUnknownShape(t *testing.T) {
	cases := map[string]string{
		"missing spot_advisor": `{"instance_types":{}}`,
		"empty spot_advisor":   `{"spot_advisor":{}}`,
		"wrong type":           `{"spot_advisor":[1,2]}`,
		"missing savings":      `{"spot_advisor":{"us-east-1":{"Linux":{"m5.large":{"r":1}}}}}`,
		"not json":             `<html>`,
	}
	for name, doc := range cases {
		if _, _, err := ParseSpotAdvisor(strings.NewReader(doc), spotModified); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}

func TestParseSpotAdvisor_RejectsZeroLastModified(t *testing.T) {
	doc := `{"spot_advisor":{"us-east-1":{"Linux":{"m5.large":{"s":10,"r":1}}}}}`
	if _, _, err := ParseSpotAdvisor(strings.NewReader(doc), time.Time{}); err == nil {
		t.Error("expected error for zero lastModified")
	}
}
