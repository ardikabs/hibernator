/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package executorparams

import (
	"reflect"
	"sort"
	"strings"
	"testing"
)

// A valid nodeSelector used to come back with an "unknown parameter" warning because the
// karpenter registration listed its known fields by hand and missed it.
func TestValidateParams_Karpenter_NodeSelectorIsKnown(t *testing.T) {
	result := ValidateParams("karpenter", []byte(`{"nodeSelector": {"matchLabels": {"pool": "batch"}}}`))
	if result == nil {
		t.Fatal("expected non-nil result")
	}
	if result.HasErrors() {
		t.Fatalf("expected no errors, got %v", result.Errors)
	}
	if len(result.Warnings) != 0 {
		t.Fatalf("expected no warnings, got %v", result.Warnings)
	}
}

// Every registered executor must accept exactly the JSON fields of its parameter struct, so a
// field added to a struct can never be reported as unknown again.
func TestRegisteredKnownFieldsMatchParameterStructs(t *testing.T) {
	structs := map[string]any{
		"ec2":            EC2Parameters{},
		"rds":            RDSParameters{},
		"eks":            EKSParameters{},
		"karpenter":      KarpenterParameters{},
		"gke":            GKEParameters{},
		"cloudsql":       CloudSQLParameters{},
		"workloadscaler": WorkloadScalerParameters{},
	}
	for _, typ := range RegisteredTypes() {
		s, ok := structs[typ]
		if !ok {
			t.Errorf("registered executor %q has no parameter struct in this test", typ)
			continue
		}
		want := []string{}
		rt := reflect.TypeOf(s)
		for i := 0; i < rt.NumField(); i++ {
			name, _, _ := strings.Cut(rt.Field(i).Tag.Get("json"), ",")
			if name != "" && name != "-" {
				want = append(want, name)
			}
		}
		got := append([]string(nil), registry[typ].knownFields...)
		sort.Strings(want)
		sort.Strings(got)
		if !reflect.DeepEqual(got, want) {
			t.Errorf("executor %q known fields = %v, want the struct's JSON fields %v", typ, got, want)
		}
	}
}
