/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package server

import (
	"net/http"
	"sort"
	"strings"
	"time"

	"k8s.io/utils/clock"
	"sigs.k8s.io/controller-runtime/pkg/client"

	hibernatorv1alpha1 "github.com/ardikabs/hibernator/api/v1alpha1"
	"github.com/ardikabs/hibernator/internal/api/auth"
	v1 "github.com/ardikabs/hibernator/internal/api/v1"
	"github.com/ardikabs/hibernator/internal/scheduler"
	"github.com/ardikabs/hibernator/internal/suspension"
)

const (
	defaultUpcomingLimit = 50
	maxUpcomingLimit     = 200
)

// GetUpcomingEvents returns a chronological feed of upcoming hibernate and wakeup transitions (F3).
func (s *Server) GetUpcomingEvents(w http.ResponseWriter, r *http.Request, params v1.GetUpcomingEventsParams) {
	principal, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized", "missing authenticated principal", nil)
		return
	}

	limit := defaultUpcomingLimit
	if params.Limit != nil {
		limit = int(*params.Limit)
		if limit < 1 {
			limit = 1
		}
		if limit > maxUpcomingLimit {
			limit = maxUpcomingLimit
		}
	}

	var listOpts []client.ListOption
	if params.Namespace != nil && strings.TrimSpace(*params.Namespace) != "" {
		listOpts = append(listOpts, client.InNamespace(strings.TrimSpace(*params.Namespace)))
	}

	var planList hibernatorv1alpha1.HibernatePlanList
	if err := s.client.List(r.Context(), &planList, listOpts...); err != nil {
		writeError(w, http.StatusInternalServerError, "list_failed", err.Error(), nil)
		return
	}

	var excList hibernatorv1alpha1.ScheduleExceptionList
	if err := s.client.List(r.Context(), &excList, listOpts...); err != nil {
		writeError(w, http.StatusInternalServerError, "list_failed", err.Error(), nil)
		return
	}
	excByPlan := indexExceptionsByPlan(excList.Items)

	authorized := auth.FilterAuthorized(s.enforcer, principal, auth.ResourceTimeline, auth.ActionGet, planList.Items, func(p hibernatorv1alpha1.HibernatePlan) string {
		return p.Namespace + "/" + p.Name
	})

	planFilter := ""
	if params.Plan != nil {
		planFilter = strings.TrimSpace(*params.Plan)
	}

	perPlanCount := limit
	if planFilter == "" && perPlanCount > 10 {
		perPlanCount = 10
	}

	var allEvents []v1.UpcomingEvent
	for i := range authorized {
		p := &authorized[i]
		if planFilter != "" && p.Name != planFilter {
			continue
		}
		if p.Spec.Suspend || len(p.Spec.Schedule.OffHours) == 0 {
			continue
		}
		// Annotation-only suspension: nothing runs before the deadline, so project from it.
		var projectClock = s.clock
		if suspension.AnnotationSuspended(p, s.clock.Now()) {
			deadline, _, _ := suspension.Deadline(p.Annotations)
			projectClock = startingAt{Clock: s.clock, now: deadline}
		}

		var schedExcs []*scheduler.Exception
		for _, exc := range excByPlan[p.Namespace+"/"+p.Name] {
			if exc.Status.State == hibernatorv1alpha1.ExceptionStateDetached ||
				exc.Status.State == hibernatorv1alpha1.ExceptionStateExpired {
				continue
			}
			schedExcs = append(schedExcs, scheduler.ConvertAPIException(exc))
		}

		events, err := scheduler.ComputeUpcomingEvents(
			projectClock,
			scheduler.ConvertAPIWindows(p.Spec.Schedule.OffHours),
			p.Spec.Schedule.Timezone,
			schedExcs,
			perPlanCount,
		)
		if err != nil {
			s.log.Error(err, "skipping upcoming events for plan", "namespace", p.Namespace, "name", p.Name)
			continue
		}

		for _, ev := range events {
			cause, excName := s.deriveEventCause(p, ev.Time, schedExcs)
			allEvents = append(allEvents, v1.UpcomingEvent{
				PlanNamespace: p.Namespace,
				PlanName:      p.Name,
				Timezone:      p.Spec.Schedule.Timezone,
				Time:          ev.Time,
				Operation:     v1.ScheduleEventOperation(ev.Operation),
				InSeconds:     int64(ev.Time.Sub(s.clock.Now()).Seconds()),
				Cause:         cause,
				ExceptionName: optString(excName),
			})
		}
	}

	sort.Slice(allEvents, func(i, j int) bool {
		if allEvents[i].Time.Equal(allEvents[j].Time) {
			if allEvents[i].PlanNamespace == allEvents[j].PlanNamespace {
				return allEvents[i].PlanName < allEvents[j].PlanName
			}
			return allEvents[i].PlanNamespace < allEvents[j].PlanNamespace
		}
		return allEvents[i].Time.Before(allEvents[j].Time)
	})

	if len(allEvents) > limit {
		allEvents = allEvents[:limit]
	}
	if allEvents == nil {
		allEvents = []v1.UpcomingEvent{}
	}

	writeJSON(w, http.StatusOK, v1.UpcomingEventsResponse{
		GeneratedAt: s.clock.Now().UTC(),
		Events:      allEvents,
	})
}

// deriveEventCause explains a projected transition of plan at `at` with the
// scheduler's own window matching, so an exception is named only when its
// windows drive the transition.
func (s *Server) deriveEventCause(plan *hibernatorv1alpha1.HibernatePlan, at time.Time, exceptions []*scheduler.Exception) (cause, excName string) {
	cause, excName, err := scheduler.DescribeEventCause(at, scheduler.ConvertAPIWindows(plan.Spec.Schedule.OffHours), plan.Spec.Schedule.Timezone, exceptions)
	if err != nil {
		// The event was already projected with this schedule, so keep it and
		// fall back to the base cause rather than dropping it.
		s.log.Error(err, "attributing schedule event cause", "namespace", plan.Namespace, "name", plan.Name, "time", at)
		return "base schedule", ""
	}
	return cause, excName
}

// startingAt is a clock that reads a fixed instant, to project a schedule from a future
// point (the end of a suspension). Everything but Now is the wrapped clock's.
type startingAt struct {
	clock.Clock
	now time.Time
}

func (c startingAt) Now() time.Time { return c.now }
