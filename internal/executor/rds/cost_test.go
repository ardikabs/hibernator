/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package rds

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsrds "github.com/aws/aws-sdk-go-v2/service/rds"
	rdstypes "github.com/aws/aws-sdk-go-v2/service/rds/types"
	"github.com/go-logr/logr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/ardikabs/hibernator/internal/executor"
	"github.com/ardikabs/hibernator/internal/executor/rds/mocks"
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
			"instance:app-db": mustJSON(DBInstanceState{
				InstanceId:   "app-db",
				WasRunning:   true,
				InstanceType: "db.r6g.large",
				Engine:       "postgres",
				MultiAZ:      true,
			}),
			"instance:stopped-db": mustJSON(DBInstanceState{
				InstanceId:   "stopped-db",
				WasRunning:   false,
				InstanceType: "db.t3.medium",
				Engine:       "mysql",
			}),
			"instance:excluded-db": mustJSON(DBInstanceState{
				InstanceId:   "excluded-db",
				WasRunning:   true,
				InstanceType: "db.t3.large",
			}),
			"cluster:aurora-main": mustJSON(DBClusterState{
				ClusterId:           "aurora-main",
				WasRunning:          true,
				Engine:              "aurora-postgresql",
				MemberInstanceTypes: []string{"db.r6g.xlarge", "db.r6g.xlarge", "db.r6g.large"},
			}),
			"cluster:aurora-empty": mustJSON(DBClusterState{
				ClusterId:  "aurora-empty",
				WasRunning: true,
				Engine:     "aurora-mysql",
			}),
		},
		Skipped: map[string]string{
			"instance:excluded-db": executor.SkipReasonExcluded,
		},
	})

	require.Len(t, units, 3)

	// Keys are sorted: cluster:aurora-main (db.r6g.large x1, db.r6g.xlarge x2), then instance:app-db
	assert.Equal(t, executor.CostUnit{
		ResourceKey: "cluster:aurora-main",
		Provider:    executor.CostProviderAWS,
		Service:     executor.CostServiceRDS,
		SKU:         "db.r6g.large",
		Quantity:    1,
		Attributes:  map[string]string{"engine": "aurora-postgresql"},
	}, units[0])
	assert.Equal(t, executor.CostUnit{
		ResourceKey: "cluster:aurora-main",
		Provider:    executor.CostProviderAWS,
		Service:     executor.CostServiceRDS,
		SKU:         "db.r6g.xlarge",
		Quantity:    2,
		Attributes:  map[string]string{"engine": "aurora-postgresql"},
	}, units[1])
	assert.Equal(t, executor.CostUnit{
		ResourceKey: "instance:app-db",
		Provider:    executor.CostProviderAWS,
		Service:     executor.CostServiceRDS,
		SKU:         "db.r6g.large",
		Quantity:    1,
		Attributes:  map[string]string{"engine": "postgres", "multiAZ": "true"},
	}, units[2])
}

func TestShutdown_CapturesDBInstanceAndClusterCostMetadata(t *testing.T) {
	t.Run("standalone instance captures engine and multiAZ", func(t *testing.T) {
		mockRDS := &mocks.RDSClient{}
		mockRDS.On("DescribeDBInstances", mock.Anything, &awsrds.DescribeDBInstancesInput{
			DBInstanceIdentifier: aws.String("app-db"),
		}).Return(&awsrds.DescribeDBInstancesOutput{
			DBInstances: []rdstypes.DBInstance{
				{
					DBInstanceIdentifier: aws.String("app-db"),
					DBInstanceClass:      aws.String("db.r6g.large"),
					DBInstanceStatus:     aws.String("available"),
					Engine:               aws.String("postgres"),
					MultiAZ:              aws.Bool(true),
				},
			},
		}, nil)
		mockRDS.On("StopDBInstance", mock.Anything, mock.Anything).Return(&awsrds.StopDBInstanceOutput{}, nil)

		exec := NewWithClients(
			func(cfg aws.Config) RDSClient { return mockRDS },
			nil,
			func(ctx context.Context, spec executor.Spec) (aws.Config, error) { return aws.Config{}, nil },
		)

		saved := make(map[string]json.RawMessage)
		_, err := exec.Shutdown(context.Background(), logr.Discard(), executor.Spec{
			TargetName:      "db",
			TargetType:      ExecutorType,
			Parameters:      json.RawMessage(`{"selector":{"instanceIds":["app-db"]}}`),
			ConnectorConfig: executor.ConnectorConfig{AWS: &executor.AWSConnectorConfig{Region: "us-east-1"}},
			ReportStateCallback: func(key string, value any) error {
				b, err := json.Marshal(value)
				require.NoError(t, err)
				saved[key] = b
				return nil
			},
		})
		require.NoError(t, err)

		units := exec.ExtractCostUnits(executor.RestoreData{Type: ExecutorType, Data: saved})
		require.Len(t, units, 1)
		assert.Equal(t, "db.r6g.large", units[0].SKU)
		assert.Equal(t, "postgres", units[0].Attributes["engine"])
		assert.Equal(t, "true", units[0].Attributes["multiAZ"])
	})

	t.Run("aurora cluster captures member instance classes and tolerates describe error", func(t *testing.T) {
		mockRDS := &mocks.RDSClient{}
		mockRDS.On("DescribeDBClusters", mock.Anything, &awsrds.DescribeDBClustersInput{
			DBClusterIdentifier: aws.String("aurora-ok"),
		}).Return(&awsrds.DescribeDBClustersOutput{
			DBClusters: []rdstypes.DBCluster{
				{
					DBClusterIdentifier: aws.String("aurora-ok"),
					Status:              aws.String("available"),
					Engine:              aws.String("aurora-postgresql"),
					DBClusterMembers: []rdstypes.DBClusterMember{
						{DBInstanceIdentifier: aws.String("m1")},
						{DBInstanceIdentifier: aws.String("m2")},
					},
				},
			},
		}, nil)
		mockRDS.On("DescribeDBInstances", mock.Anything, &awsrds.DescribeDBInstancesInput{
			Filters: []rdstypes.Filter{{Name: aws.String("db-cluster-id"), Values: []string{"aurora-ok"}}},
		}).Return(&awsrds.DescribeDBInstancesOutput{
			DBInstances: []rdstypes.DBInstance{
				{DBInstanceClass: aws.String("db.r6g.xlarge")},
				{DBInstanceClass: aws.String("db.r6g.xlarge")},
			},
		}, nil)
		mockRDS.On("StopDBCluster", mock.Anything, &awsrds.StopDBClusterInput{
			DBClusterIdentifier: aws.String("aurora-ok"),
		}).Return(&awsrds.StopDBClusterOutput{}, nil)

		// Second cluster where DescribeDBInstances fails — shutdown must still succeed.
		mockRDS.On("DescribeDBClusters", mock.Anything, &awsrds.DescribeDBClustersInput{
			DBClusterIdentifier: aws.String("aurora-err"),
		}).Return(&awsrds.DescribeDBClustersOutput{
			DBClusters: []rdstypes.DBCluster{
				{
					DBClusterIdentifier: aws.String("aurora-err"),
					Status:              aws.String("available"),
					Engine:              aws.String("aurora-mysql"),
					DBClusterMembers:    []rdstypes.DBClusterMember{{DBInstanceIdentifier: aws.String("m3")}},
				},
			},
		}, nil)
		mockRDS.On("DescribeDBInstances", mock.Anything, &awsrds.DescribeDBInstancesInput{
			Filters: []rdstypes.Filter{{Name: aws.String("db-cluster-id"), Values: []string{"aurora-err"}}},
		}).Return((*awsrds.DescribeDBInstancesOutput)(nil), errors.New("throttled"))
		mockRDS.On("StopDBCluster", mock.Anything, &awsrds.StopDBClusterInput{
			DBClusterIdentifier: aws.String("aurora-err"),
		}).Return(&awsrds.StopDBClusterOutput{}, nil)

		exec := NewWithClients(
			func(cfg aws.Config) RDSClient { return mockRDS },
			nil,
			func(ctx context.Context, spec executor.Spec) (aws.Config, error) { return aws.Config{}, nil },
		)

		saved := make(map[string]json.RawMessage)
		_, err := exec.Shutdown(context.Background(), logr.Discard(), executor.Spec{
			TargetName:      "aurora",
			TargetType:      ExecutorType,
			Parameters:      json.RawMessage(`{"selector":{"clusterIds":["aurora-ok","aurora-err"]}}`),
			ConnectorConfig: executor.ConnectorConfig{AWS: &executor.AWSConnectorConfig{Region: "us-east-1"}},
			ReportStateCallback: func(key string, value any) error {
				b, err := json.Marshal(value)
				require.NoError(t, err)
				saved[key] = b
				return nil
			},
		})
		require.NoError(t, err)

		units := exec.ExtractCostUnits(executor.RestoreData{Type: ExecutorType, Data: saved})
		require.Len(t, units, 1)
		assert.Equal(t, "cluster:aurora-ok", units[0].ResourceKey)
		assert.Equal(t, "db.r6g.xlarge", units[0].SKU)
		assert.Equal(t, 2, units[0].Quantity)
		assert.Equal(t, "aurora-postgresql", units[0].Attributes["engine"])
	})
}
