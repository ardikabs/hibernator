/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package server

import (
	"fmt"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clocktesting "k8s.io/utils/clock/testing"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	ctrlmetrics "sigs.k8s.io/controller-runtime/pkg/metrics"

	hibernatorv1alpha1 "github.com/ardikabs/hibernator/api/v1alpha1"
	"github.com/ardikabs/hibernator/internal/api/auth"
	v1 "github.com/ardikabs/hibernator/internal/api/v1"
)

type auditEntry struct {
	msg string
	kv  map[string]any
}

type auditLogSink struct {
	mu      sync.Mutex
	entries []auditEntry
}

func (s *auditLogSink) Init(logr.RuntimeInfo) {}
func (s *auditLogSink) Enabled(int) bool      { return true }
func (s *auditLogSink) Info(_ int, msg string, keysAndValues ...any) {
	if msg != "authz allowed" && msg != "authz denied" {
		return
	}
	kv := make(map[string]any, len(keysAndValues)/2)
	for i := 0; i+1 < len(keysAndValues); i += 2 {
		kv[fmt.Sprint(keysAndValues[i])] = keysAndValues[i+1]
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.entries = append(s.entries, auditEntry{msg: msg, kv: kv})
}
func (s *auditLogSink) Error(error, string, ...any)    {}
func (s *auditLogSink) WithValues(...any) logr.LogSink { return s }
func (s *auditLogSink) WithName(string) logr.LogSink   { return s }
func (s *auditLogSink) reset() {
	s.mu.Lock()
	s.entries = nil
	s.mu.Unlock()
}
func (s *auditLogSink) snapshot() []auditEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]auditEntry(nil), s.entries...)
}

func authzDecisionCounter(t *testing.T, res, act, dec string) float64 {
	t.Helper()
	families, err := ctrlmetrics.Registry.Gather()
	require.NoError(t, err)
	want := map[string]string{"resource": res, "action": act, "decision": dec}
	for _, fam := range families {
		if fam.GetName() != "hibernator_api_authz_decisions_total" {
			continue
		}
		for _, m := range fam.GetMetric() {
			matched := 0
			for _, lp := range m.GetLabel() {
				if v, ok := want[lp.GetName()]; ok && v == lp.GetValue() {
					matched++
				}
			}
			if matched == len(want) && m.GetCounter() != nil {
				return m.GetCounter().GetValue()
			}
		}
	}
	return 0
}

func newAuditTestServer(t *testing.T, rbacPolicy string, objects ...client.Object) (http.Handler, *auditLogSink, *clocktesting.FakeClock) {
	t.Helper()
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, hibernatorv1alpha1.AddToScheme(scheme))

	fc := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).Build()
	clk := clocktesting.NewFakeClock(time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC))

	enforcer, err := auth.NewEnforcer(rbacPolicy, "")
	require.NoError(t, err)

	sink := &auditLogSink{}
	logger := logr.New(sink)

	mw, err := auth.NewMiddleware(auth.MiddlewareConfig{
		Authenticator: testAuthenticator{},
		Enforcer:      enforcer,
		Logger:        logger.WithName("auth"),
	})
	require.NoError(t, err)

	bus := NewMemoryStreamBus()
	t.Cleanup(func() { _ = bus.Close() })

	srv, err := New(Config{
		Client:            fc,
		APIReader:         fc,
		Auth:              mw,
		Enforcer:          enforcer,
		Cache:             newSpyViewCache(),
		Bus:               bus,
		Clock:             clk,
		Logger:            logger.WithName("http"),
		KeepAliveInterval: 50 * time.Millisecond,
	})
	require.NoError(t, err)

	return srv.Handler(), sink, clk
}

func TestHandlerAuthzAuditLoggingAndMetrics(t *testing.T) {
	const policy = `
p, role:dev-rw, plans, *, dev/*, allow
p, role:dev-rw, exceptions, *, dev/*, allow
p, role:dev-rw, connectors, *, dev/*, allow
p, role:shared-reader, connectors, get, shared/*, allow

g, group:dev, role:dev-rw
g, group:shared-readers, role:shared-reader
`

	devToken := mintToken("github:dev", "group:dev")
	devSharedToken := mintToken("github:dev-shared", "group:dev", "group:shared-readers")

	t.Run("POST /api/v1/plans denied in unauthorized namespace audits deny only", func(t *testing.T) {
		handler, sink, _ := newAuditTestServer(t, policy)
		beforeAllow := authzDecisionCounter(t, auth.ResourcePlans, auth.ActionCreate, "allow")
		beforeDeny := authzDecisionCounter(t, auth.ResourcePlans, auth.ActionCreate, "deny")

		req := v1.CreatePlanRequest{
			Metadata: v1.CreateObjectMetadata{Namespace: "prod", Name: "web"},
			Spec:     planRequestWithConnectorNS("prod", nil),
		}
		rec := doReq(t, handler, http.MethodPost, "/api/v1/plans", devToken, req)
		require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())

		assert.Equal(t, beforeAllow, authzDecisionCounter(t, auth.ResourcePlans, auth.ActionCreate, "allow"), "must not increment allow on handler deny")
		assert.Equal(t, beforeDeny+1, authzDecisionCounter(t, auth.ResourcePlans, auth.ActionCreate, "deny"))

		entries := sink.snapshot()
		require.Len(t, entries, 1)
		assert.Equal(t, "authz denied", entries[0].msg)
		assert.Equal(t, "github:dev", entries[0].kv["subject"])
		assert.Equal(t, http.MethodPost, entries[0].kv["method"])
		assert.Equal(t, "POST /api/v1/plans", entries[0].kv["pattern"])
		assert.Equal(t, auth.ResourcePlans, entries[0].kv["resource"])
		assert.Equal(t, auth.ActionCreate, entries[0].kv["action"])
		assert.Equal(t, "prod/web", entries[0].kv["object"])
	})

	t.Run("POST /api/v1/plans allowed in authorized namespace audits allow once", func(t *testing.T) {
		handler, sink, _ := newAuditTestServer(t, policy)
		beforeAllow := authzDecisionCounter(t, auth.ResourcePlans, auth.ActionCreate, "allow")
		beforeDeny := authzDecisionCounter(t, auth.ResourcePlans, auth.ActionCreate, "deny")

		req := v1.CreatePlanRequest{
			Metadata: v1.CreateObjectMetadata{Namespace: "dev", Name: "web"},
			Spec:     planRequestWithConnectorNS("dev", nil),
		}
		rec := doReq(t, handler, http.MethodPost, "/api/v1/plans", devToken, req)
		require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

		assert.Equal(t, beforeAllow+1, authzDecisionCounter(t, auth.ResourcePlans, auth.ActionCreate, "allow"))
		assert.Equal(t, beforeDeny, authzDecisionCounter(t, auth.ResourcePlans, auth.ActionCreate, "deny"))

		entries := sink.snapshot()
		require.Len(t, entries, 1)
		assert.Equal(t, "authz allowed", entries[0].msg)
		assert.Equal(t, "github:dev", entries[0].kv["subject"])
		assert.Equal(t, http.MethodPost, entries[0].kv["method"])
		assert.Equal(t, "POST /api/v1/plans", entries[0].kv["pattern"])
		assert.Equal(t, auth.ResourcePlans, entries[0].kv["resource"])
		assert.Equal(t, auth.ActionCreate, entries[0].kv["action"])
		assert.Equal(t, "dev/web", entries[0].kv["object"])
	})

	t.Run("POST /api/v1/exceptions audits handler-level allow and deny", func(t *testing.T) {
		handler, sink, clk := newAuditTestServer(t, policy)
		now := clk.Now().UTC()
		spec := v1.ScheduleExceptionSpec{
			PlanRef:    v1.PlanReference{Name: "web"},
			Type:       v1.ExceptionTypeSuspend,
			ValidFrom:  now,
			ValidUntil: now.Add(2 * time.Hour),
			Windows:    []v1.OffHourWindow{{Start: "00:00", End: "23:59", DaysOfWeek: []v1.DayOfWeek{v1.DayOfWeekMON}}},
		}

		// Denied in prod
		beforeAllow := authzDecisionCounter(t, auth.ResourceExceptions, auth.ActionCreate, "allow")
		beforeDeny := authzDecisionCounter(t, auth.ResourceExceptions, auth.ActionCreate, "deny")

		rec := doReq(t, handler, http.MethodPost, "/api/v1/exceptions", devToken, v1.CreateExceptionRequest{
			Metadata: v1.CreateObjectMetadata{Namespace: "prod", Name: "freeze"},
			Spec:     spec,
		})
		require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
		assert.Equal(t, beforeAllow, authzDecisionCounter(t, auth.ResourceExceptions, auth.ActionCreate, "allow"))
		assert.Equal(t, beforeDeny+1, authzDecisionCounter(t, auth.ResourceExceptions, auth.ActionCreate, "deny"))

		entries := sink.snapshot()
		require.Len(t, entries, 1)
		assert.Equal(t, "authz denied", entries[0].msg)
		assert.Equal(t, auth.ResourceExceptions, entries[0].kv["resource"])
		assert.Equal(t, auth.ActionCreate, entries[0].kv["action"])
		assert.Equal(t, "prod/freeze", entries[0].kv["object"])

		// Allowed in dev
		sink.reset()
		rec = doReq(t, handler, http.MethodPost, "/api/v1/exceptions", devToken, v1.CreateExceptionRequest{
			Metadata: v1.CreateObjectMetadata{Namespace: "dev", Name: "freeze"},
			Spec:     spec,
		})
		require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
		assert.Equal(t, beforeAllow+1, authzDecisionCounter(t, auth.ResourceExceptions, auth.ActionCreate, "allow"))
		assert.Equal(t, beforeDeny+1, authzDecisionCounter(t, auth.ResourceExceptions, auth.ActionCreate, "deny"))

		entries = sink.snapshot()
		require.Len(t, entries, 1)
		assert.Equal(t, "authz allowed", entries[0].msg)
		assert.Equal(t, auth.ResourceExceptions, entries[0].kv["resource"])
		assert.Equal(t, auth.ActionCreate, entries[0].kv["action"])
		assert.Equal(t, "dev/freeze", entries[0].kv["object"])
	})

	t.Run("POST /api/v1/connectors audits handler-level allow and deny", func(t *testing.T) {
		handler, sink, _ := newAuditTestServer(t, policy)
		beforeAllow := authzDecisionCounter(t, auth.ResourceConnectors, auth.ActionCreate, "allow")
		beforeDeny := authzDecisionCounter(t, auth.ResourceConnectors, auth.ActionCreate, "deny")

		// Denied in prod
		rec := doReq(t, handler, http.MethodPost, "/api/v1/connectors", devToken, awsCreateRequest("prod", "aws"))
		require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
		assert.Equal(t, beforeAllow, authzDecisionCounter(t, auth.ResourceConnectors, auth.ActionCreate, "allow"))
		assert.Equal(t, beforeDeny+1, authzDecisionCounter(t, auth.ResourceConnectors, auth.ActionCreate, "deny"))

		entries := sink.snapshot()
		require.Len(t, entries, 1)
		assert.Equal(t, "authz denied", entries[0].msg)
		assert.Equal(t, auth.ResourceConnectors, entries[0].kv["resource"])
		assert.Equal(t, auth.ActionCreate, entries[0].kv["action"])
		assert.Equal(t, "prod/aws", entries[0].kv["object"])

		// Allowed in dev
		sink.reset()
		rec = doReq(t, handler, http.MethodPost, "/api/v1/connectors", devToken, awsCreateRequest("dev", "aws"))
		require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
		assert.Equal(t, beforeAllow+1, authzDecisionCounter(t, auth.ResourceConnectors, auth.ActionCreate, "allow"))
		assert.Equal(t, beforeDeny+1, authzDecisionCounter(t, auth.ResourceConnectors, auth.ActionCreate, "deny"))

		entries = sink.snapshot()
		require.Len(t, entries, 1)
		assert.Equal(t, "authz allowed", entries[0].msg)
		assert.Equal(t, auth.ResourceConnectors, entries[0].kv["resource"])
		assert.Equal(t, auth.ActionCreate, entries[0].kv["action"])
		assert.Equal(t, "dev/aws", entries[0].kv["object"])
	})

	t.Run("cross-namespace connectorRef denial audits connectors get deny", func(t *testing.T) {
		existing := baseTestPlan("dev", "existing", hibernatorv1alpha1.PhaseActive, nil)
		handler, sink, _ := newAuditTestServer(t, policy, existing)

		beforeConnDeny := authzDecisionCounter(t, auth.ResourceConnectors, auth.ActionGet, "deny")
		beforeConnAllow := authzDecisionCounter(t, auth.ResourceConnectors, auth.ActionGet, "allow")

		// POST /api/v1/plans with unauthorized cross-namespace connectorRef
		req := v1.CreatePlanRequest{
			Metadata: v1.CreateObjectMetadata{Namespace: "dev", Name: "web"},
			Spec:     planRequestWithConnectorNS("dev", ptr.To("shared")),
		}
		rec := doReq(t, handler, http.MethodPost, "/api/v1/plans", devToken, req)
		require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
		assert.Equal(t, "reference_forbidden", decodeError(t, rec.Body.Bytes()).Code)
		assert.Equal(t, beforeConnDeny+1, authzDecisionCounter(t, auth.ResourceConnectors, auth.ActionGet, "deny"))

		entries := sink.snapshot()
		require.GreaterOrEqual(t, len(entries), 1)
		last := entries[len(entries)-1]
		assert.Equal(t, "authz denied", last.msg)
		assert.Equal(t, "github:dev", last.kv["subject"])
		assert.Equal(t, http.MethodPost, last.kv["method"])
		assert.Equal(t, "POST /api/v1/plans", last.kv["pattern"])
		assert.Equal(t, auth.ResourceConnectors, last.kv["resource"])
		assert.Equal(t, auth.ActionGet, last.kv["action"])
		assert.Equal(t, "shared/aws-prod", last.kv["object"])

		// PUT /api/v1/plans/{namespace}/{name} with unauthorized cross-namespace connectorRef
		sink.reset()
		updateReq := v1.UpdatePlanRequest{Spec: planRequestWithConnectorNS("dev", ptr.To("shared"))}
		rec = doReq(t, handler, http.MethodPut, "/api/v1/plans/dev/existing", devToken, updateReq)
		require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
		assert.Equal(t, "reference_forbidden", decodeError(t, rec.Body.Bytes()).Code)
		assert.Equal(t, beforeConnDeny+2, authzDecisionCounter(t, auth.ResourceConnectors, auth.ActionGet, "deny"))

		entries = sink.snapshot()
		require.GreaterOrEqual(t, len(entries), 1)
		last = entries[len(entries)-1]
		assert.Equal(t, "authz denied", last.msg)
		assert.Equal(t, auth.ResourceConnectors, last.kv["resource"])
		assert.Equal(t, auth.ActionGet, last.kv["action"])
		assert.Equal(t, "shared/aws-prod", last.kv["object"])

		// POST /api/v1/connectors (K8SCluster) with unauthorized cross-namespace providerRef
		sink.reset()
		rec = doReq(t, handler, http.MethodPost, "/api/v1/connectors", devToken, eksRequest("dev", "eks-1", ptr.To("shared")))
		require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
		assert.Equal(t, "reference_forbidden", decodeError(t, rec.Body.Bytes()).Code)
		assert.Equal(t, beforeConnDeny+3, authzDecisionCounter(t, auth.ResourceConnectors, auth.ActionGet, "deny"))

		entries = sink.snapshot()
		require.GreaterOrEqual(t, len(entries), 1)
		last = entries[len(entries)-1]
		assert.Equal(t, "authz denied", last.msg)
		assert.Equal(t, auth.ResourceConnectors, last.kv["resource"])
		assert.Equal(t, auth.ActionGet, last.kv["action"])
		assert.Equal(t, "shared/aws-shared", last.kv["object"])

		// Allowed cross-namespace connectorRef must NOT double-count connectors/get allow
		sink.reset()
		rec = doReq(t, handler, http.MethodPost, "/api/v1/connectors", devSharedToken, eksRequest("dev", "eks-2", ptr.To("shared")))
		require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
		assert.Equal(t, beforeConnAllow, authzDecisionCounter(t, auth.ResourceConnectors, auth.ActionGet, "allow"), "allowed cross-namespace ref must not double-count connectors get allow")

		entries = sink.snapshot()
		require.Len(t, entries, 1)
		assert.Equal(t, "authz allowed", entries[0].msg)
		assert.Equal(t, auth.ResourceConnectors, entries[0].kv["resource"])
		assert.Equal(t, auth.ActionCreate, entries[0].kv["action"])
		assert.Equal(t, "dev/eks-2", entries[0].kv["object"])
	})
}
