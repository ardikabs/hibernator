/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package validationwebhook

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	admissionv1 "k8s.io/api/admission/v1"
	authv1 "k8s.io/api/authentication/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	hibernatorv1alpha1 "github.com/ardikabs/hibernator/api/v1alpha1"
	"github.com/ardikabs/hibernator/internal/audit"
	"github.com/ardikabs/hibernator/internal/wellknown"
)

func newWebhookTestScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	s := runtime.NewScheme()
	require.NoError(t, hibernatorv1alpha1.AddToScheme(s))
	return s
}

func mustRawJSON(t *testing.T, obj any) runtime.RawExtension {
	t.Helper()
	raw, err := json.Marshal(obj)
	require.NoError(t, err)
	return runtime.RawExtension{Raw: raw}
}

func validTestPlan(ns, name string) *hibernatorv1alpha1.HibernatePlan {
	return &hibernatorv1alpha1.HibernatePlan{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name},
		Spec: hibernatorv1alpha1.HibernatePlanSpec{
			Schedule: hibernatorv1alpha1.Schedule{
				Timezone: "UTC",
				OffHours: []hibernatorv1alpha1.OffHourWindow{
					{Start: "20:00", End: "06:00", DaysOfWeek: []string{"MON", "TUE", "WED", "THU", "FRI"}},
				},
			},
			Execution: hibernatorv1alpha1.Execution{
				Strategy: hibernatorv1alpha1.ExecutionStrategy{Type: hibernatorv1alpha1.StrategySequential},
			},
			Targets: []hibernatorv1alpha1.Target{
				{
					Name: "app",
					Type: "noop",
					ConnectorRef: hibernatorv1alpha1.ConnectorRef{
						Kind: "CloudProvider",
						Name: "aws",
					},
				},
			},
		},
	}
}

func validTestException(ns, name, planName string) *hibernatorv1alpha1.ScheduleException {
	now := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
	return &hibernatorv1alpha1.ScheduleException{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name},
		Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
			PlanRef:    hibernatorv1alpha1.PlanReference{Name: planName},
			Type:       hibernatorv1alpha1.ExceptionAwake,
			ValidFrom:  metav1.NewTime(now),
			ValidUntil: metav1.NewTime(now.Add(24 * time.Hour)),
			Windows: []hibernatorv1alpha1.OffHourWindow{
				{Start: "20:00", End: "23:00", DaysOfWeek: []string{"MON"}},
			},
		},
	}
}

func validTestCloudProvider(ns, name string) *hibernatorv1alpha1.CloudProvider {
	return &hibernatorv1alpha1.CloudProvider{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name},
		Spec: hibernatorv1alpha1.CloudProviderSpec{
			Type: hibernatorv1alpha1.CloudProviderAWS,
			AWS: &hibernatorv1alpha1.AWSConfig{
				Region: "us-east-1",
				Auth: hibernatorv1alpha1.AWSAuth{
					ServiceAccount: &hibernatorv1alpha1.ServiceAccountAuth{},
				},
			},
		},
	}
}

func validTestK8SCluster(ns, name string) *hibernatorv1alpha1.K8SCluster {
	return &hibernatorv1alpha1.K8SCluster{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name},
		Spec: hibernatorv1alpha1.K8SClusterSpec{
			ProviderRef: &hibernatorv1alpha1.ProviderRef{Name: "aws"},
			EKS:         &hibernatorv1alpha1.EKSConfig{Name: "prod-eks", Region: "us-east-1"},
		},
	}
}

func validTestNotification(ns, name string) *hibernatorv1alpha1.HibernateNotification {
	return &hibernatorv1alpha1.HibernateNotification{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name},
		Spec: hibernatorv1alpha1.HibernateNotificationSpec{
			Selector: metav1.LabelSelector{MatchLabels: map[string]string{"env": "dev"}},
			OnEvents: []hibernatorv1alpha1.NotificationEvent{hibernatorv1alpha1.EventFailure},
			Sinks: []hibernatorv1alpha1.NotificationSink{
				{Name: "ops-slack", Type: hibernatorv1alpha1.SinkSlack, SecretRef: hibernatorv1alpha1.ObjectKeyReference{Name: "slack-webhook"}},
			},
		},
	}
}

func makeAdmissionRequest(t *testing.T, op admissionv1.Operation, kind, ns, name string, obj, oldObj any, user authv1.UserInfo, dryRun *bool) admission.Request {
	t.Helper()
	req := admission.Request{
		AdmissionRequest: admissionv1.AdmissionRequest{
			Operation: op,
			Kind: metav1.GroupVersionKind{
				Group:   hibernatorv1alpha1.GroupVersion.Group,
				Version: hibernatorv1alpha1.GroupVersion.Version,
				Kind:    kind,
			},
			Namespace: ns,
			Name:      name,
			UserInfo:  user,
			DryRun:    dryRun,
		},
	}
	if obj != nil {
		req.Object = mustRawJSON(t, obj)
	}
	if oldObj != nil {
		req.OldObject = mustRawJSON(t, oldObj)
	}
	return req
}

func TestMuxHandlerAuditAllFiveCRDsCreateUpdateDelete(t *testing.T) {
	s := newWebhookTestScheme(t)
	plan := validTestPlan("team-a", "nightly")
	fc := fake.NewClientBuilder().WithScheme(s).WithObjects(plan).Build()

	store := audit.NewMemoryStore(100)
	recorder := audit.NewAsyncRecorder(store, logr.Discard())
	const controllerSA = "system:serviceaccount:hibernator-system:hibernator-controller"

	mux := newMuxHandler(s, fc, logr.Discard(), WithAuditRecorder(recorder, controllerSA))
	user := authv1.UserInfo{
		Username: "alice@example.com",
		Groups:   []string{"platform-admins", "system:authenticated"},
	}

	cases := []struct {
		kind   string
		name   string
		obj    any
		prefix string
	}{
		{"HibernatePlan", "nightly", validTestPlan("team-a", "nightly"), "plan"},
		{"ScheduleException", "freeze", validTestException("team-a", "freeze", "nightly"), "exception"},
		{"CloudProvider", "aws", validTestCloudProvider("team-a", "aws"), "connector"},
		{"K8SCluster", "eks", validTestK8SCluster("team-a", "eks"), "connector"},
		{"HibernateNotification", "alerts", validTestNotification("team-a", "alerts"), "notification"},
	}

	for _, tc := range cases {
		// CREATE
		resp := mux.Handle(context.Background(), makeAdmissionRequest(t, admissionv1.Create, tc.kind, "team-a", tc.name, tc.obj, nil, user, nil))
		require.True(t, resp.Allowed, "CREATE %s failed: %+v", tc.kind, resp.Result)

		// UPDATE
		resp = mux.Handle(context.Background(), makeAdmissionRequest(t, admissionv1.Update, tc.kind, "team-a", tc.name, tc.obj, tc.obj, user, nil))
		require.True(t, resp.Allowed, "UPDATE %s failed: %+v", tc.kind, resp.Result)

		// DELETE
		resp = mux.Handle(context.Background(), makeAdmissionRequest(t, admissionv1.Delete, tc.kind, "team-a", tc.name, nil, tc.obj, user, nil))
		require.True(t, resp.Allowed, "DELETE %s failed: %+v", tc.kind, resp.Result)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	require.NoError(t, recorder.Close(ctx))

	entries, err := store.List(context.Background())
	require.NoError(t, err)
	require.Len(t, entries, len(cases)*3)

	// Newest-first: last recorded was HibernateNotification delete.
	assert.Equal(t, audit.SourceKubernetes, entries[0].Source)
	assert.Equal(t, audit.OutcomeAllowed, entries[0].Outcome)
	assert.Equal(t, "alice@example.com", entries[0].Actor)
	assert.Equal(t, []string{"platform-admins", "system:authenticated"}, entries[0].ActorGroups)
	assert.Equal(t, "HibernateNotification", entries[0].ResourceKind)
	assert.Equal(t, "notification.delete", entries[0].Action)
	assert.Equal(t, "team-a", entries[0].Namespace)
	assert.Equal(t, "alerts", entries[0].Name)
}

func TestMuxHandlerAuditSkipsDryRunAndControllerSA(t *testing.T) {
	s := newWebhookTestScheme(t)
	fc := fake.NewClientBuilder().WithScheme(s).Build()
	store := audit.NewMemoryStore(50)
	recorder := audit.NewAsyncRecorder(store, logr.Discard())
	const controllerSA = "system:serviceaccount:hibernator-system:hibernator-controller"

	mux := newMuxHandler(s, fc, logr.Discard(), WithAuditRecorder(recorder, controllerSA))
	cluster := validTestK8SCluster("team-a", "eks")

	// DryRun request must be validated (allowed) but NOT audited.
	resp := mux.Handle(context.Background(), makeAdmissionRequest(
		t, admissionv1.Create, "K8SCluster", "team-a", "eks", cluster, nil,
		authv1.UserInfo{Username: "bob@example.com"}, ptr.To(true),
	))
	require.True(t, resp.Allowed)

	// Controller ServiceAccount request must be validated (allowed) but NOT audited.
	resp = mux.Handle(context.Background(), makeAdmissionRequest(
		t, admissionv1.Create, "K8SCluster", "team-a", "eks", cluster, nil,
		authv1.UserInfo{Username: controllerSA}, ptr.To(false),
	))
	require.True(t, resp.Allowed)

	// External GitOps SA request MUST be audited.
	resp = mux.Handle(context.Background(), makeAdmissionRequest(
		t, admissionv1.Create, "K8SCluster", "team-a", "eks", cluster, nil,
		authv1.UserInfo{Username: "system:serviceaccount:argocd:argocd-application-controller"}, nil,
	))
	require.True(t, resp.Allowed)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	require.NoError(t, recorder.Close(ctx))

	entries, err := store.List(context.Background())
	require.NoError(t, err)
	require.Len(t, entries, 1)
	assert.Equal(t, "system:serviceaccount:argocd:argocd-application-controller", entries[0].Actor)
	assert.Equal(t, "connector.create", entries[0].Action)
}

func TestMuxHandlerAuditRecordsDeniedAdmission(t *testing.T) {
	s := newWebhookTestScheme(t)
	fc := fake.NewClientBuilder().WithScheme(s).Build()
	store := audit.NewMemoryStore(50)
	recorder := audit.NewAsyncRecorder(store, logr.Discard())
	mux := newMuxHandler(s, fc, logr.Discard(), WithAuditRecorder(recorder, ""))

	// Invalid CloudProvider: AWS type without spec.aws -> denied by validator.
	badCP := &hibernatorv1alpha1.CloudProvider{
		ObjectMeta: metav1.ObjectMeta{Namespace: "team-a", Name: "bad-aws"},
		Spec:       hibernatorv1alpha1.CloudProviderSpec{Type: hibernatorv1alpha1.CloudProviderAWS},
	}
	resp := mux.Handle(context.Background(), makeAdmissionRequest(
		t, admissionv1.Create, "CloudProvider", "team-a", "bad-aws", badCP, nil,
		authv1.UserInfo{Username: "dev@example.com"}, nil,
	))
	require.False(t, resp.Allowed)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	require.NoError(t, recorder.Close(ctx))

	entries, err := store.List(context.Background())
	require.NoError(t, err)
	require.Len(t, entries, 1)
	assert.Equal(t, audit.OutcomeDenied, entries[0].Outcome)
	assert.Equal(t, audit.SourceKubernetes, entries[0].Source)
	assert.Equal(t, "dev@example.com", entries[0].Actor)
	assert.Equal(t, "connector.create", entries[0].Action)
	assert.Equal(t, "CloudProvider", entries[0].ResourceKind)
	assert.Contains(t, entries[0].Reason, "spec.aws")
}

func TestMuxHandlerAuditRefinedHibernatePlanActions(t *testing.T) {
	s := newWebhookTestScheme(t)
	fc := fake.NewClientBuilder().WithScheme(s).Build()

	tests := []struct {
		name       string
		mutateOld  func(*hibernatorv1alpha1.HibernatePlan)
		mutateNew  func(*hibernatorv1alpha1.HibernatePlan)
		wantAction string
		wantAllow  bool
	}{
		{
			name:       "spec.suspend true -> plan.suspend",
			mutateNew:  func(p *hibernatorv1alpha1.HibernatePlan) { p.Spec.Suspend = true },
			wantAction: "plan.suspend",
			wantAllow:  true,
		},
		{
			name:       "spec.suspend false -> plan.resume",
			mutateOld:  func(p *hibernatorv1alpha1.HibernatePlan) { p.Spec.Suspend = true },
			wantAction: "plan.resume",
			wantAllow:  true,
		},
		{
			name: "suspend-until annotation -> plan.suspend",
			mutateNew: func(p *hibernatorv1alpha1.HibernatePlan) {
				p.Annotations = map[string]string{wellknown.AnnotationSuspendUntil: "2027-01-01T00:00:00Z"}
			},
			wantAction: "plan.suspend",
			wantAllow:  true,
		},
		{
			name: "remove suspend-until annotation -> plan.resume",
			mutateOld: func(p *hibernatorv1alpha1.HibernatePlan) {
				p.Annotations = map[string]string{wellknown.AnnotationSuspendUntil: "2027-01-01T00:00:00Z"}
			},
			wantAction: "plan.resume",
			wantAllow:  true,
		},
		{
			name: "override annotation -> plan.override",
			mutateNew: func(p *hibernatorv1alpha1.HibernatePlan) {
				p.Annotations = map[string]string{
					wellknown.AnnotationOverrideAction:      "true",
					wellknown.AnnotationOverridePhaseTarget: "wakeup",
				}
			},
			wantAction: "plan.override",
			wantAllow:  true,
		},
		{
			name: "remove override annotation -> plan.cancel-override",
			mutateOld: func(p *hibernatorv1alpha1.HibernatePlan) {
				p.Annotations = map[string]string{wellknown.AnnotationOverrideAction: "true"}
			},
			wantAction: "plan.cancel-override",
			wantAllow:  true,
		},
		{
			name: "restart annotation -> plan.restart",
			mutateNew: func(p *hibernatorv1alpha1.HibernatePlan) {
				p.Annotations = map[string]string{wellknown.AnnotationRestart: "true"}
			},
			wantAction: "plan.restart",
			wantAllow:  true,
		},
		{
			name: "retry annotation -> plan.retry",
			mutateNew: func(p *hibernatorv1alpha1.HibernatePlan) {
				p.Annotations = map[string]string{wellknown.AnnotationRetryNow: "true"}
			},
			wantAction: "plan.retry",
			wantAllow:  true,
		},
		{
			name: "revert annotation in Error -> plan.revert allowed",
			mutateOld: func(p *hibernatorv1alpha1.HibernatePlan) {
				p.Status.Phase = hibernatorv1alpha1.PhaseError
			},
			mutateNew: func(p *hibernatorv1alpha1.HibernatePlan) {
				p.Status.Phase = hibernatorv1alpha1.PhaseError
				p.Annotations = map[string]string{wellknown.AnnotationRevert: "true"}
			},
			wantAction: "plan.revert",
			wantAllow:  true,
		},
		{
			name: "revert annotation in Active -> plan.revert denied",
			mutateOld: func(p *hibernatorv1alpha1.HibernatePlan) {
				p.Status.Phase = hibernatorv1alpha1.PhaseActive
			},
			mutateNew: func(p *hibernatorv1alpha1.HibernatePlan) {
				p.Status.Phase = hibernatorv1alpha1.PhaseActive
				p.Annotations = map[string]string{wellknown.AnnotationRevert: "true"}
			},
			wantAction: "plan.revert",
			wantAllow:  false,
		},
		{
			name: "schedule edit -> plan.update",
			mutateNew: func(p *hibernatorv1alpha1.HibernatePlan) {
				p.Spec.Schedule.Timezone = "America/New_York"
			},
			wantAction: "plan.update",
			wantAllow:  true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			store := audit.NewMemoryStore(10)
			recorder := audit.NewAsyncRecorder(store, logr.Discard())
			mux := newMuxHandler(s, fc, logr.Discard(), WithAuditRecorder(recorder, ""))

			oldPlan := validTestPlan("team-a", "nightly")
			newPlan := validTestPlan("team-a", "nightly")
			if tc.mutateOld != nil {
				tc.mutateOld(oldPlan)
			}
			if tc.mutateNew != nil {
				tc.mutateNew(newPlan)
			}

			resp := mux.Handle(context.Background(), makeAdmissionRequest(
				t, admissionv1.Update, "HibernatePlan", "team-a", "nightly", newPlan, oldPlan,
				authv1.UserInfo{Username: "ops@example.com"}, nil,
			))
			assert.Equal(t, tc.wantAllow, resp.Allowed)

			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			require.NoError(t, recorder.Close(ctx))

			entries, err := store.List(context.Background())
			require.NoError(t, err)
			require.Len(t, entries, 1)
			assert.Equal(t, tc.wantAction, entries[0].Action)
			if tc.wantAllow {
				assert.Equal(t, audit.OutcomeAllowed, entries[0].Outcome)
			} else {
				assert.Equal(t, audit.OutcomeDenied, entries[0].Outcome)
				assert.NotEmpty(t, entries[0].Reason)
			}
		})
	}
}

func TestMuxHandlerAuditCreateWithGenerateNameFallback(t *testing.T) {
	s := newWebhookTestScheme(t)
	plan := validTestPlan("team-a", "nightly")
	fc := fake.NewClientBuilder().WithScheme(s).WithObjects(plan).Build()

	store := audit.NewMemoryStore(10)
	recorder := audit.NewAsyncRecorder(store, logr.Discard())
	mux := newMuxHandler(s, fc, logr.Discard(), WithAuditRecorder(recorder, ""))

	// 1. CREATE with empty req.Name and metadata.generateName set.
	excWithGen := validTestException("team-a", "", "nightly")
	excWithGen.GenerateName = "freeze-"
	resp := mux.Handle(context.Background(), makeAdmissionRequest(
		t, admissionv1.Create, "ScheduleException", "team-a", "", excWithGen, nil,
		authv1.UserInfo{Username: "ops@example.com"}, nil,
	))
	require.True(t, resp.Allowed)

	// 2. CREATE with empty req.Name and no generateName -> "<generated>".
	excNoName := validTestException("team-a", "", "nightly")
	resp = mux.Handle(context.Background(), makeAdmissionRequest(
		t, admissionv1.Create, "ScheduleException", "team-a", "", excNoName, nil,
		authv1.UserInfo{Username: "ops@example.com"}, nil,
	))
	require.True(t, resp.Allowed)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	require.NoError(t, recorder.Close(ctx))

	entries, err := store.List(context.Background())
	require.NoError(t, err)
	require.Len(t, entries, 2)
	// Newest-first: entries[0] is excNoName, entries[1] is excWithGen.
	assert.Equal(t, "Created ScheduleException team-a/<generated>", entries[0].Summary)
	assert.Equal(t, "Created ScheduleException team-a/freeze-", entries[1].Summary)
}
