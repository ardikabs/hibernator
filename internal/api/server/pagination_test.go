/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package server

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"k8s.io/utils/ptr"

	v1 "github.com/ardikabs/hibernator/internal/api/v1"
)

func TestResolvePageBounds(t *testing.T) {
	tests := []struct {
		name      string
		limit     *int32
		offset    *int32
		total     int
		wantStart int
		wantEnd   int
		wantInfo  v1.PageInfo
	}{
		{
			name:      "defaults when params omitted",
			total:     250,
			wantStart: 0,
			wantEnd:   100,
			wantInfo:  v1.PageInfo{Total: 250, Limit: 100, Offset: 0, HasMore: true},
		},
		{
			name:      "exact boundary hasMore false",
			limit:     ptr.To[int32](100),
			offset:    ptr.To[int32](0),
			total:     100,
			wantStart: 0,
			wantEnd:   100,
			wantInfo:  v1.PageInfo{Total: 100, Limit: 100, Offset: 0, HasMore: false},
		},
		{
			name:      "middle chunk",
			limit:     ptr.To[int32](100),
			offset:    ptr.To[int32](100),
			total:     250,
			wantStart: 100,
			wantEnd:   200,
			wantInfo:  v1.PageInfo{Total: 250, Limit: 100, Offset: 100, HasMore: true},
		},
		{
			name:      "final partial chunk",
			limit:     ptr.To[int32](100),
			offset:    ptr.To[int32](200),
			total:     250,
			wantStart: 200,
			wantEnd:   250,
			wantInfo:  v1.PageInfo{Total: 250, Limit: 100, Offset: 200, HasMore: false},
		},
		{
			name:      "clamps limit below 1 to 1",
			limit:     ptr.To[int32](0),
			offset:    ptr.To[int32](0),
			total:     5,
			wantStart: 0,
			wantEnd:   1,
			wantInfo:  v1.PageInfo{Total: 5, Limit: 1, Offset: 0, HasMore: true},
		},
		{
			name:      "clamps negative limit to 1",
			limit:     ptr.To[int32](-10),
			total:     5,
			wantStart: 0,
			wantEnd:   1,
			wantInfo:  v1.PageInfo{Total: 5, Limit: 1, Offset: 0, HasMore: true},
		},
		{
			name:      "clamps limit above maxPageLimit to 500",
			limit:     ptr.To[int32](999),
			total:     600,
			wantStart: 0,
			wantEnd:   500,
			wantInfo:  v1.PageInfo{Total: 600, Limit: 500, Offset: 0, HasMore: true},
		},
		{
			name:      "clamps negative offset to 0",
			limit:     ptr.To[int32](25),
			offset:    ptr.To[int32](-20),
			total:     10,
			wantStart: 0,
			wantEnd:   10,
			wantInfo:  v1.PageInfo{Total: 10, Limit: 25, Offset: 0, HasMore: false},
		},
		{
			name:      "offset beyond total returns empty slice bounds",
			limit:     ptr.To[int32](25),
			offset:    ptr.To[int32](50),
			total:     10,
			wantStart: 10,
			wantEnd:   10,
			wantInfo:  v1.PageInfo{Total: 10, Limit: 25, Offset: 50, HasMore: false},
		},
		{
			name:      "empty total",
			total:     0,
			wantStart: 0,
			wantEnd:   0,
			wantInfo:  v1.PageInfo{Total: 0, Limit: 100, Offset: 0, HasMore: false},
		},
		{
			name:      "negative total treated as 0",
			total:     -3,
			wantStart: 0,
			wantEnd:   0,
			wantInfo:  v1.PageInfo{Total: 0, Limit: 100, Offset: 0, HasMore: false},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			start, end, info := resolvePageBounds(tt.limit, tt.offset, tt.total)
			assert.Equal(t, tt.wantStart, start)
			assert.Equal(t, tt.wantEnd, end)
			assert.Equal(t, tt.wantInfo, info)
		})
	}
}

func TestSortedKeys(t *testing.T) {
	empty := sortedKeys(map[string]struct{}{})
	assert.NotNil(t, empty)
	assert.Empty(t, empty)

	got := sortedKeys(map[string]struct{}{
		"team-c": {},
		"":       {},
		"team-a": {},
		"team-b": {},
	})
	assert.Equal(t, []string{"team-a", "team-b", "team-c"}, got)
}
