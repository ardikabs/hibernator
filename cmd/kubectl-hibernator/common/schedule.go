/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package common

import (
	"context"
	"fmt"
	"time"

	hibernatorv1alpha1 "github.com/ardikabs/hibernator/api/v1alpha1"
	"github.com/ardikabs/hibernator/internal/scheduler"
	"github.com/ardikabs/hibernator/internal/wellknown"
	"k8s.io/utils/clock"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// ScheduleEvent represents a single upcoming event.
type ScheduleEvent = scheduler.ScheduleEvent

// ConvertAPIWindows converts API OffHourWindows to scheduler OffHourWindows.
func ConvertAPIWindows(apiWindows []hibernatorv1alpha1.OffHourWindow) []scheduler.OffHourWindow {
	return scheduler.ConvertAPIWindows(apiWindows)
}

// ConvertAPIException converts an active ScheduleException resource into the
// scheduler.Exception type used by the evaluator.
func ConvertAPIException(exc hibernatorv1alpha1.ScheduleException) *scheduler.Exception {
	return scheduler.ConvertAPIException(exc)
}

// ComputeUpcomingEvents computes the next N hibernate/wakeup events by simulating
// successive evaluator steps.
func ComputeUpcomingEvents(baseWindows []scheduler.OffHourWindow, timezone string, exceptions []*scheduler.Exception, count int) ([]ScheduleEvent, error) {
	return scheduler.ComputeUpcomingEvents(clock.RealClock{}, baseWindows, timezone, exceptions, count)
}

// ComputeNextEvent computes the next hibernate or wakeup event for a schedule,
// optionally considering an active exception.
// Returns nil if the schedule has no off-hour windows defined.
func ComputeNextEvent(schedule hibernatorv1alpha1.Schedule, exceptions []*scheduler.Exception) (*ScheduleEvent, error) {
	return scheduler.ComputeNextEvent(clock.RealClock{}, schedule, exceptions)
}

// FetchActiveExceptions lists ScheduleException resources for the given plan and
// returns all active ones as scheduler exceptions, ordered by creation timestamp
// descending (newest first).
func FetchActiveExceptions(ctx context.Context, c client.Client, plan hibernatorv1alpha1.HibernatePlan) ([]*scheduler.Exception, error) {
	var list hibernatorv1alpha1.ScheduleExceptionList
	if err := c.List(ctx, &list,
		client.InNamespace(plan.Namespace),
		client.MatchingLabels{wellknown.LabelPlan: plan.Name},
	); err != nil {
		return nil, fmt.Errorf("list schedule exceptions: %w", err)
	}

	now := time.Now()
	var active []hibernatorv1alpha1.ScheduleException
	for _, exc := range list.Items {
		if exc.Status.State != hibernatorv1alpha1.ExceptionStateActive {
			continue
		}
		if now.Before(exc.Spec.ValidFrom.Time) || now.After(exc.Spec.ValidUntil.Time) {
			continue
		}
		active = append(active, exc)
	}

	if len(active) == 0 {
		return nil, nil
	}

	result := make([]*scheduler.Exception, len(active))
	for i, exc := range active {
		result[i] = ConvertAPIException(exc)
	}

	return result, nil
}
