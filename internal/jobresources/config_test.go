package jobresources

import (
	"testing"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
)

func TestDefaultProfiles(t *testing.T) {
	profiles := DefaultProfiles()

	requireResources(t, profiles.HibernatePlan, "50m", "128Mi", "", "512Mi")
	requireResources(t, profiles.ConnectorProbe, "50m", "128Mi", "", "512Mi")
}

func TestParse_EmptyUsesDefaults(t *testing.T) {
	profiles, err := Parse("")
	require.NoError(t, err)

	requireResources(t, profiles.HibernatePlan, "50m", "128Mi", "", "512Mi")
	requireResources(t, profiles.ConnectorProbe, "50m", "128Mi", "", "512Mi")
}

func TestParse_CustomDefault(t *testing.T) {
	profiles, err := Parse(`{"default":{"requests":{"cpu":"100m","memory":"256Mi"},"limits":{"memory":"768Mi"}}}`)
	require.NoError(t, err)

	requireResources(t, profiles.HibernatePlan, "100m", "256Mi", "", "768Mi")
	requireResources(t, profiles.ConnectorProbe, "100m", "256Mi", "", "768Mi")
}

func TestParse_MergesWorkloadOverride(t *testing.T) {
	profiles, err := Parse(`{"default":{"requests":{"cpu":"100m","memory":"256Mi"},"limits":{"memory":"768Mi"}},"hibernatePlan":{"requests":{"memory":"512Mi"},"limits":{"cpu":"250m"}}}`)
	require.NoError(t, err)

	requireResources(t, profiles.HibernatePlan, "100m", "512Mi", "250m", "768Mi")
	requireResources(t, profiles.ConnectorProbe, "100m", "256Mi", "", "768Mi")
}

func TestParse_InvalidConfiguration(t *testing.T) {
	tests := []struct {
		name string
		raw  string
	}{
		{name: "malformed JSON", raw: `{"default":`},
		{name: "invalid quantity", raw: `{"default":{"requests":{"cpu":"many"}}}`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Parse(tt.raw)
			require.Error(t, err)
		})
	}
}

func requireResources(t *testing.T, got corev1.ResourceRequirements, requestCPU, requestMemory, limitCPU, limitMemory string) {
	t.Helper()
	requireQuantity(t, got.Requests, corev1.ResourceCPU, requestCPU)
	requireQuantity(t, got.Requests, corev1.ResourceMemory, requestMemory)
	requireQuantity(t, got.Limits, corev1.ResourceCPU, limitCPU)
	requireQuantity(t, got.Limits, corev1.ResourceMemory, limitMemory)
}

func requireQuantity(t *testing.T, got corev1.ResourceList, name corev1.ResourceName, want string) {
	t.Helper()
	quantity, ok := got[name]
	if want == "" {
		require.False(t, ok, "resource %q should be absent", name)
		return
	}
	require.True(t, ok, "resource %q should be present", name)
	require.Equal(t, want, quantity.String())
}
