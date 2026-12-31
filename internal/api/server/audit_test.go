/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package server

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clocktesting "k8s.io/utils/clock/testing"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	hibernatorv1alpha1 "github.com/ardikabs/hibernator/api/v1alpha1"
	"github.com/ardikabs/hibernator/internal/api/auth"
	v1 "github.com/ardikabs/hibernator/internal/api/v1"
	"github.com/ardikabs/hibernator/internal/audit"
	"github.com/ardikabs/hibernator/internal/restore"
	"github.com/ardikabs/hibernator/internal/wellknown"
)

const auditTestRBACPolicy = `
p, role:readonly, statusboard, get, */*, allow
p, role:readonly, timeline, get, */*, allow
p, role:readonly, plans, get, */*, allow
p, role:readonly, exceptions, get, */*, allow
p, role:readonly, connectors, get, */*, allow
p, role:readonly, logs, get, */*, allow

p, role:auditor, audit, get, */*, allow
p, role:admin, *, *, */*, allow

p, role:dev-editor, plans, *, dev/*, allow
p, role:dev-editor, exceptions, *, dev/*, allow
p, role:dev-editor, connectors, *, dev/*, allow
p, role:dev-editor, restore, *, dev/*, allow

g, github:reader, role:readonly
g, github:auditor, role:auditor
g, github:admin, role:admin
g, github:dev, role:dev-editor
`

type auditTestEnv struct {
	handler http.Handler
	store   audit.Store
	clock   *clocktesting.FakeClock
	client  client.Client
}

func newAuditEndpointEnv(t *testing.T, store audit.Store, webhookEnabled bool, objects ...client.Object) *auditTestEnv {
	t.Helper()
	return newAuditEndpointEnvWithInterceptor(t, store, webhookEnabled, interceptor.Funcs{}, objects...)
}

func newAuditEndpointEnvWithInterceptor(t *testing.T, store audit.Store, webhookEnabled bool, funcs interceptor.Funcs, objects ...client.Object) *auditTestEnv {
	t.Helper()
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, hibernatorv1alpha1.AddToScheme(scheme))

	fc := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).WithInterceptorFuncs(funcs).Build()
	clk := clocktesting.NewFakeClock(time.Date(2026, 12, 31, 12, 30, 45, 0, time.UTC))

	enforcer, err := auth.NewEnforcer(auditTestRBACPolicy, "")
	require.NoError(t, err)

	if store == nil {
		store = audit.NewMemoryStore(100)
	}

	mw, err := auth.NewMiddleware(auth.MiddlewareConfig{
		Authenticator: testAuthenticator{},
		Enforcer:      enforcer,
		Logger:        logr.Discard(),
		OnAuthzDenied: NewAuditDenialRecorder(store, clk, logr.Discard()),
	})
	require.NoError(t, err)

	bus := NewMemoryStreamBus()
	t.Cleanup(func() { _ = bus.Close() })

	srv, err := New(Config{
		Client:                fc,
		APIReader:             fc,
		Auth:                  mw,
		Enforcer:              enforcer,
		Cache:                 newSpyViewCache(),
		Bus:                   bus,
		Audit:                 store,
		WebhookCaptureEnabled: webhookEnabled,
		Clock:                 clk,
		Logger:                logr.Discard(),
	})
	require.NoError(t, err)

	return &auditTestEnv{
		handler: srv.Handler(),
		store:   store,
		clock:   clk,
		client:  fc,
	}
}

func TestGetCurrentUserAuditPermissionGating(t *testing.T) {
	env := newAuditEndpointEnv(t, nil, true)

	hasAuditGet := func(rules []v1.PermissionRule) (bool, string) {
		for _, r := range rules {
			if r.Resource == auth.ResourceAudit {
				scope := ""
				if r.Scope != nil {
					scope = *r.Scope
				}
				for _, a := range r.Actions {
					if a == auth.ActionGet {
						return true, scope
					}
				}
			}
		}
		return false, ""
	}

	for _, tc := range []struct {
		name      string
		token     string
		wantAudit bool
	}{
		{"role:readonly does not advertise audit:get", mintToken("github:reader"), false},
		{"role:auditor advertises audit:get */*", mintToken("github:auditor"), true},
		{"role:admin advertises audit:get */*", mintToken("github:admin"), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := doReq(t, env.handler, http.MethodGet, "/api/v1/me", tc.token, nil)
			require.Equal(t, http.StatusOK, rec.Code)

			var resp v1.CurrentUserResponse
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
			got, scope := hasAuditGet(resp.Permissions.Rules)
			assert.Equal(t, tc.wantAudit, got)
			if tc.wantAudit {
				assert.Equal(t, "*/*", scope)
			}
		})
	}
}

func TestListAuditEntriesFilteringFacetsPaginationAndValidation(t *testing.T) {
	store := audit.NewMemoryStore(50)
	base := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)

	seed := []audit.Entry{
		{
			ID:           "aud:1",
			Timestamp:    base.Add(1 * time.Minute),
			Source:       audit.SourceKubernetes,
			Outcome:      audit.OutcomeAllowed,
			Actor:        "system:serviceaccount:argocd:argocd-application-controller",
			Action:       "plan.update",
			ResourceKind: "HibernatePlan",
			Namespace:    "prod",
			Name:         "billing",
			Summary:      "Updated spec.schedule on HibernatePlan prod/billing",
		},
		{
			ID:           "aud:2",
			Timestamp:    base.Add(2 * time.Minute),
			Source:       audit.SourceAPI,
			Outcome:      audit.OutcomeDenied,
			Actor:        "github:bob",
			ActorEmail:   "bob@acme.io",
			ActorGroups:  []string{"readonly"},
			Action:       "plans.delete",
			ResourceKind: "HibernatePlan",
			Namespace:    "prod",
			Name:         "billing",
			Summary:      "Denied plans.delete on prod/billing",
			Reason:       "forbidden",
			HTTPMethod:   "DELETE",
			HTTPPath:     "/api/v1/plans/prod/billing",
		},
		{
			ID:           "aud:3",
			Timestamp:    base.Add(3 * time.Minute),
			Source:       audit.SourceAPI,
			Outcome:      audit.OutcomeAllowed,
			Actor:        "github:alice",
			ActorEmail:   "alice@acme.io",
			Action:       "plan.suspend",
			ResourceKind: "HibernatePlan",
			Namespace:    "dev",
			Name:         "web",
			Summary:      "HibernatePlan dev/web suspended until 2027-01-01T00:00:00Z",
			HTTPMethod:   "POST",
			HTTPPath:     "/api/v1/plans/dev/web/actions/suspend",
		},
		{
			ID:           "aud:4",
			Timestamp:    base.Add(4 * time.Minute),
			Source:       audit.SourceKubernetes,
			Outcome:      audit.OutcomeDenied,
			Actor:        "carol@acme.io",
			Action:       "connector.create",
			ResourceKind: "CloudProvider",
			Namespace:    "dev",
			Name:         "aws-broken",
			Summary:      "Rejected creation of CloudProvider dev/aws-broken",
			Reason:       "spec.aws is required",
		},
	}
	for _, e := range seed {
		require.NoError(t, store.Append(context.Background(), e))
	}

	env := newAuditEndpointEnv(t, store, true)
	auditorTok := mintToken("github:auditor")
	readerTok := mintToken("github:reader")

	// Readonly user is denied 403 and the denial itself is recorded!
	rec := doReq(t, env.handler, http.MethodGet, "/api/v1/audit", readerTok, nil)
	require.Equal(t, http.StatusForbidden, rec.Code)

	// Auditor lists all 5 entries (4 seeded + 1 recorded denial from reader above).
	rec = doReq(t, env.handler, http.MethodGet, "/api/v1/audit?limit=2&offset=0", auditorTok, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	var listResp v1.AuditListResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &listResp))

	assert.Equal(t, 5, listResp.Total)
	assert.Equal(t, 2, listResp.Limit)
	assert.Equal(t, 0, listResp.Offset)
	assert.True(t, listResp.HasMore)
	require.Len(t, listResp.Items, 2)
	assert.Equal(t, "audit.get", listResp.Items[0].Action)
	assert.Equal(t, v1.AuditOutcomeDenied, listResp.Items[0].Outcome)
	assert.Equal(t, "github:reader", listResp.Items[0].Actor)
	assert.Equal(t, "aud:4", listResp.Items[1].Id)

	// Store metadata & facets cover all retained entries.
	assert.Equal(t, v1.AuditStoreMetaBackendMemory, listResp.Store.Backend)
	assert.Equal(t, 50, listResp.Store.Capacity)
	assert.Equal(t, 0, listResp.Store.RetentionDays)
	assert.True(t, listResp.Store.WebhookCaptureEnabled)
	assert.Equal(t, []string{"dev", "prod"}, listResp.Facets.Namespaces)
	assert.Contains(t, listResp.Facets.Actors, "github:reader")
	assert.Contains(t, listResp.Facets.Actors, "github:alice")

	// Combined filters: source + outcome + resourceKind + namespace + actor email + search + time bounds.
	rec = doReq(t, env.handler, http.MethodGet, "/api/v1/audit?source=api&outcome=denied&resourceKind=HibernatePlan&namespace=prod&actor=bob@acme.io&search=forbidden", auditorTok, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &listResp))
	require.Len(t, listResp.Items, 1)
	assert.Equal(t, "aud:2", listResp.Items[0].Id)

	// Action substring filter + time range.
	fromStr := base.Add(2 * time.Minute).Format(time.RFC3339)
	toStr := base.Add(3 * time.Minute).Format(time.RFC3339)
	rec = doReq(t, env.handler, http.MethodGet, "/api/v1/audit?action=suspend&from="+fromStr+"&to="+toStr, auditorTok, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &listResp))
	require.Len(t, listResp.Items, 1)
	assert.Equal(t, "aud:3", listResp.Items[0].Id)

	// Validation errors -> 400.
	for _, badQuery := range []string{
		"source=bogus",
		"outcome=unknown",
		"resourceKind=Pod",
		"limit=0",
		"limit=201",
		"offset=-1",
		"from=2026-12-31T12:00:00Z&to=2026-12-31T11:00:00Z",
	} {
		rec = doReq(t, env.handler, http.MethodGet, "/api/v1/audit?"+badQuery, auditorTok, nil)
		assert.Equal(t, http.StatusBadRequest, rec.Code, "query=%s body=%s", badQuery, rec.Body.String())
	}
}

type failingAuditStore struct {
	audit.Store
}

func (failingAuditStore) List(context.Context) ([]audit.Entry, error) {
	return nil, errors.New("valkey connection refused")
}

func TestAuditEndpointsReturn503OnStoreFailure(t *testing.T) {
	env := newAuditEndpointEnv(t, failingAuditStore{Store: audit.NewMemoryStore(10)}, false)
	auditorTok := mintToken("github:auditor")

	rec := doReq(t, env.handler, http.MethodGet, "/api/v1/audit", auditorTok, nil)
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)

	rec = doReq(t, env.handler, http.MethodGet, "/api/v1/audit/export?format=csv", auditorTok, nil)
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
}

func TestExportAuditEntriesJSONAndFormulaSafeCSV(t *testing.T) {
	store := audit.NewMemoryStore(20)
	ts := time.Date(2026, 12, 31, 11, 0, 0, 0, time.UTC)

	require.NoError(t, store.Append(context.Background(), audit.Entry{
		ID:           "aud:safe",
		Timestamp:    ts,
		Source:       audit.SourceAPI,
		Outcome:      audit.OutcomeAllowed,
		Actor:        "github:alice",
		Action:       "plan.create",
		ResourceKind: "HibernatePlan",
		Namespace:    "dev",
		Name:         "web",
		Summary:      "Created HibernatePlan dev/web",
		HTTPMethod:   "POST",
		HTTPPath:     "/api/v1/plans",
	}))
	require.NoError(t, store.Append(context.Background(), audit.Entry{
		ID:          "aud:inject",
		Timestamp:   ts.Add(time.Minute),
		Source:      audit.SourceAPI,
		Outcome:     audit.OutcomeFailed,
		Actor:       "=CMD|' /C calc'!A0",
		ActorEmail:  "+evil@example.com",
		ActorGroups: []string{"@admins"},
		Action:      "plan.suspend",
		Summary:     "-1+2",
		Reason:      "\tinjected\rline",
	}))

	env := newAuditEndpointEnv(t, store, false)
	auditorTok := mintToken("github:auditor")

	// JSON export (default format).
	rec := doReq(t, env.handler, http.MethodGet, "/api/v1/audit/export", auditorTok, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "nosniff", rec.Header().Get("X-Content-Type-Options"))
	assert.Equal(t, `attachment; filename="hibernator-audit-20261231-123045.json"`, rec.Header().Get("Content-Disposition"))
	assert.Contains(t, rec.Header().Get("Content-Type"), "application/json")

	var exported v1.AuditListResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &exported))
	assert.Equal(t, 2, exported.Total)
	assert.False(t, exported.HasMore)
	require.Len(t, exported.Items, 2)

	// CSV export with formula neutralization.
	rec = doReq(t, env.handler, http.MethodGet, "/api/v1/audit/export?format=csv", auditorTok, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "nosniff", rec.Header().Get("X-Content-Type-Options"))
	assert.Equal(t, `attachment; filename="hibernator-audit-20261231-123045.csv"`, rec.Header().Get("Content-Disposition"))
	assert.Equal(t, "text/csv; charset=utf-8", rec.Header().Get("Content-Type"))

	rows, err := csv.NewReader(strings.NewReader(rec.Body.String())).ReadAll()
	require.NoError(t, err)
	require.Len(t, rows, 3)
	assert.Equal(t, []string{
		"id", "timestamp", "source", "outcome", "actor", "actorEmail", "actorGroups",
		"action", "resourceKind", "namespace", "name", "summary", "reason", "httpMethod", "httpPath",
	}, rows[0])

	// Row 1 is the newest entry (aud:inject) with formula prefixes neutralized.
	assert.Equal(t, "'=CMD|' /C calc'!A0", rows[1][4])
	assert.Equal(t, "'+evil@example.com", rows[1][5])
	assert.Equal(t, "'@admins", rows[1][6])
	assert.Equal(t, "'-1+2", rows[1][11])
	assert.Equal(t, "'\tinjected\rline", rows[1][12])

	// Invalid format -> 400.
	rec = doReq(t, env.handler, http.MethodGet, "/api/v1/audit/export?format=xml", auditorTok, nil)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestAPIWriteHandlersRecordAllowedFailedAndDeniedAuditEntries(t *testing.T) {
	managedLabels := map[string]string{
		wellknown.LabelManagedBy: wellknown.AppName,
		wellknown.LabelPartOf:    wellknown.AppName,
	}
	gitopsLabels := map[string]string{
		"argocd.argoproj.io/instance": "platform",
	}

	existingPlan := baseTestPlan("dev", "existing", hibernatorv1alpha1.PhaseActive, managedLabels)
	existingPlan.ResourceVersion = "10"
	gitopsPlan := baseTestPlan("dev", "gitops", hibernatorv1alpha1.PhaseActive, gitopsLabels)
	gitopsPlan.ResourceVersion = "20"

	restoreCM := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Namespace:       "dev",
			Name:            restore.GetRestoreConfigMap("existing"),
			ResourceVersion: "5",
		},
		Data: map[string]string{
			"rds.json": `{"executor":"rds","isLive":true,"state":{"db-1":{"dbInstanceId":"db-1","secretToken":"super-secret-value"}}}`,
		},
	}

	store := audit.NewMemoryStore(100)
	env := newAuditEndpointEnv(t, store, false, existingPlan, gitopsPlan, restoreCM)
	devTok := mintToken("github:dev")

	// 1. CreatePlan denied (prod namespace) -> recorded ONCE as denied.
	rec := doReq(t, env.handler, http.MethodPost, "/api/v1/plans", devTok, v1.CreatePlanRequest{
		Metadata: v1.CreateObjectMetadata{Namespace: "prod", Name: "web"},
		Spec:     planRequestWithConnectorNS("prod", nil),
	})
	require.Equal(t, http.StatusForbidden, rec.Code)

	// 2. CreatePlan allowed (dev namespace).
	rec = doReq(t, env.handler, http.MethodPost, "/api/v1/plans", devTok, v1.CreatePlanRequest{
		Metadata: v1.CreateObjectMetadata{Namespace: "dev", Name: "created"},
		Spec:     planRequestWithConnectorNS("dev", nil),
	})
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	// 3. UpdatePlan failed (GitOps-managed 409).
	rec = doReq(t, env.handler, http.MethodPut, "/api/v1/plans/dev/gitops", devTok, v1.UpdatePlanRequest{
		Spec: planRequestWithConnectorNS("dev", nil),
	})
	require.Equal(t, http.StatusConflict, rec.Code)

	// 4. RunPlanAction allowed (suspend) and failed (retry on Active plan).
	rec = doReq(t, env.handler, http.MethodPost, "/api/v1/plans/dev/existing/actions/suspend", devTok, v1.PlanActionRequest{
		DurationSeconds: ptr.To(int64(3600)),
		Reason:          ptr.To("maintenance"),
	})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	rec = doReq(t, env.handler, http.MethodPost, "/api/v1/plans/dev/existing/actions/retry", devTok, nil)
	require.Equal(t, http.StatusConflict, rec.Code)

	// 5. CreateException & DeleteException allowed.
	now := env.clock.Now().UTC()
	rec = doReq(t, env.handler, http.MethodPost, "/api/v1/exceptions", devTok, v1.CreateExceptionRequest{
		Metadata: v1.CreateObjectMetadata{Namespace: "dev", Name: "freeze"},
		Spec: v1.ScheduleExceptionSpec{
			PlanRef:    v1.PlanReference{Name: "existing"},
			Type:       v1.ExceptionTypeAwake,
			ValidFrom:  now,
			ValidUntil: now.Add(2 * time.Hour),
			Windows:    []v1.OffHourWindow{{Start: "00:00", End: "23:59", DaysOfWeek: []v1.DayOfWeek{v1.DayOfWeekMON}}},
		},
	})
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	rec = doReq(t, env.handler, http.MethodDelete, "/api/v1/exceptions/dev/freeze", devTok, nil)
	require.Equal(t, http.StatusNoContent, rec.Code)

	// 6. CreateConnector & DeleteConnector allowed (never leaks secret data).
	rec = doReq(t, env.handler, http.MethodPost, "/api/v1/connectors", devTok, awsCreateRequest("dev", "aws-main"))
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	rec = doReq(t, env.handler, http.MethodDelete, "/api/v1/connectors/CloudProvider/dev/aws-main", devTok, nil)
	require.Equal(t, http.StatusNoContent, rec.Code)

	// 7. ChangePlanRestore allowed & failed (stale RV), never leaking raw state values.
	rec = doReq(t, env.handler, http.MethodPost, "/api/v1/plans/dev/existing/restore/changes", devTok, v1.RestoreChangeRequest{
		ResourceVersion: "5",
		Target:          "rds",
		Op:              v1.RestoreChangeRequestOpExclude,
		ResourceIds:     []string{"db-1"},
	})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	rec = doReq(t, env.handler, http.MethodPost, "/api/v1/plans/dev/existing/restore/changes", devTok, v1.RestoreChangeRequest{
		ResourceVersion: "stale-rv",
		Target:          "rds",
		Op:              v1.RestoreChangeRequestOpExclude,
		ResourceIds:     []string{"db-1"},
	})
	require.Equal(t, http.StatusConflict, rec.Code)

	// 8. DeletePlan allowed.
	rec = doReq(t, env.handler, http.MethodDelete, "/api/v1/plans/dev/created", devTok, nil)
	require.Equal(t, http.StatusNoContent, rec.Code)

	entries, err := store.List(context.Background())
	require.NoError(t, err)
	// Exact count: 12 requests above -> 12 entries (proving zero double-firing on 403!).
	require.Len(t, entries, 12)

	// Verify newest-to-oldest sequence of (action, outcome).
	type pair struct{ action, outcome string }
	got := make([]pair, len(entries))
	for i, e := range entries {
		got[i] = pair{e.Action, e.Outcome}
		assert.Equal(t, audit.SourceAPI, e.Source)
		assert.Equal(t, "github:dev", e.Actor)
		assert.NotContains(t, e.Summary, "super-secret-value")
		assert.NotContains(t, e.Reason, "super-secret-value")
	}

	expected := []pair{
		{"plan.delete", audit.OutcomeAllowed},
		{"restore.update", audit.OutcomeFailed},
		{"restore.update", audit.OutcomeAllowed},
		{"connector.delete", audit.OutcomeAllowed},
		{"connector.create", audit.OutcomeAllowed},
		{"exception.delete", audit.OutcomeAllowed},
		{"exception.create", audit.OutcomeAllowed},
		{"plan.retry", audit.OutcomeFailed},
		{"plan.suspend", audit.OutcomeAllowed},
		{"plan.update", audit.OutcomeFailed},
		{"plan.create", audit.OutcomeAllowed},
		{"plan.create", audit.OutcomeDenied},
	}
	assert.Equal(t, expected, got)
}

func TestSanitizeCSVCell(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{"empty string", "", ""},
		{"normal text", "team-a/app", "team-a/app"},
		{"leading spaces with safe text", "  hello world", "  hello world"},
		{"leading space before equals", " =CMD()", "' =CMD()"},
		{"leading newline before equals", "\n=CMD()", "'\n=CMD()"},
		{"leading spaces before plus", "  +1+1", "'  +1+1"},
		{"leading tab before at", "\t@SUM(A1)", "'\t@SUM(A1)"},
		{"leading tab with plain text", "\tplain", "'\tplain"},
		{"leading cr with plain text", "\rplain", "'\rplain"},
		{"leading lf with plain text", "\nplain", "'\nplain"},
		{"leading spaces before minus", " -2+3", "' -2+3"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, sanitizeCSVCell(tc.in))
		})
	}
}

func TestDeleteWebhookRejectionReturns400AndAuditsFailure(t *testing.T) {
	denyErr := webhookDenial("cannot delete active ScheduleException mid-cycle")
	rejectDelete := interceptor.Funcs{
		Delete: func(_ context.Context, _ client.WithWatch, _ client.Object, _ ...client.DeleteOption) error {
			return denyErr
		},
	}

	managedLabels := map[string]string{
		wellknown.LabelManagedBy: wellknown.AppName,
		wellknown.LabelPartOf:    wellknown.AppName,
	}
	plan := baseTestPlan("dev", "nightly", hibernatorv1alpha1.PhaseActive, managedLabels)
	plan.ResourceVersion = "1"
	exc := testException("freeze", "nightly", managedLabels)
	exc.Namespace = "dev"
	exc.ResourceVersion = "1"
	cp := testCloudProvider("dev", "aws-main", managedLabels)
	cp.ResourceVersion = "1"

	store := audit.NewMemoryStore(20)
	env := newAuditEndpointEnvWithInterceptor(t, store, true, rejectDelete, plan, exc, cp)
	devTok := mintToken("github:dev")

	cases := []struct {
		name       string
		path       string
		wantAction string
		wantKind   string
	}{
		{"DeleteException", "/api/v1/exceptions/dev/freeze", "exception.delete", "ScheduleException"},
		{"DeletePlan", "/api/v1/plans/dev/nightly", "plan.delete", "HibernatePlan"},
		{"DeleteConnector", "/api/v1/connectors/CloudProvider/dev/aws-main", "connector.delete", "CloudProvider"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := doReq(t, env.handler, http.MethodDelete, tc.path, devTok, nil)
			require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
			assert.Equal(t, "validation_failed", decodeError(t, rec.Body.Bytes()).Code)
		})
	}

	entries, err := store.List(context.Background())
	require.NoError(t, err)
	require.Len(t, entries, 3)

	// Newest-first: DeleteConnector, DeletePlan, DeleteException.
	assert.Equal(t, "connector.delete", entries[0].Action)
	assert.Equal(t, "CloudProvider", entries[0].ResourceKind)
	assert.Equal(t, audit.OutcomeFailed, entries[0].Outcome)
	assert.Contains(t, entries[0].Reason, "cannot delete active ScheduleException mid-cycle")

	assert.Equal(t, "plan.delete", entries[1].Action)
	assert.Equal(t, "HibernatePlan", entries[1].ResourceKind)
	assert.Equal(t, audit.OutcomeFailed, entries[1].Outcome)

	assert.Equal(t, "exception.delete", entries[2].Action)
	assert.Equal(t, "ScheduleException", entries[2].ResourceKind)
	assert.Equal(t, audit.OutcomeFailed, entries[2].Outcome)
}

func TestReferenceForbiddenAuditsSingleEntryWithExactResourceKindAndReason(t *testing.T) {
	t.Run("K8SCluster PUT with cross-namespace CloudProvider providerRef", func(t *testing.T) {
		kc := &hibernatorv1alpha1.K8SCluster{
			ObjectMeta: metav1.ObjectMeta{
				Namespace:       "dev",
				Name:            "eks-1",
				ResourceVersion: "1",
			},
			Spec: hibernatorv1alpha1.K8SClusterSpec{
				ProviderRef: &hibernatorv1alpha1.ProviderRef{Name: "aws-shared", Namespace: "shared"},
				EKS:         &hibernatorv1alpha1.EKSConfig{Name: "prod", Region: "us-east-1"},
			},
		}

		store := audit.NewMemoryStore(10)
		env := newAuditEndpointEnv(t, store, false, kc)
		devTok := mintToken("github:dev")

		body := v1.UpdateConnectorRequest{Spec: eksRequest("dev", "eks-1", ptr.To("shared")).Spec}
		rec := doReq(t, env.handler, http.MethodPut, "/api/v1/connectors/K8SCluster/dev/eks-1", devTok, body)
		require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
		assert.Equal(t, "reference_forbidden", decodeError(t, rec.Body.Bytes()).Code)

		entries, err := store.List(context.Background())
		require.NoError(t, err)
		require.Len(t, entries, 1, "must record exactly one audit entry without double-recording")
		assert.Equal(t, audit.OutcomeDenied, entries[0].Outcome)
		assert.Equal(t, "connector.get", entries[0].Action)
		assert.Equal(t, "CloudProvider", entries[0].ResourceKind)
		assert.Equal(t, "shared", entries[0].Namespace)
		assert.Equal(t, "aws-shared", entries[0].Name)
		assert.Equal(t, "reference_forbidden", entries[0].Reason)
		assert.Contains(t, entries[0].Summary, "CloudProvider")
		assert.Contains(t, entries[0].Summary, "shared/aws-shared")
	})

	t.Run("HibernatePlan POST with cross-namespace CloudProvider connectorRef", func(t *testing.T) {
		store := audit.NewMemoryStore(10)
		env := newAuditEndpointEnv(t, store, false)
		devTok := mintToken("github:dev")

		req := v1.CreatePlanRequest{
			Metadata: v1.CreateObjectMetadata{Namespace: "dev", Name: "nightly"},
			Spec:     planRequestWithConnectorNS("dev", ptr.To("shared")),
		}
		rec := doReq(t, env.handler, http.MethodPost, "/api/v1/plans", devTok, req)
		require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
		assert.Equal(t, "reference_forbidden", decodeError(t, rec.Body.Bytes()).Code)

		entries, err := store.List(context.Background())
		require.NoError(t, err)
		require.Len(t, entries, 1)
		assert.Equal(t, audit.OutcomeDenied, entries[0].Outcome)
		assert.Equal(t, "connector.get", entries[0].Action)
		assert.Equal(t, "CloudProvider", entries[0].ResourceKind)
		assert.Equal(t, "shared", entries[0].Namespace)
		assert.Equal(t, "aws-prod", entries[0].Name)
		assert.Equal(t, "reference_forbidden", entries[0].Reason)
	})
}

func TestAuthzDeniedActionNormalizationAndPathTraversal(t *testing.T) {
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	principal := &auth.Principal{Subject: "github:reader"}

	t.Run("normalizes plural Casbin resources and preserves cancel-override", func(t *testing.T) {
		cases := []struct {
			resource   string
			action     string
			object     string
			method     string
			path       string
			wantAction string
			wantNS     string
			wantName   string
		}{
			{auth.ResourcePlans, auth.ActionDelete, "prod/billing", http.MethodDelete, "/api/v1/plans/prod/billing", "plan.delete", "prod", "billing"},
			{auth.ResourceExceptions, auth.ActionCreate, "prod/freeze", http.MethodPost, "/api/v1/exceptions", "exception.create", "prod", "freeze"},
			{auth.ResourceConnectors, auth.ActionDelete, "prod/aws", http.MethodDelete, "/api/v1/connectors/CloudProvider/prod/aws", "connector.delete", "prod", "aws"},
			{auth.ResourcePlans, auth.ActionOverride, "prod/billing", http.MethodPost, "/api/v1/plans/prod/billing/actions/cancel-override", "plan.cancel-override", "prod", "billing"},
			{auth.ResourceAudit, auth.ActionGet, "*/*", http.MethodGet, "/api/v1/audit", "audit.get", "", ""},
			{auth.ResourceRestore, auth.ActionUpdate, "prod/billing", http.MethodPost, "/api/v1/plans/prod/billing/restore/changes", "restore.update", "prod", "billing"},
			{auth.ResourceLogs, auth.ActionGet, "prod/billing", http.MethodGet, "/api/v1/plans/prod/billing/logs", "logs.get", "prod", "billing"},
			{auth.ResourceTimeline, auth.ActionGet, "*/*", http.MethodGet, "/api/v1/timeline", "timeline.get", "", ""},
			{auth.ResourceStatusBoard, auth.ActionGet, "*/*", http.MethodGet, "/api/v1/status-board", "statusboard.get", "", ""},
		}

		for _, tc := range cases {
			req := httptest.NewRequest(tc.method, tc.path, nil)
			entry := buildAuthzDeniedAuditEntry(now, req, principal, tc.resource, tc.action, tc.object)
			assert.Equal(t, tc.wantAction, entry.Action, "case %s %s", tc.resource, tc.path)
			assert.Equal(t, tc.wantNS, entry.Namespace)
			assert.Equal(t, tc.wantName, entry.Name)
			assert.Contains(t, entry.Summary, tc.wantAction)
		}
	})

	t.Run("path traversal object stays in HTTPPath without polluting Namespace or Name", func(t *testing.T) {
		rawPath := "/api/v1/plans/../secrets"
		req := httptest.NewRequest(http.MethodGet, rawPath, nil)
		entry := buildAuthzDeniedAuditEntry(now, req, principal, "unknown", "unknown", rawPath)
		assert.Empty(t, entry.Namespace)
		assert.Empty(t, entry.Name)
		assert.Equal(t, rawPath, entry.HTTPPath)
	})

	t.Run("end-to-end cancel-override 403 records plan.cancel-override", func(t *testing.T) {
		store := audit.NewMemoryStore(10)
		env := newAuditEndpointEnv(t, store, false)
		readerTok := mintToken("github:reader")

		rec := doReq(t, env.handler, http.MethodPost, "/api/v1/plans/prod/billing/actions/cancel-override", readerTok, nil)
		require.Equal(t, http.StatusForbidden, rec.Code)

		entries, err := store.List(context.Background())
		require.NoError(t, err)
		require.Len(t, entries, 1)
		assert.Equal(t, "plan.cancel-override", entries[0].Action)
		assert.Equal(t, "HibernatePlan", entries[0].ResourceKind)
		assert.Equal(t, "prod", entries[0].Namespace)
		assert.Equal(t, "billing", entries[0].Name)
	})
}

type ctxCapturingAuditStore struct {
	audit.Store
	lastCtxErr     error
	hadDeadline    bool
	appendRecorded bool
}

func (c *ctxCapturingAuditStore) Append(ctx context.Context, entry audit.Entry) error {
	c.lastCtxErr = ctx.Err()
	_, c.hadDeadline = ctx.Deadline()
	c.appendRecorded = true
	return c.Store.Append(ctx, entry)
}

func TestAuditAppendDetachesCancelledRequestContextWithTimeout(t *testing.T) {
	store := &ctxCapturingAuditStore{Store: audit.NewMemoryStore(10)}
	clk := clocktesting.NewFakeClock(time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC))

	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	req := httptest.NewRequest(http.MethodDelete, "/api/v1/plans/prod/billing", nil).WithContext(cancelledCtx)

	recorder := NewAuditDenialRecorder(store, clk, logr.Discard())
	recorder(req, &auth.Principal{Subject: "github:reader"}, auth.ResourcePlans, auth.ActionDelete, "prod/billing")

	assert.True(t, store.appendRecorded)
	assert.NoError(t, store.lastCtxErr, "detached context must not inherit cancellation")
	assert.True(t, store.hadDeadline, "detached context must carry a timeout deadline")
}

func TestConnectorLookupErrorsAuditBeforeResponseWithErrorDetail(t *testing.T) {
	store := audit.NewMemoryStore(10)
	env := newAuditEndpointEnv(t, store, false)
	devTok := mintToken("github:dev")

	// UpdateConnector 404
	rec := doReq(t, env.handler, http.MethodPut, "/api/v1/connectors/CloudProvider/dev/missing-aws", devTok,
		v1.UpdateConnectorRequest{Spec: awsCreateRequest("dev", "missing-aws").Spec})
	require.Equal(t, http.StatusNotFound, rec.Code)

	// DeleteConnector 404
	rec = doReq(t, env.handler, http.MethodDelete, "/api/v1/connectors/CloudProvider/dev/missing-aws", devTok, nil)
	require.Equal(t, http.StatusNotFound, rec.Code)

	entries, err := store.List(context.Background())
	require.NoError(t, err)
	require.Len(t, entries, 2)

	assert.Equal(t, "connector.delete", entries[0].Action)
	assert.Equal(t, audit.OutcomeFailed, entries[0].Outcome)
	assert.Contains(t, entries[0].Reason, "not found")
	assert.NotEqual(t, "connector lookup failed", entries[0].Reason)

	assert.Equal(t, "connector.update", entries[1].Action)
	assert.Equal(t, audit.OutcomeFailed, entries[1].Outcome)
	assert.Contains(t, entries[1].Reason, "not found")
	assert.NotEqual(t, "connector lookup failed", entries[1].Reason)
}
