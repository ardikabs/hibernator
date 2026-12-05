/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

// Package suspension decides whether a HibernatePlan is suspended.
//
// A plan is suspended in two ways:
//
//   - spec.suspend=true: the declarative switch. It holds until someone sets it back to
//     false (or, when a suspend-until deadline is also set, until the controller clears it
//     at that deadline).
//   - annotation-only: spec.suspend=false with a hibernator.ardikabs.com/suspend-until
//     deadline in the future. The controller never writes spec for this form, so a
//     GitOps tool that owns spec (Argo CD self-heal, Flux) has nothing to revert. At the
//     deadline the controller removes the annotations and the plan resumes.
//
// A suspend-until value that is not RFC3339 is ignored rather than read as "suspend
// forever": a typo must not hold a plan indefinitely. The controller logs it.
package suspension

import (
	"time"

	hibernatorv1alpha1 "github.com/ardikabs/hibernator/api/v1alpha1"
	"github.com/ardikabs/hibernator/internal/wellknown"
)

// Deadline parses the suspend-until annotation. present reports whether the annotation
// exists; err is set when it exists but is not an RFC3339 timestamp.
func Deadline(annotations map[string]string) (deadline time.Time, present bool, err error) {
	val, ok := annotations[wellknown.AnnotationSuspendUntil]
	if !ok {
		return time.Time{}, false, nil
	}
	deadline, err = time.Parse(time.RFC3339, val)
	return deadline, true, err
}

// AnnotationSuspended reports whether the plan carries a parseable suspend-until deadline
// that is still in the future, whatever spec.suspend says.
func AnnotationSuspended(plan *hibernatorv1alpha1.HibernatePlan, now time.Time) bool {
	if plan == nil {
		return false
	}
	deadline, ok, err := Deadline(plan.Annotations)
	return ok && err == nil && now.Before(deadline)
}

// IsSuspended reports the plan's effective suspension: spec.suspend=true, or a
// suspend-until deadline in the future.
func IsSuspended(plan *hibernatorv1alpha1.HibernatePlan, now time.Time) bool {
	if plan == nil {
		return false
	}
	return plan.Spec.Suspend || AnnotationSuspended(plan, now)
}
