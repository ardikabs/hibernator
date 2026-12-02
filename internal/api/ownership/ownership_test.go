/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package ownership

import (
	"testing"

	"github.com/stretchr/testify/assert"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	hibernatorv1alpha1 "github.com/ardikabs/hibernator/api/v1alpha1"
	"github.com/ardikabs/hibernator/internal/wellknown"
)

func TestClassify(t *testing.T) {
	tests := []struct {
		name string
		obj  metav1.Object
		want Info
	}{
		{
			name: "nil interface",
			obj:  nil,
			want: Info{
				Source:   SourceNaked,
				Editable: true,
				Reason:   "no object metadata; treated as editable",
			},
		},
		{
			name: "typed nil pointer",
			obj:  (*hibernatorv1alpha1.HibernatePlan)(nil),
			want: Info{
				Source:   SourceNaked,
				Editable: true,
				Reason:   "no object metadata; treated as editable",
			},
		},
		{
			name: "argocd instance label",
			obj: &hibernatorv1alpha1.HibernatePlan{
				ObjectMeta: metav1.ObjectMeta{
					Labels: map[string]string{
						labelArgoCDInstance: "platform-apps",
					},
				},
			},
			want: Info{
				Source:    SourceGitOps,
				Tool:      "argocd",
				Reference: "platform-apps",
				Editable:  false,
				Reason:    `managed by Argo CD instance "platform-apps"; direct edits are disabled`,
			},
		},
		{
			name: "argocd tracking annotation",
			obj: &hibernatorv1alpha1.ScheduleException{
				ObjectMeta: metav1.ObjectMeta{
					Annotations: map[string]string{
						annotationArgoCDTracking: "apps:hibernator.ardikabs.com/ScheduleException:team-a/freeze",
					},
				},
			},
			want: Info{
				Source:    SourceGitOps,
				Tool:      "argocd",
				Reference: "apps:hibernator.ardikabs.com/ScheduleException:team-a/freeze",
				Editable:  false,
				Reason:    "tracked by Argo CD (apps:hibernator.ardikabs.com/ScheduleException:team-a/freeze); direct edits are disabled",
			},
		},
		{
			name: "argocd wins over managed-by hibernator",
			obj: &hibernatorv1alpha1.HibernatePlan{
				ObjectMeta: metav1.ObjectMeta{
					Labels: map[string]string{
						wellknown.LabelManagedBy: wellknown.AppName,
						labelArgoCDInstance:      "prod-gitops",
					},
				},
			},
			want: Info{
				Source:    SourceGitOps,
				Tool:      "argocd",
				Reference: "prod-gitops",
				Editable:  false,
				Reason:    `managed by Argo CD instance "prod-gitops"; direct edits are disabled`,
			},
		},
		{
			name: "flux kustomization with namespace",
			obj: &hibernatorv1alpha1.HibernatePlan{
				ObjectMeta: metav1.ObjectMeta{
					Labels: map[string]string{
						fluxKustomizeNameKey:      "infra-plans",
						fluxKustomizeNamespaceKey: "flux-system",
					},
				},
			},
			want: Info{
				Source:    SourceGitOps,
				Tool:      "flux",
				Reference: "flux-system/infra-plans",
				Editable:  false,
				Reason:    `managed by Flux Kustomization "flux-system/infra-plans"; direct edits are disabled`,
			},
		},
		{
			name: "flux kustomization annotation without namespace",
			obj: &hibernatorv1alpha1.HibernatePlan{
				ObjectMeta: metav1.ObjectMeta{
					Annotations: map[string]string{
						fluxKustomizeNameKey: "infra-plans",
					},
				},
			},
			want: Info{
				Source:    SourceGitOps,
				Tool:      "flux",
				Reference: "infra-plans",
				Editable:  false,
				Reason:    `managed by Flux Kustomization "infra-plans"; direct edits are disabled`,
			},
		},
		{
			name: "flux helmrelease",
			obj: &hibernatorv1alpha1.HibernatePlan{
				ObjectMeta: metav1.ObjectMeta{
					Labels: map[string]string{
						fluxHelmNameKey:      "hibernator-plans",
						fluxHelmNamespaceKey: "team-a",
					},
				},
			},
			want: Info{
				Source:    SourceGitOps,
				Tool:      "flux",
				Reference: "team-a/hibernator-plans",
				Editable:  false,
				Reason:    `managed by Flux HelmRelease "team-a/hibernator-plans"; direct edits are disabled`,
			},
		},
		{
			name: "managed-by hibernator",
			obj: &hibernatorv1alpha1.HibernatePlan{
				ObjectMeta: metav1.ObjectMeta{
					Labels: map[string]string{
						wellknown.LabelManagedBy: wellknown.AppName,
					},
				},
			},
			want: Info{
				Source:   SourceHibernator,
				Tool:     wellknown.AppName,
				Editable: true,
				Reason:   "managed by hibernator",
			},
		},
		{
			name: "managed-by hibernator-cli is naked and editable",
			obj: &hibernatorv1alpha1.ScheduleException{
				ObjectMeta: metav1.ObjectMeta{
					Labels: map[string]string{
						wellknown.LabelManagedBy: "hibernator-cli",
					},
				},
			},
			want: Info{
				Source:   SourceNaked,
				Tool:     "hibernator-cli",
				Editable: true,
				Reason:   "naked resource (managed-by=hibernator-cli) without GitOps markers; editable",
			},
		},
		{
			name: "unlabeled kubectl resource is naked and editable",
			obj: &hibernatorv1alpha1.HibernatePlan{
				ObjectMeta: metav1.ObjectMeta{Name: "manual-plan"},
			},
			want: Info{
				Source:   SourceNaked,
				Editable: true,
				Reason:   "naked resource without GitOps markers; editable",
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, Classify(tc.obj))
		})
	}
}

func TestIsGitOpsMarker(t *testing.T) {
	// Every key Classify reads as a GitOps signal must be recognised, otherwise
	// the API would let a caller forge or strip GitOps ownership.
	for _, key := range []string{
		labelArgoCDInstance,
		annotationArgoCDTracking,
		fluxKustomizeNameKey,
		fluxKustomizeNamespaceKey,
		fluxHelmNameKey,
		fluxHelmNamespaceKey,
	} {
		assert.True(t, IsGitOpsMarker(key), key)
	}

	for _, key := range []string{
		wellknown.LabelManagedBy,
		wellknown.LabelPartOf,
		wellknown.AnnotationOverrideAction,
		"team",
		"",
	} {
		assert.False(t, IsGitOpsMarker(key), key)
	}
}
