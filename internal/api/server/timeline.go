/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package server

import (
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/client"

	hibernatorv1alpha1 "github.com/ardikabs/hibernator/api/v1alpha1"
	"github.com/ardikabs/hibernator/internal/api/auth"
	v1 "github.com/ardikabs/hibernator/internal/api/v1"
	"github.com/ardikabs/hibernator/internal/scheduler"
	"github.com/ardikabs/hibernator/internal/suspension"
)

const (
	defaultTimelineSpan = 7 * 24 * time.Hour
	maxTimelineSpan     = 31 * 24 * time.Hour
)

// GetTimeline projects layered schedule intervals across [from, to) for authorized plans (F2).
func (s *Server) GetTimeline(w http.ResponseWriter, r *http.Request, params v1.GetTimelineParams) {
	principal, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized", "missing authenticated principal", nil)
		return
	}

	from := s.clock.Now().UTC()
	if params.From != nil {
		from = params.From.UTC()
	}
	to := from.Add(defaultTimelineSpan)
	if params.To != nil {
		to = params.To.UTC()
	}
	if !to.After(from) {
		writeError(w, http.StatusBadRequest, "bad_request", "query parameter 'to' must be after 'from'", nil)
		return
	}
	if to.Sub(from) > maxTimelineSpan {
		writeError(w, http.StatusBadRequest, "bad_request", "timeline window cannot exceed 31 days", nil)
		return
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

	sort.Slice(authorized, func(i, j int) bool {
		if authorized[i].Namespace == authorized[j].Namespace {
			return authorized[i].Name < authorized[j].Name
		}
		return authorized[i].Namespace < authorized[j].Namespace
	})

	now := s.clock.Now()
	rows := make([]v1.TimelinePlanRow, 0, len(authorized))
	for i := range authorized {
		p := &authorized[i]
		if params.Plan != nil && *params.Plan != "" && p.Name != *params.Plan {
			continue
		}

		schedExcs := timelineExceptionsInRange(excByPlan[p.Namespace+"/"+p.Name], from, to)

		// Annotation-only suspension holds the schedule until its deadline; the schedule
		// projection takes over from there.
		projectFrom := from
		var segments []v1.TimelineSegment
		if !p.Spec.Suspend && suspension.AnnotationSuspended(p, now) {
			deadline, _, _ := suspension.Deadline(p.Annotations)
			if deadline.After(from) {
				end := deadline
				if end.After(to) {
					end = to
				}
				segments = append(segments, suspendedSegment(from, end))
				projectFrom = end
			}
		}

		switch {
		case p.Spec.Suspend:
			segments = []v1.TimelineSegment{suspendedSegment(from, to)}
		case !projectFrom.Before(to):
			// The suspension covers the whole window.
		case len(p.Spec.Schedule.OffHours) > 0:
			projected, err := scheduler.ComputeTimeline(
				projectFrom,
				to,
				scheduler.ConvertAPIWindows(p.Spec.Schedule.OffHours),
				p.Spec.Schedule.Timezone,
				schedExcs,
			)
			if err != nil {
				writeError(w, http.StatusInternalServerError, "timeline_failed", fmt.Sprintf("compute timeline for %s/%s: %v", p.Namespace, p.Name, err), nil)
				return
			}
			segments = append(segments, toV1TimelineSegments(projected)...)
		default:
			segments = append(segments, v1.TimelineSegment{
				Start:          projectFrom,
				End:            to,
				EffectiveState: v1.TimelineEffectiveStateActive,
				Layer:          v1.TimelineLayerActive,
				Cause:          "no off-hours configured",
			})
		}

		targets := make([]v1.TimelineTargetSummary, 0, len(p.Spec.Targets))
		for _, t := range p.Spec.Targets {
			targets = append(targets, v1.TimelineTargetSummary{
				Name:     t.Name,
				Executor: t.Type,
			})
		}

		phase := v1.PlanPhase(p.Status.Phase)
		if phase == "" {
			phase = v1.PlanPhasePending
		}

		rows = append(rows, v1.TimelinePlanRow{
			Namespace: p.Namespace,
			Name:      p.Name,
			Phase:     phase,
			Suspend:   p.Spec.Suspend,
			Timezone:  p.Spec.Schedule.Timezone,
			Targets:   targets,
			Segments:  segments,
		})
	}

	writeJSON(w, http.StatusOK, v1.TimelineResponse{
		From:  from,
		To:    to,
		Plans: rows,
	})
}

func timelineExceptionsInRange(exceptions []hibernatorv1alpha1.ScheduleException, from, to time.Time) []*scheduler.Exception {
	var out []*scheduler.Exception
	for _, exc := range exceptions {
		if exc.Status.State == hibernatorv1alpha1.ExceptionStateDetached {
			continue
		}
		if !exc.Spec.ValidUntil.After(from) || !exc.Spec.ValidFrom.Time.Before(to) {
			continue
		}
		out = append(out, scheduler.ConvertAPIException(exc))
	}
	return out
}

func suspendedSegment(from, to time.Time) v1.TimelineSegment {
	return v1.TimelineSegment{
		Start:          from,
		End:            to,
		EffectiveState: v1.TimelineEffectiveStateActive,
		Layer:          v1.TimelineLayerSuspend,
		Cause:          "plan suspended",
	}
}
