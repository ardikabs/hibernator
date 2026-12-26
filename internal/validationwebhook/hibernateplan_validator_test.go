/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package validationwebhook

import (
	"context"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	hibernatorv1alpha1 "github.com/ardikabs/hibernator/api/v1alpha1"
	"github.com/ardikabs/hibernator/internal/wellknown"
	"github.com/go-logr/logr"
)

func validSchedule() hibernatorv1alpha1.Schedule {
	return hibernatorv1alpha1.Schedule{
		Timezone: "UTC",
		OffHours: []hibernatorv1alpha1.OffHourWindow{
			{
				Start:      "20:00",
				End:        "06:00",
				DaysOfWeek: []string{"MON", "TUE", "WED", "THU", "FRI"},
			},
		},
	}
}

func ec2Params() *hibernatorv1alpha1.Parameters {
	return &hibernatorv1alpha1.Parameters{
		Raw: []byte(`{"selector": {"instanceIds": ["i-1234567890abcdef0"]}}`),
	}
}

func rdsParams() *hibernatorv1alpha1.Parameters {
	return &hibernatorv1alpha1.Parameters{
		Raw: []byte(`{"selector": {"instanceIds": ["my-db-instance"]}}`),
	}
}

func eksParams() *hibernatorv1alpha1.Parameters {
	return &hibernatorv1alpha1.Parameters{
		Raw: []byte(`{"clusterName": "my-cluster"}`),
	}
}

func TestHibernatePlanValidator_ValidateCreate(t *testing.T) {
	validator := NewHibernatePlanValidator(logr.Discard())

	tests := []struct {
		name    string
		plan    *hibernatorv1alpha1.HibernatePlan
		wantErr bool
	}{
		{
			name: "valid sequential plan",
			plan: &hibernatorv1alpha1.HibernatePlan{
				ObjectMeta: metav1.ObjectMeta{Name: "test"},
				Spec: hibernatorv1alpha1.HibernatePlanSpec{
					Schedule: validSchedule(),
					Execution: hibernatorv1alpha1.Execution{
						Strategy: hibernatorv1alpha1.ExecutionStrategy{Type: hibernatorv1alpha1.StrategySequential},
					},
					Targets: []hibernatorv1alpha1.Target{
						{Name: "target1", Type: "ec2", ConnectorRef: hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "aws"}, Parameters: ec2Params()},
					},
				},
			},
			wantErr: false,
		},
		{
			name: "invalid time format",
			plan: &hibernatorv1alpha1.HibernatePlan{
				ObjectMeta: metav1.ObjectMeta{Name: "test"},
				Spec: hibernatorv1alpha1.HibernatePlanSpec{
					Schedule: hibernatorv1alpha1.Schedule{
						Timezone: "UTC",
						OffHours: []hibernatorv1alpha1.OffHourWindow{
							{
								Start:      "25:00",
								End:        "06:00",
								DaysOfWeek: []string{"MON"},
							},
						},
					},
					Execution: hibernatorv1alpha1.Execution{
						Strategy: hibernatorv1alpha1.ExecutionStrategy{Type: hibernatorv1alpha1.StrategySequential},
					},
					Targets: []hibernatorv1alpha1.Target{
						{Name: "target1", Type: "ec2", ConnectorRef: hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "aws"}, Parameters: ec2Params()},
					},
				},
			},
			wantErr: true,
		},
		{
			name: "invalid day of week",
			plan: &hibernatorv1alpha1.HibernatePlan{
				ObjectMeta: metav1.ObjectMeta{Name: "test"},
				Spec: hibernatorv1alpha1.HibernatePlanSpec{
					Schedule: hibernatorv1alpha1.Schedule{
						Timezone: "UTC",
						OffHours: []hibernatorv1alpha1.OffHourWindow{
							{
								Start:      "20:00",
								End:        "06:00",
								DaysOfWeek: []string{"MONDAY"},
							},
						},
					},
					Execution: hibernatorv1alpha1.Execution{
						Strategy: hibernatorv1alpha1.ExecutionStrategy{Type: hibernatorv1alpha1.StrategySequential},
					},
					Targets: []hibernatorv1alpha1.Target{
						{Name: "target1", Type: "ec2", ConnectorRef: hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "aws"}, Parameters: ec2Params()},
					},
				},
			},
			wantErr: true,
		},
		{
			name: "same start and end time",
			plan: &hibernatorv1alpha1.HibernatePlan{
				ObjectMeta: metav1.ObjectMeta{Name: "test"},
				Spec: hibernatorv1alpha1.HibernatePlanSpec{
					Schedule: hibernatorv1alpha1.Schedule{
						Timezone: "UTC",
						OffHours: []hibernatorv1alpha1.OffHourWindow{
							{
								Start:      "20:00",
								End:        "20:00",
								DaysOfWeek: []string{"MON"},
							},
						},
					},
					Execution: hibernatorv1alpha1.Execution{
						Strategy: hibernatorv1alpha1.ExecutionStrategy{Type: hibernatorv1alpha1.StrategySequential},
					},
					Targets: []hibernatorv1alpha1.Target{
						{Name: "target1", Type: "ec2", ConnectorRef: hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "aws"}, Parameters: ec2Params()},
					},
				},
			},
			wantErr: true,
		},
		{
			name: "duplicate target names",
			plan: &hibernatorv1alpha1.HibernatePlan{
				ObjectMeta: metav1.ObjectMeta{Name: "test"},
				Spec: hibernatorv1alpha1.HibernatePlanSpec{
					Schedule: validSchedule(),
					Execution: hibernatorv1alpha1.Execution{
						Strategy: hibernatorv1alpha1.ExecutionStrategy{Type: hibernatorv1alpha1.StrategySequential},
					},
					Targets: []hibernatorv1alpha1.Target{
						{Name: "target1", Type: "ec2", ConnectorRef: hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "aws"}, Parameters: ec2Params()},
						{Name: "target1", Type: "rds", ConnectorRef: hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "aws"}, Parameters: rdsParams()},
						{Name: "target2", Type: "eks", ConnectorRef: hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "aws"}, Parameters: eksParams()},
					},
				},
			},
			wantErr: true,
		},
		{
			name: "invalid connector kind",
			plan: &hibernatorv1alpha1.HibernatePlan{
				ObjectMeta: metav1.ObjectMeta{Name: "test"},
				Spec: hibernatorv1alpha1.HibernatePlanSpec{
					Schedule: validSchedule(),
					Execution: hibernatorv1alpha1.Execution{
						Strategy: hibernatorv1alpha1.ExecutionStrategy{Type: hibernatorv1alpha1.StrategySequential},
					},
					Targets: []hibernatorv1alpha1.Target{
						{Name: "target1", Type: "ec2", ConnectorRef: hibernatorv1alpha1.ConnectorRef{Kind: "Invalid", Name: "aws"}, Parameters: ec2Params()},
					},
				},
			},
			wantErr: true,
		},
		{
			name: "DAG with cycle",
			plan: &hibernatorv1alpha1.HibernatePlan{
				ObjectMeta: metav1.ObjectMeta{Name: "test"},
				Spec: hibernatorv1alpha1.HibernatePlanSpec{
					Schedule: validSchedule(),
					Execution: hibernatorv1alpha1.Execution{
						Strategy: hibernatorv1alpha1.ExecutionStrategy{
							Type: hibernatorv1alpha1.StrategyDAG,
							Dependencies: []hibernatorv1alpha1.Dependency{
								{From: "a", To: "b"},
								{From: "b", To: "c"},
								{From: "c", To: "a"},
							},
						},
					},
					Targets: []hibernatorv1alpha1.Target{
						{Name: "a", Type: "ec2", ConnectorRef: hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "aws"}, Parameters: ec2Params()},
						{Name: "b", Type: "ec2", ConnectorRef: hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "aws"}, Parameters: ec2Params()},
						{Name: "c", Type: "ec2", ConnectorRef: hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "aws"}, Parameters: ec2Params()},
					},
				},
			},
			wantErr: true,
		},
		{
			name: "valid DAG",
			plan: &hibernatorv1alpha1.HibernatePlan{
				ObjectMeta: metav1.ObjectMeta{Name: "test"},
				Spec: hibernatorv1alpha1.HibernatePlanSpec{
					Schedule: validSchedule(),
					Execution: hibernatorv1alpha1.Execution{
						Strategy: hibernatorv1alpha1.ExecutionStrategy{
							Type: hibernatorv1alpha1.StrategyDAG,
							Dependencies: []hibernatorv1alpha1.Dependency{
								{From: "frontend", To: "backend"},
								{From: "backend", To: "database"},
							},
						},
					},
					Targets: []hibernatorv1alpha1.Target{
						{Name: "frontend", Type: "ec2", ConnectorRef: hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "aws"}, Parameters: ec2Params()},
						{Name: "backend", Type: "ec2", ConnectorRef: hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "aws"}, Parameters: ec2Params()},
						{Name: "database", Type: "rds", ConnectorRef: hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "aws"}, Parameters: rdsParams()},
					},
				},
			},
			wantErr: false,
		},
		{
			name: "DAG with unknown target in dependency",
			plan: &hibernatorv1alpha1.HibernatePlan{
				ObjectMeta: metav1.ObjectMeta{Name: "test"},
				Spec: hibernatorv1alpha1.HibernatePlanSpec{
					Schedule: validSchedule(),
					Execution: hibernatorv1alpha1.Execution{
						Strategy: hibernatorv1alpha1.ExecutionStrategy{
							Type: hibernatorv1alpha1.StrategyDAG,
							Dependencies: []hibernatorv1alpha1.Dependency{
								{From: "frontend", To: "unknown"},
							},
						},
					},
					Targets: []hibernatorv1alpha1.Target{
						{Name: "frontend", Type: "ec2", ConnectorRef: hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "aws"}, Parameters: ec2Params()},
					},
				},
			},
			wantErr: true,
		},
		{
			name: "staged with all targets assigned",
			plan: &hibernatorv1alpha1.HibernatePlan{
				ObjectMeta: metav1.ObjectMeta{Name: "test"},
				Spec: hibernatorv1alpha1.HibernatePlanSpec{
					Schedule: validSchedule(),
					Execution: hibernatorv1alpha1.Execution{
						Strategy: hibernatorv1alpha1.ExecutionStrategy{
							Type: hibernatorv1alpha1.StrategyStaged,
							Stages: []hibernatorv1alpha1.Stage{
								{Name: "stage1", Targets: []string{"a", "b"}},
								{Name: "stage2", Targets: []string{"c"}},
							},
						},
					},
					Targets: []hibernatorv1alpha1.Target{
						{Name: "a", Type: "ec2", ConnectorRef: hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "aws"}, Parameters: ec2Params()},
						{Name: "b", Type: "ec2", ConnectorRef: hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "aws"}, Parameters: ec2Params()},
						{Name: "c", Type: "rds", ConnectorRef: hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "aws"}, Parameters: rdsParams()},
					},
				},
			},
			wantErr: false,
		},
		{
			name: "staged with unassigned target",
			plan: &hibernatorv1alpha1.HibernatePlan{
				ObjectMeta: metav1.ObjectMeta{Name: "test"},
				Spec: hibernatorv1alpha1.HibernatePlanSpec{
					Schedule: validSchedule(),
					Execution: hibernatorv1alpha1.Execution{
						Strategy: hibernatorv1alpha1.ExecutionStrategy{
							Type: hibernatorv1alpha1.StrategyStaged,
							Stages: []hibernatorv1alpha1.Stage{
								{Name: "stage1", Targets: []string{"a"}},
							},
						},
					},
					Targets: []hibernatorv1alpha1.Target{
						{Name: "a", Type: "ec2", ConnectorRef: hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "aws"}},
						{Name: "b", Type: "ec2", ConnectorRef: hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "aws"}},
					},
				},
			},
			wantErr: true,
		},
		{
			name: "staged with duplicate stage names",
			plan: &hibernatorv1alpha1.HibernatePlan{
				ObjectMeta: metav1.ObjectMeta{Name: "test"},
				Spec: hibernatorv1alpha1.HibernatePlanSpec{
					Schedule: validSchedule(),
					Execution: hibernatorv1alpha1.Execution{
						Strategy: hibernatorv1alpha1.ExecutionStrategy{
							Type: hibernatorv1alpha1.StrategyStaged,
							Stages: []hibernatorv1alpha1.Stage{
								{Name: "stage1", Targets: []string{"a"}},
								{Name: "stage1", Targets: []string{"b"}},
							},
						},
					},
					Targets: []hibernatorv1alpha1.Target{
						{Name: "a", Type: "ec2", ConnectorRef: hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "aws"}},
						{Name: "b", Type: "ec2", ConnectorRef: hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "aws"}},
					},
				},
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := validator.ValidateCreate(context.Background(), tt.plan)
			if (err != nil) != tt.wantErr {
				t.Errorf("ValidateCreate() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestHibernatePlanValidator_ValidateUpdate(t *testing.T) {
	validator := NewHibernatePlanValidator(logr.Discard())

	tests := []struct {
		name     string
		oldPhase hibernatorv1alpha1.PlanPhase
		newPlan  *hibernatorv1alpha1.HibernatePlan
		wantErr  bool
	}{
		{
			name:     "valid update in Active phase",
			oldPhase: hibernatorv1alpha1.PhaseActive,
			newPlan: &hibernatorv1alpha1.HibernatePlan{
				ObjectMeta: metav1.ObjectMeta{Name: "test"},
				Spec: hibernatorv1alpha1.HibernatePlanSpec{
					Schedule: validSchedule(),
					Execution: hibernatorv1alpha1.Execution{
						Strategy: hibernatorv1alpha1.ExecutionStrategy{Type: hibernatorv1alpha1.StrategyParallel},
					},
					Targets: []hibernatorv1alpha1.Target{
						{Name: "target1", Type: "ec2", ConnectorRef: hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "aws"}, Parameters: ec2Params()},
						{Name: "target2", Type: "rds", ConnectorRef: hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "aws"}, Parameters: rdsParams()},
					},
				},
			},
			wantErr: false,
		},
		{
			name:     "valid update in Suspended phase",
			oldPhase: hibernatorv1alpha1.PhaseSuspended,
			newPlan: &hibernatorv1alpha1.HibernatePlan{
				ObjectMeta: metav1.ObjectMeta{Name: "test"},
				Spec: hibernatorv1alpha1.HibernatePlanSpec{
					Schedule: validSchedule(),
					Execution: hibernatorv1alpha1.Execution{
						Strategy: hibernatorv1alpha1.ExecutionStrategy{Type: hibernatorv1alpha1.StrategyParallel},
					},
					Targets: []hibernatorv1alpha1.Target{
						{Name: "target1", Type: "ec2", ConnectorRef: hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "aws"}, Parameters: ec2Params()},
						{Name: "target2", Type: "rds", ConnectorRef: hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "aws"}, Parameters: rdsParams()},
					},
				},
			},
			wantErr: false,
		},
		{
			name:     "valid update in Error phase",
			oldPhase: hibernatorv1alpha1.PhaseError,
			newPlan: &hibernatorv1alpha1.HibernatePlan{
				ObjectMeta: metav1.ObjectMeta{Name: "test"},
				Spec: hibernatorv1alpha1.HibernatePlanSpec{
					Schedule: validSchedule(),
					Execution: hibernatorv1alpha1.Execution{
						Strategy: hibernatorv1alpha1.ExecutionStrategy{Type: hibernatorv1alpha1.StrategyParallel},
					},
					Targets: []hibernatorv1alpha1.Target{
						{Name: "target1", Type: "ec2", ConnectorRef: hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "aws"}, Parameters: ec2Params()},
						{Name: "target2", Type: "rds", ConnectorRef: hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "aws"}, Parameters: rdsParams()},
					},
				},
			},
			wantErr: false,
		},
		{
			name:     "invalid update - targets modified during Hibernating phase",
			oldPhase: hibernatorv1alpha1.PhaseHibernating,
			newPlan: &hibernatorv1alpha1.HibernatePlan{
				ObjectMeta: metav1.ObjectMeta{Name: "test"},
				Spec: hibernatorv1alpha1.HibernatePlanSpec{
					Schedule: validSchedule(),
					Execution: hibernatorv1alpha1.Execution{
						Strategy: hibernatorv1alpha1.ExecutionStrategy{Type: hibernatorv1alpha1.StrategySequential},
					},
					Targets: []hibernatorv1alpha1.Target{
						{Name: "target1", Type: "ec2", ConnectorRef: hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "aws"}, Parameters: ec2Params()},
						{Name: "target2", Type: "rds", ConnectorRef: hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "aws"}, Parameters: rdsParams()},
					},
				},
			},
			wantErr: true,
		},
		{
			name:     "invalid update - targets modified during Hibernated phase",
			oldPhase: hibernatorv1alpha1.PhaseHibernated,
			newPlan: &hibernatorv1alpha1.HibernatePlan{
				ObjectMeta: metav1.ObjectMeta{Name: "test"},
				Spec: hibernatorv1alpha1.HibernatePlanSpec{
					Schedule: validSchedule(),
					Execution: hibernatorv1alpha1.Execution{
						Strategy: hibernatorv1alpha1.ExecutionStrategy{Type: hibernatorv1alpha1.StrategySequential},
					},
					Targets: []hibernatorv1alpha1.Target{
						{Name: "target1", Type: "ec2", ConnectorRef: hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "aws"}, Parameters: ec2Params()},
						{Name: "target2", Type: "rds", ConnectorRef: hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "aws"}, Parameters: rdsParams()},
					},
				},
			},
			wantErr: true,
		},
		{
			name:     "invalid update - targets modified during WakingUp phase",
			oldPhase: hibernatorv1alpha1.PhaseWakingUp,
			newPlan: &hibernatorv1alpha1.HibernatePlan{
				ObjectMeta: metav1.ObjectMeta{Name: "test"},
				Spec: hibernatorv1alpha1.HibernatePlanSpec{
					Schedule: validSchedule(),
					Execution: hibernatorv1alpha1.Execution{
						Strategy: hibernatorv1alpha1.ExecutionStrategy{Type: hibernatorv1alpha1.StrategySequential},
					},
					Targets: []hibernatorv1alpha1.Target{
						{Name: "target1", Type: "ec2", ConnectorRef: hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "aws"}, Parameters: ec2Params()},
						{Name: "target2", Type: "rds", ConnectorRef: hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "aws"}, Parameters: rdsParams()},
					},
				},
			},
			wantErr: true,
		},
		{
			name:     "invalid update - duplicate targets",
			oldPhase: hibernatorv1alpha1.PhaseActive,
			newPlan: &hibernatorv1alpha1.HibernatePlan{
				ObjectMeta: metav1.ObjectMeta{Name: "test"},
				Spec: hibernatorv1alpha1.HibernatePlanSpec{
					Schedule: validSchedule(),
					Execution: hibernatorv1alpha1.Execution{
						Strategy: hibernatorv1alpha1.ExecutionStrategy{Type: hibernatorv1alpha1.StrategySequential},
					},
					Targets: []hibernatorv1alpha1.Target{
						{Name: "target1", Type: "ec2", ConnectorRef: hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "aws"}, Parameters: ec2Params()},
						{Name: "target1", Type: "rds", ConnectorRef: hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "aws"}, Parameters: rdsParams()},
					},
				},
			},
			wantErr: true,
		},
		{
			name:     "invalid update - bad time format",
			oldPhase: hibernatorv1alpha1.PhaseActive,
			newPlan: &hibernatorv1alpha1.HibernatePlan{
				ObjectMeta: metav1.ObjectMeta{Name: "test"},
				Spec: hibernatorv1alpha1.HibernatePlanSpec{
					Schedule: hibernatorv1alpha1.Schedule{
						Timezone: "UTC",
						OffHours: []hibernatorv1alpha1.OffHourWindow{
							{
								Start:      "invalid",
								End:        "06:00",
								DaysOfWeek: []string{"MON"},
							},
						},
					},
					Execution: hibernatorv1alpha1.Execution{
						Strategy: hibernatorv1alpha1.ExecutionStrategy{Type: hibernatorv1alpha1.StrategySequential},
					},
					Targets: []hibernatorv1alpha1.Target{
						{Name: "target1", Type: "ec2", ConnectorRef: hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "aws"}, Parameters: ec2Params()},
					},
				},
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			oldPlan := &hibernatorv1alpha1.HibernatePlan{
				ObjectMeta: metav1.ObjectMeta{Name: "test"},
				Spec: hibernatorv1alpha1.HibernatePlanSpec{
					Schedule: validSchedule(),
					Execution: hibernatorv1alpha1.Execution{
						Strategy: hibernatorv1alpha1.ExecutionStrategy{Type: hibernatorv1alpha1.StrategySequential},
					},
					Targets: []hibernatorv1alpha1.Target{
						{Name: "target1", Type: "ec2", ConnectorRef: hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "aws"}, Parameters: ec2Params()},
					},
				},
				Status: hibernatorv1alpha1.HibernatePlanStatus{
					Phase: tt.oldPhase,
				},
			}

			_, err := validator.ValidateUpdate(context.Background(), oldPlan, tt.newPlan)
			if (err != nil) != tt.wantErr {
				t.Errorf("ValidateUpdate() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestHibernatePlanValidator_ValidateDelete(t *testing.T) {
	validator := NewHibernatePlanValidator(logr.Discard())
	plan := &hibernatorv1alpha1.HibernatePlan{
		ObjectMeta: metav1.ObjectMeta{Name: "test"},
		Spec: hibernatorv1alpha1.HibernatePlanSpec{
			Schedule: validSchedule(),
			Execution: hibernatorv1alpha1.Execution{
				Strategy: hibernatorv1alpha1.ExecutionStrategy{Type: hibernatorv1alpha1.StrategySequential},
			},
			Targets: []hibernatorv1alpha1.Target{
				{Name: "target1", Type: "ec2", ConnectorRef: hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "aws"}},
			},
		},
	}

	warnings, err := validator.ValidateDelete(context.Background(), plan)
	if err != nil {
		t.Errorf("ValidateDelete() unexpected error: %v", err)
	}
	if warnings != nil {
		t.Errorf("ValidateDelete() unexpected warnings: %v", warnings)
	}
}

func TestHibernatePlanValidator_ValidateCreate_RevertAnnotation_Rejected(t *testing.T) {
	validator := NewHibernatePlanValidator(logr.Discard())
	plan := &hibernatorv1alpha1.HibernatePlan{
		ObjectMeta: metav1.ObjectMeta{
			Name: "test",
			Annotations: map[string]string{
				wellknown.AnnotationRevert: "true",
			},
		},
		Spec: hibernatorv1alpha1.HibernatePlanSpec{
			Schedule: validSchedule(),
			Execution: hibernatorv1alpha1.Execution{
				Strategy: hibernatorv1alpha1.ExecutionStrategy{Type: hibernatorv1alpha1.StrategySequential},
			},
			Targets: []hibernatorv1alpha1.Target{
				{Name: "target1", Type: "noop", ConnectorRef: hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "aws"}},
			},
		},
	}

	_, err := validator.ValidateCreate(context.Background(), plan)
	if err == nil {
		t.Error("ValidateCreate() expected error for revert annotation on new plan, got nil")
	}
}

func TestHibernatePlanValidator_ValidateUpdate_RevertAnnotation_TransitionValidation(t *testing.T) {
	validator := NewHibernatePlanValidator(logr.Discard())

	makeOldPlan := func(phase hibernatorv1alpha1.PlanPhase, hasRevert bool) *hibernatorv1alpha1.HibernatePlan {
		annotations := map[string]string{}
		if hasRevert {
			annotations[wellknown.AnnotationRevert] = "true"
		}
		return &hibernatorv1alpha1.HibernatePlan{
			ObjectMeta: metav1.ObjectMeta{Name: "test", Annotations: annotations},
			Spec: hibernatorv1alpha1.HibernatePlanSpec{
				Schedule: validSchedule(),
				Execution: hibernatorv1alpha1.Execution{
					Strategy: hibernatorv1alpha1.ExecutionStrategy{Type: hibernatorv1alpha1.StrategySequential},
				},
				Targets: []hibernatorv1alpha1.Target{
					{Name: "target1", Type: "noop", ConnectorRef: hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "aws"}},
				},
			},
			Status: hibernatorv1alpha1.HibernatePlanStatus{Phase: phase},
		}
	}

	makeNewPlan := func(phase hibernatorv1alpha1.PlanPhase, hasRevert bool) *hibernatorv1alpha1.HibernatePlan {
		annotations := map[string]string{}
		if hasRevert {
			annotations[wellknown.AnnotationRevert] = "true"
		}
		return &hibernatorv1alpha1.HibernatePlan{
			ObjectMeta: metav1.ObjectMeta{Name: "test", Annotations: annotations},
			Spec: hibernatorv1alpha1.HibernatePlanSpec{
				Schedule: validSchedule(),
				Execution: hibernatorv1alpha1.Execution{
					Strategy: hibernatorv1alpha1.ExecutionStrategy{Type: hibernatorv1alpha1.StrategySequential},
				},
				Targets: []hibernatorv1alpha1.Target{
					{Name: "target1", Type: "noop", ConnectorRef: hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "aws"}},
				},
			},
			Status: hibernatorv1alpha1.HibernatePlanStatus{Phase: phase},
		}
	}

	makeSuspendedPlan := func(suspendedAt string, hasRevert bool) *hibernatorv1alpha1.HibernatePlan {
		p := makeNewPlan(hibernatorv1alpha1.PhaseSuspended, hasRevert)
		if suspendedAt != "" {
			p.Annotations[wellknown.AnnotationSuspendedAtPhase] = suspendedAt
		}
		return p
	}

	tests := []struct {
		name    string
		oldPlan *hibernatorv1alpha1.HibernatePlan
		newPlan *hibernatorv1alpha1.HibernatePlan
		wantErr bool
	}{
		{
			name:    "adding revert to Active plan - rejected",
			oldPlan: makeOldPlan(hibernatorv1alpha1.PhaseActive, false),
			newPlan: makeNewPlan(hibernatorv1alpha1.PhaseActive, true),
			wantErr: true,
		},
		{
			name:    "adding revert to Hibernated plan - rejected",
			oldPlan: makeOldPlan(hibernatorv1alpha1.PhaseHibernated, false),
			newPlan: makeNewPlan(hibernatorv1alpha1.PhaseHibernated, true),
			wantErr: true,
		},
		{
			name:    "adding revert to WakingUp plan - rejected",
			oldPlan: makeOldPlan(hibernatorv1alpha1.PhaseWakingUp, false),
			newPlan: makeNewPlan(hibernatorv1alpha1.PhaseWakingUp, true),
			wantErr: true,
		},
		{
			name:    "adding revert to Error plan - allowed",
			oldPlan: makeOldPlan(hibernatorv1alpha1.PhaseError, false),
			newPlan: makeNewPlan(hibernatorv1alpha1.PhaseError, true),
			wantErr: false,
		},
		{
			name:    "adding revert to Hibernating plan - allowed",
			oldPlan: makeOldPlan(hibernatorv1alpha1.PhaseHibernating, false),
			newPlan: makeNewPlan(hibernatorv1alpha1.PhaseHibernating, true),
			wantErr: false,
		},
		{
			name:    "adding revert to Suspended plan halted mid-hibernation - allowed",
			oldPlan: makeSuspendedPlan(string(hibernatorv1alpha1.PhaseHibernating), false),
			newPlan: makeSuspendedPlan(string(hibernatorv1alpha1.PhaseHibernating), true),
			wantErr: false,
		},
		{
			name:    "adding revert to Suspended plan without suspended-at-phase - rejected",
			oldPlan: makeOldPlan(hibernatorv1alpha1.PhaseSuspended, false),
			newPlan: makeNewPlan(hibernatorv1alpha1.PhaseSuspended, true),
			wantErr: true,
		},
		{
			name:    "adding revert to Suspended plan halted at Active - rejected",
			oldPlan: makeSuspendedPlan(string(hibernatorv1alpha1.PhaseActive), false),
			newPlan: makeSuspendedPlan(string(hibernatorv1alpha1.PhaseActive), true),
			wantErr: true,
		},
		{
			name:    "adding revert to Suspended plan halted at WakingUp - rejected",
			oldPlan: makeSuspendedPlan(string(hibernatorv1alpha1.PhaseWakingUp), false),
			newPlan: makeSuspendedPlan(string(hibernatorv1alpha1.PhaseWakingUp), true),
			wantErr: true,
		},
		{
			name:    "adding revert to Suspended plan halted at Hibernated - rejected",
			oldPlan: makeSuspendedPlan(string(hibernatorv1alpha1.PhaseHibernated), false),
			newPlan: makeSuspendedPlan(string(hibernatorv1alpha1.PhaseHibernated), true),
			wantErr: true,
		},
		{
			name:    "preserving revert on Active plan - allowed (transition validation)",
			oldPlan: makeOldPlan(hibernatorv1alpha1.PhaseError, true),
			newPlan: makeNewPlan(hibernatorv1alpha1.PhaseActive, true),
			wantErr: false,
		},
		{
			name:    "removing revert from Active plan - allowed",
			oldPlan: makeOldPlan(hibernatorv1alpha1.PhaseError, true),
			newPlan: makeNewPlan(hibernatorv1alpha1.PhaseActive, false),
			wantErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := validator.ValidateUpdate(context.Background(), tt.oldPlan, tt.newPlan)
			if (err != nil) != tt.wantErr {
				t.Errorf("ValidateUpdate() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestHibernatePlanValidator_SmallGapWindowWarning(t *testing.T) {
	validator := NewHibernatePlanValidator(logr.Discard())

	tests := []struct {
		name          string
		start         string
		end           string
		expectWarning bool
		wantGuidance  string
	}{
		{
			name:          "1-minute gap (23:59 to 00:00) should warn",
			start:         "23:59",
			end:           "00:00",
			expectWarning: true,
			wantGuidance:  "start=00:00, end=23:59",
		},
		{
			name:          "1-minute gap (14:59 to 15:00) should warn",
			start:         "14:59",
			end:           "15:00",
			expectWarning: true,
			wantGuidance:  "start=00:00, end=23:59",
		},
		{
			name:          "2-minute gap should not warn",
			start:         "23:58",
			end:           "00:00",
			expectWarning: false,
			wantGuidance:  "",
		},
		{
			name:          "5-hour gap should not warn",
			start:         "22:00",
			end:           "03:00",
			expectWarning: false,
			wantGuidance:  "",
		},
		{
			name:          "1-hour gap (forward) should not warn",
			start:         "14:00",
			end:           "15:00",
			expectWarning: false,
			wantGuidance:  "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			plan := &hibernatorv1alpha1.HibernatePlan{
				ObjectMeta: metav1.ObjectMeta{Name: "test"},
				Spec: hibernatorv1alpha1.HibernatePlanSpec{
					Schedule: hibernatorv1alpha1.Schedule{
						Timezone: "UTC",
						OffHours: []hibernatorv1alpha1.OffHourWindow{
							{
								Start:      tt.start,
								End:        tt.end,
								DaysOfWeek: []string{"MON"},
							},
						},
					},
					Execution: hibernatorv1alpha1.Execution{
						Strategy: hibernatorv1alpha1.ExecutionStrategy{Type: hibernatorv1alpha1.StrategySequential},
					},
					Targets: []hibernatorv1alpha1.Target{
						{
							Name:         "target1",
							Type:         "ec2",
							ConnectorRef: hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "aws"},
							Parameters:   ec2Params(),
						},
					},
				},
			}

			warnings, err := validator.ValidateCreate(context.Background(), plan)
			if err != nil {
				t.Fatalf("ValidateCreate() unexpected error: %v", err)
			}

			var foundWarning string
			for _, w := range warnings {
				if len(w) > 0 {
					foundWarning = w
					break
				}
			}

			if tt.expectWarning && foundWarning == "" {
				t.Error("expected warning for small gap, got none")
			}
			if !tt.expectWarning && foundWarning != "" {
				t.Errorf("expected no warning, got: %s", foundWarning)
			}

			if tt.expectWarning && tt.wantGuidance != "" {
				if !strings.Contains(foundWarning, tt.wantGuidance) {
					t.Errorf("warning guidance missing %q, got: %s", tt.wantGuidance, foundWarning)
				}
				if !strings.Contains(foundWarning, "ScheduleException") || !strings.Contains(foundWarning, "awake") {
					t.Errorf("warning should mention 'ScheduleException' with 'awake' type, got: %s", foundWarning)
				}
			}
		})
	}
}

// ---------------------------------------------------------------------------
// Annotation conflict validation
// ---------------------------------------------------------------------------

func TestHibernatePlanValidator_ValidateCreate_ControlAnnotations_Conflicts(t *testing.T) {
	validator := NewHibernatePlanValidator(logr.Discard())

	makePlan := func(annotations map[string]string) *hibernatorv1alpha1.HibernatePlan {
		return &hibernatorv1alpha1.HibernatePlan{
			ObjectMeta: metav1.ObjectMeta{
				Name:        "test",
				Annotations: annotations,
			},
			Spec: hibernatorv1alpha1.HibernatePlanSpec{
				Schedule: validSchedule(),
				Execution: hibernatorv1alpha1.Execution{
					Strategy: hibernatorv1alpha1.ExecutionStrategy{Type: hibernatorv1alpha1.StrategySequential},
				},
				Targets: []hibernatorv1alpha1.Target{
					{Name: "target1", Type: "noop", ConnectorRef: hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "aws"}},
				},
			},
			Status: hibernatorv1alpha1.HibernatePlanStatus{Phase: hibernatorv1alpha1.PhaseActive},
		}
	}

	tests := []struct {
		name    string
		plan    *hibernatorv1alpha1.HibernatePlan
		wantErr bool
	}{
		{
			name:    "no control annotations - allowed",
			plan:    makePlan(map[string]string{}),
			wantErr: false,
		},
		{
			name: "only override-action - allowed",
			plan: makePlan(map[string]string{
				wellknown.AnnotationOverrideAction: "true",
			}),
			wantErr: false,
		},
		{
			name: "only restart - allowed",
			plan: makePlan(map[string]string{
				wellknown.AnnotationRestart: "true",
			}),
			wantErr: false,
		},
		{
			name: "only revert on new plan - rejected (ValidateCreate blocks revert on new plans)",
			plan: makePlan(map[string]string{
				wellknown.AnnotationRevert: "true",
			}),
			wantErr: true,
		},
		{
			name: "override-action + restart - rejected",
			plan: makePlan(map[string]string{
				wellknown.AnnotationOverrideAction: "true",
				wellknown.AnnotationRestart:        "true",
			}),
			wantErr: true,
		},
		{
			name: "override-action + revert - rejected",
			plan: makePlan(map[string]string{
				wellknown.AnnotationOverrideAction: "true",
				wellknown.AnnotationRevert:         "true",
			}),
			wantErr: true,
		},
		{
			name: "restart + revert - rejected",
			plan: makePlan(map[string]string{
				wellknown.AnnotationRestart: "true",
				wellknown.AnnotationRevert:  "true",
			}),
			wantErr: true,
		},
		{
			name: "all three - rejected",
			plan: makePlan(map[string]string{
				wellknown.AnnotationOverrideAction: "true",
				wellknown.AnnotationRestart:        "true",
				wellknown.AnnotationRevert:         "true",
			}),
			wantErr: true,
		},
		{
			name: "override-action + fresh modifier - allowed",
			plan: makePlan(map[string]string{
				wellknown.AnnotationOverrideAction: "true",
				wellknown.AnnotationFresh:          "true",
			}),
			wantErr: false,
		},
		{
			name: "override-action + override-until modifier - allowed",
			plan: makePlan(map[string]string{
				wellknown.AnnotationOverrideAction: "true",
				wellknown.AnnotationOverrideUntil:  "2026-01-15T06:00:00Z",
			}),
			wantErr: false,
		},
		{
			name: "override-action + override-phase-target - allowed",
			plan: makePlan(map[string]string{
				wellknown.AnnotationOverrideAction:      "true",
				wellknown.AnnotationOverridePhaseTarget: "hibernate",
			}),
			wantErr: false,
		},
		{
			name: "restart + fresh modifier - allowed",
			plan: makePlan(map[string]string{
				wellknown.AnnotationRestart: "true",
				wellknown.AnnotationFresh:   "true",
			}),
			wantErr: false,
		},
		{
			name: "override-action + restart + fresh - rejected",
			plan: makePlan(map[string]string{
				wellknown.AnnotationOverrideAction: "true",
				wellknown.AnnotationRestart:        "true",
				wellknown.AnnotationFresh:          "true",
			}),
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := validator.ValidateCreate(context.Background(), tt.plan)
			if tt.wantErr && err == nil {
				t.Errorf("ValidateCreate() expected error, got nil")
			}
			if !tt.wantErr && err != nil {
				t.Errorf("ValidateCreate() unexpected error: %v", err)
			}
		})
	}
}

func TestHibernatePlanValidator_ValidateUpdate_ControlAnnotations_Conflicts(t *testing.T) {
	validator := NewHibernatePlanValidator(logr.Discard())

	makePlan := func(annotations map[string]string) *hibernatorv1alpha1.HibernatePlan {
		return &hibernatorv1alpha1.HibernatePlan{
			ObjectMeta: metav1.ObjectMeta{
				Name:        "test",
				Annotations: annotations,
			},
			Spec: hibernatorv1alpha1.HibernatePlanSpec{
				Schedule: validSchedule(),
				Execution: hibernatorv1alpha1.Execution{
					Strategy: hibernatorv1alpha1.ExecutionStrategy{Type: hibernatorv1alpha1.StrategySequential},
				},
				Targets: []hibernatorv1alpha1.Target{
					{Name: "target1", Type: "noop", ConnectorRef: hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "aws"}},
				},
			},
			Status: hibernatorv1alpha1.HibernatePlanStatus{Phase: hibernatorv1alpha1.PhaseActive},
		}
	}

	tests := []struct {
		name    string
		oldPlan *hibernatorv1alpha1.HibernatePlan
		newPlan *hibernatorv1alpha1.HibernatePlan
		wantErr bool
	}{
		{
			name:    "adding override-action with existing restart - rejected",
			oldPlan: makePlan(map[string]string{wellknown.AnnotationRestart: "true"}),
			newPlan: makePlan(map[string]string{
				wellknown.AnnotationRestart:        "true",
				wellknown.AnnotationOverrideAction: "true",
			}),
			wantErr: true,
		},
		{
			name:    "adding restart with existing override-action - rejected",
			oldPlan: makePlan(map[string]string{wellknown.AnnotationOverrideAction: "true"}),
			newPlan: makePlan(map[string]string{
				wellknown.AnnotationOverrideAction: "true",
				wellknown.AnnotationRestart:        "true",
			}),
			wantErr: true,
		},
		{
			name:    "adding revert with existing override-action - rejected",
			oldPlan: makePlan(map[string]string{wellknown.AnnotationOverrideAction: "true"}),
			newPlan: makePlan(map[string]string{
				wellknown.AnnotationOverrideAction: "true",
				wellknown.AnnotationRevert:         "true",
			}),
			wantErr: true,
		},
		{
			name:    "adding fresh to existing override-action - allowed",
			oldPlan: makePlan(map[string]string{wellknown.AnnotationOverrideAction: "true"}),
			newPlan: makePlan(map[string]string{
				wellknown.AnnotationOverrideAction: "true",
				wellknown.AnnotationFresh:          "true",
			}),
			wantErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := validator.ValidateUpdate(context.Background(), tt.oldPlan, tt.newPlan)
			if tt.wantErr && err == nil {
				t.Errorf("ValidateUpdate() expected error, got nil")
			}
			if !tt.wantErr && err != nil {
				t.Errorf("ValidateUpdate() unexpected error: %v", err)
			}
		})
	}
}
