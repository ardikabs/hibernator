/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package karpenter

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"

	"github.com/ardikabs/hibernator/internal/executor"
	"github.com/ardikabs/hibernator/internal/executor/karpenter/mocks"
)

func TestExtractCostUnits_MixedGroupsAndDeterministicOrdering(t *testing.T) {
	exec := New()

	mustJSON := func(v any) json.RawMessage {
		b, err := json.Marshal(v)
		require.NoError(t, err)
		return b
	}

	units := exec.ExtractCostUnits(executor.RestoreData{
		Type: ExecutorType,
		Data: map[string]json.RawMessage{
			// Intentionally unsorted pool names and unsorted CapturedNodes groups.
			"spot-pool": mustJSON(NodePoolState{
				Name: "spot-pool",
				Spec: map[string]interface{}{"limits": map[string]interface{}{"cpu": "500"}},
				CapturedNodes: []CapturedNodeGroup{
					{InstanceType: "m6i.xlarge", CapacityType: "SPOT", OS: "Windows", Count: 2},
					{InstanceType: "c6i.large", CapacityType: "spot", OS: "linux", Count: 4},
					{InstanceType: "m6i.xlarge", CapacityType: "on-demand", OS: "linux", Count: 1},
					{InstanceType: "m6i.xlarge", CapacityType: "spot", OS: "linux", Count: 3},
					// Invalid/zero entries should be ignored cleanly.
					{InstanceType: "", CapacityType: "spot", OS: "linux", Count: 5},
					{InstanceType: "t3.medium", CapacityType: "on-demand", OS: "linux", Count: 0},
				},
			}),
			"default": mustJSON(NodePoolState{
				Name: "default",
				Spec: map[string]interface{}{"limits": map[string]interface{}{"cpu": "1000"}},
				CapturedNodes: []CapturedNodeGroup{
					// Omitted capacityType and os default to on-demand and linux.
					{InstanceType: "m6g.large", Count: 2},
				},
			}),
		},
	})

	require.Len(t, units, 5)
	assert.Equal(t, []executor.CostUnit{
		{
			ResourceKey: "default",
			Provider:    executor.CostProviderAWS,
			Service:     executor.CostServiceEC2,
			SKU:         "m6g.large",
			Quantity:    2,
			Attributes: map[string]string{
				"os":           "linux",
				"capacityType": "on-demand",
			},
		},
		{
			ResourceKey: "spot-pool",
			Provider:    executor.CostProviderAWS,
			Service:     executor.CostServiceEC2,
			SKU:         "c6i.large",
			Quantity:    4,
			Attributes: map[string]string{
				"os":           "linux",
				"capacityType": "spot",
			},
		},
		{
			ResourceKey: "spot-pool",
			Provider:    executor.CostProviderAWS,
			Service:     executor.CostServiceEC2,
			SKU:         "m6i.xlarge",
			Quantity:    1,
			Attributes: map[string]string{
				"os":           "linux",
				"capacityType": "on-demand",
			},
		},
		{
			ResourceKey: "spot-pool",
			Provider:    executor.CostProviderAWS,
			Service:     executor.CostServiceEC2,
			SKU:         "m6i.xlarge",
			Quantity:    3,
			Attributes: map[string]string{
				"os":           "linux",
				"capacityType": "spot",
			},
		},
		{
			ResourceKey: "spot-pool",
			Provider:    executor.CostProviderAWS,
			Service:     executor.CostServiceEC2,
			SKU:         "m6i.xlarge",
			Quantity:    2,
			Attributes: map[string]string{
				"os":           "windows",
				"capacityType": "spot",
			},
		},
	}, units)
}

func TestExtractCostUnits_EmptyLegacyAndSkipped(t *testing.T) {
	exec := New()

	mustJSON := func(v any) json.RawMessage {
		b, err := json.Marshal(v)
		require.NoError(t, err)
		return b
	}

	t.Run("empty restore data emits nothing", func(t *testing.T) {
		assert.Empty(t, exec.ExtractCostUnits(executor.RestoreData{Type: ExecutorType}))
	})

	t.Run("zero running nodes, legacy state, invalid json, and skipped pool", func(t *testing.T) {
		units := exec.ExtractCostUnits(executor.RestoreData{
			Type: ExecutorType,
			Data: map[string]json.RawMessage{
				"empty-pool": mustJSON(NodePoolState{
					Name:          "empty-pool",
					Spec:          map[string]interface{}{"limits": map[string]interface{}{"cpu": "100"}},
					CapturedNodes: []CapturedNodeGroup{},
				}),
				// Legacy restore state written before CapturedNodes existed.
				"legacy-pool": json.RawMessage(`{"name":"legacy-pool","spec":{"limits":{"cpu":"200"}},"labels":{"env":"dev"}}`),
				"malformed":   json.RawMessage(`{invalid json`),
				"excluded-pool": mustJSON(NodePoolState{
					Name: "excluded-pool",
					Spec: map[string]interface{}{"limits": map[string]interface{}{"cpu": "300"}},
					CapturedNodes: []CapturedNodeGroup{
						{InstanceType: "c6i.2xlarge", CapacityType: "on-demand", OS: "linux", Count: 5},
					},
				}),
				"active-pool": mustJSON(NodePoolState{
					Name: "active-pool",
					Spec: map[string]interface{}{"limits": map[string]interface{}{"cpu": "400"}},
					CapturedNodes: []CapturedNodeGroup{
						{InstanceType: "m6i.large", CapacityType: "spot", OS: "linux", Count: 2},
					},
				}),
			},
			Skipped: map[string]string{
				"excluded-pool": executor.SkipReasonExcluded,
			},
		})

		require.Len(t, units, 1)
		assert.Equal(t, executor.CostUnit{
			ResourceKey: "active-pool",
			Provider:    executor.CostProviderAWS,
			Service:     executor.CostServiceEC2,
			SKU:         "m6i.large",
			Quantity:    2,
			Attributes: map[string]string{
				"os":           "linux",
				"capacityType": "spot",
			},
		}, units[0])
	})
}

func TestShutdown_CapturesLiveNodeSnapshotBeforeDelete(t *testing.T) {
	ctx := context.Background()
	mockClient := mocks.NewClient(t)

	gvr := schema.GroupVersionResource{
		Group:    "karpenter.sh",
		Version:  "v1",
		Resource: "nodepools",
	}

	scheme := runtime.NewScheme()
	nodePool := &unstructured.Unstructured{
		Object: map[string]interface{}{
			"apiVersion": "karpenter.sh/v1",
			"kind":       "NodePool",
			"metadata": map[string]interface{}{
				"name": "compute",
			},
			"spec": map[string]interface{}{
				"limits": map[string]interface{}{"cpu": "1000"},
			},
		},
	}
	nodePool.SetLabels(map[string]string{"team": "platform"})

	fakeDynamic := dynamicfake.NewSimpleDynamicClient(scheme, nodePool)
	mockClient.On("Resource", gvr).Return(fakeDynamic.Resource(gvr))

	var existedWhenListing bool
	mockClient.On("ListNode", ctx, "karpenter.sh/nodepool=compute").Return(
		func(callCtx context.Context, _ string) (*corev1.NodeList, error) {
			// Verify NodePool still exists before Delete is called.
			_, err := fakeDynamic.Resource(gvr).Get(callCtx, "compute", metav1.GetOptions{})
			existedWhenListing = (err == nil)
			return &corev1.NodeList{
				Items: []corev1.Node{
					{
						ObjectMeta: metav1.ObjectMeta{
							Name: "node-1",
							Labels: map[string]string{
								"karpenter.sh/nodepool":            "compute",
								"node.kubernetes.io/instance-type": "m6i.large",
								"karpenter.sh/capacity-type":       "spot",
								"kubernetes.io/os":                 "linux",
							},
						},
					},
					{
						ObjectMeta: metav1.ObjectMeta{
							Name: "node-2",
							Labels: map[string]string{
								"karpenter.sh/nodepool":            "compute",
								"node.kubernetes.io/instance-type": "m6i.large",
								"karpenter.sh/capacity-type":       "SPOT",
								"kubernetes.io/os":                 "Linux",
							},
						},
					},
					{
						ObjectMeta: metav1.ObjectMeta{
							Name: "node-3",
							Labels: map[string]string{
								"karpenter.sh/nodepool":            "compute",
								"node.kubernetes.io/instance-type": "c6i.2xlarge",
								"karpenter.sh/capacity-type":       "on-demand",
								"kubernetes.io/os":                 "windows",
							},
						},
					},
					{
						ObjectMeta: metav1.ObjectMeta{
							Name: "node-4-defaults",
							Labels: map[string]string{
								"karpenter.sh/nodepool":            "compute",
								"node.kubernetes.io/instance-type": "m6i.large",
							},
						},
					},
					{
						// Missing instance-type label -> must be skipped.
						ObjectMeta: metav1.ObjectMeta{
							Name: "node-5-missing-sku",
							Labels: map[string]string{
								"karpenter.sh/nodepool":      "compute",
								"karpenter.sh/capacity-type": "spot",
							},
						},
					},
				},
			}, nil
		},
	)

	exec := NewWithClients(func(ctx context.Context, spec *executor.Spec) (Client, error) {
		return mockClient, nil
	})

	saved := make(map[string]json.RawMessage)
	spec := executor.Spec{
		TargetName: "eks-compute",
		TargetType: ExecutorType,
		Parameters: json.RawMessage(`{"nodePools": ["compute"]}`),
		ConnectorConfig: executor.ConnectorConfig{
			K8S: &executor.K8SConnectorConfig{
				ClusterName: "my-cluster",
				Region:      "us-west-2",
			},
		},
		ReportStateCallback: func(key string, value interface{}) error {
			b, err := json.Marshal(value)
			require.NoError(t, err)
			saved[key] = b
			return nil
		},
	}

	_, err := exec.Shutdown(ctx, logr.Discard(), spec)
	require.NoError(t, err)
	assert.True(t, existedWhenListing, "nodes should be snapshotted before deleting the NodePool")

	// Verify NodePool was deleted afterward.
	_, err = fakeDynamic.Resource(gvr).Get(ctx, "compute", metav1.GetOptions{})
	assert.True(t, apierrors.IsNotFound(err))

	raw, ok := saved["compute"]
	require.True(t, ok)

	var state NodePoolState
	require.NoError(t, json.Unmarshal(raw, &state))
	assert.Equal(t, "compute", state.Name)
	assert.Equal(t, map[string]string{"team": "platform"}, state.Labels)
	assert.Equal(t, []CapturedNodeGroup{
		{InstanceType: "c6i.2xlarge", CapacityType: "on-demand", OS: "windows", Count: 1},
		{InstanceType: "m6i.large", CapacityType: "on-demand", OS: "linux", Count: 1},
		{InstanceType: "m6i.large", CapacityType: "spot", OS: "linux", Count: 2},
	}, state.CapturedNodes)

	// Round-trip through ExtractCostUnits.
	units := exec.ExtractCostUnits(executor.RestoreData{
		Type: ExecutorType,
		Data: saved,
	})
	assert.Equal(t, []executor.CostUnit{
		{
			ResourceKey: "compute",
			Provider:    executor.CostProviderAWS,
			Service:     executor.CostServiceEC2,
			SKU:         "c6i.2xlarge",
			Quantity:    1,
			Attributes: map[string]string{
				"os":           "windows",
				"capacityType": "on-demand",
			},
		},
		{
			ResourceKey: "compute",
			Provider:    executor.CostProviderAWS,
			Service:     executor.CostServiceEC2,
			SKU:         "m6i.large",
			Quantity:    1,
			Attributes: map[string]string{
				"os":           "linux",
				"capacityType": "on-demand",
			},
		},
		{
			ResourceKey: "compute",
			Provider:    executor.CostProviderAWS,
			Service:     executor.CostServiceEC2,
			SKU:         "m6i.large",
			Quantity:    2,
			Attributes: map[string]string{
				"os":           "linux",
				"capacityType": "spot",
			},
		},
	}, units)
}

func TestShutdown_ListNodeErrorIsNonFatal(t *testing.T) {
	ctx := context.Background()
	mockClient := mocks.NewClient(t)

	gvr := schema.GroupVersionResource{
		Group:    "karpenter.sh",
		Version:  "v1",
		Resource: "nodepools",
	}

	scheme := runtime.NewScheme()
	nodePool := &unstructured.Unstructured{
		Object: map[string]interface{}{
			"apiVersion": "karpenter.sh/v1",
			"kind":       "NodePool",
			"metadata": map[string]interface{}{
				"name": "default",
			},
			"spec": map[string]interface{}{
				"limits": map[string]interface{}{"cpu": "1000"},
			},
		},
	}
	fakeDynamic := dynamicfake.NewSimpleDynamicClient(scheme, nodePool)
	mockClient.On("Resource", gvr).Return(fakeDynamic.Resource(gvr))
	mockClient.On("ListNode", ctx, "karpenter.sh/nodepool=default").Return(
		(*corev1.NodeList)(nil),
		errors.New("transient apiserver error"),
	)

	exec := NewWithClients(func(ctx context.Context, spec *executor.Spec) (Client, error) {
		return mockClient, nil
	})

	saved := make(map[string]json.RawMessage)
	spec := executor.Spec{
		TargetName: "eks-default",
		TargetType: ExecutorType,
		Parameters: json.RawMessage(`{"nodePools": ["default"]}`),
		ConnectorConfig: executor.ConnectorConfig{
			K8S: &executor.K8SConnectorConfig{
				ClusterName: "my-cluster",
				Region:      "us-east-1",
			},
		},
		ReportStateCallback: func(key string, value interface{}) error {
			b, err := json.Marshal(value)
			require.NoError(t, err)
			saved[key] = b
			return nil
		},
	}

	result, err := exec.Shutdown(ctx, logr.Discard(), spec)
	require.NoError(t, err)
	require.NotNil(t, result)
	assert.Contains(t, result.Message, "scaled down 1 Karpenter NodePool(s)")

	// NodePool should still be deleted despite ListNode failure.
	_, err = fakeDynamic.Resource(gvr).Get(ctx, "default", metav1.GetOptions{})
	assert.True(t, apierrors.IsNotFound(err))

	var state NodePoolState
	require.NoError(t, json.Unmarshal(saved["default"], &state))
	assert.Equal(t, "default", state.Name)
	assert.NotNil(t, state.Spec)
	assert.Empty(t, state.CapturedNodes)
	assert.Empty(t, exec.ExtractCostUnits(executor.RestoreData{
		Type: ExecutorType,
		Data: saved,
	}))
}

func TestShutdown_ZeroRunningNodesEmitsNoCostUnits(t *testing.T) {
	ctx := context.Background()
	mockClient := mocks.NewClient(t)

	gvr := schema.GroupVersionResource{
		Group:    "karpenter.sh",
		Version:  "v1",
		Resource: "nodepools",
	}

	scheme := runtime.NewScheme()
	nodePool := &unstructured.Unstructured{
		Object: map[string]interface{}{
			"apiVersion": "karpenter.sh/v1",
			"kind":       "NodePool",
			"metadata": map[string]interface{}{
				"name": "idle-pool",
			},
			"spec": map[string]interface{}{
				"limits": map[string]interface{}{"cpu": "100"},
			},
		},
	}
	fakeDynamic := dynamicfake.NewSimpleDynamicClient(scheme, nodePool)
	mockClient.On("Resource", gvr).Return(fakeDynamic.Resource(gvr))
	mockClient.On("ListNode", ctx, "karpenter.sh/nodepool=idle-pool").Return(&corev1.NodeList{}, nil)

	exec := NewWithClients(func(ctx context.Context, spec *executor.Spec) (Client, error) {
		return mockClient, nil
	})

	saved := make(map[string]json.RawMessage)
	spec := executor.Spec{
		TargetName: "eks-idle",
		TargetType: ExecutorType,
		Parameters: json.RawMessage(`{"nodePools": ["idle-pool"]}`),
		ConnectorConfig: executor.ConnectorConfig{
			K8S: &executor.K8SConnectorConfig{
				ClusterName: "my-cluster",
				Region:      "us-east-1",
			},
		},
		ReportStateCallback: func(key string, value interface{}) error {
			b, err := json.Marshal(value)
			require.NoError(t, err)
			saved[key] = b
			return nil
		},
	}

	_, err := exec.Shutdown(ctx, logr.Discard(), spec)
	require.NoError(t, err)

	var state NodePoolState
	require.NoError(t, json.Unmarshal(saved["idle-pool"], &state))
	assert.Empty(t, state.CapturedNodes)
	assert.Empty(t, exec.ExtractCostUnits(executor.RestoreData{
		Type: ExecutorType,
		Data: saved,
	}))
}
