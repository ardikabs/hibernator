/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package scheduler

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	clocktesting "k8s.io/utils/clock/testing"

	hibernatorv1alpha1 "github.com/ardikabs/hibernator/api/v1alpha1"
)

func TestConvertAPIWindows(t *testing.T) {
	out := ConvertAPIWindows([]hibernatorv1alpha1.OffHourWindow{
		{Start: "20:00", End: "06:00", DaysOfWeek: []string{"MON", "FRI"}},
	})
	require.Equal(t, []OffHourWindow{
		{Start: "20:00", End: "06:00", DaysOfWeek: []string{"MON", "FRI"}},
	}, out)
	require.Empty(t, ConvertAPIWindows(nil))
}

func TestConvertAPIException(t *testing.T) {
	from := time.Date(2026, 10, 5, 0, 0, 0, 0, time.UTC)
	until := time.Date(2026, 10, 6, 0, 0, 0, 0, time.UTC)

	exc := hibernatorv1alpha1.ScheduleException{
		ObjectMeta: metav1.ObjectMeta{Name: "release-freeze"},
		Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
			Type:       hibernatorv1alpha1.ExceptionSuspend,
			ValidFrom:  metav1.NewTime(from),
			ValidUntil: metav1.NewTime(until),
			LeadTime:   "30m",
			Windows: []hibernatorv1alpha1.OffHourWindow{
				{Start: "20:00", End: "06:00", DaysOfWeek: []string{"MON"}},
			},
		},
	}

	got := ConvertAPIException(exc)
	require.Equal(t, "release-freeze", got.Name)
	require.Equal(t, ExceptionSuspend, got.Type)
	require.Equal(t, from, got.ValidFrom)
	require.Equal(t, until, got.ValidUntil)
	require.Equal(t, 30*time.Minute, got.LeadTime)
	require.Len(t, got.Windows, 1)

	exc.Spec.LeadTime = "invalid"
	require.Equal(t, time.Duration(0), ConvertAPIException(exc).LeadTime)
}

func TestComputeUpcomingEvents_OvernightAndExceptions(t *testing.T) {
	base := []OffHourWindow{
		{Start: "20:00", End: "06:00", DaysOfWeek: []string{"MON", "TUE", "WED", "THU", "FRI"}},
	}

	t.Run("empty windows returns error", func(t *testing.T) {
		_, err := ComputeUpcomingEvents(clocktesting.NewFakeClock(time.Now()), nil, "UTC", nil, 4)
		require.ErrorContains(t, err, "no base windows defined")
	})

	t.Run("overnight base schedule", func(t *testing.T) {
		// Monday 2026-10-05 18:00 UTC -> Hibernate 20:00, WakeUp Tue 06:00, Hibernate Tue 20:00, WakeUp Wed 06:00
		start := time.Date(2026, 10, 5, 18, 0, 0, 0, time.UTC)
		events, err := ComputeUpcomingEvents(clocktesting.NewFakeClock(start), base, "UTC", nil, 4)
		require.NoError(t, err)
		require.Len(t, events, 4)

		assert.Equal(t, "Hibernate", events[0].Operation)
		assert.Equal(t, time.Date(2026, 10, 5, 20, 0, 0, 0, time.UTC), events[0].Time)
		assert.Equal(t, 2*time.Hour, events[0].In)

		assert.Equal(t, "WakeUp", events[1].Operation)
		assert.Equal(t, time.Date(2026, 10, 6, 6, 0, 0, 0, time.UTC), events[1].Time)
		assert.Equal(t, 12*time.Hour, events[1].In)

		assert.Equal(t, "Hibernate", events[2].Operation)
		assert.Equal(t, time.Date(2026, 10, 6, 20, 0, 0, 0, time.UTC), events[2].Time)

		assert.Equal(t, "WakeUp", events[3].Operation)
		assert.Equal(t, time.Date(2026, 10, 7, 6, 0, 0, 0, time.UTC), events[3].Time)
	})

	t.Run("DST spring forward in America/New_York", func(t *testing.T) {
		ny, err := time.LoadLocation("America/New_York")
		require.NoError(t, err)
		// 2026-03-08 is US DST spring forward (02:00 -> 03:00): 20:00 Sat -> 06:00 Sun is 9 elapsed hours, not 10.
		satEvening := time.Date(2026, 3, 7, 19, 0, 0, 0, ny)
		weekendBase := []OffHourWindow{
			{Start: "20:00", End: "06:00", DaysOfWeek: []string{"SAT", "SUN"}},
		}
		events, err := ComputeUpcomingEvents(clocktesting.NewFakeClock(satEvening), weekendBase, "America/New_York", nil, 2)
		require.NoError(t, err)
		require.Len(t, events, 2)

		assert.Equal(t, "Hibernate", events[0].Operation)
		assert.Equal(t, time.Date(2026, 3, 7, 20, 0, 0, 0, ny), events[0].Time)
		assert.Equal(t, "WakeUp", events[1].Operation)
		assert.True(t, events[1].Time.Equal(time.Date(2026, 3, 8, 6, 0, 0, 0, ny)))
		assert.Equal(t, 9*time.Hour, events[1].Time.Sub(events[0].Time))
	})

	t.Run("extend suspend and replace exceptions", func(t *testing.T) {
		monMorning := time.Date(2026, 10, 5, 10, 0, 0, 0, time.UTC)

		// Extend adds daytime hibernation 12:00-14:00 on Monday.
		ext := &Exception{
			Name:       "lunch-ext",
			Type:       ExceptionExtend,
			ValidFrom:  time.Date(2026, 10, 5, 0, 0, 0, 0, time.UTC),
			ValidUntil: time.Date(2026, 10, 6, 0, 0, 0, 0, time.UTC),
			Windows:    []OffHourWindow{{Start: "12:00", End: "14:00", DaysOfWeek: []string{"MON"}}},
		}
		extEvents, err := ComputeUpcomingEvents(clocktesting.NewFakeClock(monMorning), base, "UTC", []*Exception{ext}, 2)
		require.NoError(t, err)
		require.Len(t, extEvents, 2)
		assert.Equal(t, "Hibernate", extEvents[0].Operation)
		assert.Equal(t, time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC), extEvents[0].Time)
		assert.Equal(t, "WakeUp", extEvents[1].Operation)
		assert.Equal(t, time.Date(2026, 10, 5, 14, 0, 0, 0, time.UTC), extEvents[1].Time)

		// Suspend carves out 22:00-23:00 during Monday night hibernation.
		sus := &Exception{
			Name:       "late-deploy",
			Type:       ExceptionSuspend,
			ValidFrom:  time.Date(2026, 10, 5, 0, 0, 0, 0, time.UTC),
			ValidUntil: time.Date(2026, 10, 6, 0, 0, 0, 0, time.UTC),
			Windows:    []OffHourWindow{{Start: "22:00", End: "23:00", DaysOfWeek: []string{"MON"}}},
		}
		susEvents, err := ComputeUpcomingEvents(clocktesting.NewFakeClock(monMorning), base, "UTC", []*Exception{sus}, 3)
		require.NoError(t, err)
		require.Len(t, susEvents, 3)
		assert.Equal(t, "Hibernate", susEvents[0].Operation)
		assert.Equal(t, time.Date(2026, 10, 5, 20, 0, 0, 0, time.UTC), susEvents[0].Time)
		assert.Equal(t, "WakeUp", susEvents[1].Operation)
		assert.Equal(t, time.Date(2026, 10, 5, 22, 0, 0, 0, time.UTC), susEvents[1].Time)
		assert.Equal(t, "Hibernate", susEvents[2].Operation)
		assert.Equal(t, time.Date(2026, 10, 5, 23, 0, 0, 0, time.UTC), susEvents[2].Time)

		// Replace substitutes base 20:00-06:00 with 15:00-17:00.
		rep := &Exception{
			Name:       "event-replace",
			Type:       ExceptionReplace,
			ValidFrom:  time.Date(2026, 10, 5, 0, 0, 0, 0, time.UTC),
			ValidUntil: time.Date(2026, 10, 6, 0, 0, 0, 0, time.UTC),
			Windows:    []OffHourWindow{{Start: "15:00", End: "17:00", DaysOfWeek: []string{"MON"}}},
		}
		repEvents, err := ComputeUpcomingEvents(clocktesting.NewFakeClock(monMorning), base, "UTC", []*Exception{rep}, 2)
		require.NoError(t, err)
		require.Len(t, repEvents, 2)
		assert.Equal(t, "Hibernate", repEvents[0].Operation)
		assert.Equal(t, time.Date(2026, 10, 5, 15, 0, 0, 0, time.UTC), repEvents[0].Time)
		assert.Equal(t, "WakeUp", repEvents[1].Operation)
		assert.Equal(t, time.Date(2026, 10, 5, 17, 0, 0, 0, time.UTC), repEvents[1].Time)
	})
}

// TestComputeUpcomingEvents_ExceptionValidityBoundaries covers exceptions whose
// ValidFrom/ValidUntil falls between the cursor and the next transition the
// evaluator reports. The controller requeues at those boundaries, so the
// projection has to re-evaluate there instead of jumping past them.
func TestComputeUpcomingEvents_ExceptionValidityBoundaries(t *testing.T) {
	weekdayNights := []OffHourWindow{
		{Start: "20:00", End: "06:00", DaysOfWeek: []string{"MON", "TUE", "WED", "THU", "FRI"}},
	}
	at := mustParseTimeInLocation // 2026-10-05 is a Monday.

	type wantEvent struct {
		op string
		at time.Time
	}

	tests := []struct {
		name       string
		timezone   string
		start      time.Time
		exceptions []*Exception
		want       []wantEvent
	}{
		{
			name:     "future suspend becomes valid mid-hibernation before the next base wakeup",
			timezone: "UTC",
			start:    at("2026-10-05T21:00:00", "UTC"),
			exceptions: []*Exception{{
				Name:       "late-deploy",
				Type:       ExceptionSuspend,
				ValidFrom:  at("2026-10-05T22:30:00", "UTC"),
				ValidUntil: at("2026-10-06T12:00:00", "UTC"),
				Windows:    []OffHourWindow{{Start: "22:00", End: "23:30", DaysOfWeek: []string{"MON"}}},
			}},
			want: []wantEvent{
				{"WakeUp", at("2026-10-05T22:30:00", "UTC")},
				{"Hibernate", at("2026-10-05T23:30:00", "UTC")},
				{"WakeUp", at("2026-10-06T06:00:00", "UTC")},
			},
		},
		{
			name:     "future suspend becoming valid exactly at the base hibernate cancels it",
			timezone: "UTC",
			start:    at("2026-10-05T18:00:00", "UTC"),
			exceptions: []*Exception{{
				Name:       "late-deploy",
				Type:       ExceptionSuspend,
				ValidFrom:  at("2026-10-05T20:00:00", "UTC"),
				ValidUntil: at("2026-10-06T12:00:00", "UTC"),
				Windows:    []OffHourWindow{{Start: "19:00", End: "22:00", DaysOfWeek: []string{"MON"}}},
			}},
			want: []wantEvent{
				{"Hibernate", at("2026-10-05T22:00:00", "UTC")},
				{"WakeUp", at("2026-10-06T06:00:00", "UTC")},
			},
		},
		{
			// The boundary lands inside the ~10s requeue step after the 20:00
			// cron event, so it must be checked before the cursor advances.
			name:     "suspend becoming valid seconds after a base hibernate wakes the plan at the boundary",
			timezone: "UTC",
			start:    at("2026-10-05T18:00:00", "UTC"),
			exceptions: []*Exception{{
				Name:       "late-deploy",
				Type:       ExceptionSuspend,
				ValidFrom:  at("2026-10-05T20:00:05", "UTC"),
				ValidUntil: at("2026-10-06T12:00:00", "UTC"),
				Windows:    []OffHourWindow{{Start: "19:00", End: "22:00", DaysOfWeek: []string{"MON"}}},
			}},
			want: []wantEvent{
				{"Hibernate", at("2026-10-05T20:00:00", "UTC")},
				{"WakeUp", at("2026-10-05T20:00:05", "UTC")},
				{"Hibernate", at("2026-10-05T22:00:00", "UTC")},
				{"WakeUp", at("2026-10-06T06:00:00", "UTC")},
			},
		},
		{
			name:     "Asia/Jakarta extend expiring seconds after a base hibernate does not add an event",
			timezone: "Asia/Jakarta",
			start:    at("2026-10-05T18:00:00", "Asia/Jakarta"),
			exceptions: []*Exception{{
				Name:       "evening-ext",
				Type:       ExceptionExtend,
				ValidFrom:  at("2026-10-05T00:00:00", "Asia/Jakarta"),
				ValidUntil: at("2026-10-05T20:00:05", "Asia/Jakarta"),
				Windows:    []OffHourWindow{{Start: "19:00", End: "21:00", DaysOfWeek: []string{"MON"}}},
			}},
			want: []wantEvent{
				{"Hibernate", at("2026-10-05T19:00:00", "Asia/Jakarta")},
				{"WakeUp", at("2026-10-06T06:00:00", "Asia/Jakarta")},
			},
		},
		{
			// The extend pushes the evaluator's next wakeup to 08:00, but it
			// expires exactly at the 06:00 base wakeup, which therefore happens.
			name:     "extend expiring exactly at a base wakeup lets the wakeup happen",
			timezone: "UTC",
			start:    at("2026-10-05T21:00:00", "UTC"),
			exceptions: []*Exception{{
				Name:       "morning-ext",
				Type:       ExceptionExtend,
				ValidFrom:  at("2026-10-05T00:00:00", "UTC"),
				ValidUntil: at("2026-10-06T06:00:00", "UTC"),
				Windows:    []OffHourWindow{{Start: "05:00", End: "08:00", DaysOfWeek: []string{"TUE"}}},
			}},
			want: []wantEvent{
				{"WakeUp", at("2026-10-06T06:00:00", "UTC")},
				{"Hibernate", at("2026-10-06T20:00:00", "UTC")},
			},
		},
		{
			name:     "future extend becomes valid inside its own window",
			timezone: "UTC",
			start:    at("2026-10-05T10:00:00", "UTC"),
			exceptions: []*Exception{{
				Name:       "maintenance",
				Type:       ExceptionExtend,
				ValidFrom:  at("2026-10-05T13:00:00", "UTC"),
				ValidUntil: at("2026-10-06T00:00:00", "UTC"),
				Windows:    []OffHourWindow{{Start: "12:00", End: "15:00", DaysOfWeek: []string{"MON"}}},
			}},
			want: []wantEvent{
				{"Hibernate", at("2026-10-05T13:00:00", "UTC")},
				{"WakeUp", at("2026-10-05T15:00:00", "UTC")},
				{"Hibernate", at("2026-10-05T20:00:00", "UTC")},
			},
		},
		{
			name:     "future extend whose window opens after ValidFrom emits no event at the boundary",
			timezone: "UTC",
			start:    at("2026-10-05T10:00:00", "UTC"),
			exceptions: []*Exception{{
				Name:       "maintenance",
				Type:       ExceptionExtend,
				ValidFrom:  at("2026-10-05T11:00:00", "UTC"),
				ValidUntil: at("2026-10-06T00:00:00", "UTC"),
				Windows:    []OffHourWindow{{Start: "12:00", End: "15:00", DaysOfWeek: []string{"MON"}}},
			}},
			want: []wantEvent{
				{"Hibernate", at("2026-10-05T12:00:00", "UTC")},
				{"WakeUp", at("2026-10-05T15:00:00", "UTC")},
				{"Hibernate", at("2026-10-05T20:00:00", "UTC")},
			},
		},
		{
			name:     "extend validity ends before its window does",
			timezone: "UTC",
			start:    at("2026-10-05T10:00:00", "UTC"),
			exceptions: []*Exception{{
				Name:       "maintenance",
				Type:       ExceptionExtend,
				ValidFrom:  at("2026-10-05T00:00:00", "UTC"),
				ValidUntil: at("2026-10-05T14:00:00", "UTC"),
				Windows:    []OffHourWindow{{Start: "12:00", End: "18:00", DaysOfWeek: []string{"MON"}}},
			}},
			want: []wantEvent{
				{"Hibernate", at("2026-10-05T12:00:00", "UTC")},
				{"WakeUp", at("2026-10-05T14:00:00", "UTC")},
				{"Hibernate", at("2026-10-05T20:00:00", "UTC")},
			},
		},
		{
			name:     "Asia/Jakarta future suspend between cursor and next base wakeup",
			timezone: "Asia/Jakarta",
			start:    at("2026-10-05T21:00:00", "Asia/Jakarta"),
			exceptions: []*Exception{{
				Name:       "late-deploy",
				Type:       ExceptionSuspend,
				ValidFrom:  at("2026-10-05T22:30:00", "Asia/Jakarta"),
				ValidUntil: at("2026-10-06T12:00:00", "Asia/Jakarta"),
				Windows:    []OffHourWindow{{Start: "22:00", End: "23:30", DaysOfWeek: []string{"MON"}}},
			}},
			want: []wantEvent{
				{"WakeUp", at("2026-10-05T22:30:00", "Asia/Jakarta")},
				{"Hibernate", at("2026-10-05T23:30:00", "Asia/Jakarta")},
				{"WakeUp", at("2026-10-06T06:00:00", "Asia/Jakarta")},
			},
		},
		{
			// The replace suppresses Monday's 20:00 base hibernation; once it
			// expires at midnight the base window is already open, so the plan
			// hibernates at the expiry instant rather than at a cron boundary.
			name:     "America/New_York future replace starts and expires between base transitions",
			timezone: "America/New_York",
			start:    at("2026-10-05T09:00:00", "America/New_York"),
			exceptions: []*Exception{{
				Name:       "holiday",
				Type:       ExceptionReplace,
				ValidFrom:  at("2026-10-05T12:00:00", "America/New_York"),
				ValidUntil: at("2026-10-06T00:00:00", "America/New_York"),
				Windows:    []OffHourWindow{{Start: "11:00", End: "16:00", DaysOfWeek: []string{"MON"}}},
			}},
			want: []wantEvent{
				{"Hibernate", at("2026-10-05T12:00:00", "America/New_York")},
				{"WakeUp", at("2026-10-05T16:00:00", "America/New_York")},
				{"Hibernate", at("2026-10-06T00:00:00", "America/New_York")},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			events, err := ComputeUpcomingEvents(clocktesting.NewFakeClock(tt.start), weekdayNights, tt.timezone, tt.exceptions, len(tt.want))
			require.NoError(t, err)
			require.Len(t, events, len(tt.want))
			for i, w := range tt.want {
				assert.Equal(t, w.op, events[i].Operation, "event %d operation", i)
				assert.True(t, w.at.Equal(events[i].Time), "event %d: want %s, got %s", i, w.at, events[i].Time)
				assert.Equal(t, w.at.Sub(tt.start), events[i].In, "event %d In", i)
			}
		})
	}
}

// TestDescribeEventCause checks that a transition is blamed on an exception
// only when that exception's windows (or suspend lead time) drive it in the
// plan's timezone, not merely because its validity range spans the event.
func TestDescribeEventCause(t *testing.T) {
	weekdayNights := []OffHourWindow{
		{Start: "20:00", End: "06:00", DaysOfWeek: []string{"MON", "TUE", "WED", "THU", "FRI"}},
	}
	at := mustParseTimeInLocation // 2026-10-05 is a Monday.

	lunchExtend := func(tz string) *Exception {
		return &Exception{
			Name:       "lunch-ext",
			Type:       ExceptionExtend,
			ValidFrom:  at("2026-10-05T00:00:00", tz),
			ValidUntil: at("2026-10-07T00:00:00", tz),
			Windows:    []OffHourWindow{{Start: "12:00", End: "14:00", DaysOfWeek: []string{"MON"}}},
		}
	}
	lateSuspend := func(tz string) *Exception {
		return &Exception{
			Name:       "late-deploy",
			Type:       ExceptionSuspend,
			ValidFrom:  at("2026-10-05T00:00:00", tz),
			ValidUntil: at("2026-10-07T00:00:00", tz),
			Windows:    []OffHourWindow{{Start: "22:00", End: "23:00", DaysOfWeek: []string{"MON"}}},
		}
	}

	overlapping := func() []*Exception {
		return []*Exception{
			{
				Name:       "wide-ext",
				Type:       ExceptionExtend,
				ValidFrom:  at("2026-10-05T00:00:00", "UTC"),
				ValidUntil: at("2026-10-07T00:00:00", "UTC"),
				Windows:    []OffHourWindow{{Start: "12:00", End: "16:00", DaysOfWeek: []string{"MON"}}},
			},
			{
				Name:       "mid-sus",
				Type:       ExceptionSuspend,
				ValidFrom:  at("2026-10-05T00:00:00", "UTC"),
				ValidUntil: at("2026-10-07T00:00:00", "UTC"),
				Windows:    []OffHourWindow{{Start: "13:00", End: "14:00", DaysOfWeek: []string{"MON"}}},
			},
		}
	}

	tests := []struct {
		name       string
		timezone   string
		at         time.Time
		exceptions []*Exception
		wantCause  string
		wantName   string
	}{
		{
			name:      "no exceptions",
			timezone:  "UTC",
			at:        at("2026-10-05T20:00:00", "UTC"),
			wantCause: "base schedule",
		},
		{
			name:       "valid extend whose window does not cover a base hibernate is not blamed",
			timezone:   "UTC",
			at:         at("2026-10-05T20:00:00", "UTC"),
			exceptions: []*Exception{lunchExtend("UTC")},
			wantCause:  "base schedule",
		},
		{
			name:       "extend window opening drives hibernate",
			timezone:   "UTC",
			at:         at("2026-10-05T12:00:00", "UTC"),
			exceptions: []*Exception{lunchExtend("UTC")},
			wantCause:  "extend exception lunch-ext",
			wantName:   "lunch-ext",
		},
		{
			name:       "extend window closing drives wakeup",
			timezone:   "UTC",
			at:         at("2026-10-05T14:00:00", "UTC"),
			exceptions: []*Exception{lunchExtend("UTC")},
			wantCause:  "extend exception lunch-ext",
			wantName:   "lunch-ext",
		},
		{
			name:     "extend validity ending mid-window drives wakeup",
			timezone: "UTC",
			at:       at("2026-10-05T13:00:00", "UTC"),
			exceptions: []*Exception{{
				Name:       "short-ext",
				Type:       ExceptionExtend,
				ValidFrom:  at("2026-10-05T00:00:00", "UTC"),
				ValidUntil: at("2026-10-05T13:00:00", "UTC"),
				Windows:    []OffHourWindow{{Start: "12:00", End: "14:00", DaysOfWeek: []string{"MON"}}},
			}},
			wantCause: "extend exception short-ext",
			wantName:  "short-ext",
		},
		{
			name:       "valid suspend whose window does not cover a base wakeup is not blamed",
			timezone:   "UTC",
			at:         at("2026-10-06T06:00:00", "UTC"),
			exceptions: []*Exception{lateSuspend("UTC")},
			wantCause:  "base schedule",
		},
		{
			name:       "suspend window opening drives wakeup",
			timezone:   "UTC",
			at:         at("2026-10-05T22:00:00", "UTC"),
			exceptions: []*Exception{lunchExtend("UTC"), lateSuspend("UTC")},
			wantCause:  "suspend exception late-deploy",
			wantName:   "late-deploy",
		},
		{
			// The base window has been open since 20:00; hibernation resumes at
			// 23:00 only because the suspend carve-out closes.
			name:       "hibernate at suspend window close is blamed on the suspend",
			timezone:   "UTC",
			at:         at("2026-10-05T23:00:00", "UTC"),
			exceptions: []*Exception{lateSuspend("UTC")},
			wantCause:  "suspend exception late-deploy",
			wantName:   "late-deploy",
		},
		{
			name:       "overlapping extend and suspend: suspend opening is blamed on the suspend",
			timezone:   "UTC",
			at:         at("2026-10-05T13:00:00", "UTC"),
			exceptions: overlapping(),
			wantCause:  "suspend exception mid-sus",
			wantName:   "mid-sus",
		},
		{
			// Pins the documented precedence: the state entered (extend
			// hibernation) wins over the suspend window that just closed.
			name:       "overlapping extend and suspend: suspend closing is blamed on the extend",
			timezone:   "UTC",
			at:         at("2026-10-05T14:00:00", "UTC"),
			exceptions: overlapping(),
			wantCause:  "extend exception wide-ext",
			wantName:   "wide-ext",
		},
		{
			name:       "Asia/Jakarta suspend window is matched in plan-local time",
			timezone:   "Asia/Jakarta",
			at:         time.Date(2026, 10, 5, 15, 0, 0, 0, time.UTC), // 22:00 WIB
			exceptions: []*Exception{lateSuspend("Asia/Jakarta")},
			wantCause:  "suspend exception late-deploy",
			wantName:   "late-deploy",
		},
		{
			name:       "Asia/Jakarta base hibernate is not blamed on a valid suspend",
			timezone:   "Asia/Jakarta",
			at:         time.Date(2026, 10, 5, 13, 0, 0, 0, time.UTC), // 20:00 WIB
			exceptions: []*Exception{lateSuspend("Asia/Jakarta")},
			wantCause:  "base schedule",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cause, name, err := DescribeEventCause(tt.at, weekdayNights, tt.timezone, tt.exceptions)
			require.NoError(t, err)
			assert.Equal(t, tt.wantCause, cause)
			assert.Equal(t, tt.wantName, name)
		})
	}

	t.Run("invalid timezone", func(t *testing.T) {
		_, _, err := DescribeEventCause(at("2026-10-05T20:00:00", "UTC"), weekdayNights, "Not/AZone", nil)
		require.Error(t, err)
	})
}

func TestComputeNextEvent(t *testing.T) {
	ev, err := ComputeNextEvent(clocktesting.NewFakeClock(time.Now()), hibernatorv1alpha1.Schedule{Timezone: "UTC"}, nil)
	require.NoError(t, err)
	assert.Nil(t, ev)

	now := time.Date(2026, 10, 5, 19, 0, 0, 0, time.UTC)
	ev, err = ComputeNextEvent(clocktesting.NewFakeClock(now), hibernatorv1alpha1.Schedule{
		Timezone: "UTC",
		OffHours: []hibernatorv1alpha1.OffHourWindow{{Start: "20:00", End: "06:00", DaysOfWeek: []string{"MON"}}},
	}, nil)
	require.NoError(t, err)
	require.NotNil(t, ev)
	assert.Equal(t, "Hibernate", ev.Operation)
	assert.Equal(t, time.Date(2026, 10, 5, 20, 0, 0, 0, time.UTC), ev.Time)
}

func assertContinuousTimeline(t *testing.T, from, to time.Time, segments []TimelineSegment) {
	t.Helper()
	require.NotEmpty(t, segments)
	assert.True(t, segments[0].Start.Equal(from), "first segment should start at from")
	assert.True(t, segments[len(segments)-1].End.Equal(to), "last segment should end at to")
	for i := range segments {
		assert.True(t, segments[i].End.After(segments[i].Start), "segment %d must have positive duration", i)
		if i > 0 {
			assert.True(t, segments[i].Start.Equal(segments[i-1].End), "gap/overlap between segments %d and %d", i-1, i)
		}
	}
}

func TestComputeTimeline(t *testing.T) {
	base := []OffHourWindow{
		{Start: "20:00", End: "06:00", DaysOfWeek: []string{"MON", "TUE", "WED", "THU", "FRI"}},
	}

	t.Run("validation errors", func(t *testing.T) {
		from := time.Date(2026, 10, 5, 0, 0, 0, 0, time.UTC)
		to := from.Add(24 * time.Hour)

		_, err := ComputeTimeline(from, to, nil, "UTC", nil)
		require.ErrorContains(t, err, "no base windows defined")

		_, err = ComputeTimeline(to, from, base, "UTC", nil)
		require.ErrorContains(t, err, "must be after start")

		_, err = ComputeTimeline(from, to, base, "Invalid/Zone", nil)
		require.ErrorContains(t, err, "invalid timezone")
	})

	t.Run("base schedule only", func(t *testing.T) {
		from := time.Date(2026, 10, 5, 18, 0, 0, 0, time.UTC) // Mon 18:00
		to := time.Date(2026, 10, 6, 10, 0, 0, 0, time.UTC)   // Tue 10:00

		segs, err := ComputeTimeline(from, to, base, "UTC", nil)
		require.NoError(t, err)
		assertContinuousTimeline(t, from, to, segs)
		require.Len(t, segs, 3)

		assert.Equal(t, TimelineStateActive, segs[0].EffectiveState)
		assert.Equal(t, TimelineLayerActive, segs[0].Layer)

		assert.Equal(t, TimelineStateHibernated, segs[1].EffectiveState)
		assert.Equal(t, TimelineLayerBase, segs[1].Layer)
		assert.Equal(t, time.Date(2026, 10, 5, 20, 0, 0, 0, time.UTC), segs[1].Start)
		assert.Equal(t, time.Date(2026, 10, 6, 6, 0, 0, 0, time.UTC), segs[1].End)

		assert.Equal(t, TimelineStateActive, segs[2].EffectiveState)
		assert.Equal(t, TimelineLayerActive, segs[2].Layer)
	})

	t.Run("extend exception mid-day", func(t *testing.T) {
		from := time.Date(2026, 10, 5, 10, 0, 0, 0, time.UTC)
		to := time.Date(2026, 10, 5, 18, 0, 0, 0, time.UTC)
		ext := &Exception{
			Name:       "ext-noon",
			Type:       ExceptionExtend,
			ValidFrom:  time.Date(2026, 10, 5, 11, 0, 0, 0, time.UTC),
			ValidUntil: time.Date(2026, 10, 5, 16, 0, 0, 0, time.UTC),
			Windows:    []OffHourWindow{{Start: "12:00", End: "14:00", DaysOfWeek: []string{"MON"}}},
		}

		segs, err := ComputeTimeline(from, to, base, "UTC", []*Exception{ext})
		require.NoError(t, err)
		assertContinuousTimeline(t, from, to, segs)
		require.Len(t, segs, 3)

		assert.Equal(t, TimelineStateActive, segs[0].EffectiveState)
		assert.Equal(t, TimelineStateHibernated, segs[1].EffectiveState)
		assert.Equal(t, TimelineLayerExtend, segs[1].Layer)
		assert.Equal(t, "ext-noon", segs[1].ExceptionName)
		assert.Equal(t, time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC), segs[1].Start)
		assert.Equal(t, time.Date(2026, 10, 5, 14, 0, 0, 0, time.UTC), segs[1].End)
		assert.Equal(t, TimelineStateActive, segs[2].EffectiveState)
	})

	t.Run("suspend exception carves out hibernation and does not bleed past ValidUntil", func(t *testing.T) {
		from := time.Date(2026, 10, 5, 20, 0, 0, 0, time.UTC) // Mon 20:00
		to := time.Date(2026, 10, 6, 6, 0, 0, 0, time.UTC)    // Tue 06:00
		sus := &Exception{
			Name:       "hotfix-wake",
			Type:       ExceptionSuspend,
			ValidFrom:  time.Date(2026, 10, 5, 22, 0, 0, 0, time.UTC),
			ValidUntil: time.Date(2026, 10, 5, 23, 30, 0, 0, time.UTC),
			Windows:    []OffHourWindow{{Start: "21:00", End: "02:00", DaysOfWeek: []string{"MON", "TUE"}}},
		}

		segs, err := ComputeTimeline(from, to, base, "UTC", []*Exception{sus})
		require.NoError(t, err)
		assertContinuousTimeline(t, from, to, segs)
		require.Len(t, segs, 3)

		// 20:00-22:00 base hibernated (suspend ValidFrom starts at 22:00)
		assert.Equal(t, TimelineStateHibernated, segs[0].EffectiveState)
		assert.Equal(t, TimelineLayerBase, segs[0].Layer)
		assert.Equal(t, time.Date(2026, 10, 5, 22, 0, 0, 0, time.UTC), segs[0].End)

		// 22:00-23:30 active via suspend; expires cleanly at ValidUntil 23:30 even though window ends 02:00
		assert.Equal(t, TimelineStateActive, segs[1].EffectiveState)
		assert.Equal(t, TimelineLayerSuspend, segs[1].Layer)
		assert.Equal(t, "hotfix-wake", segs[1].ExceptionName)
		assert.Equal(t, time.Date(2026, 10, 5, 23, 30, 0, 0, time.UTC), segs[1].End)

		// 23:30-06:00 back to base hibernated
		assert.Equal(t, TimelineStateHibernated, segs[2].EffectiveState)
		assert.Equal(t, TimelineLayerBase, segs[2].Layer)
	})

	t.Run("replace exception overrides base hibernation and active hours", func(t *testing.T) {
		from := time.Date(2026, 10, 5, 16, 0, 0, 0, time.UTC)
		to := time.Date(2026, 10, 5, 23, 0, 0, 0, time.UTC)
		rep := &Exception{
			Name:       "event-mode",
			Type:       ExceptionReplace,
			ValidFrom:  time.Date(2026, 10, 5, 17, 0, 0, 0, time.UTC),
			ValidUntil: time.Date(2026, 10, 5, 22, 0, 0, 0, time.UTC),
			Windows:    []OffHourWindow{{Start: "18:00", End: "19:00", DaysOfWeek: []string{"MON"}}},
		}

		segs, err := ComputeTimeline(from, to, base, "UTC", []*Exception{rep})
		require.NoError(t, err)
		assertContinuousTimeline(t, from, to, segs)

		// Expected timeline:
		// 16:00-18:00 Active (active)
		// 18:00-19:00 Hibernated (replace)
		// 19:00-20:00 Active (active)
		// 20:00-22:00 Active (replace overrides base 20:00 hibernation!)
		// 22:00-23:00 Hibernated (base resumes after ValidUntil 22:00)
		require.Len(t, segs, 5)

		assert.Equal(t, TimelineStateActive, segs[0].EffectiveState)
		assert.Equal(t, TimelineLayerActive, segs[0].Layer)

		assert.Equal(t, TimelineStateHibernated, segs[1].EffectiveState)
		assert.Equal(t, TimelineLayerReplace, segs[1].Layer)
		assert.Equal(t, "event-mode", segs[1].ExceptionName)
		assert.Equal(t, time.Date(2026, 10, 5, 18, 0, 0, 0, time.UTC), segs[1].Start)
		assert.Equal(t, time.Date(2026, 10, 5, 19, 0, 0, 0, time.UTC), segs[1].End)

		assert.Equal(t, TimelineStateActive, segs[2].EffectiveState)
		assert.Equal(t, TimelineLayerActive, segs[2].Layer)

		assert.Equal(t, TimelineStateActive, segs[3].EffectiveState)
		assert.Equal(t, TimelineLayerReplace, segs[3].Layer)
		assert.Equal(t, "event-mode", segs[3].ExceptionName)
		assert.Equal(t, time.Date(2026, 10, 5, 20, 0, 0, 0, time.UTC), segs[3].Start)
		assert.Equal(t, time.Date(2026, 10, 5, 22, 0, 0, 0, time.UTC), segs[3].End)

		assert.Equal(t, TimelineStateHibernated, segs[4].EffectiveState)
		assert.Equal(t, TimelineLayerBase, segs[4].Layer)
		assert.Equal(t, time.Date(2026, 10, 5, 22, 0, 0, 0, time.UTC), segs[4].Start)
	})
}
