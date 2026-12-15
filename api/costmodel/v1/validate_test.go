/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package v1

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"testing"
)

func validRateCard(region string) RateCard {
	return RateCard{
		SchemaVersion: SchemaVersion,
		Provider:      "aws",
		Version:       "2026-12-15",
		Currency:      "USD",
		DefaultRegion: region,
		Services: map[string]ServiceRates{
			"ec2": {
				VariantDimensions: []string{"os"},
				VariantDefaults:   map[string]string{"os": "linux"},
				Variants: map[string]map[string]map[string]float64{
					"os=linux": {
						region: {"m5.large": 0.096},
					},
				},
				SpotDiscountPct: map[string]map[string]map[string]float64{
					region: {
						"linux": {"m5.large": 65.5},
					},
				},
			},
		},
		Source: &RateCardSource{
			Entries: []SourceEntry{
				{
					Offer:       "AmazonEC2",
					URL:         "https://pricing.example/ec2?region=" + region + "&fmt=json",
					Version:     "20261215",
					PublishedAt: "2026-12-15T00:00:00Z",
				},
				{
					Offer:       "SpotAdvisor",
					URL:         "https://spot.example/data.json",
					PublishedAt: "2026-12-14",
				},
			},
		},
	}
}

func validManifest() Manifest {
	return Manifest{
		SchemaVersion: SchemaVersion,
		Version:       "2026-12-15",
		GeneratedAt:   "2026-12-15T12:00:00Z",
		Providers: map[string]ProviderManifest{
			"aws": {
				Regions: []string{"ap-southeast-1", "eu-west-1", "us-east-1"},
				Sources: []SourceEntry{
					{
						Offer:       "AmazonEC2",
						URL:         "https://pricing.example/ec2",
						Version:     "20261215",
						PublishedAt: "2026-12-15T00:00:00Z",
					},
				},
			},
		},
	}
}

func TestEmbeddedSchemas(t *testing.T) {
	schemas := map[string][]byte{
		"manifest.schema.json": ManifestSchemaJSON,
		"ratecard.schema.json": RateCardSchemaJSON,
	}
	for name, raw := range schemas {
		if len(raw) == 0 {
			t.Fatalf("%s is empty", name)
		}
		var doc map[string]any
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatalf("%s is not valid JSON: %v", name, err)
		}
		if doc["$schema"] == nil {
			t.Errorf("%s missing $schema field", name)
		}
	}
}

func TestValidRegion(t *testing.T) {
	valid := []string{
		"us-east-1",
		"eu-west-2",
		"ap-southeast-3",
		"us-gov-west-1",
		"cn-north-1",
		"ap-southeast-12",
	}
	for _, r := range valid {
		if !ValidRegion(r) {
			t.Errorf("ValidRegion(%q) = false, want true", r)
		}
	}

	invalid := []string{
		"",
		"US-EAST-1",
		"us-east",
		"us_east_1",
		"../us-east-1",
		"us-east-1/foo",
		"us-east-1.json",
		"us-very-long-subregion-name-1", // > 25 chars
		"12-east-1",
	}
	for _, r := range invalid {
		if ValidRegion(r) {
			t.Errorf("ValidRegion(%q) = true, want false", r)
		}
	}
}

func TestRoundFloat(t *testing.T) {
	cases := []struct {
		v        float64
		decimals int
		want     float64
	}{
		{0.09644, 4, 0.0964},
		{0.09646, 4, 0.0965},
		{-1.236, 2, -1.24},
		{12.345, 0, 12},
		{math.NaN(), 4, 0},
		{math.Inf(1), 4, 0},
		{math.Inf(-1), 4, 0},
	}
	for _, tc := range cases {
		if got := RoundFloat(tc.v, tc.decimals); got != tc.want {
			t.Errorf("RoundFloat(%v, %d) = %v, want %v", tc.v, tc.decimals, got, tc.want)
		}
	}
}

func TestMarshalJSON(t *testing.T) {
	payload := struct {
		URL string `json:"url"`
	}{
		URL: "https://example.com?a=1&b=2<3>",
	}

	out, err := MarshalJSON(payload, 0)
	if err != nil {
		t.Fatalf("MarshalJSON unexpected error: %v", err)
	}
	want := "{\n  \"url\": \"https://example.com?a=1&b=2<3>\"\n}\n"
	if string(out) != want {
		t.Errorf("MarshalJSON got:\n%q\nwant:\n%q", string(out), want)
	}

	if _, err := MarshalJSON(payload, len(out)); err != nil {
		t.Errorf("MarshalJSON at exact limit failed: %v", err)
	}
	if _, err := MarshalJSON(payload, len(out)-1); err == nil {
		t.Error("MarshalJSON exceeding limit succeeded, want error")
	}
}

func TestRateCardBackwardCompatSchemaVersion(t *testing.T) {
	raw := `{
  "provider": "aws",
  "version": "2026-12-01",
  "currency": "USD",
  "defaultRegion": "us-east-1",
  "services": {
    "ec2": {
      "variants": {
        "os=linux": {
          "us-east-1": {"m5.large": 0.096}
        }
      }
    }
  }
}`
	var card RateCard
	if err := json.Unmarshal([]byte(raw), &card); err != nil {
		t.Fatalf("unmarshal legacy fixture: %v", err)
	}
	if card.SchemaVersion != "" {
		t.Errorf("SchemaVersion = %q, want empty", card.SchemaVersion)
	}
	out, err := MarshalJSON(card, 0)
	if err != nil {
		t.Fatalf("marshal legacy fixture: %v", err)
	}
	if strings.Contains(string(out), "schemaVersion") {
		t.Errorf("marshaled legacy card unexpectedly contains schemaVersion:\n%s", out)
	}
}

func TestValidateRateCard(t *testing.T) {
	t.Run("valid card", func(t *testing.T) {
		if err := ValidateRateCard("us-east-1", validRateCard("us-east-1")); err != nil {
			t.Fatalf("ValidateRateCard unexpected error: %v", err)
		}
	})

	t.Run("boundary spot discounts 0 and 100", func(t *testing.T) {
		card := validRateCard("us-east-1")
		card.Services["ec2"].SpotDiscountPct["us-east-1"]["linux"]["t3.micro"] = 0
		card.Services["ec2"].SpotDiscountPct["us-east-1"]["linux"]["c5.large"] = 100
		if err := ValidateRateCard("us-east-1", card); err != nil {
			t.Fatalf("ValidateRateCard unexpected error: %v", err)
		}
	})

	tests := []struct {
		name    string
		region  string
		mutate  func(*RateCard)
		wantErr string
	}{
		{
			name:   "wrong schemaVersion",
			region: "us-east-1",
			mutate: func(c *RateCard) {
				c.SchemaVersion = "v2"
			},
			wantErr: "schemaVersion",
		},
		{
			name:    "invalid region",
			region:  "INVALID",
			mutate:  func(c *RateCard) { c.DefaultRegion = "INVALID" },
			wantErr: "invalid region",
		},
		{
			name:    "empty provider",
			region:  "us-east-1",
			mutate:  func(c *RateCard) { c.Provider = " " },
			wantErr: "provider",
		},
		{
			name:    "empty version",
			region:  "us-east-1",
			mutate:  func(c *RateCard) { c.Version = "" },
			wantErr: "version",
		},
		{
			name:    "non-USD currency",
			region:  "us-east-1",
			mutate:  func(c *RateCard) { c.Currency = "EUR" },
			wantErr: "currency",
		},
		{
			name:    "mismatched defaultRegion",
			region:  "us-east-1",
			mutate:  func(c *RateCard) { c.DefaultRegion = "eu-west-1" },
			wantErr: "defaultRegion",
		},
		{
			name:    "empty services",
			region:  "us-east-1",
			mutate:  func(c *RateCard) { c.Services = nil },
			wantErr: "services",
		},
		{
			name:   "service with no rates",
			region: "us-east-1",
			mutate: func(c *RateCard) {
				c.Services["rds"] = ServiceRates{}
			},
			wantErr: "no positive rates",
		},
		{
			name:   "non-positive rate",
			region: "us-east-1",
			mutate: func(c *RateCard) {
				c.Services["ec2"].Variants["os=linux"]["us-east-1"]["m5.large"] = 0
			},
			wantErr: "non-positive rate",
		},
		{
			name:   "variant from another region",
			region: "us-east-1",
			mutate: func(c *RateCard) {
				c.Services["ec2"].Variants["os=linux"]["eu-west-1"] = map[string]float64{"m5.large": 0.11}
			},
			wantErr: "eu-west-1",
		},
		{
			name:   "spot from another region",
			region: "us-east-1",
			mutate: func(c *RateCard) {
				c.Services["ec2"].SpotDiscountPct["eu-west-1"] = map[string]map[string]float64{
					"linux": {"m5.large": 50},
				}
			},
			wantErr: "eu-west-1",
		},
		{
			name:   "spot discount below 0",
			region: "us-east-1",
			mutate: func(c *RateCard) {
				c.Services["ec2"].SpotDiscountPct["us-east-1"]["linux"]["m5.large"] = -1
			},
			wantErr: "out of [0, 100]",
		},
		{
			name:   "spot discount above 100",
			region: "us-east-1",
			mutate: func(c *RateCard) {
				c.Services["ec2"].SpotDiscountPct["us-east-1"]["linux"]["m5.large"] = 100.1
			},
			wantErr: "out of [0, 100]",
		},
		{
			name:    "nil source",
			region:  "us-east-1",
			mutate:  func(c *RateCard) { c.Source = nil },
			wantErr: "source entries",
		},
		{
			name:    "empty source entries",
			region:  "us-east-1",
			mutate:  func(c *RateCard) { c.Source.Entries = nil },
			wantErr: "source entries",
		},
		{
			name:   "empty source offer",
			region: "us-east-1",
			mutate: func(c *RateCard) {
				c.Source.Entries[0].Offer = ""
			},
			wantErr: "offer",
		},
		{
			name:   "empty source url",
			region: "us-east-1",
			mutate: func(c *RateCard) {
				c.Source.Entries[0].URL = ""
			},
			wantErr: "url",
		},
		{
			name:   "invalid publishedAt date",
			region: "us-east-1",
			mutate: func(c *RateCard) {
				c.Source.Entries[0].PublishedAt = "not-a-date"
			},
			wantErr: "publishedAt",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			card := validRateCard("us-east-1")
			tc.mutate(&card)
			err := ValidateRateCard(tc.region, card)
			if err == nil {
				t.Fatalf("ValidateRateCard succeeded, want error containing %q", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("ValidateRateCard error = %q, want substring %q", err.Error(), tc.wantErr)
			}
		})
	}

	t.Run("exceeds MaxSliceBytes", func(t *testing.T) {
		card := validRateCard("us-east-1")
		skus := card.Services["ec2"].Variants["os=linux"]["us-east-1"]
		for i := 0; i < 90000; i++ {
			skus[fmt.Sprintf("instance.type.%06d.xlarge", i)] = 0.1234
		}
		err := ValidateRateCard("us-east-1", card)
		if err == nil || !strings.Contains(err.Error(), "exceeds limit") {
			t.Fatalf("ValidateRateCard oversized error = %v, want size limit error", err)
		}
	})
}

func TestValidateManifest(t *testing.T) {
	t.Run("valid manifest", func(t *testing.T) {
		if err := ValidateManifest(validManifest()); err != nil {
			t.Fatalf("ValidateManifest unexpected error: %v", err)
		}
	})

	tests := []struct {
		name    string
		mutate  func(*Manifest)
		wantErr string
	}{
		{
			name:    "wrong schemaVersion",
			mutate:  func(m *Manifest) { m.SchemaVersion = "v2" },
			wantErr: "schemaVersion",
		},
		{
			name:    "empty version",
			mutate:  func(m *Manifest) { m.Version = "" },
			wantErr: "version",
		},
		{
			name:    "invalid generatedAt",
			mutate:  func(m *Manifest) { m.GeneratedAt = "2026-12-15" },
			wantErr: "generatedAt",
		},
		{
			name:    "empty providers",
			mutate:  func(m *Manifest) { m.Providers = nil },
			wantErr: "providers",
		},
		{
			name: "empty provider key",
			mutate: func(m *Manifest) {
				m.Providers[""] = m.Providers["aws"]
			},
			wantErr: "provider name",
		},
		{
			name: "invalid region",
			mutate: func(m *Manifest) {
				p := m.Providers["aws"]
				p.Regions = []string{"bad_region"}
				m.Providers["aws"] = p
			},
			wantErr: "invalid region",
		},
		{
			name: "unsorted regions",
			mutate: func(m *Manifest) {
				p := m.Providers["aws"]
				p.Regions = []string{"us-east-1", "eu-west-1"}
				m.Providers["aws"] = p
			},
			wantErr: "not sorted",
		},
		{
			name: "duplicate regions",
			mutate: func(m *Manifest) {
				p := m.Providers["aws"]
				p.Regions = []string{"eu-west-1", "eu-west-1"}
				m.Providers["aws"] = p
			},
			wantErr: "duplicate region",
		},
		{
			name: "invalid source publishedAt",
			mutate: func(m *Manifest) {
				p := m.Providers["aws"]
				p.Sources[0].PublishedAt = "2026/12/15"
				m.Providers["aws"] = p
			},
			wantErr: "publishedAt",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := validManifest()
			tc.mutate(&m)
			err := ValidateManifest(m)
			if err == nil {
				t.Fatalf("ValidateManifest succeeded, want error containing %q", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("ValidateManifest error = %q, want substring %q", err.Error(), tc.wantErr)
			}
		})
	}
}
