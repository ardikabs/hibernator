/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package server

import (
	"context"
	"fmt"
	"sort"

	"sigs.k8s.io/controller-runtime/pkg/client"

	hibernatorv1alpha1 "github.com/ardikabs/hibernator/api/v1alpha1"
	"github.com/ardikabs/hibernator/internal/cost"
	"github.com/ardikabs/hibernator/internal/cost/catalog"
)

// planRegionSource derives the regions the rate catalog must hold from the
// plans the operator manages.
type planRegionSource struct {
	reader        client.Reader
	defaultRegion string
}

// NewPlanRegionSource returns the demand side of the runtime catalog: the sorted,
// de-duplicated set of regions that managed HibernatePlans are priced in, plus
// the default region (which backs every fallback price).
func NewPlanRegionSource(c client.Reader, defaultRegion string) catalog.RegionSource {
	return &planRegionSource{reader: c, defaultRegion: defaultRegion}
}

func (s *planRegionSource) WantedRegions(ctx context.Context) ([]string, error) {
	var plans hibernatorv1alpha1.HibernatePlanList
	if err := s.reader.List(ctx, &plans); err != nil {
		return nil, fmt.Errorf("list hibernateplans: %w", err)
	}
	var providers hibernatorv1alpha1.CloudProviderList
	if err := s.reader.List(ctx, &providers); err != nil {
		return nil, fmt.Errorf("list cloudproviders: %w", err)
	}
	var clusters hibernatorv1alpha1.K8SClusterList
	if err := s.reader.List(ctx, &clusters); err != nil {
		return nil, fmt.Errorf("list k8sclusters: %w", err)
	}

	// Same keying as loadPlanConnectors so a target resolves to the region the
	// cost projection will price it in.
	lookup := cost.ConnectorLookup{
		CloudProviderRegions: make(map[string]string, len(providers.Items)),
		K8SClusters:          make(map[string]cost.K8SClusterRegionRef, len(clusters.Items)),
	}
	for i := range providers.Items {
		cp := &providers.Items[i]
		region := ""
		if cp.Spec.AWS != nil {
			region = cp.Spec.AWS.Region
		}
		lookup.CloudProviderRegions[cp.Namespace+"/"+cp.Name] = region
	}
	for i := range clusters.Items {
		cluster := &clusters.Items[i]
		lookup.K8SClusters[cluster.Namespace+"/"+cluster.Name] = cost.K8SClusterRegionFromCRD(cluster)
	}

	set := map[string]struct{}{}
	add := func(region string) {
		// Region strings come from user-editable CRD fields and end up in a URL and a
		// file name; this also drops non-AWS locations such as GKE's "us-central1".
		if catalog.ValidRegion(region) {
			set[region] = struct{}{}
		}
	}
	add(s.defaultRegion)
	for i := range plans.Items {
		plan := &plans.Items[i]
		for _, target := range plan.Spec.Targets {
			add(cost.ResolveRegion(plan.Namespace, target, lookup, "", s.defaultRegion))
		}
	}

	out := make([]string, 0, len(set))
	for region := range set {
		out = append(out, region)
	}
	sort.Strings(out)
	return out, nil
}
