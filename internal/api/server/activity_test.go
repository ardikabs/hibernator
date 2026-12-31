/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	hibernatorv1alpha1 "github.com/ardikabs/hibernator/api/v1alpha1"
	"github.com/ardikabs/hibernator/internal/api/auth"
	v1 "github.com/ardikabs/hibernator/internal/api/v1"
	"github.com/ardikabs/hibernator/internal/wellknown"
)

type failingActivityStore struct {
	ActivityStore
	listErr   error
	recordErr error
}

func (f *failingActivityStore) List(ctx context.Context) ([]v1.ActivityEvent, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	return f.ActivityStore.List(ctx)
}

func (f *failingActivityStore) Record(ctx context.Context, ev v1.ActivityEvent, dedupeKey string) (bool, error) {
	if f.recordErr != nil {
		return false, f.recordErr
	}
	return f.ActivityStore.Record(ctx, ev, dedupeKey)
}

func TestListActivityFiltersAndPagination(t *testing.T) {
	store := NewMemoryActivityStore(20)
	env := newTestEnvWithConfig(t, testInterceptorNone(), nil, func(cfg *Config) {
		cfg.Activity = store
	})

	base := env.clock.Now().UTC()
	seed := []v1.ActivityEvent{
		{
			Id: "evt:1", Timestamp: base.Add(-4 * time.Minute),
			Category: v1.ActivityCategoryPlan, Kind: v1.ActivityEventKindPlanPhaseChanged, Severity: v1.ActivitySeverityInfo,
			ResourceKind: v1.FleetStreamResourceKindHibernatePlan, Namespace: "team-a", Name: "app-1", Title: "app-1 started Hibernating",
		},
		{
			Id: "evt:2", Timestamp: base.Add(-3 * time.Minute),
			Category: v1.ActivityCategoryException, Kind: v1.ActivityEventKindExceptionStateChanged, Severity: v1.ActivitySeverityWarning,
			ResourceKind: v1.FleetStreamResourceKindScheduleException, Namespace: "team-a", Name: "freeze", Title: "Exception freeze is Detached",
		},
		{
			Id: "evt:3", Timestamp: base.Add(-2 * time.Minute),
			Category: v1.ActivityCategoryConnector, Kind: v1.ActivityEventKindConnectorDegraded, Severity: v1.ActivitySeverityWarning,
			ResourceKind: v1.FleetStreamResourceKindCloudProvider, Namespace: "team-b", Name: "aws-prod", Title: "CloudProvider aws-prod is Not Ready",
		},
		{
			Id: "evt:4", Timestamp: base.Add(-1 * time.Minute),
			Category: v1.ActivityCategoryPlan, Kind: v1.ActivityEventKindPlanFailed, Severity: v1.ActivitySeverityError,
			ResourceKind: v1.FleetStreamResourceKindHibernatePlan, Namespace: "team-b", Name: "prod-api", Title: "prod-api entered Error",
		},
	}
	require.NoError(t, store.Seed(context.Background(), seed))

	adminToken := mintToken("github:alice")
	teamAToken := mintToken("github:bob", "group:team-a")

	t.Run("admin sees all events newest-first with retention capacity", func(t *testing.T) {
		rec := doReq(t, env.handler, http.MethodGet, "/api/v1/activity", adminToken, nil)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

		var resp v1.ActivityResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
		assert.Equal(t, 20, resp.RetentionCapacity)
		assert.False(t, resp.HasMore)
		require.Len(t, resp.Items, 4)
		assert.Equal(t, []string{"evt:4", "evt:3", "evt:2", "evt:1"}, []string{
			resp.Items[0].Id, resp.Items[1].Id, resp.Items[2].Id, resp.Items[3].Id,
		})
	})

	t.Run("per-item Casbin filtering hides unauthorized namespaces", func(t *testing.T) {
		rec := doReq(t, env.handler, http.MethodGet, "/api/v1/activity", teamAToken, nil)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

		var resp v1.ActivityResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
		require.Len(t, resp.Items, 2)
		assert.Equal(t, "evt:2", resp.Items[0].Id)
		assert.Equal(t, "evt:1", resp.Items[1].Id)
	})

	t.Run("query filters: namespace, category, severity, since, limit", func(t *testing.T) {
		rec := doReq(t, env.handler, http.MethodGet, "/api/v1/activity?namespace=team-b&category=plan&severity=error", adminToken, nil)
		require.Equal(t, http.StatusOK, rec.Code)
		var resp v1.ActivityResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
		require.Len(t, resp.Items, 1)
		assert.Equal(t, "evt:4", resp.Items[0].Id)

		since := url.QueryEscape(base.Add(-3 * time.Minute).Format(time.RFC3339))
		rec = doReq(t, env.handler, http.MethodGet, "/api/v1/activity?since="+since, adminToken, nil)
		require.Equal(t, http.StatusOK, rec.Code)
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
		require.Len(t, resp.Items, 2, "since filter must be strictly greater than timestamp")
		assert.Equal(t, "evt:4", resp.Items[0].Id)
		assert.Equal(t, "evt:3", resp.Items[1].Id)

		rec = doReq(t, env.handler, http.MethodGet, "/api/v1/activity?limit=2", adminToken, nil)
		require.Equal(t, http.StatusOK, rec.Code)
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
		require.Len(t, resp.Items, 2)
		assert.True(t, resp.HasMore)
	})

	t.Run("invalid query parameters return 400 bad_request", func(t *testing.T) {
		for _, path := range []string{
			"/api/v1/activity?category=invalid",
			"/api/v1/activity?severity=critical",
			"/api/v1/activity?limit=0",
			"/api/v1/activity?limit=201",
			"/api/v1/activity?since=not-a-timestamp",
		} {
			rec := doReq(t, env.handler, http.MethodGet, path, adminToken, nil)
			assert.Equal(t, http.StatusBadRequest, rec.Code, path)
		}
	})
}

func TestListActivityEmptyEncodesJSONArrayAndHandlesStoreErrors(t *testing.T) {
	adminToken := mintToken("github:alice")

	t.Run("empty store returns [] not null", func(t *testing.T) {
		env := newTestEnv(t)
		rec := doReq(t, env.handler, http.MethodGet, "/api/v1/activity", adminToken, nil)
		require.Equal(t, http.StatusOK, rec.Code)
		assert.Contains(t, rec.Body.String(), `"items":[]`)
	})

	t.Run("store list error returns 503 service_unavailable", func(t *testing.T) {
		env := newTestEnvWithConfig(t, testInterceptorNone(), nil, func(cfg *Config) {
			cfg.Activity = &failingActivityStore{
				ActivityStore: NewMemoryActivityStore(10),
				listErr:       errors.New("valkey connection refused"),
			}
		})
		rec := doReq(t, env.handler, http.MethodGet, "/api/v1/activity", adminToken, nil)
		require.Equal(t, http.StatusServiceUnavailable, rec.Code)
		assert.Equal(t, "service_unavailable", decodeError(t, rec.Body.Bytes()).Code)
	})
}

func TestListActivityPerKindCasbinIsolation(t *testing.T) {
	const boardOnlyPolicy = `
p, role:board-only, statusboard, get, team-a/*, allow
g, github:viewer, role:board-only
`
	handler, _, _ := newAuditTestServer(t, boardOnlyPolicy)
	// Confirm route authorization passes for statusboard-only user and denies unauthorized user.
	viewerToken := mintToken("github:viewer")
	rec := doReq(t, handler, http.MethodGet, "/api/v1/activity", viewerToken, nil)
	require.Equal(t, http.StatusOK, rec.Code)

	unauthToken := mintToken("github:nobody")
	rec = doReq(t, handler, http.MethodGet, "/api/v1/activity", unauthToken, nil)
	require.Equal(t, http.StatusForbidden, rec.Code)

	// Verify per-item filtering hides exceptions/connectors from statusboard-only user.
	enforcer, err := auth.NewEnforcer(boardOnlyPolicy, "")
	require.NoError(t, err)
	mw, err := auth.NewMiddleware(auth.MiddlewareConfig{Authenticator: testAuthenticator{}, Enforcer: enforcer})
	require.NoError(t, err)
	store := NewMemoryActivityStore(10)
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	require.NoError(t, store.Seed(context.Background(), []v1.ActivityEvent{
		{Id: "p1", Timestamp: now, Category: v1.ActivityCategoryPlan, Kind: v1.ActivityEventKindPlanCreated, Severity: v1.ActivitySeverityInfo, ResourceKind: v1.FleetStreamResourceKindHibernatePlan, Namespace: "team-a", Name: "app", Title: "plan"},
		{Id: "e1", Timestamp: now, Category: v1.ActivityCategoryException, Kind: v1.ActivityEventKindExceptionCreated, Severity: v1.ActivitySeverityInfo, ResourceKind: v1.FleetStreamResourceKindScheduleException, Namespace: "team-a", Name: "exc", Title: "exc"},
		{Id: "c1", Timestamp: now, Category: v1.ActivityCategoryConnector, Kind: v1.ActivityEventKindConnectorCreated, Severity: v1.ActivitySeverityInfo, ResourceKind: v1.FleetStreamResourceKindCloudProvider, Namespace: "team-a", Name: "aws", Title: "cp"},
	}))
	env := newTestEnvWithConfig(t, testInterceptorNone(), nil, func(cfg *Config) {
		cfg.Auth = mw
		cfg.Enforcer = enforcer
		cfg.Activity = store
	})
	rec = doReq(t, env.handler, http.MethodGet, "/api/v1/activity", viewerToken, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	var resp v1.ActivityResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Len(t, resp.Items, 1)
	assert.Equal(t, "p1", resp.Items[0].Id)
}

func TestAPIWritesRecordActivityWithActorAndDeduplicateWithInformer(t *testing.T) {
	store := NewMemoryActivityStore(50)
	env := newTestEnvWithConfig(t, testInterceptorNone(), nil, func(cfg *Config) {
		cfg.Activity = store
	})
	adminToken := mintToken("github:alice")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sub, err := env.bus.SubscribeFleetEvents(ctx)
	require.NoError(t, err)

	// 1. CreatePlan records plan.created with actor and publishes SSE activity frame.
	createReq := v1.CreatePlanRequest{
		Metadata: v1.CreateObjectMetadata{Namespace: "team-a", Name: "web"},
		Spec:     planRequestWithConnectorNS("team-a", nil),
	}
	rec := doReq(t, env.handler, http.MethodPost, "/api/v1/plans", adminToken, createReq)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	var createdPlan hibernatorv1alpha1.HibernatePlan
	require.NoError(t, env.client.Get(ctx, types.NamespacedName{Namespace: "team-a", Name: "web"}, &createdPlan))

	select {
	case ev := <-sub:
		assert.Equal(t, v1.FleetStreamEventTypeActivity, ev.Type)
		require.NotNil(t, ev.Activity)
		assert.Equal(t, v1.ActivityEventKindPlanCreated, ev.Activity.Kind)
		assert.Equal(t, "github:alice", ptr.Deref(ev.Activity.Actor, ""))
	case <-time.After(time.Second):
		t.Fatal("expected activity SSE frame on CreatePlan")
	}

	// Simulate informer receiving the exact same created object: must deduplicate!
	infCand := buildPlanCreatedActivity(&createdPlan, "", env.clock.Now().UTC())
	recordActivity(ctx, store, env.bus, env.server.log, infCand.event, infCand.dedupeKey)
	items, err := store.List(ctx)
	require.NoError(t, err)
	require.Len(t, items, 1, "informer duplicate must not create a second activity event")
	assert.Equal(t, "github:alice", ptr.Deref(items[0].Actor, ""), "API actor must be preserved")

	// 2. RunPlanAction records plan.action with actor and deduplicates against informer diff.
	createdPlan.Status.Phase = hibernatorv1alpha1.PhaseActive
	require.NoError(t, env.client.Update(ctx, &createdPlan))
	beforePatch := createdPlan.DeepCopy()

	rec = doReq(t, env.handler, http.MethodPost, "/api/v1/plans/team-a/web/actions/override", adminToken, v1.PlanActionRequest{
		Target: ptr.To(v1.OverridePhaseTargetHibernate),
	})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var afterPatch hibernatorv1alpha1.HibernatePlan
	require.NoError(t, env.client.Get(ctx, types.NamespacedName{Namespace: "team-a", Name: "web"}, &afterPatch))

	// Informer diff produces the same dedupeKey and must deduplicate.
	diffCands := diffPlanUpdate(beforePatch, &afterPatch, env.clock.Now().UTC())
	require.Len(t, diffCands, 1)
	recordActivity(ctx, store, env.bus, env.server.log, diffCands[0].event, diffCands[0].dedupeKey)

	items, err = store.List(ctx)
	require.NoError(t, err)
	require.Len(t, items, 2)
	assert.Equal(t, v1.ActivityEventKindPlanAction, items[0].Kind)
	assert.Equal(t, "github:alice", ptr.Deref(items[0].Actor, ""))
	assert.Equal(t, "override", ptr.Deref(items[0].Trigger, ""))

	// 3. DeletePlan records plan.deleted with actor.
	rec = doReq(t, env.handler, http.MethodDelete, "/api/v1/plans/team-a/web", adminToken, nil)
	require.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())

	// 4. CreateException & DeleteException record exception.created / exception.deleted with actor.
	now := env.clock.Now().UTC()
	rec = doReq(t, env.handler, http.MethodPost, "/api/v1/exceptions", adminToken, v1.CreateExceptionRequest{
		Metadata: v1.CreateObjectMetadata{Namespace: "team-a", Name: "freeze"},
		Spec: v1.ScheduleExceptionSpec{
			PlanRef:    v1.PlanReference{Name: "web"},
			Type:       v1.ExceptionTypeAwake,
			ValidFrom:  now,
			ValidUntil: now.Add(2 * time.Hour),
			Windows:    []v1.OffHourWindow{{Start: "00:00", End: "23:59", DaysOfWeek: []v1.DayOfWeek{v1.DayOfWeekMON}}},
		},
	})
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	rec = doReq(t, env.handler, http.MethodDelete, "/api/v1/exceptions/team-a/freeze", adminToken, nil)
	require.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())

	// 5. CreateConnector & DeleteConnector record connector.created / connector.deleted with actor.
	rec = doReq(t, env.handler, http.MethodPost, "/api/v1/connectors", adminToken, awsCreateRequest("team-a", "aws-dev"))
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	rec = doReq(t, env.handler, http.MethodDelete, "/api/v1/connectors/CloudProvider/team-a/aws-dev", adminToken, nil)
	require.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())

	items, err = store.List(ctx)
	require.NoError(t, err)
	require.Len(t, items, 7)
	assert.Equal(t, []v1.ActivityEventKind{
		v1.ActivityEventKindConnectorDeleted,
		v1.ActivityEventKindConnectorCreated,
		v1.ActivityEventKindExceptionDeleted,
		v1.ActivityEventKindExceptionCreated,
		v1.ActivityEventKindPlanDeleted,
		v1.ActivityEventKindPlanAction,
		v1.ActivityEventKindPlanCreated,
	}, []v1.ActivityEventKind{
		items[0].Kind, items[1].Kind, items[2].Kind, items[3].Kind, items[4].Kind, items[5].Kind, items[6].Kind,
	})
	for _, ev := range items {
		assert.Equal(t, "github:alice", ptr.Deref(ev.Actor, ""), "event %s must attribute actor", ev.Kind)
	}
}

func TestAPIWriteSucceedsWhenActivityRecordFails(t *testing.T) {
	env := newTestEnvWithConfig(t, testInterceptorNone(), nil, func(cfg *Config) {
		cfg.Activity = &failingActivityStore{
			ActivityStore: NewMemoryActivityStore(10),
			recordErr:     errors.New("valkey down"),
		}
	})
	adminToken := mintToken("github:alice")

	plan := baseTestPlan("team-a", "web", hibernatorv1alpha1.PhaseActive, map[string]string{
		wellknown.LabelManagedBy: wellknown.AppName,
	})
	require.NoError(t, env.client.Create(context.Background(), plan))

	rec := doReq(t, env.handler, http.MethodDelete, "/api/v1/plans/team-a/web", adminToken, nil)
	require.Equal(t, http.StatusNoContent, rec.Code, "activity store failure must not fail API write")
}

func TestRepeatedDeleteOnTerminatingResourcesSkipsDuplicateActivity(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	store := NewMemoryActivityStore(20)
	store.now = func() time.Time { return now }

	env := newTestEnvWithConfig(t, testInterceptorNone(), nil, func(cfg *Config) {
		cfg.Activity = store
	})
	adminToken := mintToken("github:alice")

	plan := baseTestPlan("team-a", "terminating-plan", hibernatorv1alpha1.PhaseActive, map[string]string{
		wellknown.LabelManagedBy: wellknown.AppName,
	})
	plan.Finalizers = []string{"hibernator.ardikabs.com/cleanup"}
	require.NoError(t, env.client.Create(context.Background(), plan))

	exc := &hibernatorv1alpha1.ScheduleException{
		ObjectMeta: metav1.ObjectMeta{
			Namespace:  "team-a",
			Name:       "terminating-exc",
			Labels:     map[string]string{wellknown.LabelManagedBy: wellknown.AppName},
			Finalizers: []string{"hibernator.ardikabs.com/cleanup"},
		},
		Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
			PlanRef:    hibernatorv1alpha1.PlanReference{Name: "terminating-plan"},
			Type:       hibernatorv1alpha1.ExceptionAwake,
			ValidFrom:  metav1.NewTime(now),
			ValidUntil: metav1.NewTime(now.Add(2 * time.Hour)),
			Windows:    []hibernatorv1alpha1.OffHourWindow{{Start: "00:00", End: "23:59", DaysOfWeek: []string{"MON"}}},
		},
	}
	require.NoError(t, env.client.Create(context.Background(), exc))

	// First DELETE marks each object terminating (sets DeletionTimestamp) and records one event.
	rec := doReq(t, env.handler, http.MethodDelete, "/api/v1/plans/team-a/terminating-plan", adminToken, nil)
	require.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())

	rec = doReq(t, env.handler, http.MethodDelete, "/api/v1/exceptions/team-a/terminating-exc", adminToken, nil)
	require.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())

	items, err := store.List(context.Background())
	require.NoError(t, err)
	require.Len(t, items, 2)

	// Expire the store's dedupe window so only the DeletionTimestamp check prevents duplicates.
	now = now.Add(defaultActivityDedupeTTL + time.Second)

	// Second DELETE on already-terminating resources must NOT emit duplicate *.deleted events.
	rec = doReq(t, env.handler, http.MethodDelete, "/api/v1/plans/team-a/terminating-plan", adminToken, nil)
	require.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())

	rec = doReq(t, env.handler, http.MethodDelete, "/api/v1/exceptions/team-a/terminating-exc", adminToken, nil)
	require.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())

	items, err = store.List(context.Background())
	require.NoError(t, err)
	assert.Len(t, items, 2, "repeated DELETE on already-terminating resources must not emit duplicate deleted events")
}

func testInterceptorNone() interceptor.Funcs {
	return interceptor.Funcs{}
}
