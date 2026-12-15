/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package server

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	hibernatorv1alpha1 "github.com/ardikabs/hibernator/api/v1alpha1"
)

func regionTestScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, hibernatorv1alpha1.AddToScheme(scheme))
	return scheme
}

func awsProvider(ns, name, region string) *hibernatorv1alpha1.CloudProvider {
	return &hibernatorv1alpha1.CloudProvider{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name},
		Spec: hibernatorv1alpha1.CloudProviderSpec{
			Type: hibernatorv1alpha1.CloudProviderAWS,
			AWS:  &hibernatorv1alpha1.AWSConfig{AccountId: "123456789012", Region: region},
		},
	}
}

func planWithTargets(ns, name string, refs ...hibernatorv1alpha1.ConnectorRef) *hibernatorv1alpha1.HibernatePlan {
	plan := baseTestPlan(ns, name, hibernatorv1alpha1.PhaseActive, nil)
	plan.Spec.Targets = nil
	for i, ref := range refs {
		plan.Spec.Targets = append(plan.Spec.Targets, hibernatorv1alpha1.Target{
			Name: string(rune('a' + i)), Type: "ec2", ConnectorRef: ref,
		})
	}
	return plan
}

func TestPlanRegionSource_ResolvesConnectorsAndAddsDefault(t *testing.T) {
	objs := []client.Object{
		awsProvider("team-a", "aws-sg", "ap-southeast-1"),
		awsProvider("infra", "aws-eu", "eu-west-1"),
		awsProvider("team-b", "aws-sg", "ap-southeast-1"), // same region as team-a: must be deduplicated
		awsProvider("team-a", "aws-noregion", ""),
		&hibernatorv1alpha1.K8SCluster{
			ObjectMeta: metav1.ObjectMeta{Namespace: "team-a", Name: "eks-direct"},
			Spec: hibernatorv1alpha1.K8SClusterSpec{
				EKS: &hibernatorv1alpha1.EKSConfig{Name: "staging", Region: "us-west-2"},
			},
		},
		&hibernatorv1alpha1.K8SCluster{
			ObjectMeta: metav1.ObjectMeta{Namespace: "team-a", Name: "eks-via-provider"},
			Spec: hibernatorv1alpha1.K8SClusterSpec{
				ProviderRef: &hibernatorv1alpha1.ProviderRef{Name: "aws-eu", Namespace: "infra"},
			},
		},
		planWithTargets("team-a", "one",
			hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "aws-sg"},
			hibernatorv1alpha1.ConnectorRef{Kind: "K8SCluster", Name: "eks-direct"},
		),
		planWithTargets("team-a", "two",
			hibernatorv1alpha1.ConnectorRef{Kind: "K8SCluster", Name: "eks-via-provider"},
			hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "aws-sg"},
		),
		planWithTargets("team-b", "three",
			hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "aws-sg"},
		),
	}
	c := fake.NewClientBuilder().WithScheme(regionTestScheme(t)).WithObjects(objs...).Build()

	got, err := NewPlanRegionSource(c, "us-east-1").WantedRegions(context.Background())
	require.NoError(t, err)
	assert.Equal(t, []string{"ap-southeast-1", "eu-west-1", "us-east-1", "us-west-2"}, got)

	// A plan whose connector has no region, or that does not exist, is priced in the
	// default region, so the default is the only thing it adds.
	c = fake.NewClientBuilder().WithScheme(regionTestScheme(t)).WithObjects(
		awsProvider("team-a", "aws-noregion", ""),
		planWithTargets("team-a", "p",
			hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "aws-noregion"},
			hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "missing"},
		),
	).Build()
	got, err = NewPlanRegionSource(c, "eu-central-1").WantedRegions(context.Background())
	require.NoError(t, err)
	assert.Equal(t, []string{"eu-central-1"}, got)
}

func TestPlanRegionSource_NoPlansReturnsDefault(t *testing.T) {
	c := fake.NewClientBuilder().WithScheme(regionTestScheme(t)).Build()

	got, err := NewPlanRegionSource(c, "us-east-1").WantedRegions(context.Background())
	require.NoError(t, err)
	assert.Equal(t, []string{"us-east-1"}, got)
}

func TestPlanRegionSource_DropsInvalidRegions(t *testing.T) {
	objs := []client.Object{
		awsProvider("team-a", "evil", "../x"),
		awsProvider("team-a", "upper", "US-EAST-1"),
		awsProvider("team-a", "good", "eu-west-3"),
		&hibernatorv1alpha1.K8SCluster{
			ObjectMeta: metav1.ObjectMeta{Namespace: "team-a", Name: "gke"},
			Spec: hibernatorv1alpha1.K8SClusterSpec{
				GKE: &hibernatorv1alpha1.GKEConfig{Name: "c", Project: "p", Location: "us-central1"},
			},
		},
		planWithTargets("team-a", "p",
			hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "evil"},
			hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "upper"},
			hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "good"},
			hibernatorv1alpha1.ConnectorRef{Kind: "K8SCluster", Name: "gke"},
		),
	}
	c := fake.NewClientBuilder().WithScheme(regionTestScheme(t)).WithObjects(objs...).Build()

	got, err := NewPlanRegionSource(c, "us-east-1").WantedRegions(context.Background())
	require.NoError(t, err)
	assert.Equal(t, []string{"eu-west-3", "us-east-1"}, got)
}

func TestPlanRegionSource_InvalidDefaultIsNotIncluded(t *testing.T) {
	c := fake.NewClientBuilder().WithScheme(regionTestScheme(t)).Build()

	got, err := NewPlanRegionSource(c, "../etc").WantedRegions(context.Background())
	require.NoError(t, err)
	assert.Empty(t, got)
}

func TestPlanRegionSource_ListErrorReturned(t *testing.T) {
	for _, failing := range []string{"HibernatePlanList", "CloudProviderList", "K8SClusterList"} {
		t.Run(failing, func(t *testing.T) {
			boom := errors.New("apiserver down")
			c := interceptor.NewClient(
				fake.NewClientBuilder().WithScheme(regionTestScheme(t)).Build(),
				interceptor.Funcs{List: func(ctx context.Context, cl client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
					switch list.(type) {
					case *hibernatorv1alpha1.HibernatePlanList:
						if failing == "HibernatePlanList" {
							return boom
						}
					case *hibernatorv1alpha1.CloudProviderList:
						if failing == "CloudProviderList" {
							return boom
						}
					case *hibernatorv1alpha1.K8SClusterList:
						if failing == "K8SClusterList" {
							return boom
						}
					}
					return cl.List(ctx, list, opts...)
				}},
			)

			got, err := NewPlanRegionSource(c, "us-east-1").WantedRegions(context.Background())
			require.ErrorIs(t, err, boom)
			assert.Nil(t, got, "a partial list would make the runner drop regions it should keep")
		})
	}
}
