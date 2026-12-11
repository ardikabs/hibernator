/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package server

import (
	"sort"
	"strings"

	v1 "github.com/ardikabs/hibernator/internal/api/v1"
)

const (
	defaultPageLimit = 100
	maxPageLimit     = 500
)

// resolvePageBounds normalizes limit/offset query parameters and computes safe
// slice bounds [start:end] along with the response PageInfo.
func resolvePageBounds(limitParam, offsetParam *int32, total int) (start, end int, info v1.PageInfo) {
	if total < 0 {
		total = 0
	}

	limit := defaultPageLimit
	if limitParam != nil {
		limit = int(*limitParam)
		if limit < 1 {
			limit = 1
		}
		if limit > maxPageLimit {
			limit = maxPageLimit
		}
	}

	offset := 0
	if offsetParam != nil {
		offset = int(*offsetParam)
		if offset < 0 {
			offset = 0
		}
	}

	start = min(offset, total)
	end = min(start+limit, total)

	info = v1.PageInfo{
		Total:   total,
		Limit:   limit,
		Offset:  offset,
		HasMore: end < total,
	}
	return start, end, info
}

// sortedKeys returns the non-empty keys of set in ascending lexicographical
// order. Always returns a non-nil slice so JSON encodes [] rather than null.
func sortedKeys(set map[string]struct{}) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		if k != "" {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

// containsFold reports whether s contains needle (already lowercased).
func containsFold(s, needle string) bool {
	if s == "" || needle == "" {
		return false
	}
	return strings.Contains(strings.ToLower(s), needle)
}
