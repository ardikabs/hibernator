/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package server

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	hibernatorv1alpha1 "github.com/ardikabs/hibernator/api/v1alpha1"
	v1 "github.com/ardikabs/hibernator/internal/api/v1"
	"github.com/ardikabs/hibernator/internal/wellknown"
)

// An annotation-only suspension (spec.suspend=false, suspend-until in the future) holds
// the schedule until its deadline, and the views must show that rather than the schedule.
func TestTimelineAndUpcomingHonourAnnotationSuspension(t *testing.T) {
	// Server clock: Monday 2026-11-30 10:00 UTC. Off-hours 20:00-06:00 weekdays.
	plan := baseTestPlan("team-a", "nightly", hibernatorv1alpha1.PhaseSuspended, nil)
	plan.Annotations = map[string]string{wellknown.AnnotationSuspendUntil: "2026-12-01T12:00:00Z"}
	env := newTestEnv(t, plan)
	token := mintToken("github:bob", "group:team-a")

	rec := doReq(t, env.handler, http.MethodGet, "/api/v1/timeline?from=2026-11-30T10:00:00Z&to=2026-12-02T10:00:00Z", token, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var tl v1.TimelineResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &tl))
	require.Len(t, tl.Plans, 1)
	segs := tl.Plans[0].Segments
	require.NotEmpty(t, segs)
	assert.Equal(t, v1.TimelineLayerSuspend, segs[0].Layer)
	assert.True(t, segs[0].End.Equal(time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)), "suspended until the deadline, got %s", segs[0].End)
	var hibernatedAfter bool
	for _, s := range segs[1:] {
		assert.False(t, s.Start.Before(segs[0].End))
		if s.EffectiveState == v1.TimelineEffectiveStateHibernated {
			hibernatedAfter = true
		}
	}
	assert.True(t, hibernatedAfter, "the schedule resumes after the deadline")

	rec = doReq(t, env.handler, http.MethodGet, "/api/v1/events/upcoming?limit=2", token, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	var upcoming v1.UpcomingEventsResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &upcoming))
	require.NotEmpty(t, upcoming.Events)
	assert.True(t, upcoming.Events[0].Time.Equal(time.Date(2026, 12, 1, 20, 0, 0, 0, time.UTC)),
		"first event after the deadline, got %s", upcoming.Events[0].Time)
}
