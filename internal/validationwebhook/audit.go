/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package validationwebhook

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	admissionv1 "k8s.io/api/admission/v1"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	hibernatorv1alpha1 "github.com/ardikabs/hibernator/api/v1alpha1"
	"github.com/ardikabs/hibernator/internal/audit"
	"github.com/ardikabs/hibernator/internal/wellknown"
)

func (m *muxHandler) recordAudit(req admission.Request, resp admission.Response) {
	if m.auditRecorder == nil {
		return
	}
	if req.DryRun != nil && *req.DryRun {
		return
	}
	if m.controllerSAUsername != "" && req.UserInfo.Username == m.controllerSAUsername {
		return
	}

	outcome := audit.OutcomeAllowed
	var reason string
	if !resp.Allowed {
		outcome = audit.OutcomeDenied
		if resp.Result != nil {
			reason = strings.TrimSpace(resp.Result.Message)
		}
	}

	action, summary := summarizeAdmission(req, resp.Allowed)
	m.auditRecorder.Record(audit.Entry{
		Timestamp:    time.Now().UTC(),
		Source:       audit.SourceKubernetes,
		Outcome:      outcome,
		Actor:        req.UserInfo.Username,
		ActorGroups:  slices.Clone(req.UserInfo.Groups),
		Action:       action,
		ResourceKind: req.Kind.Kind,
		Namespace:    req.Namespace,
		Name:         req.Name,
		Summary:      summary,
		Reason:       reason,
	})
}

func actionPrefixForKind(kind string) string {
	switch kind {
	case "HibernatePlan":
		return "plan"
	case "ScheduleException":
		return "exception"
	case "CloudProvider", "K8SCluster":
		return "connector"
	case "HibernateNotification":
		return "notification"
	default:
		if kind == "" {
			return "resource"
		}
		return strings.ToLower(kind)
	}
}

func formatObjectRef(namespace, name string) string {
	if namespace != "" && name != "" {
		return namespace + "/" + name
	}
	if name != "" {
		return name
	}
	return namespace
}

func extractGenerateName(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	var meta struct {
		Metadata struct {
			GenerateName string `json:"generateName"`
		} `json:"metadata"`
	}
	if err := json.Unmarshal(raw, &meta); err != nil {
		return ""
	}
	return strings.TrimSpace(meta.Metadata.GenerateName)
}

func summarizeAdmission(req admission.Request, allowed bool) (action, summary string) {
	kind := req.Kind.Kind
	prefix := actionPrefixForKind(kind)
	name := req.Name
	if req.Operation == admissionv1.Create && name == "" {
		if genName := extractGenerateName(req.Object.Raw); genName != "" {
			name = genName
		} else {
			name = "<generated>"
		}
	}
	ref := formatObjectRef(req.Namespace, name)

	switch req.Operation {
	case admissionv1.Create:
		action = prefix + ".create"
		if allowed {
			return action, fmt.Sprintf("Created %s %s", kind, ref)
		}
		return action, fmt.Sprintf("Rejected creation of %s %s", kind, ref)

	case admissionv1.Delete:
		action = prefix + ".delete"
		if allowed {
			return action, fmt.Sprintf("Deleted %s %s", kind, ref)
		}
		return action, fmt.Sprintf("Rejected deletion of %s %s", kind, ref)

	case admissionv1.Update:
		if kind == "HibernatePlan" {
			if act, sum, ok := refineHibernatePlanUpdate(req, ref, allowed); ok {
				return act, sum
			}
		}
		action = prefix + ".update"
		if allowed {
			return action, fmt.Sprintf("Updated %s %s", kind, ref)
		}
		return action, fmt.Sprintf("Rejected update of %s %s", kind, ref)

	default:
		op := strings.ToLower(string(req.Operation))
		if op == "" {
			op = "unknown"
		}
		action = prefix + "." + op
		if allowed {
			return action, fmt.Sprintf("%s %s %s", string(req.Operation), kind, ref)
		}
		return action, fmt.Sprintf("Rejected %s of %s %s", op, kind, ref)
	}
}

// refineHibernatePlanUpdate inspects old/new HibernatePlan payloads best-effort
// to surface control operations (suspend, resume, override, restart, retry,
// revert) and concise spec diff summaries. Unmarshal failures fall back cleanly.
func refineHibernatePlanUpdate(req admission.Request, ref string, allowed bool) (action, summary string, ok bool) {
	if len(req.OldObject.Raw) == 0 || len(req.Object.Raw) == 0 {
		return "", "", false
	}

	var oldPlan, newPlan hibernatorv1alpha1.HibernatePlan
	if err := json.Unmarshal(req.OldObject.Raw, &oldPlan); err != nil {
		return "", "", false
	}
	if err := json.Unmarshal(req.Object.Raw, &newPlan); err != nil {
		return "", "", false
	}

	verb := func(allowedMsg, deniedMsg string) string {
		if allowed {
			return allowedMsg
		}
		return deniedMsg
	}

	// spec.suspend toggle
	if !oldPlan.Spec.Suspend && newPlan.Spec.Suspend {
		return "plan.suspend", verb(
			fmt.Sprintf("Suspended HibernatePlan %s (spec.suspend=true)", ref),
			fmt.Sprintf("Rejected suspend of HibernatePlan %s", ref),
		), true
	}
	if oldPlan.Spec.Suspend && !newPlan.Spec.Suspend {
		return "plan.resume", verb(
			fmt.Sprintf("Resumed HibernatePlan %s (spec.suspend=false)", ref),
			fmt.Sprintf("Rejected resume of HibernatePlan %s", ref),
		), true
	}

	// Control annotation transitions
	oldAnn := oldPlan.Annotations
	newAnn := newPlan.Annotations

	if oldAnn[wellknown.AnnotationRevert] != "true" && newAnn[wellknown.AnnotationRevert] == "true" {
		return "plan.revert", verb(
			fmt.Sprintf("Triggered revert on HibernatePlan %s", ref),
			fmt.Sprintf("Rejected revert on HibernatePlan %s", ref),
		), true
	}
	if oldAnn[wellknown.AnnotationRetryNow] != "true" && newAnn[wellknown.AnnotationRetryNow] == "true" {
		return "plan.retry", verb(
			fmt.Sprintf("Triggered retry on HibernatePlan %s", ref),
			fmt.Sprintf("Rejected retry on HibernatePlan %s", ref),
		), true
	}
	if oldAnn[wellknown.AnnotationRestart] != "true" && newAnn[wellknown.AnnotationRestart] == "true" {
		return "plan.restart", verb(
			fmt.Sprintf("Triggered restart on HibernatePlan %s", ref),
			fmt.Sprintf("Rejected restart on HibernatePlan %s", ref),
		), true
	}
	if oldAnn[wellknown.AnnotationOverrideAction] != "true" && newAnn[wellknown.AnnotationOverrideAction] == "true" {
		target := newAnn[wellknown.AnnotationOverridePhaseTarget]
		detail := ""
		if target != "" {
			detail = fmt.Sprintf(" (target=%s)", target)
		}
		return "plan.override", verb(
			fmt.Sprintf("Activated override on HibernatePlan %s%s", ref, detail),
			fmt.Sprintf("Rejected override on HibernatePlan %s%s", ref, detail),
		), true
	}
	if oldAnn[wellknown.AnnotationOverrideAction] == "true" && newAnn[wellknown.AnnotationOverrideAction] != "true" {
		return "plan.cancel-override", verb(
			fmt.Sprintf("Cancelled override on HibernatePlan %s", ref),
			fmt.Sprintf("Rejected cancel-override on HibernatePlan %s", ref),
		), true
	}

	oldUntil := oldAnn[wellknown.AnnotationSuspendUntil]
	newUntil := newAnn[wellknown.AnnotationSuspendUntil]
	if newUntil != "" && newUntil != oldUntil {
		return "plan.suspend", verb(
			fmt.Sprintf("Suspended HibernatePlan %s until %s", ref, newUntil),
			fmt.Sprintf("Rejected suspend of HibernatePlan %s", ref),
		), true
	}
	if oldUntil != "" && newUntil == "" {
		return "plan.resume", verb(
			fmt.Sprintf("Resumed HibernatePlan %s", ref),
			fmt.Sprintf("Rejected resume of HibernatePlan %s", ref),
		), true
	}

	// Concise spec diff summary for regular updates
	var changed []string
	if !reflect.DeepEqual(oldPlan.Spec.Schedule, newPlan.Spec.Schedule) {
		changed = append(changed, "spec.schedule")
	}
	if !reflect.DeepEqual(oldPlan.Spec.Targets, newPlan.Spec.Targets) {
		changed = append(changed, "spec.targets")
	}
	if !reflect.DeepEqual(oldPlan.Spec.Execution, newPlan.Spec.Execution) {
		changed = append(changed, "spec.execution")
	}
	if len(changed) > 0 {
		fields := strings.Join(changed, ", ")
		return "plan.update", verb(
			fmt.Sprintf("Updated %s on HibernatePlan %s", fields, ref),
			fmt.Sprintf("Rejected update of %s on HibernatePlan %s", fields, ref),
		), true
	}

	return "", "", false
}
