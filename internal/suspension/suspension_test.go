/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package suspension

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	hibernatorv1alpha1 "github.com/ardikabs/hibernator/api/v1alpha1"
	"github.com/ardikabs/hibernator/internal/wellknown"
)

var now = time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)

func planWith(specSuspend bool, until string) *hibernatorv1alpha1.HibernatePlan {
	p := &hibernatorv1alpha1.HibernatePlan{}
	p.Spec.Suspend = specSuspend
	if until != "" {
		p.Annotations = map[string]string{wellknown.AnnotationSuspendUntil: until}
	}
	return p
}

func TestDeadline(t *testing.T) {
	_, ok, err := Deadline(nil)
	assert.False(t, ok)
	assert.NoError(t, err)

	d, ok, err := Deadline(map[string]string{wellknown.AnnotationSuspendUntil: "2026-12-04T12:00:00Z"})
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC), d)

	_, ok, err = Deadline(map[string]string{wellknown.AnnotationSuspendUntil: "tomorrow"})
	assert.True(t, ok, "present even when unparseable")
	assert.Error(t, err)
}

func TestIsSuspended(t *testing.T) {
	future := now.Add(time.Hour).Format(time.RFC3339)
	past := now.Add(-time.Hour).Format(time.RFC3339)

	cases := []struct {
		name string
		plan *hibernatorv1alpha1.HibernatePlan
		want bool
	}{
		{"nil plan", nil, false},
		{"not suspended", planWith(false, ""), false},
		{"spec only", planWith(true, ""), true},
		{"spec with past deadline", planWith(true, past), true},
		{"annotation only, future deadline", planWith(false, future), true},
		{"annotation only, past deadline", planWith(false, past), false},
		{"annotation only, deadline equals now", planWith(false, now.Format(time.RFC3339)), false},
		{"annotation only, unparseable deadline is ignored", planWith(false, "soon"), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, IsSuspended(tc.plan, now))
		})
	}
}

func TestAnnotationSuspended(t *testing.T) {
	assert.True(t, AnnotationSuspended(planWith(true, now.Add(time.Minute).Format(time.RFC3339)), now))
	assert.False(t, AnnotationSuspended(planWith(true, ""), now), "spec-only suspension is not annotation-driven")
	assert.False(t, AnnotationSuspended(nil, now))
}
