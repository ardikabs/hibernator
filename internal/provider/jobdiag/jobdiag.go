/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package jobdiag

import (
	"context"
	"fmt"
	"sort"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// RunnerContainerName is the name of the primary runner container inside
// Hibernator execution and connector probe Jobs. When present alongside
// injected sidecars (e.g. istio-proxy, envoy, linkerd-proxy), diagnostics and
// startup detection inspect this container first.
const RunnerContainerName = "runner"

// StartupStatus describes whether a Job's newest Pod has started running and,
// if not, when startup waiting began along with a deterministic diagnostic.
type StartupStatus struct {
	// Started is true once the newest owned Pod has moved past startup
	// (Pod phase Running/Succeeded/Failed, or a container is Running/Terminated
	// with no init container waiting).
	Started bool
	// Since is the anchor timestamp used to evaluate startup timeout:
	// the newest Pod's CreationTimestamp, or the Job's StartTime/CreationTimestamp
	// when no Pod has been created yet.
	Since time.Time
	// Reason is a short machine-readable Kubernetes reason (e.g., ContainerCreating,
	// ImagePullBackOff, Unschedulable, PodCreationPending).
	Reason string
	// Message provides optional detail for Reason.
	Message string
}

// Diagnostic returns a deterministic summary string without ticking timestamps
// or elapsed durations so callers can use it safely in status deduplication.
func (s StartupStatus) Diagnostic() string {
	if formatted := formatReasonMessage(s.Reason, s.Message); formatted != "" {
		return formatted
	}
	return "Pending: waiting for runner pod to start"
}

// ListJobPods lists Pods owned by job using reader (typically an uncached APIReader),
// filtering strictly by OwnerReferences and sorting newest-first by CreationTimestamp.
func ListJobPods(ctx context.Context, reader client.Reader, job *batchv1.Job) ([]corev1.Pod, error) {
	if reader == nil || job == nil {
		return nil, nil
	}

	var podList corev1.PodList
	if err := reader.List(ctx, &podList,
		client.InNamespace(job.Namespace),
		client.MatchingLabels(job.Spec.Template.Labels),
	); err != nil {
		return nil, err
	}

	owned := make([]corev1.Pod, 0, len(podList.Items))
	for _, pod := range podList.Items {
		if isOwnedByJob(&pod, job) {
			owned = append(owned, pod)
		}
	}

	sort.SliceStable(owned, func(i, j int) bool {
		if owned[i].CreationTimestamp.Equal(&owned[j].CreationTimestamp) {
			return owned[i].Name > owned[j].Name
		}
		return owned[j].CreationTimestamp.Before(&owned[i].CreationTimestamp)
	})

	return owned, nil
}

// InspectStartup inspects the newest owned Pod of job to determine whether
// container startup has completed or is still blocked.
func InspectStartup(ctx context.Context, reader client.Reader, job *batchv1.Job) (StartupStatus, error) {
	pods, err := ListJobPods(ctx, reader, job)
	if err != nil {
		return StartupStatus{}, err
	}

	if len(pods) == 0 {
		return StartupStatus{
			Started: false,
			Since:   jobAnchorTime(job),
			Reason:  "PodCreationPending",
			Message: "waiting for Kubernetes Job controller to create runner pod",
		}, nil
	}

	// Always inspect the newest owned Pod so an older Failed Pod from a prior
	// BackoffLimit attempt never masks or short-circuits the current attempt.
	newest := &pods[0]
	if isPodStarted(newest) {
		return StartupStatus{Started: true}, nil
	}

	since := newest.CreationTimestamp.Time
	if since.IsZero() {
		since = jobAnchorTime(job)
	}

	reason, msg := extractPendingDiagnostic(newest)
	return StartupStatus{
		Started: false,
		Since:   since,
		Reason:  reason,
		Message: msg,
	}, nil
}

// TerminationMessage extracts the best diagnostic message for a finished Job.
//
// Priority order:
//  1. ContainerStatuses[*].State.Terminated.Message or LastTerminationState.Terminated.Message
//     (preserves /dev/termination-log written by the runner, inspecting the "runner"
//     container first so sidecars cannot shadow it).
//  2. (Non-complete Jobs only) InitContainerStatuses / ContainerStatuses waiting
//     reason+message or non-completed Terminated.Reason (e.g., OOMKilled). For
//     DeadlineExceeded Jobs, generic Terminated.Reason=="Error" (from K8s SIGTERM/SIGKILL)
//     is deferred in favor of the Job's DeadlineExceeded condition.
//  3. (Non-complete Jobs only) Pod.Status.Conditions (PodScheduled=False) or
//     Pod.Status.Reason/Message.
//  4. (Non-complete Jobs only) Job Failed condition Reason: Message (e.g.,
//     DeadlineExceeded: Job was active longer than specified deadline).
func TerminationMessage(ctx context.Context, reader client.Reader, job *batchv1.Job) string {
	if job == nil {
		return ""
	}

	pods, err := ListJobPods(ctx, reader, job)
	if err == nil {
		// Priority 1: explicit /dev/termination-log message, inspecting "runner" first.
		if msg := extractTerminationLog(pods); msg != "" {
			return msg
		}
	}

	// For Jobs that succeeded (JobComplete=True), do not synthesize failure fallbacks
	// when /dev/termination-log is empty.
	if hasJobConditionTrue(job, batchv1.JobComplete) && !hasJobConditionTrue(job, batchv1.JobFailed) {
		return ""
	}

	skipGenericTerminated := isDeadlineExceeded(job)

	if err == nil {
		// Priority 2: container/init-container waiting reason or terminated reason.
		for i := range pods {
			if msg := extractContainerFailureDiagnostic(&pods[i], skipGenericTerminated); msg != "" {
				return msg
			}
		}

		// Priority 3: Pod scheduling condition or Pod status reason/message.
		for i := range pods {
			if msg := extractPodConditionDiagnostic(&pods[i]); msg != "" {
				return msg
			}
		}
	}

	// Priority 4: Job Failed condition Reason/Message (e.g., DeadlineExceeded).
	for _, cond := range job.Status.Conditions {
		if cond.Type == batchv1.JobFailed && cond.Status == corev1.ConditionTrue {
			if msg := formatReasonMessage(cond.Reason, cond.Message); msg != "" {
				return msg
			}
		}
	}

	return ""
}

func isOwnedByJob(pod *corev1.Pod, job *batchv1.Job) bool {
	for _, ref := range pod.OwnerReferences {
		if ref.Kind != "Job" || ref.Name != job.Name {
			continue
		}
		if ref.UID != "" && job.UID != "" && ref.UID != job.UID {
			continue
		}
		return true
	}
	return false
}

func jobAnchorTime(job *batchv1.Job) time.Time {
	if job == nil {
		return time.Time{}
	}
	if job.Status.StartTime != nil && !job.Status.StartTime.IsZero() {
		return job.Status.StartTime.Time
	}
	return job.CreationTimestamp.Time
}

func isPodStarted(pod *corev1.Pod) bool {
	if pod.Status.Phase == corev1.PodSucceeded || pod.Status.Phase == corev1.PodFailed {
		return true
	}

	for _, st := range pod.Status.InitContainerStatuses {
		if st.State.Waiting != nil {
			return false
		}
	}

	if runner, ok := findContainerStatus(pod.Status.ContainerStatuses, RunnerContainerName); ok {
		return runner.State.Running != nil || runner.State.Terminated != nil
	}

	if len(pod.Status.ContainerStatuses) > 0 {
		anyStarted := false
		for _, st := range pod.Status.ContainerStatuses {
			if st.State.Waiting != nil {
				return false
			}
			if st.State.Running != nil || st.State.Terminated != nil {
				anyStarted = true
			}
		}
		return anyStarted
	}

	return pod.Status.Phase == corev1.PodRunning
}

func findContainerStatus(statuses []corev1.ContainerStatus, name string) (corev1.ContainerStatus, bool) {
	for _, st := range statuses {
		if st.Name == name {
			return st, true
		}
	}
	return corev1.ContainerStatus{}, false
}

// orderedContainerStatuses returns statuses with RunnerContainerName moved to
// index 0 when present so sidecar containers (e.g. istio-proxy, envoy,
// linkerd-proxy) never shadow the runner container's diagnostics.
func orderedContainerStatuses(statuses []corev1.ContainerStatus) []corev1.ContainerStatus {
	if len(statuses) <= 1 {
		return statuses
	}
	runnerIdx := -1
	for i := range statuses {
		if statuses[i].Name == RunnerContainerName {
			runnerIdx = i
			break
		}
	}
	if runnerIdx <= 0 {
		return statuses
	}
	ordered := make([]corev1.ContainerStatus, 0, len(statuses))
	ordered = append(ordered, statuses[runnerIdx])
	ordered = append(ordered, statuses[:runnerIdx]...)
	ordered = append(ordered, statuses[runnerIdx+1:]...)
	return ordered
}

func containerTerminationMessage(st corev1.ContainerStatus) string {
	if st.State.Terminated != nil && st.State.Terminated.Message != "" {
		return st.State.Terminated.Message
	}
	if st.LastTerminationState.Terminated != nil && st.LastTerminationState.Terminated.Message != "" {
		return st.LastTerminationState.Terminated.Message
	}
	return ""
}

func extractTerminationLog(pods []corev1.Pod) string {
	hasRunnerContainer := false
	for i := range pods {
		if runner, ok := findContainerStatus(pods[i].Status.ContainerStatuses, RunnerContainerName); ok {
			hasRunnerContainer = true
			if msg := containerTerminationMessage(runner); msg != "" {
				return msg
			}
		}
	}
	if hasRunnerContainer {
		return ""
	}
	for i := range pods {
		for _, st := range pods[i].Status.ContainerStatuses {
			if msg := containerTerminationMessage(st); msg != "" {
				return msg
			}
		}
	}
	return ""
}

func extractPendingDiagnostic(pod *corev1.Pod) (string, string) {
	// 1. InitContainerStatuses waiting
	for _, st := range pod.Status.InitContainerStatuses {
		if w := st.State.Waiting; w != nil && (w.Reason != "" || w.Message != "") {
			return w.Reason, w.Message
		}
	}

	// 2. ContainerStatuses waiting (runner first)
	for _, st := range orderedContainerStatuses(pod.Status.ContainerStatuses) {
		if w := st.State.Waiting; w != nil && (w.Reason != "" || w.Message != "") {
			return w.Reason, w.Message
		}
	}

	// 3. PodScheduled == False condition
	for _, cond := range pod.Status.Conditions {
		if cond.Type == corev1.PodScheduled && cond.Status == corev1.ConditionFalse &&
			(cond.Reason != "" || cond.Message != "") {
			return cond.Reason, cond.Message
		}
	}

	// 4. Pod.Status.Reason / Message
	if pod.Status.Reason != "" || pod.Status.Message != "" {
		return pod.Status.Reason, pod.Status.Message
	}

	// 5. Default fallback
	return "Pending", "waiting for runner pod to start"
}

func isGenericTerminatedError(t *corev1.ContainerStateTerminated) bool {
	return t.Reason == "" || t.Reason == "Error"
}

func isDeadlineExceeded(job *batchv1.Job) bool {
	for _, cond := range job.Status.Conditions {
		if cond.Type == batchv1.JobFailed && cond.Status == corev1.ConditionTrue && cond.Reason == "DeadlineExceeded" {
			return true
		}
	}
	return false
}

func extractContainerFailureDiagnostic(pod *corev1.Pod, skipGenericTerminated bool) string {
	for _, st := range pod.Status.InitContainerStatuses {
		if w := st.State.Waiting; w != nil {
			if msg := formatReasonMessage(w.Reason, w.Message); msg != "" {
				return msg
			}
		}
		if t := st.State.Terminated; t != nil && (t.ExitCode != 0 || (t.Reason != "" && t.Reason != "Completed")) {
			if t.Message != "" {
				return t.Message
			}
			if !skipGenericTerminated || !isGenericTerminatedError(t) {
				if msg := formatTerminatedReason(t); msg != "" {
					return msg
				}
			}
		}
		if t := st.LastTerminationState.Terminated; t != nil && (t.ExitCode != 0 || (t.Reason != "" && t.Reason != "Completed")) {
			if t.Message != "" {
				return t.Message
			}
			if !skipGenericTerminated || !isGenericTerminatedError(t) {
				if msg := formatTerminatedReason(t); msg != "" {
					return msg
				}
			}
		}
	}

	for _, st := range orderedContainerStatuses(pod.Status.ContainerStatuses) {
		if w := st.State.Waiting; w != nil {
			if msg := formatReasonMessage(w.Reason, w.Message); msg != "" {
				return msg
			}
		}
		if t := st.State.Terminated; t != nil && (t.ExitCode != 0 || (t.Reason != "" && t.Reason != "Completed")) {
			if !skipGenericTerminated || !isGenericTerminatedError(t) {
				if msg := formatTerminatedReason(t); msg != "" {
					return msg
				}
			}
		}
		if t := st.LastTerminationState.Terminated; t != nil && (t.ExitCode != 0 || (t.Reason != "" && t.Reason != "Completed")) {
			if !skipGenericTerminated || !isGenericTerminatedError(t) {
				if msg := formatTerminatedReason(t); msg != "" {
					return msg
				}
			}
		}
	}

	return ""
}

func extractPodConditionDiagnostic(pod *corev1.Pod) string {
	for _, cond := range pod.Status.Conditions {
		if cond.Type == corev1.PodScheduled && cond.Status == corev1.ConditionFalse {
			if msg := formatReasonMessage(cond.Reason, cond.Message); msg != "" {
				return msg
			}
		}
	}
	return formatReasonMessage(pod.Status.Reason, pod.Status.Message)
}

func formatReasonMessage(reason, message string) string {
	switch {
	case reason != "" && message != "":
		return fmt.Sprintf("%s: %s", reason, message)
	case reason != "":
		return reason
	case message != "":
		return message
	default:
		return ""
	}
}

func formatTerminatedReason(t *corev1.ContainerStateTerminated) string {
	switch {
	case t.Reason != "" && t.ExitCode != 0:
		return fmt.Sprintf("%s (exit code %d)", t.Reason, t.ExitCode)
	case t.Reason != "":
		return t.Reason
	case t.ExitCode != 0:
		return fmt.Sprintf("exit code %d", t.ExitCode)
	default:
		return ""
	}
}

func hasJobConditionTrue(job *batchv1.Job, condType batchv1.JobConditionType) bool {
	for _, cond := range job.Status.Conditions {
		if cond.Type == condType && cond.Status == corev1.ConditionTrue {
			return true
		}
	}
	return false
}
