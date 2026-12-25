/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package server

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	hibernatorv1alpha1 "github.com/ardikabs/hibernator/api/v1alpha1"
	v1 "github.com/ardikabs/hibernator/internal/api/v1"
	"github.com/ardikabs/hibernator/internal/wellknown"
)

func makeTestException(
	ns, name, planName string,
	excType hibernatorv1alpha1.ExceptionType,
	state hibernatorv1alpha1.ExceptionState,
	validFrom, validUntil time.Time,
	message string,
) *hibernatorv1alpha1.ScheduleException {
	return &hibernatorv1alpha1.ScheduleException{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name},
		Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
			PlanRef:    hibernatorv1alpha1.PlanReference{Name: planName},
			Type:       excType,
			ValidFrom:  metav1.NewTime(validFrom),
			ValidUntil: metav1.NewTime(validUntil),
			Windows:    []hibernatorv1alpha1.OffHourWindow{{Start: "20:00", End: "06:00", DaysOfWeek: []string{"MON"}}},
		},
		Status: hibernatorv1alpha1.ScheduleExceptionStatus{
			State:   state,
			Message: message,
		},
	}
}

func TestListExceptionsPaginationFiltersSummaryFacetsAndRBAC(t *testing.T) {
	// FakeClock in newTestEnv is 2026-11-30T10:00:00Z.
	now := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)

	// 3 exceptions on team-a/plan-busy -> triggers highCountPlans (>= 3).
	e1 := makeTestException("team-a", "exc-1", "plan-busy", hibernatorv1alpha1.ExceptionAwake, hibernatorv1alpha1.ExceptionStateActive, now.Add(-2*time.Hour), now.Add(6*time.Hour), "release freeze")   // active, expiringSoon
	e2 := makeTestException("team-a", "exc-2", "plan-busy", hibernatorv1alpha1.ExceptionSuspend, "", now.Add(24*time.Hour), now.Add(72*time.Hour), "pending reconciliation")                         // deprecated alias, empty state -> Pending
	e3 := makeTestException("team-a", "exc-3", "plan-busy", hibernatorv1alpha1.ExceptionReplace, hibernatorv1alpha1.ExceptionStateExpired, now.Add(-48*time.Hour), now.Add(-1*time.Hour), "done")    // expired, stale
	// 1 detached exception in team-b
	e4 := makeTestException("team-b", "exc-4", "plan-other", hibernatorv1alpha1.ExceptionAwake, hibernatorv1alpha1.ExceptionStateDetached, now.Add(-1*time.Hour), now.Add(48*time.Hour), "target plan missing")

	env := newTestEnv(t, e1, e2, e3, e4)
	admin := mintToken("github:alice")
	bob := mintToken("github:bob", "group:team-a")

	t.Run("paginates deterministically and returns pre-filter summary and facets", func(t *testing.T) {
		rec := doReq(t, env.handler, http.MethodGet, "/api/v1/exceptions?limit=2&offset=0", admin, nil)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

		var page1 v1.ExceptionListResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &page1))
		require.Len(t, page1.Items, 2)
		assert.Equal(t, []string{"exc-1", "exc-2"}, []string{page1.Items[0].Metadata.Name, page1.Items[1].Metadata.Name})
		assert.Equal(t, v1.PageInfo{Total: 4, Limit: 2, Offset: 0, HasMore: true}, page1.Pagination)
		assert.Equal(t, 4, page1.Summary.Total)
		assert.Equal(t, 1, page1.Summary.Active)
		assert.Equal(t, 1, page1.Summary.Pending)
		assert.Equal(t, 1, page1.Summary.Expired)
		assert.Equal(t, 1, page1.Summary.Detached)
		assert.Equal(t, 1, page1.Summary.ExpiringSoon)
		assert.Equal(t, 1, page1.Summary.Stale)
		assert.Equal(t, []v1.PlanExceptionCount{
			{Namespace: "team-a", PlanName: "plan-busy", Total: 3, ActiveCount: 1},
		}, page1.Summary.HighCountPlans)
		assert.Equal(t, []string{"team-a", "team-b"}, page1.Facets.Namespaces)

		rec2 := doReq(t, env.handler, http.MethodGet, "/api/v1/exceptions?limit=2&offset=2", admin, nil)
		require.Equal(t, http.StatusOK, rec2.Code)
		var page2 v1.ExceptionListResponse
		require.NoError(t, json.Unmarshal(rec2.Body.Bytes(), &page2))
		require.Len(t, page2.Items, 2)
		assert.Equal(t, []string{"exc-3", "exc-4"}, []string{page2.Items[0].Metadata.Name, page2.Items[1].Metadata.Name})
		assert.Equal(t, v1.PageInfo{Total: 4, Limit: 2, Offset: 2, HasMore: false}, page2.Pagination)
	})

	t.Run("filters by state expiringSoon stale and search while preserving summary and facets", func(t *testing.T) {
		recPending := doReq(t, env.handler, http.MethodGet, "/api/v1/exceptions?state=Pending", admin, nil)
		require.Equal(t, http.StatusOK, recPending.Code)
		var pendingResp v1.ExceptionListResponse
		require.NoError(t, json.Unmarshal(recPending.Body.Bytes(), &pendingResp))
		require.Len(t, pendingResp.Items, 1)
		assert.Equal(t, "exc-2", pendingResp.Items[0].Metadata.Name)
		assert.Equal(t, 4, pendingResp.Summary.Total)
		assert.Equal(t, []string{"team-a", "team-b"}, pendingResp.Facets.Namespaces)

		recExp := doReq(t, env.handler, http.MethodGet, "/api/v1/exceptions?expiringSoon=true", admin, nil)
		require.Equal(t, http.StatusOK, recExp.Code)
		var expResp v1.ExceptionListResponse
		require.NoError(t, json.Unmarshal(recExp.Body.Bytes(), &expResp))
		require.Len(t, expResp.Items, 1)
		assert.Equal(t, "exc-1", expResp.Items[0].Metadata.Name)

		recStale := doReq(t, env.handler, http.MethodGet, "/api/v1/exceptions?stale=true", admin, nil)
		require.Equal(t, http.StatusOK, recStale.Code)
		var staleResp v1.ExceptionListResponse
		require.NoError(t, json.Unmarshal(recStale.Body.Bytes(), &staleResp))
		require.Len(t, staleResp.Items, 1)
		assert.Equal(t, "exc-3", staleResp.Items[0].Metadata.Name)

		recSearch := doReq(t, env.handler, http.MethodGet, "/api/v1/exceptions?search=FREEZE", admin, nil)
		require.Equal(t, http.StatusOK, recSearch.Code)
		var searchResp v1.ExceptionListResponse
		require.NoError(t, json.Unmarshal(recSearch.Body.Bytes(), &searchResp))
		require.Len(t, searchResp.Items, 1)
		assert.Equal(t, "exc-1", searchResp.Items[0].Metadata.Name)
	})

	t.Run("enforces Casbin tenant isolation", func(t *testing.T) {
		rec := doReq(t, env.handler, http.MethodGet, "/api/v1/exceptions", bob, nil)
		require.Equal(t, http.StatusOK, rec.Code)
		var resp v1.ExceptionListResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
		assert.Equal(t, 3, resp.Summary.Total)
		assert.Equal(t, 0, resp.Summary.Detached)
		assert.Equal(t, []string{"team-a"}, resp.Facets.Namespaces)
		assert.Equal(t, 3, resp.Pagination.Total)
	})
}

func TestListExceptionsSearchMatchesPurposeAndReference(t *testing.T) {
	now := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)

	e1 := makeTestException("team-a", "exc-ramadan", "plan-a", hibernatorv1alpha1.ExceptionAwake, hibernatorv1alpha1.ExceptionStateActive, now.Add(-2*time.Hour), now.Add(24*time.Hour), "")
	e1.Annotations = map[string]string{
		wellknown.AnnotationPurpose:   "Ramadan traffic spike support",
		wellknown.AnnotationReference: "Email: Ramadan Readiness Approval",
	}

	e2 := makeTestException("team-a", "exc-incident", "plan-b", hibernatorv1alpha1.ExceptionReplace, hibernatorv1alpha1.ExceptionStatePending, now.Add(2*time.Hour), now.Add(48*time.Hour), "")
	e2.Annotations = map[string]string{
		wellknown.AnnotationPurpose:   "Database migration window",
		wellknown.AnnotationReference: "https://workspace.slack.com/archives/C0123/p1732960000",
	}

	env := newTestEnv(t, e1, e2)
	admin := mintToken("github:alice")

	t.Run("matches reason (AnnotationPurpose) case-insensitively", func(t *testing.T) {
		rec := doReq(t, env.handler, http.MethodGet, "/api/v1/exceptions?search=TRAFFIC+SPIKE", admin, nil)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var resp v1.ExceptionListResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
		require.Len(t, resp.Items, 1)
		assert.Equal(t, "exc-ramadan", resp.Items[0].Metadata.Name)
	})

	t.Run("matches reference URL (AnnotationReference) case-insensitively", func(t *testing.T) {
		rec := doReq(t, env.handler, http.MethodGet, "/api/v1/exceptions?search=archives/c0123", admin, nil)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var resp v1.ExceptionListResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
		require.Len(t, resp.Items, 1)
		assert.Equal(t, "exc-incident", resp.Items[0].Metadata.Name)
	})

	t.Run("matches email subject reference", func(t *testing.T) {
		rec := doReq(t, env.handler, http.MethodGet, "/api/v1/exceptions?search=readiness+approval", admin, nil)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var resp v1.ExceptionListResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
		require.Len(t, resp.Items, 1)
		assert.Equal(t, "exc-ramadan", resp.Items[0].Metadata.Name)
	})
}
