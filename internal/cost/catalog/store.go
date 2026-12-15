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

	"github.com/ardikabs/hibernator/internal/cost"
	"github.com/ardikabs/hibernator/internal/cost/ratesgen"
)

const (
	// maxSliceBytes keeps one region's file small enough to read and merge on
	// every refresh without the catalog's memory growing with the region count.
	maxSliceBytes = 2097152

	// maxSliceSlackBytes is the headroom Load grants over what Save may write, so
	// formatting differences in a hand-edited or older file do not lock it out.
	maxSliceSlackBytes = 64 * 1024

	providerDir = "aws"
	sliceExt    = ".json"
)

// Store keeps one rate-card slice per region as <Dir>/aws/<region>.json. Each
// slice is a cost.RateCard holding exactly one region, so a region refreshes,
// fails and rolls back independently of the others.
type Store struct {
	Dir string
}

func (s Store) providerPath() string {
	return filepath.Join(s.Dir, providerDir)
}

func (s Store) slicePath(region string) string {
	return filepath.Join(s.providerPath(), region+sliceExt)
}

// Save writes the slice atomically: a reader (or a crash) sees either the
// previous file or the new one, never a partial write.
func (s Store) Save(region string, slice cost.RateCard) error {
	if !ValidRegion(region) {
		return fmt.Errorf("invalid region %q", region)
	}
	if s.Dir == "" {
		return errors.New("rate store directory is not set")
	}
	if err := checkSliceRegion(region, slice); err != nil {
		return err
	}
	body, err := ratesgen.MarshalCard(slice, maxSliceBytes)
	if err != nil {
		return fmt.Errorf("save slice %s: %w", region, err)
	}

	dir := s.providerPath()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("save slice %s: %w", region, err)
	}

	// Same directory as the target so the rename never crosses a filesystem,
	// which would turn it into a non-atomic copy. The leading dot and .tmp
	// suffix keep it out of Regions() while it is being written.
	tmp, err := os.CreateTemp(dir, "."+region+"-*.tmp")
	if err != nil {
		return fmt.Errorf("save slice %s: %w", region, err)
	}
	committed := false
	defer func() {
		if !committed {
			tmp.Close()
			os.Remove(tmp.Name())
		}
	}()

	if _, err := tmp.Write(body); err != nil {
		return fmt.Errorf("save slice %s: %w", region, err)
	}
	// Flush before the rename so a power loss cannot leave the new name
	// pointing at empty data.
	if err := tmp.Sync(); err != nil {
		return fmt.Errorf("save slice %s: %w", region, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("save slice %s: %w", region, err)
	}
	// CreateTemp makes 0600; the file is not secret and other processes
	// (a sidecar, an operator) may need to read it.
	if err := os.Chmod(tmp.Name(), 0o644); err != nil {
		return fmt.Errorf("save slice %s: %w", region, err)
	}
	if err := os.Rename(tmp.Name(), s.slicePath(region)); err != nil {
		return fmt.Errorf("save slice %s: %w", region, err)
	}
	committed = true
	return nil
}

// Load returns the stored slice. A missing file is not an error (ok is false),
// but a file that cannot be used is, so a corrupt slice is reported rather than
// silently treated as "no data yet".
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
	// A slice filed under the wrong name would otherwise be merged as if it were
	// this region and shadow its rates.
	if err := checkSliceRegion(region, card); err != nil {
		return cost.RateCard{}, false, fmt.Errorf("load slice %s: %w", region, err)
	}
	return card, true, nil
}

// Has reports whether a slice file exists, without reading it. A stat error other
// than "missing" (permissions, a path component that is not a directory) comes back
// as an error, so a caller does not mistake an unreadable directory for a deleted
// file.
func (s Store) Has(region string) (bool, error) {
	if !ValidRegion(region) {
		return false, fmt.Errorf("invalid region %q", region)
	}
	if s.Dir == "" {
		return false, errors.New("rate store directory is not set")
	}
	_, err := os.Stat(s.slicePath(region))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("stat slice %s: %w", region, err)
	}
	return true, nil
}

// readBounded reads a file of at most limit bytes. The directory is writable by
// anything sharing the volume, so a stray or hostile huge file must not be pulled
// into memory: the size is checked before reading, and the read itself is capped
// in case the file grows between the check and the read.
func readBounded(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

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

// Regions lists the regions that have a slice file, sorted. Names that are not
// valid regions are skipped, not reported, because the directory may be shared
// with temp files or stray files an operator dropped there.
func (s Store) Regions() ([]string, error) {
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

// checkSliceRegion enforces the slice invariant: data for the named region and
// no other. Merging trusts this, so every slice crossing the store boundary
// (written or read) passes through here.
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
