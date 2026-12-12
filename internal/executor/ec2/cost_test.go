/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package ec2

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsec2 "github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/go-logr/logr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/ardikabs/hibernator/internal/executor"
	"github.com/ardikabs/hibernator/internal/executor/ec2/mocks"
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
			"i-linux": mustJSON(InstanceState{
				InstanceID:   "i-linux",
				WasRunning:   true,
				InstanceType: "m6i.large",
			}),
			"i-windows": mustJSON(InstanceState{
				InstanceID:   "i-windows",
				WasRunning:   true,
				InstanceType: "t3.xlarge",
				Platform:     "windows",
			}),
			"i-already-stopped": mustJSON(InstanceState{
				InstanceID:   "i-already-stopped",
				WasRunning:   false,
				InstanceType: "m6i.large",
			}),
			"i-excluded": mustJSON(InstanceState{
				InstanceID:   "i-excluded",
				WasRunning:   true,
				InstanceType: "c6i.large",
			}),
			"i-legacy-no-type": mustJSON(InstanceState{
				InstanceID: "i-legacy-no-type",
				WasRunning: true,
			}),
		},
		Skipped: map[string]string{
			"i-excluded": executor.SkipReasonExcluded,
		},
	})

	require.Len(t, units, 2)
	assert.Equal(t, executor.CostUnit{
		ResourceKey: "i-linux",
		Provider:    executor.CostProviderAWS,
		Service:     executor.CostServiceEC2,
		SKU:         "m6i.large",
		Quantity:    1,
		Attributes:  map[string]string{"os": "linux"},
	}, units[0])
	assert.Equal(t, executor.CostUnit{
		ResourceKey: "i-windows",
		Provider:    executor.CostProviderAWS,
		Service:     executor.CostServiceEC2,
		SKU:         "t3.xlarge",
		Quantity:    1,
		Attributes:  map[string]string{"os": "windows"},
	}, units[1])
}

func TestShutdown_CapturesInstanceTypeAndPlatform(t *testing.T) {
	mockEC2 := &mocks.EC2Client{}
	mockEC2.On("DescribeInstances", mock.Anything, mock.Anything).Return(&awsec2.DescribeInstancesOutput{
		Reservations: []types.Reservation{
			{
				Instances: []types.Instance{
					{
						InstanceId:   aws.String("i-linux-1"),
						InstanceType: types.InstanceTypeM6iLarge,
						State:        &types.InstanceState{Name: types.InstanceStateNameRunning},
					},
					{
						InstanceId:   aws.String("i-win-1"),
						InstanceType: types.InstanceTypeT3Xlarge,
						Platform:     types.PlatformValuesWindows,
						State:        &types.InstanceState{Name: types.InstanceStateNameRunning},
					},
				},
			},
		},
	}, nil)
	mockEC2.On("StopInstances", mock.Anything, mock.Anything).Return(&awsec2.StopInstancesOutput{}, nil)

	exec := NewWithClients(
		func(cfg aws.Config) EC2Client { return mockEC2 },
		func(ctx context.Context, spec executor.Spec) (aws.Config, error) { return aws.Config{}, nil },
	)

	saved := make(map[string]json.RawMessage)
	spec := executor.Spec{
		TargetName:      "web",
		TargetType:      ExecutorType,
		Parameters:      json.RawMessage(`{"selector": {"instanceIds": ["i-linux-1", "i-win-1"]}}`),
		ConnectorConfig: executor.ConnectorConfig{AWS: &executor.AWSConnectorConfig{Region: "us-east-1"}},
		ReportStateCallback: func(key string, value any) error {
			b, err := json.Marshal(value)
			require.NoError(t, err)
			saved[key] = b
			return nil
		},
	}

	_, err := exec.Shutdown(context.Background(), logr.Discard(), spec)
	require.NoError(t, err)

	units := exec.ExtractCostUnits(executor.RestoreData{Type: ExecutorType, Data: saved})
	require.Len(t, units, 2)
	assert.Equal(t, "m6i.large", units[0].SKU)
	assert.Equal(t, "linux", units[0].Attributes["os"])
	assert.Equal(t, "t3.xlarge", units[1].SKU)
	assert.Equal(t, "windows", units[1].Attributes["os"])
}
