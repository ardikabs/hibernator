/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package server

import (
	"fmt"
	"sort"
	"strings"

	"github.com/ardikabs/hibernator/internal/api/ownership"
	v1 "github.com/ardikabs/hibernator/internal/api/v1"
	"github.com/ardikabs/hibernator/internal/wellknown"
)

// privilegedControlAnnotations drive controller actions (phase overrides,
// retries, reverts, restarts, suspension deadlines). They are written through
// kubectl-hibernator or the plan action endpoint (RunPlanAction, authorized per
// action), never through a generic CRUD payload, so a UI user cannot trigger an
// operation that Casbin only grants as a plain edit.
var privilegedControlAnnotations = map[string]struct{}{
	wellknown.AnnotationOverrideAction:      {},
	wellknown.AnnotationOverridePhaseTarget: {},
	wellknown.AnnotationOverrideUntil:       {},
	wellknown.AnnotationRetryNow:            {},
	wellknown.AnnotationRetryAt:             {},
	wellknown.AnnotationRevert:              {},
	wellknown.AnnotationRestart:             {},
	wellknown.AnnotationFresh:               {},
	wellknown.AnnotationSuspendUntil:        {},
	wellknown.AnnotationSuspendReason:       {},
}

func isPrivilegedControlAnnotation(key string) bool {
	_, ok := privilegedControlAnnotations[key]
	return ok
}

// isReservedAnnotation reports annotation keys the API never lets a payload
// change: controller-owned Hibernator annotations and GitOps markers. The
// purpose and reference annotations carry user intent, not controller state,
// so they stay editable.
func isReservedAnnotation(key string) bool {
	if ownership.IsGitOpsMarker(key) {
		return true
	}
	return strings.HasPrefix(key, wellknown.AnnotationKeyPrefix) &&
		key != wellknown.AnnotationPurpose &&
		key != wellknown.AnnotationReference
}

// isReservedLabel reports label keys the API never lets a payload change:
// GitOps markers and the D11 ownership labels (managed-by / part-of), so an
// edit cannot convert a naked object into a hibernator- or GitOps-owned one.
func isReservedLabel(key string) bool {
	return ownership.IsGitOpsMarker(key) || key == wellknown.LabelManagedBy || key == wellknown.LabelPartOf
}

// validateProtectedMetadata rejects payloads that try to set a GitOps marker or
// a privileged control annotation. Re-sending the live value is accepted so a
// client that echoes the metadata it read is not penalised; existing is nil on
// create, which makes every protected key a rejection.
func validateProtectedMetadata(labels, annotations, existingLabels, existingAnnotations map[string]string) error {
	if err := checkProtectedKeys("label", labels, existingLabels, ownership.IsGitOpsMarker); err != nil {
		return err
	}
	return checkProtectedKeys("annotation", annotations, existingAnnotations, func(key string) bool {
		return ownership.IsGitOpsMarker(key) || isPrivilegedControlAnnotation(key)
	})
}

func checkProtectedKeys(kind string, requested, existing map[string]string, protected func(string) bool) error {
	// Sorted so the error names the same key on every request.
	keys := make([]string, 0, len(requested))
	for k := range requested {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	for _, k := range keys {
		if !protected(k) {
			continue
		}
		if current, ok := existing[k]; ok && current == requested[k] {
			continue
		}
		if ownership.IsGitOpsMarker(k) {
			return fmt.Errorf("%s %q is a GitOps ownership marker and cannot be set through the API", kind, k)
		}
		return fmt.Errorf("%s %q is a privileged control annotation; use kubectl-hibernator to trigger this action", kind, k)
	}
	return nil
}

// mergeMetadata applies a requested label or annotation map onto existing.
// A nil request keeps existing untouched. Otherwise non-reserved keys follow
// the request (missing keys are removed) and reserved keys keep their
// existing values.
func mergeMetadata(existing, requested map[string]string, reserved func(string) bool) map[string]string {
	if requested == nil {
		return existing
	}
	merged := make(map[string]string, len(requested)+len(existing))
	for k, v := range requested {
		if !reserved(k) {
			merged[k] = v
		}
	}
	for k, v := range existing {
		if reserved(k) {
			merged[k] = v
		}
	}
	return merged
}

// updateMetadataFields unpacks the optional update metadata; every field is
// optional, so a nil block yields "no resourceVersion, keep labels and annotations".
func updateMetadataFields(meta *v1.UpdateObjectMetadata) (resourceVersion string, labels, annotations map[string]string) {
	if meta == nil {
		return "", nil, nil
	}
	if meta.ResourceVersion != nil {
		resourceVersion = strings.TrimSpace(*meta.ResourceVersion)
	}
	return resourceVersion, meta.Labels, meta.Annotations
}

// syncPlanLabel points the plan label at planName so label selectors never
// resolve an exception to the plan it targeted before an edit.
func syncPlanLabel(labels map[string]string, planName string) map[string]string {
	if planName == "" {
		delete(labels, wellknown.LabelPlan)
		return labels
	}
	if labels == nil {
		labels = make(map[string]string, 1)
	}
	labels[wellknown.LabelPlan] = planName
	return labels
}

// createAnnotations drops reserved annotations from a create payload; with no
// existing object, "keep the existing value" means "absent". Protected keys are
// rejected earlier by validateProtectedMetadata.
func createAnnotations(requested map[string]string) map[string]string {
	if requested == nil {
		return nil
	}
	return mergeMetadata(nil, requested, isReservedAnnotation)
}
