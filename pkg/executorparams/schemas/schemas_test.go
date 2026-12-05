/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package schemas

import (
	"encoding/json"
	"testing"

	"github.com/ardikabs/hibernator/pkg/executorparams"
)

func TestEveryCatalogExecutorHasASchema(t *testing.T) {
	for _, info := range executorparams.Catalog() {
		raw, ok := Get(info.Type)
		if !ok {
			t.Errorf("no embedded schema for %q; run make generate-executor-schemas", info.Type)
			continue
		}
		var doc map[string]any
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Errorf("%s schema is not valid JSON: %v", info.Type, err)
			continue
		}
		if doc["$schema"] != "https://json-schema.org/draft/2020-12/schema" {
			t.Errorf("%s schema dialect = %v", info.Type, doc["$schema"])
		}
		if doc["type"] != "object" {
			t.Errorf("%s schema type = %v, want object", info.Type, doc["type"])
		}
	}
}

func TestUnknownExecutorHasNoSchema(t *testing.T) {
	if _, ok := Get("does-not-exist"); ok {
		t.Fatal("expected no schema")
	}
}

func TestKarpenterSchemaOffersNodeSelector(t *testing.T) {
	raw, _ := Get("karpenter")
	var doc struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if _, ok := doc.Properties["nodeSelector"]; !ok {
		t.Fatalf("karpenter schema has no nodeSelector property: %v", doc.Properties)
	}
}
