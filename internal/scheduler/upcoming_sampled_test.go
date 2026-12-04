/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package scheduler

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	clocktesting "k8s.io/utils/clock/testing"
)

// flipSampleStep is the sampling resolution when brute-forcing state flips. Every window,
// lead time and validity bound the generator produces is a multiple of it, so a
// flip can only land on a sample.
const flipSampleStep = 15 * time.Minute

type flipCase struct {
	start   time.Time
	windows []OffHourWindow
	tz      string
	excs    []*Exception
}

func (c flipCase) String() string {
	var b strings.Builder
	fmt.Fprintf(&b, "start=%s tz=%s base=%v\n", c.start.Format(time.RFC3339), c.tz, c.windows)
	for _, e := range c.excs {
		fmt.Fprintf(&b, "  exc %s %s..%s lead=%s %v\n", e.Type, e.ValidFrom.Format(time.RFC3339), e.ValidUntil.Format(time.RFC3339), e.LeadTime, e.Windows)
	}
	return b.String()
}

// sampledFlips lists the first `limit` state flips within horizon by sampling the
// evaluator's ShouldHibernate directly, with no reasoning about next-edge hints. It is
// the brute-force reference that ComputeUpcomingEvents is checked against.
func sampledFlips(t *testing.T, c flipCase, horizon time.Duration, limit int) []ScheduleEvent {
	t.Helper()
	loc, err := time.LoadLocation(c.tz)
	require.NoError(t, err)

	_, r, err := evaluateAt(c.start, c.windows, c.tz, c.excs)
	require.NoError(t, err)
	prev := r.ShouldHibernate

	var out []ScheduleEvent
	for d := flipSampleStep; d <= horizon && len(out) < limit; d += flipSampleStep {
		at := c.start.Add(d)
		_, r, err := evaluateAt(at, c.windows, c.tz, c.excs)
		require.NoError(t, err)
		if r.ShouldHibernate == prev {
			continue
		}
		op := "WakeUp"
		if r.ShouldHibernate {
			op = "Hibernate"
		}
		out = append(out, ScheduleEvent{Time: at.In(loc), Operation: op})
		prev = r.ShouldHibernate
	}
	return out
}

var flipDays = []string{"MON", "TUE", "WED", "THU", "FRI", "SAT", "SUN"}

func genFlipWindow(rng *rand.Rand) OffHourWindow {
	hm := func() string { return fmt.Sprintf("%02d:%02d", rng.Intn(24), rng.Intn(4)*15) }
	start, end := hm(), hm()
	for start == end {
		end = hm()
	}
	days := flipDays
	if rng.Intn(2) == 0 {
		days = nil
		for _, d := range flipDays {
			if rng.Intn(2) == 0 {
				days = append(days, d)
			}
		}
		if len(days) == 0 {
			days = []string{"MON"}
		}
	}
	return OffHourWindow{Start: start, End: end, DaysOfWeek: days}
}

func genFlipCase(rng *rand.Rand) flipCase {
	c := flipCase{
		tz:    []string{"UTC", "Asia/Jakarta"}[rng.Intn(2)],
		start: time.Date(2026, 10, 5, 0, 0, 0, 0, time.UTC).Add(time.Duration(rng.Intn(7*24*4)) * flipSampleStep),
	}
	for range rng.Intn(2) + 1 {
		c.windows = append(c.windows, genFlipWindow(rng))
	}
	for i := 0; i < rng.Intn(3); i++ {
		typ := []ExceptionType{ExceptionExtend, ExceptionSuspend, ExceptionReplace}[rng.Intn(3)]
		from := c.start.Add(time.Duration(rng.Intn(48*4)-8) * flipSampleStep)
		exc := &Exception{
			Name:       fmt.Sprintf("exc-%d", i),
			Type:       typ,
			ValidFrom:  from,
			ValidUntil: from.Add(time.Duration(1+rng.Intn(48*4)) * flipSampleStep),
		}
		for j := 0; j <= rng.Intn(2); j++ {
			exc.Windows = append(exc.Windows, genFlipWindow(rng))
		}
		if typ == ExceptionSuspend && rng.Intn(2) == 0 {
			exc.LeadTime = time.Duration(1+rng.Intn(8)) * flipSampleStep
		}
		c.excs = append(c.excs, exc)
	}
	return c
}

// TestComputeUpcomingEvents_MatchesSampledStateFlips checks the projection against
// brute-force sampling: the instants at which the evaluator's own ShouldHibernate
// changes. The evaluator's NextHibernateTime/NextWakeUpTime are only hints for
// when to look again, and several shapes of schedule make them diverge from real
// flips (overlapping windows, suspend lead time, calendar-day window matching),
// so every reported event must be verified against the state it claims to change.
func TestComputeUpcomingEvents_MatchesSampledStateFlips(t *testing.T) {
	const (
		cases   = 120
		count   = 6
		horizon = 72 * time.Hour
	)

	// Cases are generated up front so the seeded sequence is independent of how the
	// subtests are scheduled; each is self-contained and runs in parallel.
	rng := rand.New(rand.NewSource(1))
	generated := make([]flipCase, cases)
	for i := range generated {
		generated[i] = genFlipCase(rng)
	}

	for i, c := range generated {
		t.Run(fmt.Sprintf("case-%03d", i), func(t *testing.T) {
			t.Parallel()

			want := sampledFlips(t, c, horizon, count)

			got, err := ComputeUpcomingEvents(clocktesting.NewFakeClock(c.start), c.windows, c.tz, c.excs, count)
			require.NoError(t, err)

			// The sampling only looks horizon ahead, so compare the events it could see.
			require.GreaterOrEqual(t, len(got), len(want), "dropped events\n%s", c)
			for j := range want {
				require.True(t, got[j].Time.Equal(want[j].Time) && got[j].Operation == want[j].Operation,
					"event %d: got %s %s, want %s %s\n%s", j, got[j].Operation, got[j].Time, want[j].Operation, want[j].Time, c)
			}
		})
	}
}
