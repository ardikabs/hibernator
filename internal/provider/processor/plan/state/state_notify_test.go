/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package state

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	clocktesting "k8s.io/utils/clock/testing"

	hibernatorv1alpha1 "github.com/ardikabs/hibernator/api/v1alpha1"
	"github.com/ardikabs/hibernator/internal/cost"
	"github.com/ardikabs/hibernator/internal/notification"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// ---------------------------------------------------------------------------
// buildPayload
// ---------------------------------------------------------------------------

func TestBuildPayload_PopulatesPlanInfo(t *testing.T) {
	plan := &hibernatorv1alpha1.HibernatePlan{
		ObjectMeta: metav1.ObjectMeta{
			Name:        "prod-plan",
			Namespace:   "infra",
			Labels:      map[string]string{"env": "prod"},
			Annotations: map[string]string{"team": "platform"},
		},
		Status: hibernatorv1alpha1.HibernatePlanStatus{
			Phase:            hibernatorv1alpha1.PhaseHibernating,
			CurrentOperation: hibernatorv1alpha1.OperationHibernate,
			CurrentCycleID:   "cycle-1",
		},
	}
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

	p := buildPayload(plan, hibernatorv1alpha1.EventStart, func() time.Time { return now })

	assert.Equal(t, "prod-plan", p.Plan.Name)
	assert.Equal(t, "infra", p.Plan.Namespace)
	assert.Equal(t, map[string]string{"env": "prod"}, p.Plan.Labels)
	assert.Equal(t, map[string]string{"team": "platform"}, p.Plan.Annotations)
	assert.Equal(t, string(hibernatorv1alpha1.EventStart), p.Event)
	assert.Equal(t, now, p.Timestamp)
}

func TestBuildPayload_MapsConnectorRefFromSpecTargets(t *testing.T) {
	plan := &hibernatorv1alpha1.HibernatePlan{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "plan-a",
			Namespace: "default",
		},
		Spec: hibernatorv1alpha1.HibernatePlanSpec{
			Targets: []hibernatorv1alpha1.Target{
				{
					Name: "eks-target",
					Type: "eks",
					ConnectorRef: hibernatorv1alpha1.ConnectorRef{
						Kind: "K8SCluster",
						Name: "prod-cluster",
					},
				},
				{
					Name: "rds-target",
					Type: "rds",
					ConnectorRef: hibernatorv1alpha1.ConnectorRef{
						Kind: "CloudProvider",
						Name: "aws-prod",
					},
				},
			},
		},
		Status: hibernatorv1alpha1.HibernatePlanStatus{
			Phase:            hibernatorv1alpha1.PhaseHibernating,
			CurrentOperation: hibernatorv1alpha1.OperationHibernate,
			Executions: []hibernatorv1alpha1.ExecutionStatus{
				{Target: "eks-target", Executor: "eks", State: hibernatorv1alpha1.StateCompleted},
				{Target: "rds-target", Executor: "rds", State: hibernatorv1alpha1.StateCompleted},
			},
		},
	}

	clk := clocktesting.NewFakeClock(time.Now())
	p := buildPayload(plan, hibernatorv1alpha1.EventSuccess, clk.Now)

	require.Len(t, p.Targets, 2)

	assert.Equal(t, "K8SCluster", p.Targets[0].Connector.Kind)
	assert.Equal(t, "prod-cluster", p.Targets[0].Connector.Name)
	assert.Equal(t, "CloudProvider", p.Targets[1].Connector.Kind)
	assert.Equal(t, "aws-prod", p.Targets[1].Connector.Name)
}

func TestBuildPayload_NoSpecTargetMatch_EmptyConnector(t *testing.T) {
	plan := &hibernatorv1alpha1.HibernatePlan{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "plan-b",
			Namespace: "default",
		},
		Spec: hibernatorv1alpha1.HibernatePlanSpec{
			Targets: []hibernatorv1alpha1.Target{},
		},
		Status: hibernatorv1alpha1.HibernatePlanStatus{
			Executions: []hibernatorv1alpha1.ExecutionStatus{
				{Target: "orphan", Executor: "noop", State: hibernatorv1alpha1.StateCompleted},
			},
		},
	}

	clk := clocktesting.NewFakeClock(time.Now())
	p := buildPayload(plan, hibernatorv1alpha1.EventSuccess, clk.Now)

	require.Len(t, p.Targets, 1)
	assert.Empty(t, p.Targets[0].Connector.Kind)
	assert.Empty(t, p.Targets[0].Connector.Name)
}

func TestBuildPayload_SuccessPreservesMixedTargetStates(t *testing.T) {
	plan := &hibernatorv1alpha1.HibernatePlan{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "plan-c",
			Namespace: "default",
		},
		Status: hibernatorv1alpha1.HibernatePlanStatus{
			Executions: []hibernatorv1alpha1.ExecutionStatus{
				{Target: "t1", Executor: "eks", State: hibernatorv1alpha1.StateCompleted},
				{Target: "t2", Executor: "rds", State: hibernatorv1alpha1.StateFailed},
				{Target: "t3", Executor: "ec2", State: hibernatorv1alpha1.StateAborted},
			},
		},
	}

	clk := clocktesting.NewFakeClock(time.Now())
	p := buildPayload(plan, hibernatorv1alpha1.EventSuccess, clk.Now)

	require.Len(t, p.Targets, 3)
	assert.Equal(t, "Completed", p.Targets[0].State)
	assert.Equal(t, "Failed", p.Targets[1].State)
	assert.Equal(t, "Aborted", p.Targets[2].State)
}

// ---------------------------------------------------------------------------
// enrichConnectorInfo
// ---------------------------------------------------------------------------

func TestEnrichConnectorInfo_CloudProvider_AWS(t *testing.T) {
	cp := &hibernatorv1alpha1.CloudProvider{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "aws-prod",
			Namespace: "default",
		},
		Spec: hibernatorv1alpha1.CloudProviderSpec{
			Type: hibernatorv1alpha1.CloudProviderAWS,
			AWS: &hibernatorv1alpha1.AWSConfig{
				AccountId: "123456789012",
				Region:    "us-east-1",
				Auth:      hibernatorv1alpha1.AWSAuth{},
			},
		},
	}

	c := newHandlerFakeClient(cp)
	targets := []notification.TargetInfo{
		{
			Name:     "rds-main",
			Executor: "rds",
			Connector: notification.ConnectorInfo{
				Kind: "CloudProvider",
				Name: "aws-prod",
			},
		},
	}

	enrichConnectorInfo(context.Background(), c, "default", targets)

	assert.Equal(t, "aws", targets[0].Connector.Provider)
	assert.Equal(t, "123456789012", targets[0].Connector.AccountID)
	assert.Equal(t, "us-east-1", targets[0].Connector.Region)
	assert.Empty(t, targets[0].Connector.ClusterName)
}

func TestEnrichConnectorInfo_K8SCluster_EKS(t *testing.T) {
	kc := &hibernatorv1alpha1.K8SCluster{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "prod-cluster",
			Namespace: "default",
		},
		Spec: hibernatorv1alpha1.K8SClusterSpec{
			EKS: &hibernatorv1alpha1.EKSConfig{
				Name:   "prod-eks",
				Region: "us-west-2",
			},
		},
	}

	c := newHandlerFakeClient(kc)
	targets := []notification.TargetInfo{
		{
			Name:     "eks-target",
			Executor: "eks",
			Connector: notification.ConnectorInfo{
				Kind: "K8SCluster",
				Name: "prod-cluster",
			},
		},
	}

	enrichConnectorInfo(context.Background(), c, "default", targets)

	assert.Equal(t, "prod-eks", targets[0].Connector.ClusterName)
	assert.Equal(t, "us-west-2", targets[0].Connector.Region)
}

func TestEnrichConnectorInfo_K8SCluster_GKE(t *testing.T) {
	kc := &hibernatorv1alpha1.K8SCluster{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "gke-cluster",
			Namespace: "default",
		},
		Spec: hibernatorv1alpha1.K8SClusterSpec{
			GKE: &hibernatorv1alpha1.GKEConfig{
				Name:     "gke-prod",
				Project:  "my-gcp-project",
				Location: "us-central1",
			},
		},
	}

	c := newHandlerFakeClient(kc)
	targets := []notification.TargetInfo{
		{
			Name:     "gke-target",
			Executor: "gke",
			Connector: notification.ConnectorInfo{
				Kind: "K8SCluster",
				Name: "gke-cluster",
			},
		},
	}

	enrichConnectorInfo(context.Background(), c, "default", targets)

	assert.Equal(t, "gke-prod", targets[0].Connector.ClusterName)
	assert.Equal(t, "us-central1", targets[0].Connector.Region)
	assert.Equal(t, "my-gcp-project", targets[0].Connector.ProjectID)
}

func TestEnrichConnectorInfo_K8SCluster_WithProviderRef(t *testing.T) {
	cp := &hibernatorv1alpha1.CloudProvider{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "aws-shared",
			Namespace: "default",
		},
		Spec: hibernatorv1alpha1.CloudProviderSpec{
			Type: hibernatorv1alpha1.CloudProviderAWS,
			AWS: &hibernatorv1alpha1.AWSConfig{
				AccountId: "999888777666",
				Region:    "eu-west-1",
				Auth:      hibernatorv1alpha1.AWSAuth{},
			},
		},
	}
	kc := &hibernatorv1alpha1.K8SCluster{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "eks-with-ref",
			Namespace: "default",
		},
		Spec: hibernatorv1alpha1.K8SClusterSpec{
			ProviderRef: &hibernatorv1alpha1.ProviderRef{
				Name: "aws-shared",
			},
			EKS: &hibernatorv1alpha1.EKSConfig{
				Name:   "shared-eks",
				Region: "eu-west-1",
			},
		},
	}

	c := newHandlerFakeClient(cp, kc)
	targets := []notification.TargetInfo{
		{
			Name:     "eks-shared",
			Executor: "eks",
			Connector: notification.ConnectorInfo{
				Kind: "K8SCluster",
				Name: "eks-with-ref",
			},
		},
	}

	enrichConnectorInfo(context.Background(), c, "default", targets)

	assert.Equal(t, "shared-eks", targets[0].Connector.ClusterName)
	assert.Equal(t, "eu-west-1", targets[0].Connector.Region)
	assert.Equal(t, "aws", targets[0].Connector.Provider)
	assert.Equal(t, "999888777666", targets[0].Connector.AccountID)
}

func TestEnrichConnectorInfo_MissingResource_Skips(t *testing.T) {
	c := newHandlerFakeClient() // no resources
	targets := []notification.TargetInfo{
		{
			Name:     "target",
			Executor: "rds",
			Connector: notification.ConnectorInfo{
				Kind: "CloudProvider",
				Name: "nonexistent",
			},
		},
	}

	enrichConnectorInfo(context.Background(), c, "default", targets)

	// Fields remain empty when resource not found.
	assert.Empty(t, targets[0].Connector.Provider)
	assert.Empty(t, targets[0].Connector.AccountID)
}

func TestEnrichConnectorInfo_EmptyKindOrName_Skips(t *testing.T) {
	c := newHandlerFakeClient()
	targets := []notification.TargetInfo{
		{
			Name:     "no-connector",
			Executor: "noop",
			Connector: notification.ConnectorInfo{
				Kind: "",
				Name: "",
			},
		},
	}

	enrichConnectorInfo(context.Background(), c, "default", targets)

	assert.Empty(t, targets[0].Connector.Provider)
}

// ---------------------------------------------------------------------------
// subscribesToEvent
// ---------------------------------------------------------------------------

func TestSubscribesToEvent_Match(t *testing.T) {
	notif := &hibernatorv1alpha1.HibernateNotification{
		Spec: hibernatorv1alpha1.HibernateNotificationSpec{
			OnEvents: []hibernatorv1alpha1.NotificationEvent{
				hibernatorv1alpha1.EventStart,
				hibernatorv1alpha1.EventFailure,
			},
		},
	}

	assert.True(t, subscribesToEvent(notif, hibernatorv1alpha1.EventStart))
	assert.True(t, subscribesToEvent(notif, hibernatorv1alpha1.EventFailure))
	assert.False(t, subscribesToEvent(notif, hibernatorv1alpha1.EventSuccess))
}

// ---------------------------------------------------------------------------
// chainHooks
// ---------------------------------------------------------------------------

func TestChainHooks_AllNil_ReturnsNil(t *testing.T) {
	result := chainHooks[client.Object](nil, nil)
	assert.Nil(t, result)
}

func TestChainHooks_SingleNonNil_ReturnsThatHook(t *testing.T) {
	called := false
	h := func(_ context.Context, _ client.Object) error {
		called = true
		return nil
	}

	result := chainHooks[client.Object](nil, h, nil)
	require.NotNil(t, result)
	require.NoError(t, result(context.Background(), nil))
	assert.True(t, called)
}

func TestChainHooks_MultipleHooks_RunsInOrder(t *testing.T) {
	var order []int
	h1 := func(_ context.Context, _ client.Object) error { order = append(order, 1); return nil }
	h2 := func(_ context.Context, _ client.Object) error { order = append(order, 2); return nil }

	result := chainHooks[client.Object](h1, h2)
	require.NotNil(t, result)
	require.NoError(t, result(context.Background(), nil))
	assert.Equal(t, []int{1, 2}, order)
}

// ---------------------------------------------------------------------------
// spyNotifier
// ---------------------------------------------------------------------------

type spyNotifier struct {
	requests []notification.Request
}

func (s *spyNotifier) Submit(req notification.Request) {
	s.requests = append(s.requests, req)
}

// ---------------------------------------------------------------------------
// executionProgressPostHook
// ---------------------------------------------------------------------------

func TestExecutionProgressPostHook_DispatchesOnStateChange(t *testing.T) {
	plan := &hibernatorv1alpha1.HibernatePlan{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "prod-plan",
			Namespace: "infra",
			Labels:    map[string]string{"env": "prod"},
		},
		Spec: hibernatorv1alpha1.HibernatePlanSpec{
			Targets: []hibernatorv1alpha1.Target{
				{
					Name: "rds-main",
					Type: "rds",
					ConnectorRef: hibernatorv1alpha1.ConnectorRef{
						Kind: "CloudProvider",
						Name: "aws-prod",
					},
				},
			},
		},
		Status: hibernatorv1alpha1.HibernatePlanStatus{
			Phase:            hibernatorv1alpha1.PhaseHibernating,
			CurrentOperation: hibernatorv1alpha1.OperationHibernate,
			CurrentCycleID:   "cycle-1",
			Executions: []hibernatorv1alpha1.ExecutionStatus{
				{Target: "rds-main", Executor: "rds", State: hibernatorv1alpha1.StateRunning, Message: "running"},
			},
		},
	}

	notif := hibernatorv1alpha1.HibernateNotification{
		ObjectMeta: metav1.ObjectMeta{Name: "n1", Namespace: "infra"},
		Spec: hibernatorv1alpha1.HibernateNotificationSpec{
			OnEvents: []hibernatorv1alpha1.NotificationEvent{hibernatorv1alpha1.EventExecutionProgress},
			Sinks: []hibernatorv1alpha1.NotificationSink{
				{Name: "slack", Type: hibernatorv1alpha1.SinkSlack, SecretRef: hibernatorv1alpha1.ObjectKeyReference{Name: "s1"}},
			},
		},
	}

	spy := &spyNotifier{}
	c := newHandlerFakeClient(plan)
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	s := newHandlerState(plan, c)
	s.Notifier = spy
	s.PlanCtx.Notifications = []hibernatorv1alpha1.HibernateNotification{notif}
	s.Clock = clocktesting.NewFakeClock(now)

	// Snapshot before transition: target was Pending.
	prevSnapshot := map[string]executionSnapshot{
		"rds-main": {State: hibernatorv1alpha1.StatePending},
	}

	hook := s.executionProgressPostHook(prevSnapshot)
	require.NotNil(t, hook)
	require.NoError(t, hook(context.Background(), plan))

	require.Len(t, spy.requests, 1)
	req := spy.requests[0]
	assert.Equal(t, string(hibernatorv1alpha1.EventExecutionProgress), req.Payload.Event)
	assert.Equal(t, "slack", req.SinkName)

	// TargetExecution must be populated.
	require.NotNil(t, req.Payload.TargetExecution)
	assert.Equal(t, "rds-main", req.Payload.TargetExecution.Name)
	assert.Equal(t, "rds", req.Payload.TargetExecution.Executor)
	assert.Equal(t, "Running", req.Payload.TargetExecution.State)
	assert.Equal(t, "running", req.Payload.TargetExecution.Message)

	// Connector kind/name resolved from spec.
	assert.Equal(t, "CloudProvider", req.Payload.TargetExecution.Connector.Kind)
	assert.Equal(t, "aws-prod", req.Payload.TargetExecution.Connector.Name)

	// Full Targets slice is also present.
	require.Len(t, req.Payload.Targets, 1)
	assert.Equal(t, "rds-main", req.Payload.Targets[0].Name)
}

func TestExecutionProgressPostHook_NilNotifier_ReturnsNil(t *testing.T) {
	plan := &hibernatorv1alpha1.HibernatePlan{
		ObjectMeta: metav1.ObjectMeta{Name: "p", Namespace: "ns"},
	}
	c := newHandlerFakeClient(plan)
	s := newHandlerState(plan, c)
	s.Notifier = nil // explicitly nil

	hook := s.executionProgressPostHook(nil)
	assert.Nil(t, hook)
}

func TestExecutionProgressPostHook_NoNotifications_ReturnsNil(t *testing.T) {
	plan := &hibernatorv1alpha1.HibernatePlan{
		ObjectMeta: metav1.ObjectMeta{Name: "p", Namespace: "ns"},
	}
	spy := &spyNotifier{}
	c := newHandlerFakeClient(plan)
	s := newHandlerState(plan, c)
	s.Notifier = spy
	s.PlanCtx.Notifications = nil // no notifications

	hook := s.executionProgressPostHook(nil)
	assert.Nil(t, hook)
}

func TestExecutionProgressPostHook_NoStateChange_NoDispatch(t *testing.T) {
	plan := &hibernatorv1alpha1.HibernatePlan{
		ObjectMeta: metav1.ObjectMeta{Name: "p", Namespace: "ns"},
		Status: hibernatorv1alpha1.HibernatePlanStatus{
			Executions: []hibernatorv1alpha1.ExecutionStatus{
				{Target: "t1", Executor: "noop", State: hibernatorv1alpha1.StateRunning},
			},
		},
	}

	notif := hibernatorv1alpha1.HibernateNotification{
		ObjectMeta: metav1.ObjectMeta{Name: "n1", Namespace: "ns"},
		Spec: hibernatorv1alpha1.HibernateNotificationSpec{
			OnEvents: []hibernatorv1alpha1.NotificationEvent{hibernatorv1alpha1.EventExecutionProgress},
			Sinks: []hibernatorv1alpha1.NotificationSink{
				{Name: "slack", Type: hibernatorv1alpha1.SinkSlack, SecretRef: hibernatorv1alpha1.ObjectKeyReference{Name: "s1"}},
			},
		},
	}

	spy := &spyNotifier{}
	c := newHandlerFakeClient(plan)
	s := newHandlerState(plan, c)
	s.Notifier = spy
	s.PlanCtx.Notifications = []hibernatorv1alpha1.HibernateNotification{notif}

	// Snapshot matches current state — no transition.
	prevSnapshot := map[string]executionSnapshot{
		"t1": {State: hibernatorv1alpha1.StateRunning},
	}

	hook := s.executionProgressPostHook(prevSnapshot)
	require.NotNil(t, hook)
	require.NoError(t, hook(context.Background(), plan))
	assert.Empty(t, spy.requests, "should not dispatch when state has not changed")
}

func TestExecutionProgressPostHook_NotSubscribed_NoDispatch(t *testing.T) {
	plan := &hibernatorv1alpha1.HibernatePlan{
		ObjectMeta: metav1.ObjectMeta{Name: "p", Namespace: "ns"},
		Status: hibernatorv1alpha1.HibernatePlanStatus{
			Executions: []hibernatorv1alpha1.ExecutionStatus{
				{Target: "t1", Executor: "noop", State: hibernatorv1alpha1.StateCompleted},
			},
		},
	}

	notif := hibernatorv1alpha1.HibernateNotification{
		ObjectMeta: metav1.ObjectMeta{Name: "n1", Namespace: "ns"},
		Spec: hibernatorv1alpha1.HibernateNotificationSpec{
			OnEvents: []hibernatorv1alpha1.NotificationEvent{hibernatorv1alpha1.EventSuccess}, // NOT ExecutionProgress
			Sinks: []hibernatorv1alpha1.NotificationSink{
				{Name: "slack", Type: hibernatorv1alpha1.SinkSlack, SecretRef: hibernatorv1alpha1.ObjectKeyReference{Name: "s1"}},
			},
		},
	}

	spy := &spyNotifier{}
	c := newHandlerFakeClient(plan)
	s := newHandlerState(plan, c)
	s.Notifier = spy
	s.PlanCtx.Notifications = []hibernatorv1alpha1.HibernateNotification{notif}

	// State changed from Pending → Completed.
	prevSnapshot := map[string]executionSnapshot{
		"t1": {State: hibernatorv1alpha1.StatePending},
	}

	hook := s.executionProgressPostHook(prevSnapshot)
	require.NotNil(t, hook)
	require.NoError(t, hook(context.Background(), plan))
	assert.Empty(t, spy.requests, "should not dispatch when not subscribed to ExecutionProgress")
}

func TestExecutionProgressPostHook_MultipleSinks_DispatchesAll(t *testing.T) {
	plan := &hibernatorv1alpha1.HibernatePlan{
		ObjectMeta: metav1.ObjectMeta{Name: "p", Namespace: "ns"},
		Status: hibernatorv1alpha1.HibernatePlanStatus{
			Executions: []hibernatorv1alpha1.ExecutionStatus{
				{Target: "t1", Executor: "eks", State: hibernatorv1alpha1.StateCompleted},
			},
		},
	}

	notif := hibernatorv1alpha1.HibernateNotification{
		ObjectMeta: metav1.ObjectMeta{Name: "n1", Namespace: "ns"},
		Spec: hibernatorv1alpha1.HibernateNotificationSpec{
			OnEvents: []hibernatorv1alpha1.NotificationEvent{hibernatorv1alpha1.EventExecutionProgress},
			Sinks: []hibernatorv1alpha1.NotificationSink{
				{Name: "slack", Type: hibernatorv1alpha1.SinkSlack, SecretRef: hibernatorv1alpha1.ObjectKeyReference{Name: "s1"}},
				{Name: "telegram", Type: hibernatorv1alpha1.SinkTelegram, SecretRef: hibernatorv1alpha1.ObjectKeyReference{Name: "s2"}},
			},
		},
	}

	spy := &spyNotifier{}
	c := newHandlerFakeClient(plan)
	s := newHandlerState(plan, c)
	s.Notifier = spy
	s.PlanCtx.Notifications = []hibernatorv1alpha1.HibernateNotification{notif}

	// State changed from Running → Completed.
	prevSnapshot := map[string]executionSnapshot{
		"t1": {State: hibernatorv1alpha1.StateRunning},
	}

	hook := s.executionProgressPostHook(prevSnapshot)
	require.NotNil(t, hook)
	require.NoError(t, hook(context.Background(), plan))
	require.Len(t, spy.requests, 2)
	assert.Equal(t, "slack", spy.requests[0].SinkName)
	assert.Equal(t, "telegram", spy.requests[1].SinkName)
}

func TestExecutionProgressPostHook_MultipleTargets_OnlyChangedDispatched(t *testing.T) {
	plan := &hibernatorv1alpha1.HibernatePlan{
		ObjectMeta: metav1.ObjectMeta{Name: "p", Namespace: "ns"},
		Status: hibernatorv1alpha1.HibernatePlanStatus{
			Executions: []hibernatorv1alpha1.ExecutionStatus{
				{Target: "t1", Executor: "eks", State: hibernatorv1alpha1.StateCompleted},
				{Target: "t2", Executor: "rds", State: hibernatorv1alpha1.StateRunning},
			},
		},
	}

	notif := hibernatorv1alpha1.HibernateNotification{
		ObjectMeta: metav1.ObjectMeta{Name: "n1", Namespace: "ns"},
		Spec: hibernatorv1alpha1.HibernateNotificationSpec{
			OnEvents: []hibernatorv1alpha1.NotificationEvent{hibernatorv1alpha1.EventExecutionProgress},
			Sinks: []hibernatorv1alpha1.NotificationSink{
				{Name: "slack", Type: hibernatorv1alpha1.SinkSlack, SecretRef: hibernatorv1alpha1.ObjectKeyReference{Name: "s1"}},
			},
		},
	}

	spy := &spyNotifier{}
	c := newHandlerFakeClient(plan)
	s := newHandlerState(plan, c)
	s.Notifier = spy
	s.PlanCtx.Notifications = []hibernatorv1alpha1.HibernateNotification{notif}

	// Only t1 changed (Running → Completed); t2 stayed Running.
	prevSnapshot := map[string]executionSnapshot{
		"t1": {State: hibernatorv1alpha1.StateRunning},
		"t2": {State: hibernatorv1alpha1.StateRunning},
	}

	hook := s.executionProgressPostHook(prevSnapshot)
	require.NotNil(t, hook)
	require.NoError(t, hook(context.Background(), plan))

	require.Len(t, spy.requests, 1, "only the changed target should dispatch")
	assert.Equal(t, "t1", spy.requests[0].Payload.TargetExecution.Name)
	assert.Equal(t, "Completed", spy.requests[0].Payload.TargetExecution.State)
}

// ---------------------------------------------------------------------------
// CostSummary enrichment
// ---------------------------------------------------------------------------

func newTestCostProjector() *cost.Projector {
	pricer := cost.NewStaticPricer(cost.RateCard{
		Currency:      "USD",
		DefaultRegion: "us-east-1",
		Services: map[string]cost.ServiceRates{
			"ec2": {
				VariantDimensions: []string{"os"},
				VariantDefaults:   map[string]string{"os": "linux"},
				Variants: map[string]map[string]map[string]float64{
					"os=linux": {
						"us-east-1": {
							"m6i.large": 0.10,
						},
						"us-west-2": {
							"m6i.xlarge": 0.25,
						},
					},
				},
			},
		},
	}, "us-east-1")
	return cost.NewProjector(pricer, cost.DefaultExecutorRegistry())
}

func newTestCostFixtures(op hibernatorv1alpha1.PlanOperation, phase hibernatorv1alpha1.PlanPhase, execs []hibernatorv1alpha1.ExecutionStatus, history []hibernatorv1alpha1.ExecutionCycle) (*hibernatorv1alpha1.HibernatePlan, *hibernatorv1alpha1.CloudProvider, *hibernatorv1alpha1.CloudProvider, *corev1.ConfigMap) {
	plan := &hibernatorv1alpha1.HibernatePlan{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "cost-plan",
			Namespace: "infra",
		},
		Spec: hibernatorv1alpha1.HibernatePlanSpec{
			Schedule: hibernatorv1alpha1.Schedule{
				Timezone: "UTC",
				OffHours: []hibernatorv1alpha1.OffHourWindow{
					{Start: "20:00", End: "06:00", DaysOfWeek: []string{"MON", "TUE", "WED", "THU", "FRI"}},
				},
			},
			Targets: []hibernatorv1alpha1.Target{
				{
					Name: "ec2-east",
					Type: "ec2",
					ConnectorRef: hibernatorv1alpha1.ConnectorRef{
						Kind: "CloudProvider",
						Name: "aws-east",
					},
				},
				{
					Name: "ec2-west",
					Type: "ec2",
					ConnectorRef: hibernatorv1alpha1.ConnectorRef{
						Kind: "CloudProvider",
						Name: "aws-west",
					},
				},
			},
		},
		Status: hibernatorv1alpha1.HibernatePlanStatus{
			Phase:            phase,
			CurrentOperation: op,
			CurrentCycleID:   "cycle-cost-1",
			Executions:       execs,
			ExecutionHistory: history,
		},
	}

	cpEast := &hibernatorv1alpha1.CloudProvider{
		ObjectMeta: metav1.ObjectMeta{Name: "aws-east", Namespace: "infra"},
		Spec: hibernatorv1alpha1.CloudProviderSpec{
			Type: hibernatorv1alpha1.CloudProviderAWS,
			AWS:  &hibernatorv1alpha1.AWSConfig{AccountId: "111111111111", Region: "us-east-1"},
		},
	}
	cpWest := &hibernatorv1alpha1.CloudProvider{
		ObjectMeta: metav1.ObjectMeta{Name: "aws-west", Namespace: "infra"},
		Spec: hibernatorv1alpha1.CloudProviderSpec{
			Type: hibernatorv1alpha1.CloudProviderAWS,
			AWS:  &hibernatorv1alpha1.AWSConfig{AccountId: "222222222222", Region: "us-west-2"},
		},
	}

	restoreCM := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: "hibernator-restore-cost-plan", Namespace: "infra"},
		Data: map[string]string{
			"ec2-east.json": `{"executor":"ec2","isLive":true,"state":{"i-1":{"instanceId":"i-1","wasRunning":true,"instanceType":"m6i.large"}}}`,
			"ec2-west.json": `{"executor":"ec2","isLive":true,"state":{"i-2":{"instanceId":"i-2","wasRunning":true,"instanceType":"m6i.xlarge"}}}`,
		},
	}

	return plan, cpEast, cpWest, restoreCM
}

func TestExecutionProgressPostHook_ShutdownProgressiveCostSummary(t *testing.T) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	notif := hibernatorv1alpha1.HibernateNotification{
		ObjectMeta: metav1.ObjectMeta{Name: "n1", Namespace: "infra"},
		Spec: hibernatorv1alpha1.HibernateNotificationSpec{
			OnEvents: []hibernatorv1alpha1.NotificationEvent{hibernatorv1alpha1.EventExecutionProgress},
			Sinks: []hibernatorv1alpha1.NotificationSink{
				{Name: "slack", Type: hibernatorv1alpha1.SinkSlack, SecretRef: hibernatorv1alpha1.ObjectKeyReference{Name: "s1"}},
			},
		},
	}

	// Step 1: ec2-east completes while ec2-west is still Running.
	plan, cpEast, cpWest, restoreCM := newTestCostFixtures(
		hibernatorv1alpha1.OperationHibernate,
		hibernatorv1alpha1.PhaseHibernating,
		[]hibernatorv1alpha1.ExecutionStatus{
			{Target: "ec2-east", Executor: "ec2", State: hibernatorv1alpha1.StateCompleted},
			{Target: "ec2-west", Executor: "ec2", State: hibernatorv1alpha1.StateRunning},
		},
		nil,
	)

	c := newHandlerFakeClient(plan, cpEast, cpWest, restoreCM)
	spy := &spyNotifier{}
	s := newHandlerState(plan, c)
	s.APIReader = c
	s.Notifier = spy
	s.CostProjector = newTestCostProjector()
	s.Clock = clocktesting.NewFakeClock(now)
	s.PlanCtx.Notifications = []hibernatorv1alpha1.HibernateNotification{notif}

	hook1 := s.executionProgressPostHook(map[string]executionSnapshot{
		"ec2-east": {State: hibernatorv1alpha1.StateRunning},
		"ec2-west": {State: hibernatorv1alpha1.StateRunning},
	})
	require.NotNil(t, hook1)
	require.NoError(t, hook1(context.Background(), plan))

	require.Len(t, spy.requests, 1)
	cs1 := spy.requests[0].Payload.CostSummary
	require.NotNil(t, cs1)
	assert.Equal(t, "projection", cs1.Kind)
	assert.Equal(t, "USD", cs1.Currency)
	assert.Equal(t, 1, cs1.CompletedTargets)
	assert.Equal(t, 1, cs1.EstimatedTargets)
	assert.Equal(t, 2, cs1.TotalTargets)
	assert.InDelta(t, 0.10, cs1.HourlySavingsUSD, 1e-4)
	assert.Equal(t, costProjectionDisclaimer, cs1.Disclaimer)
	assert.Greater(t, cs1.ProjectedWeeklyUSD, 0.0)
	assert.Greater(t, cs1.ProjectedMonthlyUSD, 0.0)
	require.NotNil(t, spy.requests[0].Payload.TargetExecution)
	require.NotNil(t, spy.requests[0].Payload.TargetExecution.Cost)
	assert.Equal(t, "estimated", spy.requests[0].Payload.TargetExecution.Cost.Status)
	assert.InDelta(t, 0.10, spy.requests[0].Payload.TargetExecution.Cost.HourlySavingsUSD, 1e-4)
	assert.Nil(t, spy.requests[0].Payload.Targets[1].Cost, "running target should not have cost attached yet")

	// Step 2: ec2-west completes as well — hourly savings accumulate to 0.10 + 0.25 = 0.35.
	plan.Status.Executions[1].State = hibernatorv1alpha1.StateCompleted
	spy2 := &spyNotifier{}
	s.Notifier = spy2

	hook2 := s.executionProgressPostHook(map[string]executionSnapshot{
		"ec2-east": {State: hibernatorv1alpha1.StateCompleted},
		"ec2-west": {State: hibernatorv1alpha1.StateRunning},
	})
	require.NotNil(t, hook2)
	require.NoError(t, hook2(context.Background(), plan))

	require.Len(t, spy2.requests, 1)
	cs2 := spy2.requests[0].Payload.CostSummary
	require.NotNil(t, cs2)
	assert.Equal(t, "projection", cs2.Kind)
	assert.Equal(t, 2, cs2.CompletedTargets)
	assert.Equal(t, 2, cs2.EstimatedTargets)
	assert.Equal(t, 2, cs2.TotalTargets)
	assert.InDelta(t, 0.35, cs2.HourlySavingsUSD, 1e-4)
	assert.Greater(t, cs2.HourlySavingsUSD, cs1.HourlySavingsUSD)
	assert.Greater(t, cs2.ProjectedMonthlyUSD, cs1.ProjectedMonthlyUSD)
	require.NotNil(t, spy2.requests[0].Payload.TargetExecution)
	require.NotNil(t, spy2.requests[0].Payload.TargetExecution.Cost)
	assert.Equal(t, "estimated", spy2.requests[0].Payload.TargetExecution.Cost.Status)
	assert.InDelta(t, 0.25, spy2.requests[0].Payload.TargetExecution.Cost.HourlySavingsUSD, 1e-4)
	require.NotNil(t, spy2.requests[0].Payload.Targets[0].Cost)
	assert.InDelta(t, 0.10, spy2.requests[0].Payload.Targets[0].Cost.HourlySavingsUSD, 1e-4)
	require.NotNil(t, spy2.requests[0].Payload.Targets[1].Cost)
	assert.InDelta(t, 0.25, spy2.requests[0].Payload.Targets[1].Cost.HourlySavingsUSD, 1e-4)
}

func TestNotifyHook_ShutdownSuccessCostSummary(t *testing.T) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	plan, cpEast, cpWest, restoreCM := newTestCostFixtures(
		hibernatorv1alpha1.OperationHibernate,
		hibernatorv1alpha1.PhaseHibernated,
		[]hibernatorv1alpha1.ExecutionStatus{
			{Target: "ec2-east", Executor: "ec2", State: hibernatorv1alpha1.StateCompleted},
			{Target: "ec2-west", Executor: "ec2", State: hibernatorv1alpha1.StateCompleted},
		},
		nil,
	)

	notif := hibernatorv1alpha1.HibernateNotification{
		ObjectMeta: metav1.ObjectMeta{Name: "n1", Namespace: "infra"},
		Spec: hibernatorv1alpha1.HibernateNotificationSpec{
			OnEvents: []hibernatorv1alpha1.NotificationEvent{hibernatorv1alpha1.EventSuccess},
			Sinks: []hibernatorv1alpha1.NotificationSink{
				{Name: "slack", Type: hibernatorv1alpha1.SinkSlack, SecretRef: hibernatorv1alpha1.ObjectKeyReference{Name: "s1"}},
			},
		},
	}

	c := newHandlerFakeClient(plan, cpEast, cpWest, restoreCM)
	spy := &spyNotifier{}
	s := newHandlerState(plan, c)
	s.APIReader = c
	s.Notifier = spy
	s.CostProjector = newTestCostProjector()
	s.Clock = clocktesting.NewFakeClock(now)
	s.PlanCtx.Notifications = []hibernatorv1alpha1.HibernateNotification{notif}

	hook := s.notifyHook(hibernatorv1alpha1.EventSuccess, func(p *hibernatorv1alpha1.HibernatePlan) notification.Payload {
		return buildPayload(p, hibernatorv1alpha1.EventSuccess, s.Clock.Now)
	})
	require.NotNil(t, hook)
	require.NoError(t, hook(context.Background(), plan))

	require.Len(t, spy.requests, 1)
	cs := spy.requests[0].Payload.CostSummary
	require.NotNil(t, cs)
	assert.Equal(t, "projection", cs.Kind)
	assert.Equal(t, 2, cs.CompletedTargets)
	assert.Equal(t, 2, cs.EstimatedTargets)
	assert.InDelta(t, 0.35, cs.HourlySavingsUSD, 1e-4)
	assert.Equal(t, costProjectionDisclaimer, cs.Disclaimer)
}

func TestNotifyHook_WakeUpSuccessRealizationCostSummary(t *testing.T) {
	shutdownEnd := metav1.NewTime(time.Date(2026, 12, 26, 2, 0, 0, 0, time.UTC))
	wakeupStart := metav1.NewTime(time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC))
	now := wakeupStart.Time.Add(5 * time.Minute)

	history := []hibernatorv1alpha1.ExecutionCycle{
		{
			CycleID: "cycle-cost-1",
			ShutdownExecution: &hibernatorv1alpha1.ExecutionOperationSummary{
				Operation: hibernatorv1alpha1.OperationHibernate,
				StartTime: metav1.NewTime(shutdownEnd.Add(-10 * time.Minute)),
				EndTime:   &shutdownEnd,
				Success:   true,
			},
			WakeupExecution: &hibernatorv1alpha1.ExecutionOperationSummary{
				Operation: hibernatorv1alpha1.OperationWakeUp,
				StartTime: wakeupStart,
				Success:   true,
			},
		},
	}

	plan, cpEast, cpWest, restoreCM := newTestCostFixtures(
		hibernatorv1alpha1.OperationWakeUp,
		hibernatorv1alpha1.PhaseActive,
		[]hibernatorv1alpha1.ExecutionStatus{
			{Target: "ec2-east", Executor: "ec2", State: hibernatorv1alpha1.StateCompleted},
			{Target: "ec2-west", Executor: "ec2", State: hibernatorv1alpha1.StateCompleted},
		},
		history,
	)

	notif := hibernatorv1alpha1.HibernateNotification{
		ObjectMeta: metav1.ObjectMeta{Name: "n1", Namespace: "infra"},
		Spec: hibernatorv1alpha1.HibernateNotificationSpec{
			OnEvents: []hibernatorv1alpha1.NotificationEvent{hibernatorv1alpha1.EventSuccess},
			Sinks: []hibernatorv1alpha1.NotificationSink{
				{Name: "slack", Type: hibernatorv1alpha1.SinkSlack, SecretRef: hibernatorv1alpha1.ObjectKeyReference{Name: "s1"}},
			},
		},
	}

	c := newHandlerFakeClient(plan, cpEast, cpWest, restoreCM)
	spy := &spyNotifier{}
	s := newHandlerState(plan, c)
	s.APIReader = c
	s.Notifier = spy
	s.CostProjector = newTestCostProjector()
	s.Clock = clocktesting.NewFakeClock(now)
	s.PlanCtx.Notifications = []hibernatorv1alpha1.HibernateNotification{notif}

	hook := s.notifyHook(hibernatorv1alpha1.EventSuccess, func(p *hibernatorv1alpha1.HibernatePlan) notification.Payload {
		return buildPayload(p, hibernatorv1alpha1.EventSuccess, s.Clock.Now)
	})
	require.NotNil(t, hook)
	require.NoError(t, hook(context.Background(), plan))

	require.Len(t, spy.requests, 1)
	cs := spy.requests[0].Payload.CostSummary
	require.NotNil(t, cs)
	assert.Equal(t, "realization", cs.Kind)
	assert.Equal(t, "USD", cs.Currency)
	assert.InDelta(t, 10.0, cs.HibernatedHours, 1e-4)
	assert.InDelta(t, 0.35, cs.HourlySavingsUSD, 1e-4)
	assert.InDelta(t, 3.50, cs.RealizedSavingsUSD, 1e-4)
	assert.Equal(t, costRealizationDisclaimer, cs.Disclaimer)
	require.NotNil(t, spy.requests[0].Payload.Targets[0].Cost)
	assert.InDelta(t, 1.00, spy.requests[0].Payload.Targets[0].Cost.RealizedSavingsUSD, 1e-4)
	require.NotNil(t, spy.requests[0].Payload.Targets[1].Cost)
	assert.InDelta(t, 2.50, spy.requests[0].Payload.Targets[1].Cost.RealizedSavingsUSD, 1e-4)
}

func TestNotifyAndProgress_EventsWithoutCostSummary(t *testing.T) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)

	tests := []struct {
		name  string
		op    hibernatorv1alpha1.PlanOperation
		event hibernatorv1alpha1.NotificationEvent
	}{
		{name: "shutdown start", op: hibernatorv1alpha1.OperationHibernate, event: hibernatorv1alpha1.EventStart},
		{name: "shutdown failure", op: hibernatorv1alpha1.OperationHibernate, event: hibernatorv1alpha1.EventFailure},
		{name: "wakeup execution progress", op: hibernatorv1alpha1.OperationWakeUp, event: hibernatorv1alpha1.EventExecutionProgress},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			plan, cpEast, cpWest, restoreCM := newTestCostFixtures(
				tt.op,
				hibernatorv1alpha1.PhaseHibernating,
				[]hibernatorv1alpha1.ExecutionStatus{
					{Target: "ec2-east", Executor: "ec2", State: hibernatorv1alpha1.StateCompleted},
				},
				nil,
			)
			notif := hibernatorv1alpha1.HibernateNotification{
				ObjectMeta: metav1.ObjectMeta{Name: "n1", Namespace: "infra"},
				Spec: hibernatorv1alpha1.HibernateNotificationSpec{
					OnEvents: []hibernatorv1alpha1.NotificationEvent{tt.event},
					Sinks: []hibernatorv1alpha1.NotificationSink{
						{Name: "slack", Type: hibernatorv1alpha1.SinkSlack, SecretRef: hibernatorv1alpha1.ObjectKeyReference{Name: "s1"}},
					},
				},
			}

			c := newHandlerFakeClient(plan, cpEast, cpWest, restoreCM)
			spy := &spyNotifier{}
			s := newHandlerState(plan, c)
			s.APIReader = c
			s.Notifier = spy
			s.CostProjector = newTestCostProjector()
			s.Clock = clocktesting.NewFakeClock(now)
			s.PlanCtx.Notifications = []hibernatorv1alpha1.HibernateNotification{notif}

			if tt.event == hibernatorv1alpha1.EventExecutionProgress {
				hook := s.executionProgressPostHook(map[string]executionSnapshot{
					"ec2-east": {State: hibernatorv1alpha1.StateRunning},
				})
				require.NotNil(t, hook)
				require.NoError(t, hook(context.Background(), plan))
			} else {
				hook := s.notifyHook(tt.event, func(p *hibernatorv1alpha1.HibernatePlan) notification.Payload {
					return buildPayload(p, tt.event, s.Clock.Now)
				})
				require.NotNil(t, hook)
				require.NoError(t, hook(context.Background(), plan))
			}

			require.Len(t, spy.requests, 1)
			assert.Nil(t, spy.requests[0].Payload.CostSummary)
		})
	}
}

func TestNotifyHook_NilProjectorOrMissingConfigMap_StillDelivers(t *testing.T) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	notif := hibernatorv1alpha1.HibernateNotification{
		ObjectMeta: metav1.ObjectMeta{Name: "n1", Namespace: "infra"},
		Spec: hibernatorv1alpha1.HibernateNotificationSpec{
			OnEvents: []hibernatorv1alpha1.NotificationEvent{hibernatorv1alpha1.EventSuccess},
			Sinks: []hibernatorv1alpha1.NotificationSink{
				{Name: "slack", Type: hibernatorv1alpha1.SinkSlack, SecretRef: hibernatorv1alpha1.ObjectKeyReference{Name: "s1"}},
			},
		},
	}

	t.Run("nil cost projector", func(t *testing.T) {
		plan, cpEast, cpWest, restoreCM := newTestCostFixtures(
			hibernatorv1alpha1.OperationHibernate,
			hibernatorv1alpha1.PhaseHibernated,
			[]hibernatorv1alpha1.ExecutionStatus{
				{Target: "ec2-east", Executor: "ec2", State: hibernatorv1alpha1.StateCompleted},
			},
			nil,
		)
		c := newHandlerFakeClient(plan, cpEast, cpWest, restoreCM)
		spy := &spyNotifier{}
		s := newHandlerState(plan, c)
		s.APIReader = c
		s.Notifier = spy
		s.CostProjector = nil
		s.Clock = clocktesting.NewFakeClock(now)
		s.PlanCtx.Notifications = []hibernatorv1alpha1.HibernateNotification{notif}

		hook := s.notifyHook(hibernatorv1alpha1.EventSuccess, func(p *hibernatorv1alpha1.HibernatePlan) notification.Payload {
			return buildPayload(p, hibernatorv1alpha1.EventSuccess, s.Clock.Now)
		})
		require.NotNil(t, hook)
		require.NoError(t, hook(context.Background(), plan))

		require.Len(t, spy.requests, 1)
		assert.Nil(t, spy.requests[0].Payload.CostSummary)
	})

	t.Run("missing restore configmap", func(t *testing.T) {
		plan, cpEast, cpWest, _ := newTestCostFixtures(
			hibernatorv1alpha1.OperationHibernate,
			hibernatorv1alpha1.PhaseHibernated,
			[]hibernatorv1alpha1.ExecutionStatus{
				{Target: "ec2-east", Executor: "ec2", State: hibernatorv1alpha1.StateCompleted},
			},
			nil,
		)
		c := newHandlerFakeClient(plan, cpEast, cpWest)
		spy := &spyNotifier{}
		s := newHandlerState(plan, c)
		s.APIReader = c
		s.Notifier = spy
		s.CostProjector = newTestCostProjector()
		s.Clock = clocktesting.NewFakeClock(now)
		s.PlanCtx.Notifications = []hibernatorv1alpha1.HibernateNotification{notif}

		hook := s.notifyHook(hibernatorv1alpha1.EventSuccess, func(p *hibernatorv1alpha1.HibernatePlan) notification.Payload {
			return buildPayload(p, hibernatorv1alpha1.EventSuccess, s.Clock.Now)
		})
		require.NotNil(t, hook)
		require.NoError(t, hook(context.Background(), plan))

		require.Len(t, spy.requests, 1)
		assert.Nil(t, spy.requests[0].Payload.CostSummary)
	})
}
