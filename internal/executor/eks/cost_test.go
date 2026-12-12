/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package eks

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/eks"
	"github.com/aws/aws-sdk-go-v2/service/eks/types"
	"github.com/go-logr/logr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/ardikabs/hibernator/internal/executor"
	"github.com/ardikabs/hibernator/internal/executor/eks/mocks"
)

func TestExtractCostUnits(t *testing.T) {
	exec := New()

	mustJSON := func(v any) json.RawMessage {
		b, err := json.Marshal(v)
		require.NoError(t, err)
		return b
	}

	units := exec.ExtractCostUnits(executor.RestoreData{
		Type: ExecutorType,
		Data: map[string]json.RawMessage{
			"ng-ondemand-linux": mustJSON(NodeGroupState{
				DesiredSize:   3,
				MinSize:       1,
				MaxSize:       5,
				WasScaled:     true,
				InstanceTypes: []string{"m6i.large"},
			}),
			"ng-spot-windows": mustJSON(NodeGroupState{
				DesiredSize:   2,
				MinSize:       1,
				MaxSize:       4,
				WasScaled:     true,
				InstanceTypes: []string{"c6i.xlarge"},
				CapacityType:  "SPOT",
				OS:            "Windows",
			}),
			"ng-mixed": mustJSON(NodeGroupState{
				DesiredSize:   5,
				MinSize:       1,
				MaxSize:       10,
				WasScaled:     true,
				InstanceTypes: []string{"m6i.large", "m5.large"},
				InstanceCounts: map[string]int{
					"m6i.large": 3,
					"m5.large":  2,
					"":          1,
					"t3.medium": 0,
				},
				CapacityType: "on-demand",
				OS:           "linux",
			}),
			"ng-not-scaled": mustJSON(NodeGroupState{
				DesiredSize:   3,
				WasScaled:     false,
				InstanceTypes: []string{"m6i.large"},
			}),
			"ng-zero-desired": mustJSON(NodeGroupState{
				DesiredSize:   0,
				WasScaled:     true,
				InstanceTypes: []string{"m6i.large"},
			}),
			"ng-excluded": mustJSON(NodeGroupState{
				DesiredSize:   4,
				WasScaled:     true,
				InstanceTypes: []string{"r6i.xlarge"},
			}),
			"ng-legacy-no-types": mustJSON(NodeGroupState{
				DesiredSize: 3,
				MinSize:     1,
				MaxSize:     5,
				WasScaled:   true,
			}),
			"ng-invalid-json": json.RawMessage(`{invalid`),
		},
		Skipped: map[string]string{
			"ng-excluded": executor.SkipReasonExcluded,
		},
	})

	require.Len(t, units, 4)

	// Deterministic sorted order by ResourceKey, then sorted SKU within InstanceCounts:
	// ng-mixed (m5.large x2, m6i.large x3), ng-ondemand-linux (m6i.large x3), ng-spot-windows (c6i.xlarge x2)
	assert.Equal(t, executor.CostUnit{
		ResourceKey: "ng-mixed",
		Provider:    executor.CostProviderAWS,
		Service:     executor.CostServiceEC2,
		SKU:         "m5.large",
		Quantity:    2,
		Attributes: map[string]string{
			"os":           "linux",
			"capacityType": "on-demand",
		},
	}, units[0])
	assert.Equal(t, executor.CostUnit{
		ResourceKey: "ng-mixed",
		Provider:    executor.CostProviderAWS,
		Service:     executor.CostServiceEC2,
		SKU:         "m6i.large",
		Quantity:    3,
		Attributes: map[string]string{
			"os":           "linux",
			"capacityType": "on-demand",
		},
	}, units[1])
	assert.Equal(t, executor.CostUnit{
		ResourceKey: "ng-ondemand-linux",
		Provider:    executor.CostProviderAWS,
		Service:     executor.CostServiceEC2,
		SKU:         "m6i.large",
		Quantity:    3,
		Attributes: map[string]string{
			"os":           "linux",
			"capacityType": "on-demand",
		},
	}, units[2])
	assert.Equal(t, executor.CostUnit{
		ResourceKey: "ng-spot-windows",
		Provider:    executor.CostProviderAWS,
		Service:     executor.CostServiceEC2,
		SKU:         "c6i.xlarge",
		Quantity:    2,
		Attributes: map[string]string{
			"os":           "windows",
			"capacityType": "spot",
		},
	}, units[3])
}

func TestExtractCostUnits_InvalidInstanceCountsFallsBackToInstanceTypes(t *testing.T) {
	exec := New()
	raw, err := json.Marshal(NodeGroupState{
		DesiredSize:    2,
		WasScaled:      true,
		InstanceTypes:  []string{"m5.large"},
		InstanceCounts: map[string]int{"": 3, "m6i.large": 0},
		CapacityType:   "on-demand",
		OS:             "linux",
	})
	require.NoError(t, err)

	units := exec.ExtractCostUnits(executor.RestoreData{
		Type: ExecutorType,
		Data: map[string]json.RawMessage{"ng-fallback": raw},
	})
	require.Len(t, units, 1)
	assert.Equal(t, "m5.large", units[0].SKU)
	assert.Equal(t, 2, units[0].Quantity)
}

func TestExtractCostUnits_EmptyRestoreData(t *testing.T) {
	exec := New()
	assert.Nil(t, exec.ExtractCostUnits(executor.RestoreData{Type: ExecutorType}))
}

func TestScaleNodeGroupToZero_CapturesCostMetadata_SingleTypeSpotWindows(t *testing.T) {
	ctx := context.Background()
	mockEKS := &mocks.EKSClient{}
	mockK8S := &mocks.K8SClient{}

	mockEKS.On("DescribeNodegroup", mock.Anything, &eks.DescribeNodegroupInput{
		ClusterName:   aws.String("prod-cluster"),
		NodegroupName: aws.String("ng-win-spot"),
	}).Return(&eks.DescribeNodegroupOutput{
		Nodegroup: &types.Nodegroup{
			InstanceTypes: []string{"m6i.xlarge"},
			CapacityType:  types.CapacityTypesSpot,
			AmiType:       types.AMITypesWindowsFull2022X8664,
			ScalingConfig: &types.NodegroupScalingConfig{
				DesiredSize: aws.Int32(4),
				MinSize:     aws.Int32(1),
				MaxSize:     aws.Int32(8),
			},
		},
	}, nil)

	mockEKS.On("UpdateNodegroupConfig", mock.Anything, mock.Anything).
		Return(&eks.UpdateNodegroupConfigOutput{}, nil)

	var savedKey string
	var savedState NodeGroupState
	callback := func(key string, value any) error {
		savedKey = key
		savedState = value.(NodeGroupState)
		return nil
	}

	e := New()
	outcome, err := e.scaleNodeGroupToZero(ctx, logr.Discard(), mockEKS, mockK8S, "prod-cluster", "ng-win-spot", Parameters{}, callback)
	require.NoError(t, err)
	assert.Equal(t, operationOutcomeApplied, outcome)

	assert.Equal(t, "ng-win-spot", savedKey)
	assert.Equal(t, NodeGroupState{
		DesiredSize:   4,
		MinSize:       1,
		MaxSize:       8,
		WasScaled:     true,
		InstanceTypes: []string{"m6i.xlarge"},
		CapacityType:  "spot",
		OS:            "windows",
	}, savedState)

	mockEKS.AssertExpectations(t)
	mockK8S.AssertNotCalled(t, "ListNode", mock.Anything, mock.Anything)
}

func TestScaleNodeGroupToZero_CapturesMixedInstanceCounts(t *testing.T) {
	ctx := context.Background()
	mockEKS := &mocks.EKSClient{}
	mockK8S := &mocks.K8SClient{}

	mockEKS.On("DescribeNodegroup", mock.Anything, &eks.DescribeNodegroupInput{
		ClusterName:   aws.String("prod-cluster"),
		NodegroupName: aws.String("ng-mixed"),
	}).Return(&eks.DescribeNodegroupOutput{
		Nodegroup: &types.Nodegroup{
			InstanceTypes: []string{"m6i.large", "m5.large"},
			CapacityType:  types.CapacityTypesOnDemand,
			AmiType:       types.AMITypesAl2023X8664Standard,
			ScalingConfig: &types.NodegroupScalingConfig{
				DesiredSize: aws.Int32(3),
				MinSize:     aws.Int32(1),
				MaxSize:     aws.Int32(6),
			},
		},
	}, nil)

	mockK8S.On("ListNode", mock.Anything, "eks.amazonaws.com/nodegroup=ng-mixed").Return(&corev1.NodeList{
		Items: []corev1.Node{
			{ObjectMeta: metav1.ObjectMeta{Name: "n1", Labels: map[string]string{"node.kubernetes.io/instance-type": "m6i.large"}}},
			{ObjectMeta: metav1.ObjectMeta{Name: "n2", Labels: map[string]string{"node.kubernetes.io/instance-type": "m5.large"}}},
			{ObjectMeta: metav1.ObjectMeta{Name: "n3", Labels: map[string]string{"node.kubernetes.io/instance-type": "m6i.large"}}},
			{ObjectMeta: metav1.ObjectMeta{Name: "n4-unlabeled"}},
		},
	}, nil)

	mockEKS.On("UpdateNodegroupConfig", mock.Anything, mock.Anything).
		Return(&eks.UpdateNodegroupConfigOutput{}, nil)

	var savedState NodeGroupState
	callback := func(_ string, value any) error {
		savedState = value.(NodeGroupState)
		return nil
	}

	e := New()
	outcome, err := e.scaleNodeGroupToZero(ctx, logr.Discard(), mockEKS, mockK8S, "prod-cluster", "ng-mixed", Parameters{}, callback)
	require.NoError(t, err)
	assert.Equal(t, operationOutcomeApplied, outcome)

	assert.Equal(t, NodeGroupState{
		DesiredSize:   3,
		MinSize:       1,
		MaxSize:       6,
		WasScaled:     true,
		InstanceTypes: []string{"m6i.large", "m5.large"},
		InstanceCounts: map[string]int{
			"m6i.large": 2,
			"m5.large":  1,
		},
		CapacityType: "on-demand",
		OS:           "linux",
	}, savedState)

	mockEKS.AssertExpectations(t)
	mockK8S.AssertExpectations(t)
}

func TestScaleNodeGroupToZero_MixedListNodeErrorIsNonFatal(t *testing.T) {
	ctx := context.Background()
	mockEKS := &mocks.EKSClient{}
	mockK8S := &mocks.K8SClient{}

	mockEKS.On("DescribeNodegroup", mock.Anything, &eks.DescribeNodegroupInput{
		ClusterName:   aws.String("prod-cluster"),
		NodegroupName: aws.String("ng-mixed"),
	}).Return(&eks.DescribeNodegroupOutput{
		Nodegroup: &types.Nodegroup{
			InstanceTypes: []string{"m6i.large", "m5.large"},
			CapacityType:  types.CapacityTypesSpot,
			AmiType:       types.AMITypesAl2023X8664Standard,
			ScalingConfig: &types.NodegroupScalingConfig{
				DesiredSize: aws.Int32(3),
				MinSize:     aws.Int32(0),
				MaxSize:     aws.Int32(6),
			},
		},
	}, nil)

	mockK8S.On("ListNode", mock.Anything, "eks.amazonaws.com/nodegroup=ng-mixed").
		Return(nil, errors.New("k8s api timeout"))

	mockEKS.On("UpdateNodegroupConfig", mock.Anything, mock.Anything).
		Return(&eks.UpdateNodegroupConfigOutput{}, nil)

	var savedState NodeGroupState
	callback := func(_ string, value any) error {
		savedState = value.(NodeGroupState)
		return nil
	}

	e := New()
	outcome, err := e.scaleNodeGroupToZero(ctx, logr.Discard(), mockEKS, mockK8S, "prod-cluster", "ng-mixed", Parameters{}, callback)
	require.NoError(t, err)
	assert.Equal(t, operationOutcomeApplied, outcome)

	assert.Equal(t, []string{"m6i.large", "m5.large"}, savedState.InstanceTypes)
	assert.Nil(t, savedState.InstanceCounts)
	assert.Equal(t, "spot", savedState.CapacityType)
	assert.Equal(t, "linux", savedState.OS)

	mockEKS.AssertExpectations(t)
	mockK8S.AssertExpectations(t)
}

func TestScaleNodeGroupToZero_LaunchTemplateCapturesInstanceCounts(t *testing.T) {
	ctx := context.Background()
	mockEKS := &mocks.EKSClient{}
	mockK8S := &mocks.K8SClient{}

	mockEKS.On("DescribeNodegroup", mock.Anything, &eks.DescribeNodegroupInput{
		ClusterName:   aws.String("prod-cluster"),
		NodegroupName: aws.String("ng-lt"),
	}).Return(&eks.DescribeNodegroupOutput{
		Nodegroup: &types.Nodegroup{
			LaunchTemplate: &types.LaunchTemplateSpecification{
				Id:      aws.String("lt-123456"),
				Version: aws.String("1"),
			},
			CapacityType: types.CapacityTypesOnDemand,
			AmiType:      types.AMITypesCustom,
			ScalingConfig: &types.NodegroupScalingConfig{
				DesiredSize: aws.Int32(2),
				MinSize:     aws.Int32(0),
				MaxSize:     aws.Int32(5),
			},
		},
	}, nil)

	mockK8S.On("ListNode", mock.Anything, "eks.amazonaws.com/nodegroup=ng-lt").Return(&corev1.NodeList{
		Items: []corev1.Node{
			{ObjectMeta: metav1.ObjectMeta{Name: "lt-1", Labels: map[string]string{"node.kubernetes.io/instance-type": "c6i.2xlarge"}}},
			{ObjectMeta: metav1.ObjectMeta{Name: "lt-2", Labels: map[string]string{"node.kubernetes.io/instance-type": "c6i.2xlarge"}}},
		},
	}, nil)

	mockEKS.On("UpdateNodegroupConfig", mock.Anything, mock.Anything).
		Return(&eks.UpdateNodegroupConfigOutput{}, nil)

	var savedState NodeGroupState
	callback := func(_ string, value any) error {
		savedState = value.(NodeGroupState)
		return nil
	}

	e := New()
	outcome, err := e.scaleNodeGroupToZero(ctx, logr.Discard(), mockEKS, mockK8S, "prod-cluster", "ng-lt", Parameters{}, callback)
	require.NoError(t, err)
	assert.Equal(t, operationOutcomeApplied, outcome)

	assert.Empty(t, savedState.InstanceTypes)
	assert.Equal(t, map[string]int{"c6i.2xlarge": 2}, savedState.InstanceCounts)
	assert.Equal(t, "on-demand", savedState.CapacityType)
	assert.Equal(t, "linux", savedState.OS)

	mockEKS.AssertExpectations(t)
	mockK8S.AssertExpectations(t)
}
