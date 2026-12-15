/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package catalog

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	costmodelv1 "github.com/ardikabs/hibernator/api/costmodel/v1"
	"github.com/ardikabs/hibernator/internal/cost"
)

const (
	OfferEC2  = "AmazonEC2"
	OfferRDS  = "AmazonRDS"
	OfferSpot = "SpotAdvisor"

	// maxSliceBytes keeps one region's file bounded when reading from disk.
	maxSliceBytes = costmodelv1.MaxSliceBytes

	// maxSliceSlackBytes is the headroom Load grants over the nominal slice budget
	// so minor formatting differences do not lock a file out.
	maxSliceSlackBytes = 64 * 1024

	// maxManifestBytes bounds manifest.json reads from disk (4 MiB).
	maxManifestBytes = 4 * 1024 * 1024

	manifestFile = "manifest.json"
	providerDir  = "aws"
	sliceExt     = ".json"
)

// ValidRegion reports whether region is safe to use in a file path.
func ValidRegion(region string) bool {
	return costmodelv1.ValidRegion(region)
}

// Store reads a curated, pre-built cost model directory laid out as:
//
//	<Dir>/
//	  manifest.json
//	  aws/
//	    <region>.json
type Store struct {
	Dir string
}

func (s Store) manifestPath() string {
	return filepath.Join(s.Dir, manifestFile)
}

func (s Store) providerPath() string {
	return filepath.Join(s.Dir, providerDir)
}

func (s Store) slicePath(region string) string {
	return filepath.Join(s.providerPath(), region+sliceExt)
}

// LoadManifest reads <Dir>/manifest.json bounded to 4 MiB. A missing manifest is
// not an error (ok is false), whereas invalid JSON or an unsupported
// schemaVersion returns an error.
func (s Store) LoadManifest() (manifest cost.Manifest, ok bool, err error) {
	if s.Dir == "" {
		return cost.Manifest{}, false, errors.New("rate store directory is not set")
	}

	raw, err := readBounded(s.manifestPath(), maxManifestBytes)
	if errors.Is(err, fs.ErrNotExist) {
		return cost.Manifest{}, false, nil
	}
	if err != nil {
		return cost.Manifest{}, false, fmt.Errorf("load manifest: %w", err)
	}

	if err := json.Unmarshal(raw, &manifest); err != nil {
		return cost.Manifest{}, false, fmt.Errorf("load manifest: %w", err)
	}
	if manifest.SchemaVersion != cost.CostModelSchemaVersion {
		return cost.Manifest{}, false, fmt.Errorf("load manifest: unsupported schemaVersion %q (expected %q)",
			manifest.SchemaVersion, cost.CostModelSchemaVersion)
	}
	return manifest, true, nil
}

// Load returns the stored slice for region. A missing file is not an error
// (ok is false), but an unreadable, oversized, incompatible, or corrupt slice
// returns an error rather than being silently treated as missing.
func (s Store) Load(region string) (slice cost.RateCard, ok bool, err error) {
	if !ValidRegion(region) {
		return cost.RateCard{}, false, fmt.Errorf("invalid region %q", region)
	}
	if s.Dir == "" {
		return cost.RateCard{}, false, errors.New("rate store directory is not set")
	}

	raw, err := readBounded(s.slicePath(region), maxSliceBytes+maxSliceSlackBytes)
	if errors.Is(err, fs.ErrNotExist) {
		return cost.RateCard{}, false, nil
	}
	if err != nil {
		return cost.RateCard{}, false, fmt.Errorf("load slice %s: %w", region, err)
	}

	var card cost.RateCard
	if err := json.Unmarshal(raw, &card); err != nil {
		return cost.RateCard{}, false, fmt.Errorf("load slice %s: %w", region, err)
	}
	if card.SchemaVersion != "" && card.SchemaVersion != cost.CostModelSchemaVersion {
		return cost.RateCard{}, false, fmt.Errorf("load slice %s: unsupported schemaVersion %q (expected %q)",
			region, card.SchemaVersion, cost.CostModelSchemaVersion)
	}
	// A slice filed under the wrong name would otherwise be merged as if it were
	// this region and shadow its rates.
	if err := checkSliceRegion(region, card); err != nil {
		return cost.RateCard{}, false, fmt.Errorf("load slice %s: %w", region, err)
	}
	return card, true, nil
}

// Regions lists the regions that have a slice file, sorted. Names that are not
// valid regions are skipped rather than reported so stray or temporary files in
// the mounted directory are ignored.
func (s Store) Regions() ([]string, error) {
	if s.Dir == "" {
		return nil, errors.New("rate store directory is not set")
	}
	entries, err := os.ReadDir(s.providerPath())
	if errors.Is(err, fs.ErrNotExist) {
		return []string{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("list slices: %w", err)
	}

	regions := []string{}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		region, found := strings.CutSuffix(e.Name(), sliceExt)
		if found && ValidRegion(region) {
			regions = append(regions, region)
		}
	}
	sort.Strings(regions)
	return regions, nil
}

// readBounded reads a file of at most limit bytes. Size is checked before
// reading, and the read itself is capped in case the file grows mid-read.
func readBounded(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if info.Size() > limit {
		return nil, fmt.Errorf("file too large (%d bytes, limit %d)", info.Size(), limit)
	}
	raw, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(raw)) > limit {
		return nil, fmt.Errorf("file too large (over %d bytes)", limit)
	}
	return raw, nil
}

// checkSliceRegion enforces the slice invariant: data for the named region and
// no other. Every slice crossing the store boundary passes through here.
func checkSliceRegion(region string, slice cost.RateCard) error {
	found := false
	for name, svc := range slice.Services {
		for variant, byRegion := range svc.Variants {
			for r := range byRegion {
				if r != region {
					return fmt.Errorf("slice for %s holds %s data (%s %s)", region, r, name, variant)
				}
				found = true
			}
		}
		for r := range svc.SpotDiscountPct {
			if r != region {
				return fmt.Errorf("slice for %s holds %s spot data (%s)", region, r, name)
			}
		}
	}
	if !found {
		return fmt.Errorf("slice has no data for region %s", region)
	}
	return nil
}
