/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package scheduler

import (
	"fmt"
	"strings"
	"time"

	"k8s.io/utils/clock"

	hibernatorv1alpha1 "github.com/ardikabs/hibernator/api/v1alpha1"
)

const (
	// TimelineStateHibernated is the EffectiveState value when hibernation is active.
	TimelineStateHibernated = "Hibernated"
	// TimelineStateActive is the EffectiveState value when resources are awake.
	TimelineStateActive = "Active"

	// TimelineLayerBase indicates hibernation driven by the plan's base offHours.
	TimelineLayerBase = "base"
	// TimelineLayerExtend indicates hibernation added by an extend exception.
	TimelineLayerExtend = "extend"
	// TimelineLayerSuspend indicates an active carve-out driven by a suspend exception.
	TimelineLayerSuspend = "suspend"
	// TimelineLayerReplace indicates state driven by a replace exception.
	TimelineLayerReplace = "replace"
	// TimelineLayerActive indicates an active window outside all hibernation windows.
	TimelineLayerActive = "active"

	maxTimelineIterations = 10000
)

// ScheduleEvent represents a single upcoming hibernate or wakeup transition.
type ScheduleEvent struct {
	Time      time.Time `json:"time"`
	Operation string    `json:"operation"`
	// In is the duration from computation start until the event occurs.
	In time.Duration `json:"in,omitempty"`
}

// TimelineSegment represents one contiguous interval on a schedule timeline.
type TimelineSegment struct {
	Start          time.Time `json:"start"`
	End            time.Time `json:"end"`
	EffectiveState string    `json:"effectiveState"`
	Layer          string    `json:"layer"`
	Cause          string    `json:"cause"`
	ExceptionName  string    `json:"exceptionName,omitempty"`
}

// fixedClock implements clock.Clock while returning a deterministic fixed time.
type fixedClock struct {
	clock.RealClock

	t time.Time
}

func (c fixedClock) Now() time.Time                  { return c.t }
func (c fixedClock) Since(t time.Time) time.Duration { return c.t.Sub(t) }

// ConvertAPIWindows converts API OffHourWindows to scheduler OffHourWindows.
func ConvertAPIWindows(apiWindows []hibernatorv1alpha1.OffHourWindow) []OffHourWindow {
	out := make([]OffHourWindow, len(apiWindows))
	for i, w := range apiWindows {
		out[i] = OffHourWindow{
			Start:      w.Start,
			End:        w.End,
			DaysOfWeek: w.DaysOfWeek,
		}
	}
	return out
}

// ConvertAPIException converts a ScheduleException CRD into the scheduler Exception type.
func ConvertAPIException(exc hibernatorv1alpha1.ScheduleException) *Exception {
	windows := make([]OffHourWindow, len(exc.Spec.Windows))
	for i, w := range exc.Spec.Windows {
		windows[i] = OffHourWindow{
			Start:      w.Start,
			End:        w.End,
			DaysOfWeek: w.DaysOfWeek,
		}
	}

	var leadTime time.Duration
	if exc.Spec.LeadTime != "" {
		leadTime, _ = time.ParseDuration(exc.Spec.LeadTime)
	}

	return &Exception{
		Name:       exc.Name,
		Type:       ExceptionType(exc.Spec.Type),
		ValidFrom:  exc.Spec.ValidFrom.Time,
		ValidUntil: exc.Spec.ValidUntil.Time,
		LeadTime:   leadTime,
		Windows:    windows,
	}
}

// ComputeUpcomingEvents computes the next count hibernate/wakeup transitions starting
// from clk.Now() by stepping through successive ScheduleEvaluator transitions.
// Like the controller, it also re-evaluates at every exception ValidFrom and
// ValidUntil, since the evaluator cannot foresee an exception becoming valid or
// expiring before the transition it reports.
func ComputeUpcomingEvents(clk clock.Clock, baseWindows []OffHourWindow, timezone string, exceptions []*Exception, count int) ([]ScheduleEvent, error) {
	if len(baseWindows) == 0 {
		return nil, fmt.Errorf("no base windows defined")
	}
	if clk == nil {
		clk = clock.RealClock{}
	}

	loc, err := time.LoadLocation(timezone)
	if err != nil {
		return nil, fmt.Errorf("invalid timezone %s: %w", timezone, err)
	}

	var events []ScheduleEvent
	startTime := clk.Now()
	cursor := startTime

	// stepToBoundary moves the cursor onto a validity boundary. The caller
	// guarantees no cron transition lies between the last known state
	// (hibernatedBefore) and the boundary, so a different state there is an
	// event at the boundary instant itself.
	stepToBoundary := func(boundary time.Time, hibernatedBefore bool) error {
		_, atBoundary, err := evaluateAt(boundary, baseWindows, timezone, exceptions)
		if err != nil {
			return err
		}
		if atBoundary.ShouldHibernate != hibernatedBefore {
			op := "WakeUp"
			if atBoundary.ShouldHibernate {
				op = "Hibernate"
			}
			events = append(events, ScheduleEvent{
				Time:      boundary.In(loc),
				Operation: op,
				In:        boundary.Sub(startTime),
			})
		}
		cursor = boundary
		return nil
	}

	for iter := 0; len(events) < count && iter < maxTimelineIterations; iter++ {
		eval, result, err := evaluateAt(cursor, baseWindows, timezone, exceptions)
		if err != nil {
			return nil, err
		}

		nextEventTime, operation := nextTransition(result)

		// A boundary that coincides with the reported transition goes through
		// here too: the exception that becomes valid (or expires) at that
		// instant may cancel or reverse the transition.
		if boundary := nextStateBoundary(exceptions, cursor, loc); !boundary.IsZero() &&
			(nextEventTime.IsZero() || !boundary.After(nextEventTime)) {
			if err := stepToBoundary(boundary, result.ShouldHibernate); err != nil {
				return nil, err
			}
			continue
		}

		if nextEventTime.IsZero() || !nextEventTime.After(cursor) {
			break
		}

		in := eval.NextRequeueTime(result)
		if in <= 0 {
			break
		}

		// The evaluator reports the next cron edge, not the next state flip: with
		// overlapping windows an edge can land inside another window that keeps
		// the plan in its current state. Only a real flip is an event.
		_, atEvent, err := evaluateAt(nextEventTime, baseWindows, timezone, exceptions)
		if err != nil {
			return nil, err
		}
		if atEvent.ShouldHibernate != result.ShouldHibernate {
			events = append(events, ScheduleEvent{
				Time:      nextEventTime,
				Operation: operation,
				In:        nextEventTime.Sub(startTime),
			})
			if len(events) >= count {
				break
			}
		}

		// Advance to the point the controller would next reconcile, unless a
		// validity boundary comes first: the controller requeues at the
		// boundary itself, while the next iteration would only look for
		// boundaries after the advanced cursor and skip it. A non-flip edge
		// advances the same way, so day-boundary caps in the evaluator are
		// stepped over exactly as the controller does.
		requeueAt := cursor.Add(in)
		if boundary := nextStateBoundary(exceptions, nextEventTime, loc); !boundary.IsZero() && !boundary.After(requeueAt) {
			if err := stepToBoundary(boundary, atEvent.ShouldHibernate); err != nil {
				return nil, err
			}
			continue
		}
		cursor = requeueAt
	}

	return events, nil
}

// evaluateAt runs the evaluator at `at` with only the exceptions valid over
// [ValidFrom, ValidUntil), matching ComputeTimeline and the controller, which
// drops an exception once ValidUntil is reached.
func evaluateAt(at time.Time, baseWindows []OffHourWindow, timezone string, exceptions []*Exception) (*ScheduleEvaluator, *EvaluationResult, error) {
	eval := NewScheduleEvaluator(fixedClock{t: at})
	result, err := eval.Evaluate(baseWindows, timezone, activeExceptionsForInterval(exceptions, at))
	if err != nil {
		return nil, nil, fmt.Errorf("evaluate schedule: %w", err)
	}
	return eval, result, nil
}

// nextTransition returns the evaluator's next transition away from the current
// state and the operation it performs.
func nextTransition(result *EvaluationResult) (time.Time, string) {
	if result.ShouldHibernate {
		return result.NextWakeUpTime, "WakeUp"
	}
	return result.NextHibernateTime, "Hibernate"
}

// ComputeNextEvent computes the next hibernate or wakeup event for a schedule.
// Returns nil if the schedule has no off-hour windows defined.
func ComputeNextEvent(clk clock.Clock, schedule hibernatorv1alpha1.Schedule, exceptions []*Exception) (*ScheduleEvent, error) {
	if len(schedule.OffHours) == 0 {
		return nil, nil
	}

	events, err := ComputeUpcomingEvents(clk, ConvertAPIWindows(schedule.OffHours), schedule.Timezone, exceptions, 1)
	if err != nil {
		return nil, err
	}

	if len(events) == 0 {
		return nil, nil
	}

	return &events[0], nil
}

// ComputeTimeline projects effective schedule segments across [from, to) with
// base windows and exceptions layered according to ScheduleEvaluator precedence.
func ComputeTimeline(from, to time.Time, baseWindows []OffHourWindow, timezone string, exceptions []*Exception) ([]TimelineSegment, error) {
	if len(baseWindows) == 0 {
		return nil, fmt.Errorf("no base windows defined")
	}
	if !to.After(from) {
		return nil, fmt.Errorf("timeline end %s must be after start %s", to, from)
	}

	loc, err := time.LoadLocation(timezone)
	if err != nil {
		return nil, fmt.Errorf("invalid timezone %s: %w", timezone, err)
	}

	var segments []TimelineSegment
	cursor := from

	for iter := 0; cursor.Before(to) && iter < maxTimelineIterations; iter++ {
		view, err := classifyInstant(cursor, baseWindows, timezone, loc, exceptions)
		if err != nil {
			return nil, err
		}

		segEnd := nextSegmentEnd(cursor, to, view.result, view.baseResult, exceptions, loc)
		if !segEnd.After(cursor) {
			segEnd = cursor.Add(time.Minute)
			if segEnd.After(to) {
				segEnd = to
			}
		}
		segEnd = segEnd.In(from.Location())

		seg := TimelineSegment{
			Start:          cursor,
			End:            segEnd,
			EffectiveState: view.state,
			Layer:          view.layer,
			Cause:          view.cause,
			ExceptionName:  view.excName,
		}

		if n := len(segments); n > 0 && sameSegmentMeta(segments[n-1], seg) {
			segments[n-1].End = seg.End
		} else {
			segments = append(segments, seg)
		}

		cursor = segEnd
	}

	return segments, nil
}

// activeExceptionsForInterval returns exceptions active over [cursor, cursor+ε):
// ValidFrom <= cursor < ValidUntil. Using strict ValidUntil.After(cursor) prevents
// an exception whose validity ends exactly at a boundary from bleeding into the
// interval that starts at that boundary.
func activeExceptionsForInterval(exceptions []*Exception, cursor time.Time) []*Exception {
	var active []*Exception
	for _, exc := range exceptions {
		if exc == nil {
			continue
		}
		if !exc.ValidFrom.After(cursor) && exc.ValidUntil.After(cursor) {
			active = append(active, exc)
		}
	}
	return active
}

func nextSegmentEnd(cursor, to time.Time, result, baseResult *EvaluationResult, exceptions []*Exception, loc *time.Location) time.Time {
	segEnd := to

	for _, res := range []*EvaluationResult{result, baseResult} {
		if res == nil {
			continue
		}
		next, _ := nextTransition(res)
		if !next.IsZero() && next.After(cursor) && next.Before(segEnd) {
			segEnd = next
		}
	}

	if boundary := nextStateBoundary(exceptions, cursor, loc); !boundary.IsZero() && boundary.Before(segEnd) {
		segEnd = boundary
	}

	return segEnd
}

// nextStateBoundary returns the earliest instant after cursor, other than a
// cron edge, at which the effective state may change: an exception validity
// boundary or, while exceptions exist, the next local midnight. Exception
// windows match DaysOfWeek against the current calendar day, so an overnight
// window's tail begins or stops at midnight on a listed day without any cron
// edge or evaluator hint pointing there.
func nextStateBoundary(exceptions []*Exception, cursor time.Time, loc *time.Location) time.Time {
	next := nextValidityBoundary(exceptions, cursor)
	if len(exceptions) == 0 {
		return next
	}
	local := cursor.In(loc)
	midnight := time.Date(local.Year(), local.Month(), local.Day()+1, 0, 0, 0, 0, loc)
	return earlierTime(next, midnight)
}

// nextValidityBoundary returns the earliest exception ValidFrom or ValidUntil
// strictly after cursor, or the zero time if there is none. These are the
// instants the controller's requeue processor wakes the plan up at, because
// the evaluator itself cannot see an exception outside its validity.
func nextValidityBoundary(exceptions []*Exception, cursor time.Time) time.Time {
	var next time.Time
	for _, exc := range exceptions {
		if exc == nil {
			continue
		}
		for _, boundary := range []time.Time{exc.ValidFrom, exc.ValidUntil} {
			if boundary.After(cursor) {
				next = earlierTime(next, boundary)
			}
		}
	}
	return next
}

// instantView is the evaluator's reading of a single instant: the effective
// and base-only results, plus the layer that explains the effective state.
type instantView struct {
	result     *EvaluationResult
	baseResult *EvaluationResult
	state      string
	layer      string
	cause      string
	excName    string
}

// classifyInstant evaluates the schedule at `at` with only the exceptions valid
// over [ValidFrom, ValidUntil) and attributes the resulting state to a layer.
func classifyInstant(at time.Time, baseWindows []OffHourWindow, timezone string, loc *time.Location, exceptions []*Exception) (*instantView, error) {
	activeExceptions := activeExceptionsForInterval(exceptions, at)
	eval := NewScheduleEvaluator(fixedClock{t: at})

	result, err := eval.Evaluate(baseWindows, timezone, activeExceptions)
	if err != nil {
		return nil, fmt.Errorf("evaluate schedule: %w", err)
	}

	baseResult, err := eval.Evaluate(baseWindows, timezone, nil)
	if err != nil {
		return nil, fmt.Errorf("evaluate base schedule: %w", err)
	}

	state, layer, cause, excName, err := classifyTimelineSegment(eval, baseWindows, timezone, loc, at, activeExceptions, result, baseResult)
	if err != nil {
		return nil, err
	}

	return &instantView{
		result:     result,
		baseResult: baseResult,
		state:      state,
		layer:      layer,
		cause:      cause,
		excName:    excName,
	}, nil
}

// causeLookback is how far before a transition DescribeEventCause probes for
// the state being left. Windows have minute granularity, so one second before
// a window's end still falls inside it.
const causeLookback = time.Second

// DescribeEventCause attributes the transition at `at` to the schedule layer
// that drives it, using the same precedence as ComputeTimeline. An exception
// is blamed only when its windows (or suspend lead time) explain the state
// just after the transition (a window opening) or just before it (a window
// closing, or its validity ending mid-window). An exception whose validity
// merely spans `at` is not blamed. Without an exception cause the result is
// "base schedule".
//
// The state entered at `at` takes precedence over the state left. So when
// overlapping exceptions both touch the event, the one holding the plan in its
// new state is named. For example, with extend 12:00-16:00 and suspend
// 13:00-14:00, the 14:00 Hibernate is blamed on the extend that keeps the plan
// hibernated, not on the suspend whose window just closed.
func DescribeEventCause(at time.Time, baseWindows []OffHourWindow, timezone string, exceptions []*Exception) (cause, exceptionName string, err error) {
	loc, err := time.LoadLocation(timezone)
	if err != nil {
		return "", "", fmt.Errorf("invalid timezone %s: %w", timezone, err)
	}

	for _, probe := range []time.Time{at, at.Add(-causeLookback)} {
		view, err := classifyInstant(probe, baseWindows, timezone, loc, exceptions)
		if err != nil {
			return "", "", err
		}
		switch view.layer {
		case TimelineLayerExtend, TimelineLayerSuspend, TimelineLayerReplace:
			return view.cause, view.excName, nil
		}
	}

	return "base schedule", "", nil
}

func classifyTimelineSegment(
	eval *ScheduleEvaluator,
	baseWindows []OffHourWindow,
	timezone string,
	loc *time.Location,
	cursor time.Time,
	activeExceptions []*Exception,
	result, baseResult *EvaluationResult,
) (state, layer, cause, excName string, err error) {

	hasRep := hasExceptionType(activeExceptions, ExceptionReplace)
	hasExt := hasExceptionType(activeExceptions, ExceptionExtend)
	hasSus := hasExceptionType(activeExceptions, ExceptionSuspend)
	localCursor := cursor.In(loc)

	if result.ShouldHibernate {
		state = TimelineStateHibernated
		if hasRep {
			repOnly, repErr := eval.Evaluate(baseWindows, timezone, filterExceptionsByType(activeExceptions, ExceptionReplace))
			if repErr != nil {
				return "", "", "", "", fmt.Errorf("evaluate replace schedule: %w", repErr)
			}
			if !hasExt || repOnly.ShouldHibernate {
				excName = matchExceptionNames(activeExceptions, ExceptionReplace, localCursor)
				return state, TimelineLayerReplace, formatExceptionCause("replace", excName), excName, nil
			}
			excName = matchExceptionNames(activeExceptions, ExceptionExtend, localCursor)
			return state, TimelineLayerExtend, formatExceptionCause("extend", excName), excName, nil
		}
		if baseResult.ShouldHibernate {
			return state, TimelineLayerBase, "base schedule", "", nil
		}
		excName = matchExceptionNames(activeExceptions, ExceptionExtend, localCursor)
		return state, TimelineLayerExtend, formatExceptionCause("extend", excName), excName, nil
	}

	state = TimelineStateActive
	if hasSus {
		preSuspend, preErr := eval.Evaluate(baseWindows, timezone, excludeExceptionType(activeExceptions, ExceptionSuspend))
		if preErr != nil {
			return "", "", "", "", fmt.Errorf("evaluate pre-suspend schedule: %w", preErr)
		}
		if preSuspend.ShouldHibernate {
			excName = matchExceptionNames(activeExceptions, ExceptionSuspend, localCursor)
			return state, TimelineLayerSuspend, formatExceptionCause("suspend", excName), excName, nil
		}
	}
	if hasRep && baseResult.ShouldHibernate {
		excName = matchExceptionNames(activeExceptions, ExceptionReplace, localCursor)
		return state, TimelineLayerReplace, formatExceptionCause("replace", excName), excName, nil
	}
	return state, TimelineLayerActive, "outside hibernation windows", "", nil
}

func sameSegmentMeta(a, b TimelineSegment) bool {
	return a.EffectiveState == b.EffectiveState &&
		a.Layer == b.Layer &&
		a.Cause == b.Cause &&
		a.ExceptionName == b.ExceptionName
}

func hasExceptionType(exceptions []*Exception, t ExceptionType) bool {
	for _, exc := range exceptions {
		if exc != nil && exc.Type == t {
			return true
		}
	}
	return false
}

func filterExceptionsByType(exceptions []*Exception, t ExceptionType) []*Exception {
	var out []*Exception
	for _, exc := range exceptions {
		if exc != nil && exc.Type == t {
			out = append(out, exc)
		}
	}
	return out
}

func excludeExceptionType(exceptions []*Exception, t ExceptionType) []*Exception {
	var out []*Exception
	for _, exc := range exceptions {
		if exc != nil && exc.Type != t {
			out = append(out, exc)
		}
	}
	return out
}

func matchExceptionNames(exceptions []*Exception, t ExceptionType, localCursor time.Time) string {
	var matched, fallback []string
	for _, exc := range exceptions {
		if exc == nil || exc.Type != t || exc.Name == "" {
			continue
		}
		fallback = append(fallback, exc.Name)
		if t == ExceptionReplace {
			matched = append(matched, exc.Name)
			continue
		}
		if isInTimeWindows(exc.Windows, localCursor) ||
			(t == ExceptionSuspend && exc.LeadTime > 0 && isInLeadTimeWindow(exc.Windows, localCursor, exc.LeadTime)) {
			matched = append(matched, exc.Name)
		}
	}
	if len(matched) > 0 {
		return strings.Join(matched, ",")
	}
	return strings.Join(fallback, ",")
}

func formatExceptionCause(kind, name string) string {
	if name == "" {
		return fmt.Sprintf("%s exception", kind)
	}
	return fmt.Sprintf("%s exception %s", kind, name)
}
