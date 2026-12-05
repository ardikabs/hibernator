/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package server

import (
	"testing"

	"github.com/stretchr/testify/assert"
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
