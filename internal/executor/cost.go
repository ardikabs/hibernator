/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package executor

// Provider and service constants for CostUnit classification.
const (
	CostProviderAWS = "aws"
	CostServiceEC2  = "ec2"
	CostServiceRDS  = "rds"
)

// CostUnit represents a single billable compute unit captured by an executor
// during hibernation. Pricing is resolved separately by internal/cost so
// executors stay decoupled from rate cards and need no extra IAM permissions.
type CostUnit struct {
	// ResourceKey matches the entry key in RestoreData.Data
	// (e.g. "i-0abc123", "instance:my-db", "cluster:my-aurora").
	ResourceKey string `json:"resourceKey"`

	// Provider identifies the cloud provider (e.g. "aws").
	Provider string `json:"provider"`

	// Service identifies the cloud service (e.g. "ec2", "rds").
	Service string `json:"service"`

	// SKU is the billable instance class/type (e.g. "m6i.large", "db.r6g.xlarge").
	SKU string `json:"sku"`

	// Quantity is the number of identical units (>= 1).
	Quantity int `json:"quantity"`

	// Attributes holds optional pricing qualifiers such as "os" ("linux"|"windows"),
	// "engine" ("postgres"|"mysql"|"aurora-postgresql"|...), or "multiAZ" ("true"|"false").
	Attributes map[string]string `json:"attributes,omitempty"`
}

// CostFootprinter is optionally implemented by executors that can translate
// their RestoreData into billable CostUnits for best-effort cost projection.
//
// Executors without direct billing parameters (e.g. karpenter, workloadscaler,
// eks, noop) do not implement this interface and are reported as non-estimable.
type CostFootprinter interface {
	ExtractCostUnits(restore RestoreData) []CostUnit
}
