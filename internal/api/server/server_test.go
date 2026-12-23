/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clocktesting "k8s.io/utils/clock/testing"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	hibernatorv1alpha1 "github.com/ardikabs/hibernator/api/v1alpha1"
	"github.com/ardikabs/hibernator/internal/api/auth"
	"github.com/ardikabs/hibernator/internal/api/ownership"
	"github.com/ardikabs/hibernator/internal/api/readiness"
	v1 "github.com/ardikabs/hibernator/internal/api/v1"
	"github.com/ardikabs/hibernator/internal/cost/costtest"
	"github.com/ardikabs/hibernator/internal/restore"
	"github.com/ardikabs/hibernator/internal/streaming/pubsub"
	"github.com/ardikabs/hibernator/internal/wellknown"
)

const testRBACPolicy = `
p, role:admin, *, *, */*, allow
p, role:team-a-rw, statusboard, get, team-a/*, allow
p, role:team-a-rw, timeline, get, team-a/*, allow
p, role:team-a-rw, plans, *, team-a/*, allow
p, role:team-a-rw, exceptions, *, team-a/*, allow
p, role:team-a-rw, connectors, *, team-a/*, allow
p, role:team-a-rw, logs, get, team-a/*, allow
p, role:shared-connector-reader, connectors, get, shared/*, allow
p, role:team-a-restore, restore, get, team-a/*, allow

g, github:alice, role:admin
g, group:team-a, role:team-a-rw
g, group:shared-readers, role:shared-connector-reader
g, group:team-a-restore, role:team-a-restore
`

type testEnv struct {
	server  *Server
	handler http.Handler
	client  client.Client
	bus     *MemoryStreamBus
	cache   *spyViewCache
	clock   *clocktesting.FakeClock
}

type spyViewCache struct {
	enabled   bool
	pingErr   error
	epoch     atomic.Int64
	store     map[string][]byte
	gets      atomic.Int64
	sets      atomic.Int64
	bumpCalls atomic.Int64
}

func newSpyViewCache() *spyViewCache {
	return &spyViewCache{
		enabled: true,
		store:   make(map[string][]byte),
	}
}

func (c *spyViewCache) Enabled() bool { return c.enabled }
func (c *spyViewCache) Close() error  { return nil }
func (c *spyViewCache) Ping(context.Context) error {
	return c.pingErr
}
func (c *spyViewCache) Epoch(context.Context) (int64, error) {
	return c.epoch.Load(), nil
}
func (c *spyViewCache) BumpEpoch(context.Context) error {
	c.bumpCalls.Add(1)
	c.epoch.Add(1)
	return nil
}
func (c *spyViewCache) Get(ctx context.Context, key string) ([]byte, bool, error) {
	c.gets.Add(1)
	e, _ := c.Epoch(ctx)
	b, ok := c.store[formatViewCacheKey(e, key)]
	return b, ok, nil
}
func (c *spyViewCache) SetForEpoch(_ context.Context, epoch int64, key string, data []byte, _ time.Duration) error {
	c.sets.Add(1)
	c.store[formatViewCacheKey(epoch, key)] = append([]byte(nil), data...)
	return nil
}

func newTestEnv(t *testing.T, objects ...client.Object) *testEnv {
	t.Helper()
	return newTestEnvWithInterceptor(t, interceptor.Funcs{}, objects...)
}

// newTestEnvWithInterceptor builds a testEnv whose fake client routes calls
// through funcs, letting tests inject side effects mid-request.
func newTestEnvWithInterceptor(t *testing.T, funcs interceptor.Funcs, objects ...client.Object) *testEnv {
	t.Helper()
	return newTestEnvWithCache(t, funcs, nil, objects...)
}

// newTestEnvWithCache is newTestEnvWithInterceptor with a separate cached client: when
// wrapCache is set, the server's Client is wrapCache(fc) and its APIReader is fc itself, as in
// production where mgr.GetClient() reads an informer cache and mgr.GetAPIReader() does not.
func newTestEnvWithCache(t *testing.T, funcs interceptor.Funcs, wrapCache func(client.WithWatch) client.Client, objects ...client.Object) *testEnv {
	t.Helper()
	return newTestEnvWithConfig(t, funcs, wrapCache, func(cfg *Config) {
		// Synthetic rates for the regions the cost tests use, so projections are exact and offline.
		cfg.CostPricer = costtest.FixturePricer(t, "ap-southeast-1", "eu-west-1")
	}, objects...)
}

// newTestEnvWithConfig is newTestEnvWithCache with a hook on the server Config, so a test
// can change what the server is built from (for instance leave the cost pricer unset).
func newTestEnvWithConfig(t *testing.T, funcs interceptor.Funcs, wrapCache func(client.WithWatch) client.Client, mutate func(*Config), objects ...client.Object) *testEnv {
	t.Helper()
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, hibernatorv1alpha1.AddToScheme(scheme))

	fc := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).WithInterceptorFuncs(funcs).Build()
	var cached client.Client = fc
	var apiReader client.Reader
	if wrapCache != nil {
		cached = wrapCache(fc)
		apiReader = fc
	}
	clk := clocktesting.NewFakeClock(time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC))

	enforcer, err := auth.NewEnforcer(testRBACPolicy, "")
	require.NoError(t, err)

	mw, err := auth.NewMiddleware(auth.MiddlewareConfig{
		Authenticator: testAuthenticator{},
		Enforcer:      enforcer,
		Logger:        logr.Discard(),
	})
	require.NoError(t, err)

	bus := NewMemoryStreamBus()
	cache := newSpyViewCache()
	cfg := Config{
		Client:            cached,
		APIReader:         apiReader,
		Auth:              mw,
		Enforcer:          enforcer,
		Cache:             cache,
		Bus:               bus,
		Clock:             clk,
		Logger:            logr.Discard(),
		KeepAliveInterval: 50 * time.Millisecond,
	}
	if mutate != nil {
		mutate(&cfg)
	}
	srv, err := New(cfg)
	require.NoError(t, err)

	t.Cleanup(func() {
		_ = bus.Close()
	})

	return &testEnv{
		server:  srv,
		handler: srv.Handler(),
		client:  fc,
		bus:     bus,
		cache:   cache,
		clock:   clk,
	}
}

// testAuthenticator stands in for TokenReview: a token names its user directly,
// as "subject" or "subject|group,group" (see mintToken).
type testAuthenticator struct{}

func (testAuthenticator) Authenticate(_ context.Context, bearer string, _ http.Header) (*auth.Principal, error) {
	subject, groups, _ := strings.Cut(bearer, "|")
	if subject == "" {
		return nil, auth.ErrInvalidToken
	}
	p := &auth.Principal{Subject: subject, Email: subject + "@example.com"}
	if groups != "" {
		p.Groups = strings.Split(groups, ",")
	}
	return p, nil
}

func mintToken(sub string, groups ...string) string {
	if len(groups) == 0 {
		return sub
	}
	return sub + "|" + strings.Join(groups, ",")
}

func doReq(t *testing.T, handler http.Handler, method, target, token string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		require.NoError(t, err)
		reader = bytes.NewReader(raw)
	}
	req := httptest.NewRequest(method, target, reader)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func baseTestPlan(ns, name string, phase hibernatorv1alpha1.PlanPhase, labels map[string]string) *hibernatorv1alpha1.HibernatePlan {
	return &hibernatorv1alpha1.HibernatePlan{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: ns,
			Name:      name,
			Labels:    labels,
		},
		Spec: hibernatorv1alpha1.HibernatePlanSpec{
			Schedule: hibernatorv1alpha1.Schedule{
				Timezone: "UTC",
				OffHours: []hibernatorv1alpha1.OffHourWindow{{
					Start:      "20:00",
					End:        "06:00",
					DaysOfWeek: []string{"MON", "TUE", "WED", "THU", "FRI"},
				}},
			},
			Execution: hibernatorv1alpha1.Execution{
				Strategy: hibernatorv1alpha1.ExecutionStrategy{
					Type: hibernatorv1alpha1.StrategySequential,
				},
			},
			Targets: []hibernatorv1alpha1.Target{{
				Name: "db",
				Type: "rds",
				ConnectorRef: hibernatorv1alpha1.ConnectorRef{
					Kind: "CloudProvider",
					Name: "aws-prod",
				},
			}},
		},
		Status: hibernatorv1alpha1.HibernatePlanStatus{
			Phase:          phase,
			CurrentCycleID: "cyc-1",
		},
	}
}

func TestStartGatesReadinessOnListener(t *testing.T) {
	t.Run("ready only while the listener is bound", func(t *testing.T) {
		env := newTestEnv(t)
		srv := env.server
		srv.bindAddr = "127.0.0.1:0"
		require.Error(t, srv.ReadyCheck(nil), "not ready before Start")

		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- srv.Start(ctx) }()
		require.Eventually(t, func() bool { return srv.ReadyCheck(nil) == nil }, 2*time.Second, 5*time.Millisecond)

		cancel()
		select {
		case err := <-done:
			require.NoError(t, err)
		case <-time.After(5 * time.Second):
			t.Fatal("Start did not return after cancellation")
		}
		assert.Error(t, srv.ReadyCheck(nil), "not ready after shutdown")
	})

	t.Run("bind failure returns from Start", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)
		t.Cleanup(func() { _ = ln.Close() })

		env := newTestEnv(t)
		srv := env.server
		srv.bindAddr = ln.Addr().String()

		done := make(chan error, 1)
		go func() { done <- srv.Start(context.Background()) }()
		select {
		case err := <-done:
			require.Error(t, err)
			assert.Contains(t, err.Error(), "listen on hibernator-api address")
		case <-time.After(5 * time.Second):
			t.Fatal("Start did not return on bind failure")
		}
		assert.Error(t, srv.ReadyCheck(nil))
	})
}

// Graceful shutdown waits for in-flight requests, and an SSE stream never ends
// by itself, so without help every open stream pins shutdown to its full timeout.
func TestStartShutdownEndsOpenSSEStreamsPromptly(t *testing.T) {
	env := newTestEnv(t)
	srv := env.server

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	srv.bindAddr = ln.Addr().String()
	require.NoError(t, ln.Close())

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- srv.Start(ctx) }()
	require.Eventually(t, func() bool { return srv.ReadyCheck(nil) == nil }, 2*time.Second, 5*time.Millisecond)

	token := mintToken("github:alice", "group:team-a")
	streams := []string{"/api/v1/stream/events", "/api/v1/stream/logs/team-a/app/exec-1"}
	bodies := make(chan error, len(streams))
	for _, path := range streams {
		req, err := http.NewRequest(http.MethodGet, "http://"+srv.bindAddr+path, nil)
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, resp.StatusCode)
		t.Cleanup(func() { _ = resp.Body.Close() })
		go func() {
			_, err := io.Copy(io.Discard, resp.Body)
			bodies <- err
		}()
	}

	start := time.Now()
	cancel()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("Start did not return: open SSE streams are holding shutdown")
	}
	assert.Less(t, time.Since(start), 3*time.Second, "shutdown must not wait out defaultShutdownTimeout")

	for range streams {
		select {
		case <-bodies:
		case <-time.After(2 * time.Second):
			t.Fatal("an SSE stream was left open after shutdown")
		}
	}
}

func TestHealthzAndMe(t *testing.T) {
	env := newTestEnv(t)

	// Public healthz succeeds without token.
	rec := doReq(t, env.handler, http.MethodGet, "/api/v1/healthz", "", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	var health v1.HealthResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &health))
	assert.Equal(t, v1.HealthStatusOk, health.Status)
	assert.Equal(t, v1.ValkeyHealthStatusOk, health.Valkey.Status)

	// Degraded Valkey reports degraded status.
	env.cache.pingErr = errors.New("connection refused")
	rec = doReq(t, env.handler, http.MethodGet, "/api/v1/healthz", "", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &health))
	assert.Equal(t, v1.HealthStatusDegraded, health.Status)
	assert.Equal(t, v1.ValkeyHealthStatusUnavailable, health.Valkey.Status)

	// /me returns principal, effective roles, and scoped Casbin capabilities.
	teamAToken := mintToken("github:bob", "group:team-a")
	rec = doReq(t, env.handler, http.MethodGet, "/api/v1/me", teamAToken, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	var me v1.CurrentUserResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &me))
	assert.Equal(t, "github:bob", me.Subject)
	assert.Equal(t, []string{"group:team-a"}, me.Groups)
	assert.Equal(t, []string{"role:team-a-rw"}, me.Roles)
	require.NotEmpty(t, me.Permissions.Rules)

	// The deleted revoke endpoint is not routable any more.
	rec = doReq(t, env.handler, http.MethodPost, "/api/v1/auth/revoke", teamAToken, nil)
	require.Equal(t, http.StatusNotFound, rec.Code)
}

func TestHealthzReportsConfiguredValkeyThatFellBack(t *testing.T) {
	env := newTestEnv(t)

	newServer := func(valkeyConfigured bool) *Server {
		srv, err := New(Config{
			Client:           env.client,
			Auth:             env.server.auth,
			Enforcer:         env.server.enforcer,
			Cache:            NoopViewCache{},
			Bus:              env.bus,
			ValkeyConfigured: valkeyConfigured,
		})
		require.NoError(t, err)
		return srv
	}

	t.Run("configured but on in-memory fallback is degraded", func(t *testing.T) {
		rec := doReq(t, newServer(true).Handler(), http.MethodGet, "/api/v1/healthz", "", nil)
		require.Equal(t, http.StatusOK, rec.Code)
		var health v1.HealthResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &health))
		assert.Equal(t, v1.HealthStatusDegraded, health.Status)
		assert.Equal(t, v1.ValkeyHealthStatusUnavailable, health.Valkey.Status)
		assert.Contains(t, ptr.Deref(health.Valkey.Message, ""), "configured but not connected")
	})

	t.Run("not configured stays ok and disabled", func(t *testing.T) {
		rec := doReq(t, newServer(false).Handler(), http.MethodGet, "/api/v1/healthz", "", nil)
		require.Equal(t, http.StatusOK, rec.Code)
		var health v1.HealthResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &health))
		assert.Equal(t, v1.HealthStatusOk, health.Status)
		assert.Equal(t, v1.ValkeyHealthStatusDisabled, health.Valkey.Status)
	})
}

func TestCurrentUserScopeIsDenyAware(t *testing.T) {
	env := newTestEnv(t)
	require.NoError(t, env.server.enforcer.Reload(`
p, role:admin, *, *, */*, allow
p, role:team-a-rw, plans, *, team-a/*, allow
p, github:alice, plans, delete, prod/*, deny
p, github:alice, connectors, *, */*, deny

g, github:alice, role:admin
g, group:team-a, role:team-a-rw
`, ""))

	getMe := func(t *testing.T, token string) map[string]v1.PermissionRule {
		t.Helper()
		rec := doReq(t, env.handler, http.MethodGet, "/api/v1/me", token, nil)
		require.Equal(t, http.StatusOK, rec.Code)
		var me v1.CurrentUserResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &me))
		byRes := make(map[string]v1.PermissionRule, len(me.Permissions.Rules))
		for _, r := range me.Permissions.Rules {
			byRes[r.Resource] = r
		}
		return byRes
	}

	alice := getMe(t, mintToken("github:alice", "group:team-a"))

	// Wildcard admin allow, but a prod/* delete deny: plans must not be advertised as */*.
	require.Contains(t, alice, auth.ResourcePlans)
	assert.ElementsMatch(t, append([]string{"get", "create", "update", "delete"}, auth.PlanActions()...), alice[auth.ResourcePlans].Actions)
	assert.Equal(t, "scoped", *alice[auth.ResourcePlans].Scope)

	// Unaffected resources keep the global scope.
	require.Contains(t, alice, auth.ResourceExceptions)
	assert.Equal(t, "*/*", *alice[auth.ResourceExceptions].Scope)

	// A */* deny on every action removes the resource entirely.
	assert.NotContains(t, alice, auth.ResourceConnectors)

	// A token claiming a role directly gains nothing.
	forged := getMe(t, mintToken("role:admin", "role:admin"))
	assert.Empty(t, forged)
}

func TestStatusBoardFilteringCacheAndTenantIsolation(t *testing.T) {
	now := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)
	restoreJSON, err := json.Marshal(restore.Data{
		Target:   "db",
		Executor: "rds",
		IsLive:   true,
		CycleID:  "cyc-1",
		State:    map[string]any{"instance:db-1": map[string]any{}},
	})
	require.NoError(t, err)

	planA := baseTestPlan("team-a", "app-a", hibernatorv1alpha1.PhaseActive, map[string]string{
		"team":                   "payments",
		"env":                    "staging",
		wellknown.LabelManagedBy: wellknown.AppName,
	})
	planB := baseTestPlan("team-b", "app-b", hibernatorv1alpha1.PhaseHibernated, map[string]string{
		"team": "analytics",
		"env":  "dev",
	})
	cmA := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: "team-a",
			Name:      restore.GetRestoreConfigMap("app-a"),
			Labels:    map[string]string{wellknown.LabelPlan: "app-a"},
		},
		Data: map[string]string{"db.json": string(restoreJSON)},
	}
	excA := &hibernatorv1alpha1.ScheduleException{
		ObjectMeta: metav1.ObjectMeta{Namespace: "team-a", Name: "release-freeze"},
		Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
			PlanRef:    hibernatorv1alpha1.PlanReference{Name: "app-a"},
			Type:       hibernatorv1alpha1.ExceptionSuspend,
			ValidFrom:  metav1.NewTime(now.Add(-time.Hour)),
			ValidUntil: metav1.NewTime(now.Add(2 * time.Hour)),
			Windows:    []hibernatorv1alpha1.OffHourWindow{{Start: "20:00", End: "06:00", DaysOfWeek: []string{"MON"}}},
		},
		Status: hibernatorv1alpha1.ScheduleExceptionStatus{State: hibernatorv1alpha1.ExceptionStateActive},
	}

	env := newTestEnv(t, planA, planB, cmA, excA)
	adminToken := mintToken("github:alice")
	teamAToken := mintToken("github:bob", "group:team-a")

	// Admin primes raw cache and sees both plans.
	rec := doReq(t, env.handler, http.MethodGet, "/api/v1/status-board", adminToken, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	var adminBoard v1.StatusBoardResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &adminBoard))
	require.Len(t, adminBoard.Items, 2)
	assert.Equal(t, 2, adminBoard.Summary.Total)
	assert.Equal(t, 1, adminBoard.Summary.AvailableNow)
	assert.Equal(t, int64(1), env.cache.sets.Load())

	// Team-A reads from the warm raw snapshot yet only sees team-a (no cross-tenant cache leak).
	rec = doReq(t, env.handler, http.MethodGet, "/api/v1/status-board", teamAToken, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	var teamABoard v1.StatusBoardResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &teamABoard))
	require.Len(t, teamABoard.Items, 1)
	assert.Equal(t, "team-a", teamABoard.Items[0].Namespace)
	assert.Equal(t, v1.ReadinessStatusReady, teamABoard.Items[0].Readiness.Status)
	assert.Equal(t, v1.OwnershipSourceHibernator, teamABoard.Items[0].Ownership.Source)
	require.Len(t, teamABoard.Items[0].ActiveExceptions, 1)
	require.NotNil(t, teamABoard.Items[0].NextEvent)

	// Query filters work for admin.
	rec = doReq(t, env.handler, http.MethodGet, "/api/v1/status-board?availableNow=false&executor=rds&team=analytics", adminToken, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	var filtered v1.StatusBoardResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &filtered))
	require.Len(t, filtered.Items, 1)
	assert.Equal(t, "app-b", filtered.Items[0].Name)
}

func TestStatusBoardSnapshotCachesOnlyRestoreConfigMaps(t *testing.T) {
	plan := baseTestPlan("team-a", "app-a", hibernatorv1alpha1.PhaseActive, nil)
	restoreCM := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: "team-a",
			Name:      restore.GetRestoreConfigMap("app-a"),
			Labels:    map[string]string{wellknown.LabelPlan: "app-a"},
		},
		Data: map[string]string{"db.json": "{}"},
	}
	systemCM := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Namespace: "kube-system", Name: "kubeadm-config"},
		Data:       map[string]string{"ClusterConfiguration": "secret-ish"},
	}
	rbacCM := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Namespace: "hibernator-system", Name: "hibernator-rbac-cm"},
		Data:       map[string]string{"policy.csv": testRBACPolicy},
	}
	appCM := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Namespace: "team-a", Name: "app-settings"},
		Data:       map[string]string{"DB_PASSWORD": "hunter2"},
	}

	env := newTestEnv(t, plan, restoreCM, systemCM, rbacCM, appCM)
	token := mintToken("github:alice")

	rec := doReq(t, env.handler, http.MethodGet, "/api/v1/status-board", token, nil)
	require.Equal(t, http.StatusOK, rec.Code)

	raw, ok := env.cache.store[formatViewCacheKey(0, statusBoardCacheKey)]
	require.True(t, ok, "status-board snapshot must be cached")
	var snap rawStatusBoardSnapshot
	require.NoError(t, json.Unmarshal(raw, &snap))

	keys := make([]string, 0, len(snap.ConfigMaps))
	for k := range snap.ConfigMaps {
		keys = append(keys, k)
	}
	assert.ElementsMatch(t, []string{"team-a/" + restore.GetRestoreConfigMap("app-a")}, keys)
	assert.NotContains(t, string(raw), "hunter2")
	assert.NotContains(t, string(raw), "secret-ish")
}

func TestStatusBoardSnapshotPinnedToEpochReadBeforeListing(t *testing.T) {
	plan := baseTestPlan("team-a", "app-a", hibernatorv1alpha1.PhaseActive, nil)

	// A concurrent watcher event bumps the epoch while the snapshot is being
	// listed; the stale snapshot must not land under the post-bump epoch.
	var env *testEnv
	env = newTestEnvWithInterceptor(t, interceptor.Funcs{
		List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
			if _, isCM := list.(*corev1.ConfigMapList); isCM {
				require.NoError(t, env.cache.BumpEpoch(ctx))
			}
			return c.List(ctx, list, opts...)
		},
	}, plan)
	token := mintToken("github:alice")

	rec := doReq(t, env.handler, http.MethodGet, "/api/v1/status-board", token, nil)
	require.Equal(t, http.StatusOK, rec.Code)

	assert.Equal(t, int64(1), env.cache.epoch.Load())
	_, atOldEpoch := env.cache.store[formatViewCacheKey(0, statusBoardCacheKey)]
	_, atNewEpoch := env.cache.store[formatViewCacheKey(1, statusBoardCacheKey)]
	assert.True(t, atOldEpoch, "snapshot must be stored under the epoch read before listing")
	assert.False(t, atNewEpoch, "snapshot listed before the bump must not be served at the new epoch")
}

func TestTimelineAndUpcomingEvents(t *testing.T) {
	now := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC) // Monday
	plan := baseTestPlan("team-a", "nightly", hibernatorv1alpha1.PhaseActive, nil)
	exc := &hibernatorv1alpha1.ScheduleException{
		ObjectMeta: metav1.ObjectMeta{Namespace: "team-a", Name: "late-release"},
		Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
			PlanRef:    hibernatorv1alpha1.PlanReference{Name: "nightly"},
			Type:       hibernatorv1alpha1.ExceptionSuspend,
			ValidFrom:  metav1.NewTime(now),
			ValidUntil: metav1.NewTime(now.Add(24 * time.Hour)),
			Windows:    []hibernatorv1alpha1.OffHourWindow{{Start: "21:00", End: "23:00", DaysOfWeek: []string{"MON"}}},
		},
		Status: hibernatorv1alpha1.ScheduleExceptionStatus{State: hibernatorv1alpha1.ExceptionStateActive},
	}

	env := newTestEnv(t, plan, exc)
	token := mintToken("github:bob", "group:team-a")

	// Invalid range rejected with 400.
	rec := doReq(t, env.handler, http.MethodGet, "/api/v1/timeline?from=2026-12-01T00:00:00Z&to=2026-11-30T00:00:00Z", token, nil)
	require.Equal(t, http.StatusBadRequest, rec.Code)

	// Valid timeline projects base + suspend segments.
	rec = doReq(t, env.handler, http.MethodGet, "/api/v1/timeline?from=2026-11-30T18:00:00Z&to=2026-12-01T08:00:00Z", token, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	var tl v1.TimelineResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &tl))
	require.Len(t, tl.Plans, 1)
	var sawSuspend bool
	for _, seg := range tl.Plans[0].Segments {
		if seg.Layer == v1.TimelineLayerSuspend {
			sawSuspend = true
			assert.Equal(t, "late-release", ptr.Deref(seg.ExceptionName, ""))
		}
	}
	assert.True(t, sawSuspend)

	// Upcoming events returns chronological events.
	rec = doReq(t, env.handler, http.MethodGet, "/api/v1/events/upcoming?limit=3", token, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	var upcoming v1.UpcomingEventsResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &upcoming))
	require.Len(t, upcoming.Events, 3)
	assert.Equal(t, v1.ScheduleEventOperationHibernate, upcoming.Events[0].Operation)
	assert.Equal(t, v1.ScheduleEventOperationWakeUp, upcoming.Events[1].Operation)
	assert.True(t, upcoming.Events[1].Time.After(upcoming.Events[0].Time))

	// The suspend is valid all day, but its 21:00-23:00 window does not cover
	// the 20:00 base hibernate, so only the 21:00 wakeup is blamed on it.
	assert.True(t, upcoming.Events[0].Time.Equal(time.Date(2026, 11, 30, 20, 0, 0, 0, time.UTC)))
	assert.Equal(t, "base schedule", upcoming.Events[0].Cause)
	assert.Nil(t, upcoming.Events[0].ExceptionName)
	assert.True(t, upcoming.Events[1].Time.Equal(time.Date(2026, 11, 30, 21, 0, 0, 0, time.UTC)))
	assert.Equal(t, "suspend exception late-release", upcoming.Events[1].Cause)
	assert.Equal(t, "late-release", ptr.Deref(upcoming.Events[1].ExceptionName, ""))
}

func TestGetPlanNextEventAndUpcomingPlanFilter(t *testing.T) {
	now := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC) // Monday
	nightly := baseTestPlan("team-a", "nightly", hibernatorv1alpha1.PhaseActive, nil)
	weekend := baseTestPlan("team-a", "weekend", hibernatorv1alpha1.PhaseActive, nil)
	weekend.Spec.Schedule.OffHours = []hibernatorv1alpha1.OffHourWindow{
		{Start: "00:00", End: "23:59", DaysOfWeek: []string{"SAT", "SUN"}},
	}
	suspended := baseTestPlan("team-a", "paused", hibernatorv1alpha1.PhaseSuspended, nil)
	suspended.Spec.Suspend = true

	exc := &hibernatorv1alpha1.ScheduleException{
		ObjectMeta: metav1.ObjectMeta{Namespace: "team-a", Name: "early-off"},
		Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
			PlanRef:    hibernatorv1alpha1.PlanReference{Name: "nightly"},
			Type:       hibernatorv1alpha1.ExceptionExtend,
			ValidFrom:  metav1.NewTime(now),
			ValidUntil: metav1.NewTime(now.Add(24 * time.Hour)),
			Windows:    []hibernatorv1alpha1.OffHourWindow{{Start: "18:00", End: "20:00", DaysOfWeek: []string{"MON"}}},
		},
		Status: hibernatorv1alpha1.ScheduleExceptionStatus{State: hibernatorv1alpha1.ExceptionStateActive},
	}

	env := newTestEnv(t, nightly, weekend, suspended, exc)
	token := mintToken("github:bob", "group:team-a")

	// GetPlan returns nextEvent honouring active exceptions.
	rec := doReq(t, env.handler, http.MethodGet, "/api/v1/plans/team-a/nightly", token, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var gotNightly v1.HibernatePlan
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &gotNightly))
	require.NotNil(t, gotNightly.NextEvent)
	assert.Equal(t, v1.ScheduleEventOperationHibernate, gotNightly.NextEvent.Operation)
	assert.True(t, gotNightly.NextEvent.Time.Equal(time.Date(2026, 11, 30, 18, 0, 0, 0, time.UTC)))
	assert.Equal(t, "extend exception early-off", ptr.Deref(gotNightly.NextEvent.Cause, ""))
	assert.Equal(t, "early-off", ptr.Deref(gotNightly.NextEvent.ExceptionName, ""))

	// Suspended plans omit nextEvent.
	rec = doReq(t, env.handler, http.MethodGet, "/api/v1/plans/team-a/paused", token, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	var gotPaused v1.HibernatePlan
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &gotPaused))
	assert.Nil(t, gotPaused.NextEvent)

	// /api/v1/events/upcoming?plan=... returns only events for the matching plan and respects limit > 10.
	rec = doReq(t, env.handler, http.MethodGet, "/api/v1/events/upcoming?namespace=team-a&plan=nightly&limit=12", token, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var upcoming v1.UpcomingEventsResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &upcoming))
	require.Len(t, upcoming.Events, 12)
	for _, ev := range upcoming.Events {
		assert.Equal(t, "team-a", ev.PlanNamespace)
		assert.Equal(t, "nightly", ev.PlanName)
	}

	// Non-matching plan returns an empty list.
	rec = doReq(t, env.handler, http.MethodGet, "/api/v1/events/upcoming?namespace=team-a&plan=missing", token, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	var empty v1.UpcomingEventsResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &empty))
	assert.Empty(t, empty.Events)
}

func TestListExceptionsStateFilterTreatsEmptyStateAsPending(t *testing.T) {
	now := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)
	newExc := func(name string, state hibernatorv1alpha1.ExceptionState) *hibernatorv1alpha1.ScheduleException {
		return &hibernatorv1alpha1.ScheduleException{
			ObjectMeta: metav1.ObjectMeta{Namespace: "team-a", Name: name},
			Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
				PlanRef:    hibernatorv1alpha1.PlanReference{Name: "nightly"},
				Type:       hibernatorv1alpha1.ExceptionSuspend,
				ValidFrom:  metav1.NewTime(now.Add(time.Hour)),
				ValidUntil: metav1.NewTime(now.Add(48 * time.Hour)),
				Windows:    []hibernatorv1alpha1.OffHourWindow{{Start: "21:00", End: "23:00", DaysOfWeek: []string{"MON"}}},
			},
			Status: hibernatorv1alpha1.ScheduleExceptionStatus{State: state},
		}
	}

	// "fresh" has not been reconciled yet, so the controller has not written a state.
	env := newTestEnv(t,
		newExc("fresh", ""),
		newExc("queued", hibernatorv1alpha1.ExceptionStatePending),
		newExc("running", hibernatorv1alpha1.ExceptionStateActive),
	)
	token := mintToken("github:bob", "group:team-a")

	tests := []struct {
		query string
		want  []string
	}{
		{query: "?state=Pending", want: []string{"fresh", "queued"}},
		{query: "?state=Active", want: []string{"running"}},
		{query: "", want: []string{"fresh", "queued", "running"}},
	}
	for _, tt := range tests {
		t.Run("query="+tt.query, func(t *testing.T) {
			rec := doReq(t, env.handler, http.MethodGet, "/api/v1/exceptions"+tt.query, token, nil)
			require.Equal(t, http.StatusOK, rec.Code)
			var resp v1.ExceptionListResponse
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
			names := make([]string, 0, len(resp.Items))
			for _, item := range resp.Items {
				names = append(names, item.Metadata.Name)
				// What the filter matches as Pending must also be reported as Pending.
				require.NotNil(t, item.Status.State, "%s reports no state", item.Metadata.Name)
				if item.Metadata.Name == "fresh" {
					assert.Equal(t, v1.ExceptionStatePending, *item.Status.State)
				}
			}
			assert.Equal(t, tt.want, names)
		})
	}
}

func TestPlansCRUDAndD10GitOpsProtection(t *testing.T) {
	argoPlan := baseTestPlan("team-a", "argo-plan", hibernatorv1alpha1.PhaseActive, map[string]string{
		"argocd.argoproj.io/instance": "platform-apps",
	})
	nakedPlan := baseTestPlan("team-a", "naked-plan", hibernatorv1alpha1.PhaseActive, nil)

	env := newTestEnv(t, argoPlan, nakedPlan)
	teamAToken := mintToken("github:bob", "group:team-a")

	// CreatePlan stamps managed-by=hibernator and part-of=hibernator.
	createBody := v1.CreatePlanRequest{
		Metadata: v1.CreateObjectMetadata{
			Namespace: "team-a",
			Name:      "ui-plan",
			Labels:    map[string]string{"team": "payments"},
		},
		Spec: v1.HibernatePlanSpec{
			Schedule: v1.Schedule{
				Timezone: "UTC",
				OffHours: []v1.OffHourWindow{{Start: "20:00", End: "06:00", DaysOfWeek: []v1.DayOfWeek{v1.DayOfWeekMON}}},
			},
			Execution: v1.Execution{
				Strategy: v1.ExecutionStrategy{Type: v1.ExecutionStrategyTypeSequential},
			},
			Targets: []v1.Target{{
				Name:         "db",
				Type:         "rds",
				ConnectorRef: v1.ConnectorRef{Kind: v1.ConnectorKindCloudProvider, Name: "aws-prod"},
				Parameters:   &v1.TargetParameters{"snapshotBeforeStop": true},
			}},
		},
	}
	rec := doReq(t, env.handler, http.MethodPost, "/api/v1/plans", teamAToken, createBody)
	require.Equal(t, http.StatusCreated, rec.Code)

	var created v1.HibernatePlan
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &created))
	assert.Equal(t, v1.OwnershipSourceHibernator, created.Ownership.Source)
	assert.True(t, created.Ownership.Editable)
	assert.Equal(t, readiness.StatusUnknown, readiness.Status(created.Readiness.Status))
	require.NotNil(t, created.Yaml)
	assert.Contains(t, *created.Yaml, "kind: HibernatePlan")
	assert.NotContains(t, *created.Yaml, "resourceVersion")

	var stored hibernatorv1alpha1.HibernatePlan
	require.NoError(t, env.client.Get(context.Background(), types.NamespacedName{Namespace: "team-a", Name: "ui-plan"}, &stored))
	assert.Equal(t, wellknown.AppName, stored.Labels[wellknown.LabelManagedBy])
	assert.Equal(t, wellknown.AppName, stored.Labels[wellknown.LabelPartOf])

	// Team-A cannot create in team-b (403).
	createForbidden := createBody
	createForbidden.Metadata.Namespace = "team-b"
	rec = doReq(t, env.handler, http.MethodPost, "/api/v1/plans", teamAToken, createForbidden)
	require.Equal(t, http.StatusForbidden, rec.Code)

	// D10: Updating or deleting Argo CD-managed plan fails with 409 Conflict + Ownership metadata.
	updateBody := v1.UpdatePlanRequest{Spec: createBody.Spec}
	rec = doReq(t, env.handler, http.MethodPut, "/api/v1/plans/team-a/argo-plan", teamAToken, updateBody)
	require.Equal(t, http.StatusConflict, rec.Code)
	var errResp v1.ErrorResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &errResp))
	assert.Equal(t, "gitops_managed", errResp.Code)
	require.NotNil(t, errResp.Ownership)
	assert.False(t, errResp.Ownership.Editable)
	assert.Equal(t, ownership.SourceGitOps, ownership.Source(errResp.Ownership.Source))

	rec = doReq(t, env.handler, http.MethodDelete, "/api/v1/plans/team-a/argo-plan", teamAToken, nil)
	require.Equal(t, http.StatusConflict, rec.Code)

	// Naked plan IS editable and deletable (D10).
	rec = doReq(t, env.handler, http.MethodPut, "/api/v1/plans/team-a/naked-plan", teamAToken, updateBody)
	require.Equal(t, http.StatusOK, rec.Code)
	rec = doReq(t, env.handler, http.MethodDelete, "/api/v1/plans/team-a/naked-plan", teamAToken, nil)
	require.Equal(t, http.StatusNoContent, rec.Code)
}

func TestExceptionsCRUDAndConnectors(t *testing.T) {
	now := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)
	argoPlan := baseTestPlan("team-a", "argo-plan", hibernatorv1alpha1.PhaseHibernated, map[string]string{
		"argocd.argoproj.io/instance": "platform-apps",
	})
	fluxExc := &hibernatorv1alpha1.ScheduleException{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: "team-a",
			Name:      "flux-exc",
			Labels:    map[string]string{"kustomize.toolkit.fluxcd.io/name": "infra"},
		},
		Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
			PlanRef:    hibernatorv1alpha1.PlanReference{Name: "argo-plan"},
			Type:       hibernatorv1alpha1.ExceptionSuspend,
			ValidFrom:  metav1.NewTime(now.Add(-48 * time.Hour)),
			ValidUntil: metav1.NewTime(now.Add(-1 * time.Hour)),
			Windows:    []hibernatorv1alpha1.OffHourWindow{{Start: "20:00", End: "06:00", DaysOfWeek: []string{"MON"}}},
		},
		Status: hibernatorv1alpha1.ScheduleExceptionStatus{State: hibernatorv1alpha1.ExceptionStateExpired},
	}
	cp := &hibernatorv1alpha1.CloudProvider{
		ObjectMeta: metav1.ObjectMeta{Namespace: "team-a", Name: "aws-prod"},
		Spec:       hibernatorv1alpha1.CloudProviderSpec{Type: hibernatorv1alpha1.CloudProviderAWS},
		Status: hibernatorv1alpha1.CloudProviderStatus{
			Ready:            true,
			AllowedExecutors: []string{"rds", "ec2"},
		},
	}
	kc := &hibernatorv1alpha1.K8SCluster{
		ObjectMeta: metav1.ObjectMeta{Namespace: "team-a", Name: "eks-dev"},
		Status: hibernatorv1alpha1.K8SClusterStatus{
			Ready:       true,
			ClusterType: hibernatorv1alpha1.ClusterTypeEKS,
		},
	}

	env := newTestEnv(t, argoPlan, fluxExc, cp, kc)
	teamAToken := mintToken("github:bob", "group:team-a")

	// Creating a ScheduleException targeting an Argo CD-managed plan IS allowed (D10).
	createExc := v1.CreateExceptionRequest{
		Metadata: v1.CreateObjectMetadata{
			Namespace: "team-a",
			Name:      "wake-now",
		},
		Spec: v1.ScheduleExceptionSpec{
			PlanRef:    v1.PlanReference{Name: "argo-plan"},
			Type:       v1.ExceptionTypeSuspend,
			ValidFrom:  now,
			ValidUntil: now.Add(4 * time.Hour),
			Windows:    []v1.OffHourWindow{{Start: "00:00", End: "23:59", DaysOfWeek: []v1.DayOfWeek{v1.DayOfWeekMON}}},
		},
	}
	rec := doReq(t, env.handler, http.MethodPost, "/api/v1/exceptions", teamAToken, createExc)
	require.Equal(t, http.StatusCreated, rec.Code)

	var created v1.ScheduleException
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &created))
	assert.Equal(t, v1.OwnershipSourceHibernator, created.Ownership.Source)
	assert.True(t, created.ExpiringSoon)
	assert.False(t, created.Stale)

	// Flux-managed exception is read-only (409) and flagged stale.
	rec = doReq(t, env.handler, http.MethodGet, "/api/v1/exceptions/team-a/flux-exc", teamAToken, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	var fetchedFlux v1.ScheduleException
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &fetchedFlux))
	assert.True(t, fetchedFlux.Stale)
	assert.False(t, fetchedFlux.Ownership.Editable)

	rec = doReq(t, env.handler, http.MethodDelete, "/api/v1/exceptions/team-a/flux-exc", teamAToken, nil)
	require.Equal(t, http.StatusConflict, rec.Code)

	// Connectors endpoint lists and filters CloudProvider / K8SCluster.
	rec = doReq(t, env.handler, http.MethodGet, "/api/v1/connectors?kind=CloudProvider", teamAToken, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	var conns v1.ConnectorListResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &conns))
	require.Len(t, conns.Items, 1)
	assert.Equal(t, "aws-prod", conns.Items[0].Name)
	assert.Equal(t, []string{"rds", "ec2"}, conns.Items[0].AllowedExecutors)
}

func TestUpdateExceptionGuardsAndPlanLabel(t *testing.T) {
	now := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)
	// A naked exception, created with kubectl: editable, and carrying no labels at all.
	naked := &hibernatorv1alpha1.ScheduleException{
		ObjectMeta: metav1.ObjectMeta{Namespace: "team-a", Name: "naked-exc"},
		Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
			PlanRef:    hibernatorv1alpha1.PlanReference{Name: "old-plan"},
			Type:       hibernatorv1alpha1.ExceptionSuspend,
			ValidFrom:  metav1.NewTime(now),
			ValidUntil: metav1.NewTime(now.Add(4 * time.Hour)),
			Windows:    []hibernatorv1alpha1.OffHourWindow{{Start: "20:00", End: "06:00", DaysOfWeek: []string{"MON"}}},
		},
	}
	env := newTestEnv(t, naked)
	token := mintToken("github:bob", "group:team-a")

	spec := func(plan string) v1.ScheduleExceptionSpec {
		return v1.ScheduleExceptionSpec{
			PlanRef:    v1.PlanReference{Name: plan},
			Type:       v1.ExceptionTypeSuspend,
			ValidFrom:  now,
			ValidUntil: now.Add(4 * time.Hour),
			Windows:    []v1.OffHourWindow{{Start: "20:00", End: "06:00", DaysOfWeek: []v1.DayOfWeek{v1.DayOfWeekMON}}},
		}
	}
	stored := func() hibernatorv1alpha1.ScheduleException {
		var got hibernatorv1alpha1.ScheduleException
		require.NoError(t, env.client.Get(context.Background(), types.NamespacedName{Namespace: "team-a", Name: "naked-exc"}, &got))
		return got
	}
	var errBody v1.ErrorResponse

	t.Run("stale resourceVersion is a conflict", func(t *testing.T) {
		rec := doReq(t, env.handler, http.MethodPut, "/api/v1/exceptions/team-a/naked-exc", token, v1.UpdateExceptionRequest{
			Metadata: &v1.UpdateObjectMetadata{ResourceVersion: ptr.To("stale-rv")},
			Spec:     spec("old-plan"),
		})
		require.Equal(t, http.StatusConflict, rec.Code)
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &errBody))
		assert.Equal(t, "conflict", errBody.Code)
	})

	t.Run("a GitOps marker label is rejected", func(t *testing.T) {
		rec := doReq(t, env.handler, http.MethodPut, "/api/v1/exceptions/team-a/naked-exc", token, v1.UpdateExceptionRequest{
			Metadata: &v1.UpdateObjectMetadata{Labels: map[string]string{"argocd.argoproj.io/instance": "apps"}},
			Spec:     spec("old-plan"),
		})
		require.Equal(t, http.StatusBadRequest, rec.Code)
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &errBody))
		assert.Equal(t, "protected_metadata", errBody.Code)
		assert.NotContains(t, stored().Labels, "argocd.argoproj.io/instance", "a rejected edit must not change the object")
	})

	t.Run("plan label is created on an object that had no labels", func(t *testing.T) {
		require.Empty(t, stored().Labels)
		rec := doReq(t, env.handler, http.MethodPut, "/api/v1/exceptions/team-a/naked-exc", token, v1.UpdateExceptionRequest{Spec: spec("new-plan")})
		require.Equal(t, http.StatusOK, rec.Code)
		assert.Equal(t, "new-plan", stored().Labels[wellknown.LabelPlan])
	})

	t.Run("plan label follows the plan reference", func(t *testing.T) {
		rec := doReq(t, env.handler, http.MethodPut, "/api/v1/exceptions/team-a/naked-exc", token, v1.UpdateExceptionRequest{Spec: spec("third-plan")})
		require.Equal(t, http.StatusOK, rec.Code)
		assert.Equal(t, "third-plan", stored().Labels[wellknown.LabelPlan])
	})

	t.Run("plan label is removed when the plan reference is cleared", func(t *testing.T) {
		rec := doReq(t, env.handler, http.MethodPut, "/api/v1/exceptions/team-a/naked-exc", token, v1.UpdateExceptionRequest{Spec: spec("")})
		require.Equal(t, http.StatusOK, rec.Code)
		assert.NotContains(t, stored().Labels, wellknown.LabelPlan)
	})
}

func TestWriteEndpointsRejectOversizedBodies(t *testing.T) {
	now := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)
	nakedPlan := baseTestPlan("team-a", "naked-plan", hibernatorv1alpha1.PhaseActive, nil)
	nakedExc := &hibernatorv1alpha1.ScheduleException{
		ObjectMeta: metav1.ObjectMeta{Namespace: "team-a", Name: "naked-exc"},
		Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
			PlanRef:    hibernatorv1alpha1.PlanReference{Name: "naked-plan"},
			Type:       hibernatorv1alpha1.ExceptionSuspend,
			ValidFrom:  metav1.NewTime(now),
			ValidUntil: metav1.NewTime(now.Add(time.Hour)),
			Windows:    []hibernatorv1alpha1.OffHourWindow{{Start: "20:00", End: "06:00", DaysOfWeek: []string{"MON"}}},
		},
	}
	env := newTestEnv(t, nakedPlan, nakedExc)
	token := mintToken("github:bob", "group:team-a")

	// A syntactically valid prefix whose label value alone exceeds the cap, so
	// only the size limit (not a JSON syntax error) can reject it.
	oversized := `{"metadata":{"namespace":"team-a","name":"big","labels":{"k":"` +
		strings.Repeat("a", maxJSONBodyBytes+1) + `"}}}`

	for _, tc := range []struct {
		method, target string
	}{
		{http.MethodPost, "/api/v1/plans"},
		{http.MethodPut, "/api/v1/plans/team-a/naked-plan"},
		{http.MethodPost, "/api/v1/exceptions"},
		{http.MethodPut, "/api/v1/exceptions/team-a/naked-exc"},
	} {
		t.Run(tc.method+" "+tc.target, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.target, strings.NewReader(oversized))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer "+token)
			rec := httptest.NewRecorder()
			env.handler.ServeHTTP(rec, req)

			require.Equal(t, http.StatusRequestEntityTooLarge, rec.Code, rec.Body.String())
			var errResp v1.ErrorResponse
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &errResp))
			assert.Equal(t, "payload_too_large", errResp.Code)
			assert.Contains(t, errResp.Message, "1048576")
		})
	}

	// Malformed bodies under the cap keep their 400 response.
	req := httptest.NewRequest(http.MethodPost, "/api/v1/plans", strings.NewReader(`{"metadata":`))
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	env.handler.ServeHTTP(rec, req)
	require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
}

func TestSSEStreamsRespectCasbinAndDeliverLogs(t *testing.T) {
	env := newTestEnv(t)
	ts := httptest.NewServer(env.handler)
	defer ts.Close()

	teamAToken := mintToken("github:bob", "group:team-a")

	// 1. Fleet events SSE: team-b events are filtered out by Casbin while team-a arrives.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/v1/stream/events", nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+teamAToken)

	resp, err := ts.Client().Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Contains(t, resp.Header.Get("Content-Type"), "text/event-stream")

	reader := bufio.NewReader(resp.Body)
	firstEvent, firstData := readSSEEvent(t, reader)
	assert.Equal(t, "heartbeat", firstEvent)
	assert.Contains(t, firstData, `"type":"heartbeat"`)

	require.NoError(t, env.bus.PublishFleetEvent(context.Background(), v1.FleetStreamEvent{
		Type:         v1.FleetStreamEventTypePlanUpdated,
		ResourceKind: ptrFleetKind(v1.FleetStreamResourceKindHibernatePlan),
		Namespace:    ptr.To("team-b"),
		Name:         ptr.To("secret-plan"),
		Timestamp:    env.clock.Now(),
	}))
	require.NoError(t, env.bus.PublishFleetEvent(context.Background(), v1.FleetStreamEvent{
		Type:         v1.FleetStreamEventTypePlanUpdated,
		ResourceKind: ptrFleetKind(v1.FleetStreamResourceKindHibernatePlan),
		Namespace:    ptr.To("team-a"),
		Name:         ptr.To("visible-plan"),
		Timestamp:    env.clock.Now(),
	}))

	evName, evData := readSSEEvent(t, reader)
	assert.Equal(t, "plan.updated", evName)
	assert.Contains(t, evData, `"name":"visible-plan"`)
	assert.NotContains(t, evData, "secret-plan")

	// 2. Execution logs SSE: team-b returns 403, team-a streams log events.
	rec := doReq(t, env.handler, http.MethodGet, "/api/v1/stream/logs/team-b/app/exec-1", teamAToken, nil)
	require.Equal(t, http.StatusForbidden, rec.Code)

	logCtx, logCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer logCancel()
	logReq, err := http.NewRequestWithContext(logCtx, http.MethodGet, ts.URL+"/api/v1/stream/logs/team-a/app/exec-1", nil)
	require.NoError(t, err)
	logReq.Header.Set("Authorization", "Bearer "+teamAToken)

	logResp, err := ts.Client().Do(logReq)
	require.NoError(t, err)
	defer logResp.Body.Close()
	require.Equal(t, http.StatusOK, logResp.StatusCode)

	logReader := bufio.NewReader(logResp.Body)
	hbEvent, _ := readSSEEvent(t, logReader)
	assert.Equal(t, "heartbeat", hbEvent)

	env.bus.PublishExecutionEvent("team-a", "app", "exec-1", v1.ExecutionStreamEvent{
		Type:        v1.ExecutionStreamEventTypeLog,
		Namespace:   "team-a",
		PlanName:    "app",
		ExecutionId: "exec-1",
		Level:       ptr.To("INFO"),
		Message:     ptr.To("stopping RDS instance db-1"),
		Timestamp:   env.clock.Now(),
	})

	logEv, logData := readSSEEvent(t, logReader)
	assert.Equal(t, "log", logEv)
	assert.Contains(t, logData, "stopping RDS instance db-1")
}

func TestStreamExecutionLogsNormalizesExecutionIDPrefix(t *testing.T) {
	env := newTestEnv(t)
	principal := &auth.Principal{Subject: "github:bob", Groups: []string{"group:team-a"}}

	// Call the handler directly: an execution-id:// segment cannot survive the routed path
	// (slashes split it), but the handler must still map a raw logsRef onto the runner channel.
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r = r.WithContext(auth.ContextWithPrincipal(r.Context(), principal))
		env.server.StreamExecutionLogs(w, r, "team-a", "app", r.URL.Query().Get("id"))
	}))
	defer ts.Close()

	t.Run("prefixed id subscribes to the bare execution channel", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"?id="+wellknown.ExecutionIDLogPrefix+"exec-1", nil)
		require.NoError(t, err)

		resp, err := ts.Client().Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode)

		reader := bufio.NewReader(resp.Body)
		hbEvent, hbData := readSSEEvent(t, reader)
		assert.Equal(t, "heartbeat", hbEvent)
		assert.Contains(t, hbData, `"executionId":"exec-1"`)
		assert.NotContains(t, hbData, wellknown.ExecutionIDLogPrefix)

		env.bus.PublishExecutionEvent("team-a", "app", "exec-1", v1.ExecutionStreamEvent{
			Type:        v1.ExecutionStreamEventTypeLog,
			Namespace:   "team-a",
			PlanName:    "app",
			ExecutionId: "exec-1",
			Message:     ptr.To("scaling node group to zero"),
			Timestamp:   env.clock.Now(),
		})

		logEv, logData := readSSEEvent(t, reader)
		assert.Equal(t, "log", logEv)
		assert.Contains(t, logData, "scaling node group to zero")
	})

	t.Run("id that is only the prefix is rejected", func(t *testing.T) {
		resp, err := ts.Client().Get(ts.URL + "?id=" + wellknown.ExecutionIDLogPrefix)
		require.NoError(t, err)
		defer resp.Body.Close()
		assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
	})
}

func TestDecodeExecutionStreamEventFromPubSub(t *testing.T) {
	raw, err := json.Marshal(pubsub.Event{
		Type:            pubsub.EventTypeProgress,
		Namespace:       "team-a",
		PlanName:        "nightly",
		TargetName:      "db",
		ExecutionID:     "exec-99",
		Timestamp:       time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC),
		Phase:           "Stopping",
		ProgressPercent: 50,
		Message:         "waiting for snapshot",
	})
	require.NoError(t, err)

	ev, err := decodeExecutionStreamEvent(raw)
	require.NoError(t, err)
	assert.Equal(t, v1.ExecutionStreamEventTypeProgress, ev.Type)
	assert.Equal(t, "team-a", ev.Namespace)
	assert.Equal(t, "nightly", ev.PlanName)
	assert.Equal(t, "exec-99", ev.ExecutionId)
	assert.Equal(t, int32(50), ptr.Deref(ev.ProgressPercent, 0))
	assert.Equal(t, "waiting for snapshot", ptr.Deref(ev.Message, ""))
}

func readSSEEvent(t *testing.T, r *bufio.Reader) (string, string) {
	t.Helper()
	var eventName, data string
	for {
		line, err := r.ReadString('\n')
		require.NoError(t, err)
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			if eventName != "" || data != "" {
				return eventName, data
			}
			continue
		}
		if after, ok := strings.CutPrefix(line, "event: "); ok {
			eventName = after
		} else if after, ok := strings.CutPrefix(line, "data: "); ok {
			data = after
		}
	}
}
