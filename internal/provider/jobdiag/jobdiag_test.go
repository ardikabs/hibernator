/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package jobdiag

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func newFakeReader(t *testing.T, objs ...client.Object) client.Reader {
	t.Helper()
	scheme := runtime.NewScheme()
	require.NoError(t, clientgoscheme.AddToScheme(scheme))
	return fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).Build()
}

func makeJob(name string, uid types.UID, created time.Time, startTime *time.Time) *batchv1.Job {
	job := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:              name,
			Namespace:         "default",
			UID:               uid,
			CreationTimestamp: metav1.NewTime(created),
		},
		Spec: batchv1.JobSpec{
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{
					Labels: map[string]string{
						"app": "runner",
					},
				},
			},
		},
	}
	if startTime != nil {
		st := metav1.NewTime(*startTime)
		job.Status.StartTime = &st
	}
	return job
}

func makeOwnedPod(job *batchv1.Job, name string, created time.Time, status corev1.PodStatus) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:              name,
			Namespace:         job.Namespace,
			Labels:            job.Spec.Template.Labels,
			CreationTimestamp: metav1.NewTime(created),
			OwnerReferences: []metav1.OwnerReference{
				{
					APIVersion: "batch/v1",
					Kind:       "Job",
					Name:       job.Name,
					UID:        job.UID,
				},
			},
		},
		Status: status,
	}
}

func TestListJobPods_FiltersByOwnerAndSortsNewestFirst(t *testing.T) {
	base := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	job := makeJob("runner-job-1", "uid-job-1", base, nil)

	podOld := makeOwnedPod(job, "pod-old", base.Add(1*time.Minute), corev1.PodStatus{Phase: corev1.PodFailed})
	podNew := makeOwnedPod(job, "pod-new", base.Add(3*time.Minute), corev1.PodStatus{Phase: corev1.PodPending})

	// Same labels, different owner Job name
	otherJobPod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "pod-other-job",
			Namespace:         "default",
			Labels:            job.Spec.Template.Labels,
			CreationTimestamp: metav1.NewTime(base.Add(5 * time.Minute)),
			OwnerReferences: []metav1.OwnerReference{
				{Kind: "Job", Name: "runner-job-other", UID: "uid-other"},
			},
		},
	}

	// Same owner name, mismatched UID
	mismatchedUIDPod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "pod-mismatched-uid",
			Namespace:         "default",
			Labels:            job.Spec.Template.Labels,
			CreationTimestamp: metav1.NewTime(base.Add(6 * time.Minute)),
			OwnerReferences: []metav1.OwnerReference{
				{Kind: "Job", Name: job.Name, UID: "uid-different"},
			},
		},
	}

	// Unowned pod with same labels
	unownedPod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "pod-unowned",
			Namespace:         "default",
			Labels:            job.Spec.Template.Labels,
			CreationTimestamp: metav1.NewTime(base.Add(7 * time.Minute)),
		},
	}

	reader := newFakeReader(t, podOld, podNew, otherJobPod, mismatchedUIDPod, unownedPod)
	pods, err := ListJobPods(context.Background(), reader, job)
	require.NoError(t, err)
	require.Len(t, pods, 2)
	assert.Equal(t, "pod-new", pods[0].Name)
	assert.Equal(t, "pod-old", pods[1].Name)
}

func TestInspectStartup_ZeroPods(t *testing.T) {
	created := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	started := created.Add(5 * time.Second)

	t.Run("uses Job StartTime when present", func(t *testing.T) {
		job := makeJob("job-0", "uid-0", created, &started)
		reader := newFakeReader(t)

		st, err := InspectStartup(context.Background(), reader, job)
		require.NoError(t, err)
		assert.False(t, st.Started)
		assert.True(t, st.Since.Equal(started))
		assert.Equal(t, "PodCreationPending", st.Reason)
		assert.Equal(t, "PodCreationPending: waiting for Kubernetes Job controller to create runner pod", st.Diagnostic())
	})

	t.Run("falls back to Job CreationTimestamp when StartTime is nil", func(t *testing.T) {
		job := makeJob("job-0", "uid-0", created, nil)
		reader := newFakeReader(t)

		st, err := InspectStartup(context.Background(), reader, job)
		require.NoError(t, err)
		assert.False(t, st.Started)
		assert.True(t, st.Since.Equal(created))
		assert.Equal(t, "PodCreationPending", st.Reason)
	})
}

func TestInspectStartup_DiagnosticPriority(t *testing.T) {
	base := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	podCreated := base.Add(10 * time.Second)
	job := makeJob("job-1", "uid-1", base, &base)

	tests := []struct {
		name     string
		status   corev1.PodStatus
		wantDiag string
	}{
		{
			name: "init container waiting takes highest priority",
			status: corev1.PodStatus{
				Phase: corev1.PodPending,
				InitContainerStatuses: []corev1.ContainerStatus{{
					Name: "init",
					State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{
						Reason:  "CreateContainerConfigError",
						Message: "secret missing",
					}},
				}},
				ContainerStatuses: []corev1.ContainerStatus{{
					Name: "runner",
					State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{
						Reason: "PodInitializing",
					}},
				}},
			},
			wantDiag: "CreateContainerConfigError: secret missing",
		},
		{
			name: "container waiting ContainerCreating",
			status: corev1.PodStatus{
				Phase: corev1.PodPending,
				ContainerStatuses: []corev1.ContainerStatus{{
					Name: "runner",
					State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{
						Reason: "ContainerCreating",
					}},
				}},
			},
			wantDiag: "ContainerCreating",
		},
		{
			name: "container waiting ImagePullBackOff with message",
			status: corev1.PodStatus{
				Phase: corev1.PodPending,
				ContainerStatuses: []corev1.ContainerStatus{{
					Name: "runner",
					State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{
						Reason:  "ImagePullBackOff",
						Message: "Back-off pulling image ghcr.io/bad:tag",
					}},
				}},
			},
			wantDiag: "ImagePullBackOff: Back-off pulling image ghcr.io/bad:tag",
		},
		{
			name: "PodScheduled False Unschedulable",
			status: corev1.PodStatus{
				Phase: corev1.PodPending,
				Conditions: []corev1.PodCondition{{
					Type:    corev1.PodScheduled,
					Status:  corev1.ConditionFalse,
					Reason:  "Unschedulable",
					Message: "0/3 nodes are available: insufficient cpu",
				}},
			},
			wantDiag: "Unschedulable: 0/3 nodes are available: insufficient cpu",
		},
		{
			name: "Pod Status Reason and Message",
			status: corev1.PodStatus{
				Phase:   corev1.PodPending,
				Reason:  "NodeAffinity",
				Message: "pod rejected by node affinity",
			},
			wantDiag: "NodeAffinity: pod rejected by node affinity",
		},
		{
			name: "default pending fallback",
			status: corev1.PodStatus{
				Phase: corev1.PodPending,
			},
			wantDiag: "Pending: waiting for runner pod to start",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			pod := makeOwnedPod(job, "pod-1", podCreated, tc.status)
			reader := newFakeReader(t, pod)

			st, err := InspectStartup(context.Background(), reader, job)
			require.NoError(t, err)
			assert.False(t, st.Started)
			assert.True(t, st.Since.Equal(podCreated))
			assert.Equal(t, tc.wantDiag, st.Diagnostic())
		})
	}
}

func TestInspectStartup_StartedStates(t *testing.T) {
	base := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	job := makeJob("job-1", "uid-1", base, &base)

	tests := []struct {
		name   string
		status corev1.PodStatus
	}{
		{name: "phase Running", status: corev1.PodStatus{Phase: corev1.PodRunning}},
		{name: "phase Succeeded", status: corev1.PodStatus{Phase: corev1.PodSucceeded}},
		{name: "phase Failed", status: corev1.PodStatus{Phase: corev1.PodFailed}},
		{
			name: "container running while phase still Pending",
			status: corev1.PodStatus{
				Phase: corev1.PodPending,
				ContainerStatuses: []corev1.ContainerStatus{{
					Name:  "runner",
					State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}},
				}},
			},
		},
		{
			name: "container terminated while phase still Pending",
			status: corev1.PodStatus{
				Phase: corev1.PodPending,
				ContainerStatuses: []corev1.ContainerStatus{{
					Name:  "runner",
					State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 1}},
				}},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			pod := makeOwnedPod(job, "pod-1", base.Add(time.Second), tc.status)
			reader := newFakeReader(t, pod)

			st, err := InspectStartup(context.Background(), reader, job)
			require.NoError(t, err)
			assert.True(t, st.Started)
		})
	}
}

func TestInspectStartup_MultiPodBackoffUsesNewestPod(t *testing.T) {
	base := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	job := makeJob("job-backoff", "uid-backoff", base, &base)

	// Pod #1 failed earlier
	pod1 := makeOwnedPod(job, "pod-attempt-1", base.Add(5*time.Second), corev1.PodStatus{
		Phase: corev1.PodFailed,
		ContainerStatuses: []corev1.ContainerStatus{{
			Name:  "runner",
			State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 1, Reason: "Error"}},
		}},
	})
	// Pod #2 is fresh and currently in ContainerCreating
	pod2Created := base.Add(6 * time.Minute)
	pod2 := makeOwnedPod(job, "pod-attempt-2", pod2Created, corev1.PodStatus{
		Phase: corev1.PodPending,
		ContainerStatuses: []corev1.ContainerStatus{{
			Name:  "runner",
			State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ContainerCreating"}},
		}},
	})

	reader := newFakeReader(t, pod1, pod2)
	st, err := InspectStartup(context.Background(), reader, job)
	require.NoError(t, err)
	assert.False(t, st.Started, "must inspect newest pod, not older failed pod")
	assert.True(t, st.Since.Equal(pod2Created), "Since must come from newest pod CreationTimestamp")
	assert.Equal(t, "ContainerCreating", st.Diagnostic())
}

func TestTerminationMessage_PriorityOrder(t *testing.T) {
	base := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)

	t.Run("prefers /dev/termination-log over pod and job diagnostics", func(t *testing.T) {
		job := makeJob("job-1", "uid-1", base, &base)
		job.Status.Conditions = []batchv1.JobCondition{{
			Type:    batchv1.JobFailed,
			Status:  corev1.ConditionTrue,
			Reason:  "BackoffLimitExceeded",
			Message: "Job has reached the specified backoff limit",
		}}
		pod := makeOwnedPod(job, "pod-1", base.Add(time.Second), corev1.PodStatus{
			Phase: corev1.PodFailed,
			ContainerStatuses: []corev1.ContainerStatus{{
				Name: "runner",
				State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
					ExitCode: 1,
					Reason:   "Error",
					Message:  "RDS stop failed: AccessDenied",
				}},
			}},
		})
		reader := newFakeReader(t, pod)
		assert.Equal(t, "RDS stop failed: AccessDenied", TerminationMessage(context.Background(), reader, job))
	})

	t.Run("uses LastTerminationState.Terminated.Message when current state has no message", func(t *testing.T) {
		job := makeJob("job-1", "uid-1", base, &base)
		pod := makeOwnedPod(job, "pod-1", base.Add(time.Second), corev1.PodStatus{
			ContainerStatuses: []corev1.ContainerStatus{{
				Name: "runner",
				LastTerminationState: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
					Message: "last crash detail",
				}},
			}},
		})
		reader := newFakeReader(t, pod)
		assert.Equal(t, "last crash detail", TerminationMessage(context.Background(), reader, job))
	})

	t.Run("falls back to OOMKilled Terminated.Reason skipping Completed init container", func(t *testing.T) {
		job := makeJob("job-1", "uid-1", base, &base)
		job.Status.Conditions = []batchv1.JobCondition{{
			Type:   batchv1.JobFailed,
			Status: corev1.ConditionTrue,
			Reason: "BackoffLimitExceeded",
		}}
		pod := makeOwnedPod(job, "pod-1", base.Add(time.Second), corev1.PodStatus{
			Phase: corev1.PodFailed,
			InitContainerStatuses: []corev1.ContainerStatus{{
				Name: "init",
				State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
					ExitCode: 0,
					Reason:   "Completed",
				}},
			}},
			ContainerStatuses: []corev1.ContainerStatus{{
				Name: "runner",
				State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
					ExitCode: 137,
					Reason:   "OOMKilled",
				}},
			}},
		})
		reader := newFakeReader(t, pod)
		assert.Equal(t, "OOMKilled (exit code 137)", TerminationMessage(context.Background(), reader, job))
	})

	t.Run("falls back to container waiting reason when pod never started", func(t *testing.T) {
		job := makeJob("job-1", "uid-1", base, &base)
		job.Status.Conditions = []batchv1.JobCondition{{
			Type:    batchv1.JobFailed,
			Status:  corev1.ConditionTrue,
			Reason:  "DeadlineExceeded",
			Message: "Job was active longer than specified deadline",
		}}
		pod := makeOwnedPod(job, "pod-1", base.Add(time.Second), corev1.PodStatus{
			Phase: corev1.PodPending,
			ContainerStatuses: []corev1.ContainerStatus{{
				Name: "runner",
				State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{
					Reason:  "ImagePullBackOff",
					Message: "Back-off pulling image",
				}},
			}},
		})
		reader := newFakeReader(t, pod)
		assert.Equal(t, "ImagePullBackOff: Back-off pulling image", TerminationMessage(context.Background(), reader, job))
	})

	t.Run("falls back to PodScheduled=False condition", func(t *testing.T) {
		job := makeJob("job-1", "uid-1", base, &base)
		job.Status.Conditions = []batchv1.JobCondition{{
			Type:    batchv1.JobFailed,
			Status:  corev1.ConditionTrue,
			Reason:  "DeadlineExceeded",
			Message: "Job was active longer than specified deadline",
		}}
		pod := makeOwnedPod(job, "pod-1", base.Add(time.Second), corev1.PodStatus{
			Phase: corev1.PodPending,
			Conditions: []corev1.PodCondition{{
				Type:    corev1.PodScheduled,
				Status:  corev1.ConditionFalse,
				Reason:  "Unschedulable",
				Message: "0/2 nodes available",
			}},
		})
		reader := newFakeReader(t, pod)
		assert.Equal(t, "Unschedulable: 0/2 nodes available", TerminationMessage(context.Background(), reader, job))
	})

	t.Run("falls back to Job Failed condition DeadlineExceeded when pod is gone", func(t *testing.T) {
		job := makeJob("job-1", "uid-1", base, &base)
		job.Status.Conditions = []batchv1.JobCondition{{
			Type:    batchv1.JobFailed,
			Status:  corev1.ConditionTrue,
			Reason:  "DeadlineExceeded",
			Message: "Job was active longer than specified deadline",
		}}
		reader := newFakeReader(t)
		assert.Equal(t, "DeadlineExceeded: Job was active longer than specified deadline", TerminationMessage(context.Background(), reader, job))
	})

	t.Run("JobComplete with empty termination log returns empty string", func(t *testing.T) {
		job := makeJob("job-1", "uid-1", base, &base)
		job.Status.Conditions = []batchv1.JobCondition{{
			Type:   batchv1.JobComplete,
			Status: corev1.ConditionTrue,
		}}
		pod := makeOwnedPod(job, "pod-1", base.Add(time.Second), corev1.PodStatus{
			Phase: corev1.PodSucceeded,
			ContainerStatuses: []corev1.ContainerStatus{{
				Name: "runner",
				State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
					ExitCode: 0,
					Reason:   "Completed",
				}},
			}},
		})
		reader := newFakeReader(t, pod)
		assert.Empty(t, TerminationMessage(context.Background(), reader, job))
	})

	t.Run("DeadlineExceeded beats generic Error exit 137/143 from SIGTERM/SIGKILL", func(t *testing.T) {
		for _, code := range []int32{137, 143} {
			job := makeJob("job-deadline", "uid-deadline", base, &base)
			job.Status.Conditions = []batchv1.JobCondition{{
				Type:    batchv1.JobFailed,
				Status:  corev1.ConditionTrue,
				Reason:  "DeadlineExceeded",
				Message: "Job was active longer than specified deadline",
			}}
			pod := makeOwnedPod(job, "pod-1", base.Add(time.Second), corev1.PodStatus{
				Phase: corev1.PodFailed,
				ContainerStatuses: []corev1.ContainerStatus{{
					Name: "runner",
					State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
						ExitCode: code,
						Reason:   "Error",
					}},
				}},
			})
			reader := newFakeReader(t, pod)
			assert.Equal(t, "DeadlineExceeded: Job was active longer than specified deadline",
				TerminationMessage(context.Background(), reader, job))
		}
	})

	t.Run("DeadlineExceeded still yields to specific OOMKilled cause", func(t *testing.T) {
		job := makeJob("job-oom-deadline", "uid-oom-deadline", base, &base)
		job.Status.Conditions = []batchv1.JobCondition{{
			Type:    batchv1.JobFailed,
			Status:  corev1.ConditionTrue,
			Reason:  "DeadlineExceeded",
			Message: "Job was active longer than specified deadline",
		}}
		pod := makeOwnedPod(job, "pod-1", base.Add(time.Second), corev1.PodStatus{
			Phase: corev1.PodFailed,
			ContainerStatuses: []corev1.ContainerStatus{{
				Name: "runner",
				State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
					ExitCode: 137,
					Reason:   "OOMKilled",
				}},
			}},
		})
		reader := newFakeReader(t, pod)
		assert.Equal(t, "OOMKilled (exit code 137)", TerminationMessage(context.Background(), reader, job))
	})

	t.Run("BackoffLimitExceeded still surfaces generic Error exit code when no termination log", func(t *testing.T) {
		job := makeJob("job-backoff", "uid-backoff", base, &base)
		job.Status.Conditions = []batchv1.JobCondition{{
			Type:    batchv1.JobFailed,
			Status:  corev1.ConditionTrue,
			Reason:  "BackoffLimitExceeded",
			Message: "Job has reached the specified backoff limit",
		}}
		pod := makeOwnedPod(job, "pod-1", base.Add(time.Second), corev1.PodStatus{
			Phase: corev1.PodFailed,
			ContainerStatuses: []corev1.ContainerStatus{{
				Name: "runner",
				State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
					ExitCode: 1,
					Reason:   "Error",
				}},
			}},
		})
		reader := newFakeReader(t, pod)
		assert.Equal(t, "Error (exit code 1)", TerminationMessage(context.Background(), reader, job))
	})
}

func TestInspectStartup_SidecarContainers(t *testing.T) {
	base := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	podCreated := base.Add(5 * time.Second)
	job := makeJob("job-sidecar", "uid-sidecar", base, &base)

	t.Run("running istio-proxy sidecar with PodRunning does not mask runner ImagePullBackOff", func(t *testing.T) {
		pod := makeOwnedPod(job, "pod-sidecar-1", podCreated, corev1.PodStatus{
			Phase: corev1.PodRunning,
			ContainerStatuses: []corev1.ContainerStatus{
				{
					Name:  "istio-proxy",
					State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}},
				},
				{
					Name: "runner",
					State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{
						Reason:  "ImagePullBackOff",
						Message: "Back-off pulling image ghcr.io/bad:tag",
					}},
				},
			},
		})
		reader := newFakeReader(t, pod)
		st, err := InspectStartup(context.Background(), reader, job)
		require.NoError(t, err)
		assert.False(t, st.Started)
		assert.True(t, st.Since.Equal(podCreated))
		assert.Equal(t, "ImagePullBackOff: Back-off pulling image ghcr.io/bad:tag", st.Diagnostic())
	})

	t.Run("running istio-proxy sidecar does not mask runner ContainerCreating", func(t *testing.T) {
		pod := makeOwnedPod(job, "pod-sidecar-2", podCreated, corev1.PodStatus{
			Phase: corev1.PodRunning,
			ContainerStatuses: []corev1.ContainerStatus{
				{
					Name:  "istio-proxy",
					State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}},
				},
				{
					Name: "runner",
					State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{
						Reason: "ContainerCreating",
					}},
				},
			},
		})
		reader := newFakeReader(t, pod)
		st, err := InspectStartup(context.Background(), reader, job)
		require.NoError(t, err)
		assert.False(t, st.Started)
		assert.Equal(t, "ContainerCreating", st.Diagnostic())
	})

	t.Run("both istio-proxy and runner running reports Started", func(t *testing.T) {
		pod := makeOwnedPod(job, "pod-sidecar-3", podCreated, corev1.PodStatus{
			Phase: corev1.PodRunning,
			ContainerStatuses: []corev1.ContainerStatus{
				{
					Name:  "istio-proxy",
					State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}},
				},
				{
					Name:  "runner",
					State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}},
				},
			},
		})
		reader := newFakeReader(t, pod)
		st, err := InspectStartup(context.Background(), reader, job)
		require.NoError(t, err)
		assert.True(t, st.Started)
	})

	t.Run("sidecar waiting does not shadow runner waiting diagnostic", func(t *testing.T) {
		pod := makeOwnedPod(job, "pod-sidecar-4", podCreated, corev1.PodStatus{
			Phase: corev1.PodPending,
			ContainerStatuses: []corev1.ContainerStatus{
				{
					Name: "envoy",
					State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{
						Reason: "ContainerCreating",
					}},
				},
				{
					Name: "runner",
					State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{
						Reason:  "ImagePullBackOff",
						Message: "runner image not found",
					}},
				},
			},
		})
		reader := newFakeReader(t, pod)
		st, err := InspectStartup(context.Background(), reader, job)
		require.NoError(t, err)
		assert.False(t, st.Started)
		assert.Equal(t, "ImagePullBackOff: runner image not found", st.Diagnostic())
	})
}

func TestTerminationMessage_SidecarContainers(t *testing.T) {
	base := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)

	t.Run("runner JSON termination log beats istio-proxy non-empty message", func(t *testing.T) {
		job := makeJob("job-sc-1", "uid-sc-1", base, &base)
		job.Status.Conditions = []batchv1.JobCondition{{
			Type:   batchv1.JobComplete,
			Status: corev1.ConditionTrue,
		}}
		wantJSON := `{"ready":true,"message":"authenticated","accessVerified":true}`
		pod := makeOwnedPod(job, "pod-sc-1", base.Add(time.Second), corev1.PodStatus{
			Phase: corev1.PodSucceeded,
			ContainerStatuses: []corev1.ContainerStatus{
				{
					Name: "istio-proxy",
					State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
						ExitCode: 137,
						Reason:   "Error",
						Message:  "envoy shutdown on SIGKILL",
					}},
				},
				{
					Name: "runner",
					State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
						ExitCode: 0,
						Reason:   "Completed",
						Message:  wantJSON,
					}},
				},
			},
		})
		reader := newFakeReader(t, pod)
		assert.Equal(t, wantJSON, TerminationMessage(context.Background(), reader, job))
	})

	t.Run("runner OOMKilled beats istio-proxy non-empty message and exit 137", func(t *testing.T) {
		job := makeJob("job-sc-2", "uid-sc-2", base, &base)
		job.Status.Conditions = []batchv1.JobCondition{{
			Type:   batchv1.JobFailed,
			Status: corev1.ConditionTrue,
			Reason: "BackoffLimitExceeded",
		}}
		pod := makeOwnedPod(job, "pod-sc-2", base.Add(time.Second), corev1.PodStatus{
			Phase: corev1.PodFailed,
			ContainerStatuses: []corev1.ContainerStatus{
				{
					Name: "istio-proxy",
					State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
						ExitCode: 137,
						Reason:   "Error",
						Message:  "proxy terminated",
					}},
				},
				{
					Name: "runner",
					State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
						ExitCode: 137,
						Reason:   "OOMKilled",
					}},
				},
			},
		})
		reader := newFakeReader(t, pod)
		assert.Equal(t, "OOMKilled (exit code 137)", TerminationMessage(context.Background(), reader, job))
	})

	t.Run("JobComplete with empty runner log ignores istio-proxy message", func(t *testing.T) {
		job := makeJob("job-sc-3", "uid-sc-3", base, &base)
		job.Status.Conditions = []batchv1.JobCondition{{
			Type:   batchv1.JobComplete,
			Status: corev1.ConditionTrue,
		}}
		pod := makeOwnedPod(job, "pod-sc-3", base.Add(time.Second), corev1.PodStatus{
			Phase: corev1.PodSucceeded,
			ContainerStatuses: []corev1.ContainerStatus{
				{
					Name: "istio-proxy",
					State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
						ExitCode: 137,
						Message:  "proxy terminated",
					}},
				},
				{
					Name: "runner",
					State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
						ExitCode: 0,
						Reason:   "Completed",
					}},
				},
			},
		})
		reader := newFakeReader(t, pod)
		assert.Empty(t, TerminationMessage(context.Background(), reader, job))
	})
}
