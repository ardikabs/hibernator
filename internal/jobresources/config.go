package jobresources

import (
	"encoding/json"
	"fmt"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
)

// Config defines the shared runner Job resources and optional workload overrides.
type Config struct {
	Default        corev1.ResourceRequirements `json:"default"`
	HibernatePlan  corev1.ResourceRequirements `json:"hibernatePlan"`
	ConnectorProbe corev1.ResourceRequirements `json:"connectorProbe"`
}

// Profiles contains the resolved resources for each runner Job workload.
type Profiles struct {
	HibernatePlan  corev1.ResourceRequirements
	ConnectorProbe corev1.ResourceRequirements
}

// DefaultProfiles returns the built-in resource requirements used when no
// configuration is provided or when configured resources cannot be parsed.
func DefaultProfiles() Profiles {
	defaults := defaultRequirements()
	return Profiles{
		HibernatePlan:  *defaults.DeepCopy(),
		ConnectorProbe: *defaults.DeepCopy(),
	}
}

// Parse resolves a JSON resource configuration. Empty input uses built-in
// defaults. Invalid JSON or resource quantities return an error to the caller.
func Parse(raw string) (Profiles, error) {
	if strings.TrimSpace(raw) == "" {
		return DefaultProfiles(), nil
	}

	var config Config
	if err := json.Unmarshal([]byte(raw), &config); err != nil {
		return Profiles{}, fmt.Errorf("decode runner job resources: %w", err)
	}

	defaults := mergeRequirements(defaultRequirements(), config.Default)
	return Profiles{
		HibernatePlan:  mergeRequirements(defaults, config.HibernatePlan),
		ConnectorProbe: mergeRequirements(defaults, config.ConnectorProbe),
	}, nil
}

func defaultRequirements() corev1.ResourceRequirements {
	return corev1.ResourceRequirements{
		Requests: corev1.ResourceList{
			corev1.ResourceCPU:    resource.MustParse("50m"),
			corev1.ResourceMemory: resource.MustParse("128Mi"),
		},
		Limits: corev1.ResourceList{
			corev1.ResourceMemory: resource.MustParse("512Mi"),
		},
	}
}

func mergeRequirements(base, override corev1.ResourceRequirements) corev1.ResourceRequirements {
	merged := *base.DeepCopy()
	merged.Requests = mergeResourceList(merged.Requests, override.Requests)
	merged.Limits = mergeResourceList(merged.Limits, override.Limits)
	return merged
}

func mergeResourceList(base, override corev1.ResourceList) corev1.ResourceList {
	if len(override) == 0 {
		return base
	}

	if base == nil {
		base = make(corev1.ResourceList, len(override))
	} else {
		base = base.DeepCopy()
	}
	for name, quantity := range override {
		base[name] = quantity.DeepCopy()
	}
	return base
}
