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
	"k8s.io/utils/ptr"

	hibernatorv1alpha1 "github.com/ardikabs/hibernator/api/v1alpha1"
	v1 "github.com/ardikabs/hibernator/internal/api/v1"
)

func TestPlanTeam(t *testing.T) {
	tests := []struct {
		name   string
		labels map[string]string
		want   string
	}{
		{
			name:   "prefers the hibernator team label",
			labels: map[string]string{"hibernator.ardikabs.com/team": "payments", "team": "platform"},
			want:   "payments",
		},
		{
			name:   "falls back to the plain team label",
			labels: map[string]string{"team": "platform"},
			want:   "platform",
		},
		{
			name:   "skips an empty hibernator team label",
			labels: map[string]string{"hibernator.ardikabs.com/team": "", "team": "platform"},
			want:   "platform",
		},
		{
			name:   "ignores part-of, which every plan carries",
			labels: map[string]string{"app.kubernetes.io/part-of": "hibernator"},
			want:   "",
		},
		{
			name:   "no labels",
			labels: nil,
			want:   "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, planTeam(tt.labels))
		})
	}
}

func TestPlanEnv(t *testing.T) {
	tests := []struct {
		name   string
		labels map[string]string
		want   string
	}{
		{"prefers the hibernator env label", map[string]string{"hibernator.ardikabs.com/env": "prod", "env": "dev", "environment": "qa"}, "prod"},
		{"falls back to env", map[string]string{"env": "dev", "environment": "qa"}, "dev"},
		{"falls back to environment", map[string]string{"environment": "qa"}, "qa"},
		{"skips empty values", map[string]string{"hibernator.ardikabs.com/env": "", "env": "", "environment": "qa"}, "qa"},
		{"no labels", nil, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, planEnv(tt.labels))
		})
	}
}

func TestMatchesStatusBoardFilterEnvHonorsHibernatorLabel(t *testing.T) {
	plan := baseTestPlan("team-a", "nightly", hibernatorv1alpha1.PhaseActive, map[string]string{"hibernator.ardikabs.com/env": "prod"})
	env := "prod"
	assert.True(t, matchesStatusBoardFilter(plan, v1.StatusBoardItem{Namespace: "team-a"}, v1.GetStatusBoardParams{Env: &env}))
	other := "dev"
	assert.False(t, matchesStatusBoardFilter(plan, v1.StatusBoardItem{Namespace: "team-a"}, v1.GetStatusBoardParams{Env: &other}))
}

func TestMatchesStatusBoardFilterTeam(t *testing.T) {
	planWith := func(labels map[string]string) *hibernatorv1alpha1.HibernatePlan {
		return baseTestPlan("team-a", "nightly", hibernatorv1alpha1.PhaseActive, labels)
	}
	params := v1.GetStatusBoardParams{Team: ptr.To("payments")}

	assert.True(t, matchesStatusBoardFilter(
		planWith(map[string]string{"hibernator.ardikabs.com/team": "payments"}), v1.StatusBoardItem{}, params),
		"the hibernator team label must satisfy the team filter")
	assert.True(t, matchesStatusBoardFilter(
		planWith(map[string]string{"team": "payments"}), v1.StatusBoardItem{}, params))
	assert.False(t, matchesStatusBoardFilter(
		planWith(map[string]string{"team": "platform"}), v1.StatusBoardItem{}, params))
	assert.False(t, matchesStatusBoardFilter(
		planWith(map[string]string{"app.kubernetes.io/part-of": "hibernator"}), v1.StatusBoardItem{},
		v1.GetStatusBoardParams{Team: ptr.To("hibernator")}),
		"part-of must not be read as a team")
}

func TestGetStatusBoardPaginationFiltersGroupByAndRBAC(t *testing.T) {
	p1 := baseTestPlan("team-a", "alpha", hibernatorv1alpha1.PhaseActive, map[string]string{
		"hibernator.ardikabs.com/team": "payments",
		"hibernator.ardikabs.com/env":  "prod",
	})
	p1.Spec.Targets = []hibernatorv1alpha1.Target{{
		Name:         "eks-payments",
		Type:         "eks",
		ConnectorRef: hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "aws-prod"},
	}}

	p2 := baseTestPlan("team-a", "beta", hibernatorv1alpha1.PhaseHibernated, map[string]string{
		"team": "core",
		"env":  "staging",
	})
	p2.Spec.Targets = []hibernatorv1alpha1.Target{{
		Name:         "rds-core",
		Type:         "rds",
		ConnectorRef: hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "aws-staging"},
	}}

	p3 := baseTestPlan("team-a", "gamma", hibernatorv1alpha1.PhaseError, nil)
	p3.Status.ErrorMessage = "RDS snapshot timed out"
	p3.Spec.Targets = []hibernatorv1alpha1.Target{{
		Name:         "karpenter-nodes",
		Type:         "karpenter",
		ConnectorRef: hibernatorv1alpha1.ConnectorRef{Kind: "K8SCluster", Name: "k8s-dev"},
	}}

	p4 := baseTestPlan("team-b", "delta", hibernatorv1alpha1.PhaseActive, map[string]string{
		"team": "analytics",
		"env":  "dev",
	})
	p4.Spec.Targets = []hibernatorv1alpha1.Target{{
		Name:         "ec2-batch",
		Type:         "ec2",
		ConnectorRef: hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "aws-b"},
	}}

	exc := &hibernatorv1alpha1.ScheduleException{
		ObjectMeta: metav1.ObjectMeta{Namespace: "team-a", Name: "release-freeze-exc"},
		Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
			PlanRef:    hibernatorv1alpha1.PlanReference{Name: "alpha"},
			Type:       hibernatorv1alpha1.ExceptionSuspend,
			ValidFrom:  metav1.NewTime(time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC)),
			ValidUntil: metav1.NewTime(time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)),
			Windows:    []hibernatorv1alpha1.OffHourWindow{{Start: "20:00", End: "06:00", DaysOfWeek: []string{"MON"}}},
		},
		Status: hibernatorv1alpha1.ScheduleExceptionStatus{State: hibernatorv1alpha1.ExceptionStateActive},
	}

	env := newTestEnv(t, p1, p2, p3, p4, exc)
	admin := mintToken("github:alice")
	bob := mintToken("github:bob", "group:team-a")

	t.Run("paginates deterministically with limit and offset", func(t *testing.T) {
		rec := doReq(t, env.handler, http.MethodGet, "/api/v1/status-board?limit=2&offset=0", admin, nil)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

		var page1 v1.StatusBoardResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &page1))
		require.Len(t, page1.Items, 2)
		assert.Equal(t, []string{"alpha", "beta"}, []string{page1.Items[0].Name, page1.Items[1].Name})
		assert.Equal(t, v1.PageInfo{Total: 4, Limit: 2, Offset: 0, HasMore: true}, page1.Pagination)
		assert.Equal(t, 4, page1.Summary.Total)
		assert.Equal(t, 2, page1.Summary.AvailableNow)
		assert.Equal(t, []string{"team-a", "team-b"}, page1.Facets.Namespaces)
		assert.Equal(t, []string{"analytics", "core", "payments"}, page1.Facets.Teams)
		assert.Equal(t, []string{"dev", "prod", "staging"}, page1.Facets.Envs)
		assert.Equal(t, []string{"aws-b", "aws-prod", "aws-staging", "k8s-dev"}, page1.Facets.Connectors)
		assert.Equal(t, []string{"ec2", "eks", "karpenter", "rds"}, page1.Facets.Executors)
		assert.Equal(t, []v1.PlanPhase{v1.PlanPhaseActive, v1.PlanPhaseError, v1.PlanPhaseHibernated}, page1.Facets.Phases)

		rec2 := doReq(t, env.handler, http.MethodGet, "/api/v1/status-board?limit=2&offset=2", admin, nil)
		require.Equal(t, http.StatusOK, rec2.Code)
		var page2 v1.StatusBoardResponse
		require.NoError(t, json.Unmarshal(rec2.Body.Bytes(), &page2))
		require.Len(t, page2.Items, 2)
		assert.Equal(t, []string{"gamma", "delta"}, []string{page2.Items[0].Name, page2.Items[1].Name})
		assert.Equal(t, v1.PageInfo{Total: 4, Limit: 2, Offset: 2, HasMore: false}, page2.Pagination)
	})

	t.Run("preserves fleet summary and facets under filters and search", func(t *testing.T) {
		rec := doReq(t, env.handler, http.MethodGet, "/api/v1/status-board?search=snapshot", admin, nil)
		require.Equal(t, http.StatusOK, rec.Code)
		var resp v1.StatusBoardResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
		require.Len(t, resp.Items, 1)
		assert.Equal(t, "gamma", resp.Items[0].Name)
		assert.Equal(t, v1.PageInfo{Total: 1, Limit: 100, Offset: 0, HasMore: false}, resp.Pagination)
		// Summary and facets remain pre-filter fleet-wide.
		assert.Equal(t, 4, resp.Summary.Total)
		assert.Equal(t, []string{"team-a", "team-b"}, resp.Facets.Namespaces)

		// Search matches active exception name too.
		recExc := doReq(t, env.handler, http.MethodGet, "/api/v1/status-board?search=RELEASE-FREEZE", admin, nil)
		require.Equal(t, http.StatusOK, recExc.Code)
		var respExc v1.StatusBoardResponse
		require.NoError(t, json.Unmarshal(recExc.Body.Bytes(), &respExc))
		require.Len(t, respExc.Items, 1)
		assert.Equal(t, "alpha", respExc.Items[0].Name)
	})

	t.Run("orders by groupBy with unassigned last before pagination", func(t *testing.T) {
		rec := doReq(t, env.handler, http.MethodGet, "/api/v1/status-board?groupBy=team&limit=10", admin, nil)
		require.Equal(t, http.StatusOK, rec.Code)
		var byTeam v1.StatusBoardResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &byTeam))
		require.Len(t, byTeam.Items, 4)
		// analytics (delta), core (beta), payments (alpha), Unassigned (gamma)
		assert.Equal(t, []string{"delta", "beta", "alpha", "gamma"}, []string{
			byTeam.Items[0].Name, byTeam.Items[1].Name, byTeam.Items[2].Name, byTeam.Items[3].Name,
		})

		recPhase := doReq(t, env.handler, http.MethodGet, "/api/v1/status-board?groupBy=phase&limit=10", admin, nil)
		require.Equal(t, http.StatusOK, recPhase.Code)
		var byPhase v1.StatusBoardResponse
		require.NoError(t, json.Unmarshal(recPhase.Body.Bytes(), &byPhase))
		require.Len(t, byPhase.Items, 4)
		// Active (team-a/alpha, team-b/delta), Error (team-a/gamma), Hibernated (team-a/beta)
		assert.Equal(t, []string{"alpha", "delta", "gamma", "beta"}, []string{
			byPhase.Items[0].Name, byPhase.Items[1].Name, byPhase.Items[2].Name, byPhase.Items[3].Name,
		})
	})

	t.Run("enforces Casbin tenant isolation across items summary facets and pagination", func(t *testing.T) {
		rec := doReq(t, env.handler, http.MethodGet, "/api/v1/status-board?limit=2&offset=0", bob, nil)
		require.Equal(t, http.StatusOK, rec.Code)
		var resp v1.StatusBoardResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
		assert.Equal(t, 3, resp.Summary.Total)
		assert.Equal(t, 1, resp.Summary.AvailableNow)
		assert.Equal(t, []string{"team-a"}, resp.Facets.Namespaces)
		assert.Equal(t, []string{"core", "payments"}, resp.Facets.Teams)
		assert.Equal(t, v1.PageInfo{Total: 3, Limit: 2, Offset: 0, HasMore: true}, resp.Pagination)
	})
}
