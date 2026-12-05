/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package ownership

import (
	"fmt"
	"reflect"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/ardikabs/hibernator/internal/wellknown"
)

const (
	labelArgoCDInstance      = "argocd.argoproj.io/instance"
	annotationArgoCDTracking = "argocd.argoproj.io/tracking-id"

	fluxKustomizeNameKey      = "kustomize.toolkit.fluxcd.io/name"
	fluxKustomizeNamespaceKey = "kustomize.toolkit.fluxcd.io/namespace"
	fluxHelmNameKey           = "helm.toolkit.fluxcd.io/name"
	fluxHelmNamespaceKey      = "helm.toolkit.fluxcd.io/namespace"
)

// Source identifies who manages a HibernatePlan or ScheduleException.
type Source string

const (
	// SourceHibernator marks objects explicitly created/managed by hibernator-api / hibernator-ui.
	SourceHibernator Source = "hibernator"
	// SourceGitOps marks objects tracked by a GitOps controller (Argo CD or Flux) — read-only in UI.
	SourceGitOps Source = "gitops"
	// SourceNaked marks objects created without GitOps ownership markers (e.g., kubectl or kubectl-hibernator).
	SourceNaked Source = "naked"
)

// Info summarizes ownership and UI editability (D10) for a Kubernetes object.
type Info struct {
	Source    Source `json:"source"`
	Tool      string `json:"tool,omitempty"`
	Reference string `json:"reference,omitempty"`
	Editable  bool   `json:"editable"`
	Reason    string `json:"reason"`
}

// Classify inspects labels and annotations of obj to determine its ownership
// source and whether direct UI/API edits are permitted under D10.
func Classify(obj metav1.Object) Info {
	if isNilObject(obj) {
		return Info{
			Source:   SourceNaked,
			Editable: true,
			Reason:   "no object metadata; treated as editable",
		}
	}

	labels := obj.GetLabels()
	annotations := obj.GetAnnotations()

	// GitOps markers take precedence even if managed-by=hibernator is present.
	if instance := labels[labelArgoCDInstance]; instance != "" {
		return Info{
			Source:    SourceGitOps,
			Tool:      "argocd",
			Reference: instance,
			Editable:  false,
			Reason:    fmt.Sprintf("managed by Argo CD instance %q; direct edits are disabled", instance),
		}
	}

	if trackingID := annotations[annotationArgoCDTracking]; trackingID != "" {
		return Info{
			Source:    SourceGitOps,
			Tool:      "argocd",
			Reference: trackingID,
			Editable:  false,
			Reason:    fmt.Sprintf("tracked by Argo CD (%s); direct edits are disabled", trackingID),
		}
	}

	if ref := fluxReference(labels, annotations, fluxKustomizeNameKey, fluxKustomizeNamespaceKey); ref != "" {
		return Info{
			Source:    SourceGitOps,
			Tool:      "flux",
			Reference: ref,
			Editable:  false,
			Reason:    fmt.Sprintf("managed by Flux Kustomization %q; direct edits are disabled", ref),
		}
	}

	if ref := fluxReference(labels, annotations, fluxHelmNameKey, fluxHelmNamespaceKey); ref != "" {
		return Info{
			Source:    SourceGitOps,
			Tool:      "flux",
			Reference: ref,
			Editable:  false,
			Reason:    fmt.Sprintf("managed by Flux HelmRelease %q; direct edits are disabled", ref),
		}
	}

	managedBy := labels[wellknown.LabelManagedBy]
	if managedBy == wellknown.AppName {
		return Info{
			Source:   SourceHibernator,
			Tool:     wellknown.AppName,
			Editable: true,
			Reason:   "managed by hibernator",
		}
	}

	if managedBy != "" {
		return Info{
			Source:   SourceNaked,
			Tool:     managedBy,
			Editable: true,
			Reason:   fmt.Sprintf("naked resource (managed-by=%s) without GitOps markers; editable", managedBy),
		}
	}

	return Info{
		Source:   SourceNaked,
		Editable: true,
		Reason:   "naked resource without GitOps markers; editable",
	}
}

// IsGitOpsMarker reports whether key is a label or annotation key that Classify
// treats as a GitOps ownership signal. The API rejects payloads that try to set
// these so a caller cannot forge or strip GitOps ownership (D10).
func IsGitOpsMarker(key string) bool {
	switch key {
	case labelArgoCDInstance, annotationArgoCDTracking,
		fluxKustomizeNameKey, fluxKustomizeNamespaceKey,
		fluxHelmNameKey, fluxHelmNamespaceKey:
		return true
	}
	return false
}

func isNilObject(obj metav1.Object) bool {
	if obj == nil {
		return true
	}
	v := reflect.ValueOf(obj)
	return v.Kind() == reflect.Pointer && v.IsNil()
}

func fluxReference(labels, annotations map[string]string, nameKey, nsKey string) string {
	name := labels[nameKey]
	if name == "" {
		name = annotations[nameKey]
	}
	if name == "" {
		return ""
	}
	ns := labels[nsKey]
	if ns == "" {
		ns = annotations[nsKey]
	}
	if ns != "" {
		return ns + "/" + name
	}
	return name
}
