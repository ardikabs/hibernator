/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package validationwebhook

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	hibernatorv1alpha1 "github.com/ardikabs/hibernator/api/v1alpha1"
	"github.com/ardikabs/hibernator/internal/wellknown"
	"github.com/go-logr/logr"
)

func validException() *hibernatorv1alpha1.ScheduleException {
	return &hibernatorv1alpha1.ScheduleException{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-exception",
			Namespace: "default",
		},
		Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
			PlanRef: hibernatorv1alpha1.PlanReference{
				Name:      "test-plan",
				Namespace: "default",
			},
			ValidFrom:  metav1.Time{Time: time.Now().Add(-24 * time.Hour)},
			ValidUntil: metav1.Time{Time: time.Now().Add(7 * 24 * time.Hour)},
			Type:       hibernatorv1alpha1.ExceptionReplace,
			Windows: []hibernatorv1alpha1.OffHourWindow{
				{
					Start:      "06:00",
					End:        "11:00",
					DaysOfWeek: []string{"SAT", "SUN"},
				},
			},
		},
	}
}

func setupTestClient(objs ...client.Object) client.Client {
	scheme := runtime.NewScheme()
	_ = hibernatorv1alpha1.AddToScheme(scheme)

	return fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(objs...).
		Build()
}

func TestScheduleExceptionValidator_ValidateCreate(t *testing.T) {
	tests := []struct {
		name        string
		exception   *hibernatorv1alpha1.ScheduleException
		setup       func() client.Client
		wantErr     bool
		errMsg      string
		wantWarning string
	}{
		{
			name:      "valid exception",
			exception: validException(),
			setup: func() client.Client {
				plan := &hibernatorv1alpha1.HibernatePlan{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "test-plan",
						Namespace: "default",
					},
					Spec: hibernatorv1alpha1.HibernatePlanSpec{
						Schedule: hibernatorv1alpha1.Schedule{
							Timezone: "UTC",
							OffHours: []hibernatorv1alpha1.OffHourWindow{
								{Start: "20:00", End: "06:00", DaysOfWeek: []string{"MON"}},
							},
						},
					},
				}
				return setupTestClient(plan)
			},
			wantErr: false,
		},
		{
			name: "nonexistent plan - warning only",
			exception: &hibernatorv1alpha1.ScheduleException{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-exception",
					Namespace: "default",
				},
				Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
					PlanRef: hibernatorv1alpha1.PlanReference{
						Name:      "nonexistent-plan",
						Namespace: "default",
					},
					ValidFrom:  metav1.Time{Time: time.Now()},
					ValidUntil: metav1.Time{Time: time.Now().Add(7 * 24 * time.Hour)},
					Type:       hibernatorv1alpha1.ExceptionReplace,
					Windows:    []hibernatorv1alpha1.OffHourWindow{{Start: "06:00", End: "11:00", DaysOfWeek: []string{"SAT"}}},
				},
			},
			setup: func() client.Client {
				return setupTestClient()
			},
			wantErr:     false,
			wantWarning: "not found",
		},
		{
			name: "invalid planRef - wrong namespace",
			exception: &hibernatorv1alpha1.ScheduleException{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-exception",
					Namespace: "default",
				},
				Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
					PlanRef: hibernatorv1alpha1.PlanReference{
						Name:      "test-plan",
						Namespace: "other-namespace",
					},
					ValidFrom:  metav1.Time{Time: time.Now()},
					ValidUntil: metav1.Time{Time: time.Now().Add(7 * 24 * time.Hour)},
					Type:       hibernatorv1alpha1.ExceptionReplace,
					Windows:    []hibernatorv1alpha1.OffHourWindow{{Start: "06:00", End: "11:00", DaysOfWeek: []string{"SAT"}}},
				},
			},
			setup: func() client.Client {
				return setupTestClient()
			},
			wantErr: true,
			errMsg:  "same namespace",
		},
		{
			name: "invalid time range - validUntil before validFrom",
			exception: &hibernatorv1alpha1.ScheduleException{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-exception",
					Namespace: "default",
				},
				Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
					PlanRef: hibernatorv1alpha1.PlanReference{
						Name:      "test-plan",
						Namespace: "default",
					},
					ValidFrom:  metav1.Time{Time: time.Now().Add(7 * 24 * time.Hour)},
					ValidUntil: metav1.Time{Time: time.Now()},
					Type:       hibernatorv1alpha1.ExceptionReplace,
					Windows:    []hibernatorv1alpha1.OffHourWindow{{Start: "06:00", End: "11:00", DaysOfWeek: []string{"SAT"}}},
				},
			},
			setup: func() client.Client {
				plan := &hibernatorv1alpha1.HibernatePlan{
					ObjectMeta: metav1.ObjectMeta{Name: "test-plan", Namespace: "default"},
					Spec: hibernatorv1alpha1.HibernatePlanSpec{
						Schedule: hibernatorv1alpha1.Schedule{
							Timezone: "UTC",
							OffHours: []hibernatorv1alpha1.OffHourWindow{{Start: "20:00", End: "06:00", DaysOfWeek: []string{"MON"}}},
						},
					},
				}
				return setupTestClient(plan)
			},
			wantErr: true,
			errMsg:  "validUntil must be after validFrom",
		},
		{
			name: "invalid time range - exceeds 90 days",
			exception: &hibernatorv1alpha1.ScheduleException{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-exception",
					Namespace: "default",
				},
				Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
					PlanRef: hibernatorv1alpha1.PlanReference{
						Name:      "test-plan",
						Namespace: "default",
					},
					ValidFrom:  metav1.Time{Time: time.Now()},
					ValidUntil: metav1.Time{Time: time.Now().Add(100 * 24 * time.Hour)},
					Type:       hibernatorv1alpha1.ExceptionReplace,
					Windows:    []hibernatorv1alpha1.OffHourWindow{{Start: "06:00", End: "11:00", DaysOfWeek: []string{"SAT"}}},
				},
			},
			setup: func() client.Client {
				plan := &hibernatorv1alpha1.HibernatePlan{
					ObjectMeta: metav1.ObjectMeta{Name: "test-plan", Namespace: "default"},
					Spec: hibernatorv1alpha1.HibernatePlanSpec{
						Schedule: hibernatorv1alpha1.Schedule{
							Timezone: "UTC",
							OffHours: []hibernatorv1alpha1.OffHourWindow{{Start: "20:00", End: "06:00", DaysOfWeek: []string{"MON"}}},
						},
					},
				}
				return setupTestClient(plan)
			},
			wantErr: true,
			errMsg:  "exceeds maximum of 90 days",
		},
		{
			name: "invalid type-specific fields - leadTime with replace type",
			exception: &hibernatorv1alpha1.ScheduleException{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-exception",
					Namespace: "default",
				},
				Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
					PlanRef: hibernatorv1alpha1.PlanReference{
						Name:      "test-plan",
						Namespace: "default",
					},
					ValidFrom:  metav1.Time{Time: time.Now()},
					ValidUntil: metav1.Time{Time: time.Now().Add(7 * 24 * time.Hour)},
					Type:       hibernatorv1alpha1.ExceptionReplace,
					LeadTime:   "1h",
					Windows:    []hibernatorv1alpha1.OffHourWindow{{Start: "06:00", End: "11:00", DaysOfWeek: []string{"SAT"}}},
				},
			},
			setup: func() client.Client {
				plan := &hibernatorv1alpha1.HibernatePlan{
					ObjectMeta: metav1.ObjectMeta{Name: "test-plan", Namespace: "default"},
					Spec: hibernatorv1alpha1.HibernatePlanSpec{
						Schedule: hibernatorv1alpha1.Schedule{
							Timezone: "UTC",
							OffHours: []hibernatorv1alpha1.OffHourWindow{{Start: "20:00", End: "06:00", DaysOfWeek: []string{"MON"}}},
						},
					},
				}
				return setupTestClient(plan)
			},
			wantErr: true,
			errMsg:  "leadTime is only valid when type is 'awake'",
		},
		{
			name: "removed extend type rejected with migration hint",
			exception: &hibernatorv1alpha1.ScheduleException{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-extend",
					Namespace: "default",
				},
				Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
					PlanRef: hibernatorv1alpha1.PlanReference{
						Name:      "test-plan",
						Namespace: "default",
					},
					ValidFrom:  metav1.Time{Time: time.Now()},
					ValidUntil: metav1.Time{Time: time.Now().Add(7 * 24 * time.Hour)},
					Type:       hibernatorv1alpha1.ExceptionType("extend"),
					Windows:    []hibernatorv1alpha1.OffHourWindow{{Start: "06:00", End: "11:00", DaysOfWeek: []string{"SAT"}}},
				},
			},
			setup: func() client.Client {
				plan := &hibernatorv1alpha1.HibernatePlan{
					ObjectMeta: metav1.ObjectMeta{Name: "test-plan", Namespace: "default"},
				}
				return setupTestClient(plan)
			},
			wantErr: true,
			errMsg:  "exception type 'extend' has been removed; use 'replace' instead",
		},
		{
			name: "deprecated suspend type accepted with warning",
			exception: &hibernatorv1alpha1.ScheduleException{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-suspend",
					Namespace: "default",
				},
				Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
					PlanRef: hibernatorv1alpha1.PlanReference{
						Name:      "test-plan",
						Namespace: "default",
					},
					ValidFrom:  metav1.Time{Time: time.Now()},
					ValidUntil: metav1.Time{Time: time.Now().Add(7 * 24 * time.Hour)},
					Type:       hibernatorv1alpha1.ExceptionSuspend,
					LeadTime:   "30m",
					Windows:    []hibernatorv1alpha1.OffHourWindow{{Start: "06:00", End: "11:00", DaysOfWeek: []string{"SAT"}}},
				},
			},
			setup: func() client.Client {
				plan := &hibernatorv1alpha1.HibernatePlan{
					ObjectMeta: metav1.ObjectMeta{Name: "test-plan", Namespace: "default"},
				}
				return setupTestClient(plan)
			},
			wantErr:     false,
			wantWarning: "deprecated",
		},
		{
			name: "canonical awake type accepted without deprecation warning",
			exception: &hibernatorv1alpha1.ScheduleException{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-awake",
					Namespace: "default",
				},
				Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
					PlanRef: hibernatorv1alpha1.PlanReference{
						Name:      "test-plan",
						Namespace: "default",
					},
					ValidFrom:  metav1.Time{Time: time.Now()},
					ValidUntil: metav1.Time{Time: time.Now().Add(7 * 24 * time.Hour)},
					Type:       hibernatorv1alpha1.ExceptionAwake,
					LeadTime:   "30m",
					Windows:    []hibernatorv1alpha1.OffHourWindow{{Start: "06:00", End: "11:00", DaysOfWeek: []string{"SAT"}}},
				},
			},
			setup: func() client.Client {
				plan := &hibernatorv1alpha1.HibernatePlan{
					ObjectMeta: metav1.ObjectMeta{Name: "test-plan", Namespace: "default"},
				}
				return setupTestClient(plan)
			},
			wantErr: false,
		},
		{
			name: "invalid windows - bad time format",
			exception: &hibernatorv1alpha1.ScheduleException{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-exception",
					Namespace: "default",
				},
				Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
					PlanRef: hibernatorv1alpha1.PlanReference{
						Name:      "test-plan",
						Namespace: "default",
					},
					ValidFrom:  metav1.Time{Time: time.Now()},
					ValidUntil: metav1.Time{Time: time.Now().Add(7 * 24 * time.Hour)},
					Type:       hibernatorv1alpha1.ExceptionReplace,
					Windows: []hibernatorv1alpha1.OffHourWindow{
						{Start: "25:00", End: "11:00", DaysOfWeek: []string{"SAT"}},
					},
				},
			},
			setup: func() client.Client {
				plan := &hibernatorv1alpha1.HibernatePlan{
					ObjectMeta: metav1.ObjectMeta{Name: "test-plan", Namespace: "default"},
					Spec: hibernatorv1alpha1.HibernatePlanSpec{
						Schedule: hibernatorv1alpha1.Schedule{
							Timezone: "UTC",
							OffHours: []hibernatorv1alpha1.OffHourWindow{{Start: "20:00", End: "06:00", DaysOfWeek: []string{"MON"}}},
						},
					},
				}
				return setupTestClient(plan)
			},
			wantErr: true,
			errMsg:  "must be in HH:MM format",
		},
		{
			name: "invalid windows - bad day name",
			exception: &hibernatorv1alpha1.ScheduleException{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-exception",
					Namespace: "default",
				},
				Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
					PlanRef: hibernatorv1alpha1.PlanReference{
						Name:      "test-plan",
						Namespace: "default",
					},
					ValidFrom:  metav1.Time{Time: time.Now()},
					ValidUntil: metav1.Time{Time: time.Now().Add(7 * 24 * time.Hour)},
					Type:       hibernatorv1alpha1.ExceptionReplace,
					Windows: []hibernatorv1alpha1.OffHourWindow{
						{Start: "06:00", End: "11:00", DaysOfWeek: []string{"INVALID"}},
					},
				},
			},
			setup: func() client.Client {
				plan := &hibernatorv1alpha1.HibernatePlan{
					ObjectMeta: metav1.ObjectMeta{Name: "test-plan", Namespace: "default"},
					Spec: hibernatorv1alpha1.HibernatePlanSpec{
						Schedule: hibernatorv1alpha1.Schedule{
							Timezone: "UTC",
							OffHours: []hibernatorv1alpha1.OffHourWindow{{Start: "20:00", End: "06:00", DaysOfWeek: []string{"MON"}}},
						},
					},
				}
				return setupTestClient(plan)
			},
			wantErr: true,
			errMsg:  "must be one of: MON, TUE, WED, THU, FRI, SAT, SUN",
		},
		{
			name: "same start and end time",
			exception: &hibernatorv1alpha1.ScheduleException{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-exception",
					Namespace: "default",
				},
				Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
					PlanRef: hibernatorv1alpha1.PlanReference{
						Name:      "test-plan",
						Namespace: "default",
					},
					ValidFrom:  metav1.Time{Time: time.Now()},
					ValidUntil: metav1.Time{Time: time.Now().Add(7 * 24 * time.Hour)},
					Type:       hibernatorv1alpha1.ExceptionReplace,
					Windows: []hibernatorv1alpha1.OffHourWindow{
						{Start: "06:00", End: "06:00", DaysOfWeek: []string{"SAT"}},
					},
				},
			},
			setup: func() client.Client {
				plan := &hibernatorv1alpha1.HibernatePlan{
					ObjectMeta: metav1.ObjectMeta{Name: "test-plan", Namespace: "default"},
					Spec: hibernatorv1alpha1.HibernatePlanSpec{
						Schedule: hibernatorv1alpha1.Schedule{
							Timezone: "UTC",
							OffHours: []hibernatorv1alpha1.OffHourWindow{{Start: "20:00", End: "06:00", DaysOfWeek: []string{"MON"}}},
						},
					},
				}
				return setupTestClient(plan)
			},
			wantErr: true,
			errMsg:  "start and end times must be different",
		},
		{
			name: "non-colliding same-type exceptions allowed (different days)",
			exception: &hibernatorv1alpha1.ScheduleException{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "new-exception",
					Namespace: "default",
				},
				Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
					PlanRef: hibernatorv1alpha1.PlanReference{
						Name:      "test-plan",
						Namespace: "default",
					},
					ValidFrom:  metav1.Time{Time: time.Now()},
					ValidUntil: metav1.Time{Time: time.Now().Add(7 * 24 * time.Hour)},
					Type:       hibernatorv1alpha1.ExceptionReplace,
					Windows:    []hibernatorv1alpha1.OffHourWindow{{Start: "06:00", End: "11:00", DaysOfWeek: []string{"SAT"}}},
				},
			},
			setup: func() client.Client {
				plan := &hibernatorv1alpha1.HibernatePlan{
					ObjectMeta: metav1.ObjectMeta{Name: "test-plan", Namespace: "default"},
					Spec: hibernatorv1alpha1.HibernatePlanSpec{
						Schedule: hibernatorv1alpha1.Schedule{
							Timezone: "UTC",
							OffHours: []hibernatorv1alpha1.OffHourWindow{{Start: "20:00", End: "06:00", DaysOfWeek: []string{"MON"}}},
						},
					},
				}
				existingException := &hibernatorv1alpha1.ScheduleException{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "existing-exception",
						Namespace: "default",
						Labels:    map[string]string{wellknown.LabelPlan: "test-plan"},
					},
					Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
						PlanRef:    hibernatorv1alpha1.PlanReference{Name: "test-plan", Namespace: "default"},
						ValidFrom:  metav1.Time{Time: time.Now()},
						ValidUntil: metav1.Time{Time: time.Now().Add(14 * 24 * time.Hour)},
						Type:       hibernatorv1alpha1.ExceptionReplace,
						Windows:    []hibernatorv1alpha1.OffHourWindow{{Start: "06:00", End: "11:00", DaysOfWeek: []string{"SUN"}}},
					},
					Status: hibernatorv1alpha1.ScheduleExceptionStatus{
						State: hibernatorv1alpha1.ExceptionStateActive,
					},
				}
				return setupTestClient(plan, existingException)
			},
			wantErr: false,
		},
		{
			name: "colliding same-type pending exception rejected",
			exception: &hibernatorv1alpha1.ScheduleException{
				ObjectMeta: metav1.ObjectMeta{Name: "new-exception", Namespace: "default"},
				Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
					PlanRef:    hibernatorv1alpha1.PlanReference{Name: "test-plan"},
					ValidFrom:  metav1.Time{Time: time.Now().Add(24 * time.Hour)},
					ValidUntil: metav1.Time{Time: time.Now().Add(48 * time.Hour)},
					Type:       hibernatorv1alpha1.ExceptionReplace,
					Windows:    []hibernatorv1alpha1.OffHourWindow{{Start: "06:00", End: "11:00", DaysOfWeek: []string{"SUN"}}},
				},
			},
			setup: func() client.Client {
				plan := &hibernatorv1alpha1.HibernatePlan{ObjectMeta: metav1.ObjectMeta{Name: "test-plan", Namespace: "default"}}
				existingException := &hibernatorv1alpha1.ScheduleException{
					ObjectMeta: metav1.ObjectMeta{Name: "pending-exception", Namespace: "default", Labels: map[string]string{wellknown.LabelPlan: "test-plan"}},
					Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
						PlanRef:    hibernatorv1alpha1.PlanReference{Name: "test-plan"},
						ValidFrom:  metav1.Time{Time: time.Now().Add(30 * time.Hour)},
						ValidUntil: metav1.Time{Time: time.Now().Add(60 * time.Hour)},
						Type:       hibernatorv1alpha1.ExceptionReplace,
						Windows:    []hibernatorv1alpha1.OffHourWindow{{Start: "06:00", End: "11:00", DaysOfWeek: []string{"SUN"}}},
					},
					Status: hibernatorv1alpha1.ScheduleExceptionStatus{
						State: hibernatorv1alpha1.ExceptionStatePending,
					},
				}
				return setupTestClient(plan, existingException)
			},
			wantErr: true,
			errMsg:  "colliding same-type",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			validator := NewScheduleExceptionValidator(logr.Discard(), tt.setup())

			warnings, err := validator.ValidateCreate(context.Background(), tt.exception)

			if tt.wantWarning != "" {
				found := false
				for _, w := range warnings {
					if strings.Contains(w, tt.wantWarning) {
						found = true
						break
					}
				}
				if !found {
					t.Errorf("ValidateCreate() expected warning containing %q, got %v", tt.wantWarning, warnings)
				}
			}

			if tt.wantErr {
				if err == nil {
					t.Errorf("ValidateCreate() expected error containing %q, got nil", tt.errMsg)
					return
				}
				if tt.errMsg != "" && !strings.Contains(err.Error(), tt.errMsg) {
					t.Errorf("ValidateCreate() error = %v, want error containing %q", err, tt.errMsg)
				}
			} else {
				if err != nil {
					t.Errorf("ValidateCreate() unexpected error = %v", err)
				}
			}
		})
	}
}

func TestScheduleExceptionValidator_ValidateUpdate(t *testing.T) {
	tests := []struct {
		name         string
		oldException *hibernatorv1alpha1.ScheduleException
		newException *hibernatorv1alpha1.ScheduleException
		setup        func() client.Client
		wantErr      bool
		errMsg       string
		wantWarning  string
	}{
		{
			name:         "valid update",
			oldException: validException(),
			newException: func() *hibernatorv1alpha1.ScheduleException {
				exc := validException()
				exc.Spec.Windows = append(exc.Spec.Windows, hibernatorv1alpha1.OffHourWindow{
					Start:      "01:00",
					End:        "06:00",
					DaysOfWeek: []string{"MON"},
				})
				return exc
			}(),
			setup: func() client.Client {
				plan := &hibernatorv1alpha1.HibernatePlan{
					ObjectMeta: metav1.ObjectMeta{Name: "test-plan", Namespace: "default"},
					Spec: hibernatorv1alpha1.HibernatePlanSpec{
						Schedule: hibernatorv1alpha1.Schedule{
							Timezone: "UTC",
							OffHours: []hibernatorv1alpha1.OffHourWindow{{Start: "20:00", End: "06:00", DaysOfWeek: []string{"MON"}}},
						},
					},
				}
				return setupTestClient(plan)
			},
			wantErr: false,
		},
		{
			name:         "nonexistent plan on update - warning only",
			oldException: validException(),
			newException: func() *hibernatorv1alpha1.ScheduleException {
				exc := validException()
				exc.Spec.PlanRef.Name = "different-plan"
				return exc
			}(),
			setup: func() client.Client {
				return setupTestClient()
			},
			wantErr:     false,
			wantWarning: "not found",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			validator := NewScheduleExceptionValidator(logr.Discard(), tt.setup())

			warnings, err := validator.ValidateUpdate(context.Background(), tt.oldException, tt.newException)

			if tt.wantWarning != "" {
				found := false
				for _, w := range warnings {
					if strings.Contains(w, tt.wantWarning) {
						found = true
						break
					}
				}
				if !found {
					t.Errorf("ValidateUpdate() expected warning containing %q, got %v", tt.wantWarning, warnings)
				}
			}

			if tt.wantErr {
				if err == nil {
					t.Errorf("ValidateUpdate() expected error containing %q, got nil", tt.errMsg)
					return
				}
				if tt.errMsg != "" && !strings.Contains(err.Error(), tt.errMsg) {
					t.Errorf("ValidateUpdate() error = %v, want error containing %q", err, tt.errMsg)
				}
			} else {
				if err != nil {
					t.Errorf("ValidateUpdate() unexpected error = %v", err)
				}
			}
		})
	}
}

func TestScheduleExceptionValidator_ValidateDelete(t *testing.T) {
	validator := NewScheduleExceptionValidator(logr.Discard(), setupTestClient())
	exc := validException()
	_, err := validator.ValidateDelete(context.Background(), exc)
	if err != nil {
		t.Errorf("ValidateDelete() unexpected error = %v", err)
	}
}

func TestValidateNoOverlappingExceptions_MultiException(t *testing.T) {
	basePlan := &hibernatorv1alpha1.HibernatePlan{
		ObjectMeta: metav1.ObjectMeta{Name: "test-plan", Namespace: "default"},
		Spec: hibernatorv1alpha1.HibernatePlanSpec{
			Schedule: hibernatorv1alpha1.Schedule{
				Timezone: "UTC",
				OffHours: []hibernatorv1alpha1.OffHourWindow{{Start: "20:00", End: "06:00", DaysOfWeek: []string{"MON", "TUE", "WED", "THU", "FRI"}}},
			},
		},
	}

	now := time.Now()
	validFrom := metav1.Time{Time: now}
	validUntil := metav1.Time{Time: now.Add(7 * 24 * time.Hour)}

	tests := []struct {
		name     string
		incoming *hibernatorv1alpha1.ScheduleException
		existing *hibernatorv1alpha1.ScheduleException
		wantErr  bool
		errMsg   string
	}{
		{
			name: "replace+awake colliding windows allowed",
			incoming: &hibernatorv1alpha1.ScheduleException{
				ObjectMeta: metav1.ObjectMeta{Name: "new-awake", Namespace: "default"},
				Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
					PlanRef:    hibernatorv1alpha1.PlanReference{Name: "test-plan"},
					ValidFrom:  validFrom,
					ValidUntil: validUntil,
					Type:       hibernatorv1alpha1.ExceptionAwake,
					Windows:    []hibernatorv1alpha1.OffHourWindow{{Start: "20:00", End: "23:00", DaysOfWeek: []string{"THU"}}},
				},
			},
			existing: &hibernatorv1alpha1.ScheduleException{
				ObjectMeta: metav1.ObjectMeta{Name: "existing-replace", Namespace: "default", Labels: map[string]string{wellknown.LabelPlan: "test-plan"}},
				Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
					PlanRef:    hibernatorv1alpha1.PlanReference{Name: "test-plan"},
					ValidFrom:  validFrom,
					ValidUntil: validUntil,
					Type:       hibernatorv1alpha1.ExceptionReplace,
					Windows:    []hibernatorv1alpha1.OffHourWindow{{Start: "20:00", End: "23:59", DaysOfWeek: []string{"THU"}}},
				},
				Status: hibernatorv1alpha1.ScheduleExceptionStatus{State: hibernatorv1alpha1.ExceptionStateActive},
			},
			wantErr: false,
		},
		{
			name: "awake+suspend colliding windows rejected as same-type",
			incoming: &hibernatorv1alpha1.ScheduleException{
				ObjectMeta: metav1.ObjectMeta{Name: "new-awake", Namespace: "default"},
				Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
					PlanRef:    hibernatorv1alpha1.PlanReference{Name: "test-plan"},
					ValidFrom:  validFrom,
					ValidUntil: validUntil,
					Type:       hibernatorv1alpha1.ExceptionAwake,
					Windows:    []hibernatorv1alpha1.OffHourWindow{{Start: "00:00", End: "23:59", DaysOfWeek: []string{"WED"}}},
				},
			},
			existing: &hibernatorv1alpha1.ScheduleException{
				ObjectMeta: metav1.ObjectMeta{Name: "existing-suspend", Namespace: "default", Labels: map[string]string{wellknown.LabelPlan: "test-plan"}},
				Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
					PlanRef:    hibernatorv1alpha1.PlanReference{Name: "test-plan"},
					ValidFrom:  validFrom,
					ValidUntil: validUntil,
					Type:       hibernatorv1alpha1.ExceptionSuspend,
					Windows:    []hibernatorv1alpha1.OffHourWindow{{Start: "22:00", End: "04:00", DaysOfWeek: []string{"WED", "THU"}}},
				},
				Status: hibernatorv1alpha1.ScheduleExceptionStatus{State: hibernatorv1alpha1.ExceptionStateActive},
			},
			wantErr: true,
			errMsg:  "colliding same-type",
		},
		{
			name: "replace+replace colliding windows rejected",
			incoming: &hibernatorv1alpha1.ScheduleException{
				ObjectMeta: metav1.ObjectMeta{Name: "new-replace", Namespace: "default"},
				Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
					PlanRef:    hibernatorv1alpha1.PlanReference{Name: "test-plan"},
					ValidFrom:  validFrom,
					ValidUntil: validUntil,
					Type:       hibernatorv1alpha1.ExceptionReplace,
					Windows:    []hibernatorv1alpha1.OffHourWindow{{Start: "20:00", End: "06:00", DaysOfWeek: []string{"MON"}}},
				},
			},
			existing: &hibernatorv1alpha1.ScheduleException{
				ObjectMeta: metav1.ObjectMeta{Name: "existing-replace", Namespace: "default", Labels: map[string]string{wellknown.LabelPlan: "test-plan"}},
				Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
					PlanRef:    hibernatorv1alpha1.PlanReference{Name: "test-plan"},
					ValidFrom:  validFrom,
					ValidUntil: validUntil,
					Type:       hibernatorv1alpha1.ExceptionReplace,
					Windows:    []hibernatorv1alpha1.OffHourWindow{{Start: "22:00", End: "04:00", DaysOfWeek: []string{"MON"}}},
				},
				Status: hibernatorv1alpha1.ScheduleExceptionStatus{State: hibernatorv1alpha1.ExceptionStateActive},
			},
			wantErr: true,
			errMsg:  "colliding same-type",
		},
		{
			name: "replace+replace non-colliding windows allowed",
			incoming: &hibernatorv1alpha1.ScheduleException{
				ObjectMeta: metav1.ObjectMeta{Name: "new-replace", Namespace: "default"},
				Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
					PlanRef:    hibernatorv1alpha1.PlanReference{Name: "test-plan"},
					ValidFrom:  validFrom,
					ValidUntil: validUntil,
					Type:       hibernatorv1alpha1.ExceptionReplace,
					Windows:    []hibernatorv1alpha1.OffHourWindow{{Start: "20:00", End: "06:00", DaysOfWeek: []string{"MON"}}},
				},
			},
			existing: &hibernatorv1alpha1.ScheduleException{
				ObjectMeta: metav1.ObjectMeta{Name: "existing-replace", Namespace: "default", Labels: map[string]string{wellknown.LabelPlan: "test-plan"}},
				Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
					PlanRef:    hibernatorv1alpha1.PlanReference{Name: "test-plan"},
					ValidFrom:  validFrom,
					ValidUntil: validUntil,
					Type:       hibernatorv1alpha1.ExceptionReplace,
					Windows:    []hibernatorv1alpha1.OffHourWindow{{Start: "20:00", End: "06:00", DaysOfWeek: []string{"WED"}}},
				},
				Status: hibernatorv1alpha1.ScheduleExceptionStatus{State: hibernatorv1alpha1.ExceptionStateActive},
			},
			wantErr: false,
		},
		{
			name: "disjoint validity periods always allowed",
			incoming: &hibernatorv1alpha1.ScheduleException{
				ObjectMeta: metav1.ObjectMeta{Name: "new-replace", Namespace: "default"},
				Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
					PlanRef:    hibernatorv1alpha1.PlanReference{Name: "test-plan"},
					ValidFrom:  metav1.Time{Time: now.Add(30 * 24 * time.Hour)},
					ValidUntil: metav1.Time{Time: now.Add(37 * 24 * time.Hour)},
					Type:       hibernatorv1alpha1.ExceptionReplace,
					Windows:    []hibernatorv1alpha1.OffHourWindow{{Start: "06:00", End: "11:00", DaysOfWeek: []string{"MON"}}},
				},
			},
			existing: &hibernatorv1alpha1.ScheduleException{
				ObjectMeta: metav1.ObjectMeta{Name: "existing-replace", Namespace: "default", Labels: map[string]string{wellknown.LabelPlan: "test-plan"}},
				Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
					PlanRef:    hibernatorv1alpha1.PlanReference{Name: "test-plan"},
					ValidFrom:  validFrom,
					ValidUntil: validUntil,
					Type:       hibernatorv1alpha1.ExceptionReplace,
					Windows:    []hibernatorv1alpha1.OffHourWindow{{Start: "06:00", End: "11:00", DaysOfWeek: []string{"MON"}}},
				},
				Status: hibernatorv1alpha1.ScheduleExceptionStatus{State: hibernatorv1alpha1.ExceptionStateActive},
			},
			wantErr: false,
		},
		{
			name: "awake+awake colliding windows rejected",
			incoming: &hibernatorv1alpha1.ScheduleException{
				ObjectMeta: metav1.ObjectMeta{Name: "new-awake", Namespace: "default"},
				Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
					PlanRef:    hibernatorv1alpha1.PlanReference{Name: "test-plan"},
					ValidFrom:  validFrom,
					ValidUntil: validUntil,
					Type:       hibernatorv1alpha1.ExceptionAwake,
					Windows:    []hibernatorv1alpha1.OffHourWindow{{Start: "08:00", End: "14:00", DaysOfWeek: []string{"SAT"}}},
				},
			},
			existing: &hibernatorv1alpha1.ScheduleException{
				ObjectMeta: metav1.ObjectMeta{Name: "existing-awake", Namespace: "default", Labels: map[string]string{wellknown.LabelPlan: "test-plan"}},
				Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
					PlanRef:    hibernatorv1alpha1.PlanReference{Name: "test-plan"},
					ValidFrom:  validFrom,
					ValidUntil: validUntil,
					Type:       hibernatorv1alpha1.ExceptionAwake,
					Windows:    []hibernatorv1alpha1.OffHourWindow{{Start: "10:00", End: "16:00", DaysOfWeek: []string{"SAT"}}},
				},
				Status: hibernatorv1alpha1.ScheduleExceptionStatus{State: hibernatorv1alpha1.ExceptionStateActive},
			},
			wantErr: true,
			errMsg:  "colliding same-type",
		},
		{
			name: "suspend+suspend colliding windows rejected",
			incoming: &hibernatorv1alpha1.ScheduleException{
				ObjectMeta: metav1.ObjectMeta{Name: "new-suspend", Namespace: "default"},
				Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
					PlanRef:    hibernatorv1alpha1.PlanReference{Name: "test-plan"},
					ValidFrom:  validFrom,
					ValidUntil: validUntil,
					Type:       hibernatorv1alpha1.ExceptionSuspend,
					Windows:    []hibernatorv1alpha1.OffHourWindow{{Start: "21:00", End: "23:00", DaysOfWeek: []string{"FRI"}}},
				},
			},
			existing: &hibernatorv1alpha1.ScheduleException{
				ObjectMeta: metav1.ObjectMeta{Name: "existing-suspend", Namespace: "default", Labels: map[string]string{wellknown.LabelPlan: "test-plan"}},
				Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
					PlanRef:    hibernatorv1alpha1.PlanReference{Name: "test-plan"},
					ValidFrom:  validFrom,
					ValidUntil: validUntil,
					Type:       hibernatorv1alpha1.ExceptionSuspend,
					Windows:    []hibernatorv1alpha1.OffHourWindow{{Start: "20:00", End: "22:00", DaysOfWeek: []string{"FRI"}}},
				},
				Status: hibernatorv1alpha1.ScheduleExceptionStatus{State: hibernatorv1alpha1.ExceptionStateActive},
			},
			wantErr: true,
			errMsg:  "colliding same-type",
		},
		{
			name: "suspend+replace colliding windows allowed",
			incoming: &hibernatorv1alpha1.ScheduleException{
				ObjectMeta: metav1.ObjectMeta{Name: "new-suspend", Namespace: "default"},
				Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
					PlanRef:    hibernatorv1alpha1.PlanReference{Name: "test-plan"},
					ValidFrom:  validFrom,
					ValidUntil: validUntil,
					Type:       hibernatorv1alpha1.ExceptionSuspend,
					Windows:    []hibernatorv1alpha1.OffHourWindow{{Start: "22:00", End: "02:00", DaysOfWeek: []string{"WED"}}},
				},
			},
			existing: &hibernatorv1alpha1.ScheduleException{
				ObjectMeta: metav1.ObjectMeta{Name: "existing-replace", Namespace: "default", Labels: map[string]string{wellknown.LabelPlan: "test-plan"}},
				Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
					PlanRef:    hibernatorv1alpha1.PlanReference{Name: "test-plan"},
					ValidFrom:  validFrom,
					ValidUntil: validUntil,
					Type:       hibernatorv1alpha1.ExceptionReplace,
					Windows:    []hibernatorv1alpha1.OffHourWindow{{Start: "20:00", End: "06:00", DaysOfWeek: []string{"WED", "THU"}}},
				},
				Status: hibernatorv1alpha1.ScheduleExceptionStatus{State: hibernatorv1alpha1.ExceptionStateActive},
			},
			wantErr: false,
		},
		{
			name: "expired exception ignored",
			incoming: &hibernatorv1alpha1.ScheduleException{
				ObjectMeta: metav1.ObjectMeta{Name: "new-replace", Namespace: "default"},
				Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
					PlanRef:    hibernatorv1alpha1.PlanReference{Name: "test-plan"},
					ValidFrom:  validFrom,
					ValidUntil: validUntil,
					Type:       hibernatorv1alpha1.ExceptionReplace,
					Windows:    []hibernatorv1alpha1.OffHourWindow{{Start: "06:00", End: "11:00", DaysOfWeek: []string{"MON"}}},
				},
			},
			existing: &hibernatorv1alpha1.ScheduleException{
				ObjectMeta: metav1.ObjectMeta{Name: "expired-replace", Namespace: "default", Labels: map[string]string{wellknown.LabelPlan: "test-plan"}},
				Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
					PlanRef:    hibernatorv1alpha1.PlanReference{Name: "test-plan"},
					ValidFrom:  validFrom,
					ValidUntil: validUntil,
					Type:       hibernatorv1alpha1.ExceptionReplace,
					Windows:    []hibernatorv1alpha1.OffHourWindow{{Start: "06:00", End: "11:00", DaysOfWeek: []string{"MON"}}},
				},
				Status: hibernatorv1alpha1.ScheduleExceptionStatus{State: hibernatorv1alpha1.ExceptionStateExpired},
			},
			wantErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := setupTestClient(basePlan, tt.existing)
			validator := NewScheduleExceptionValidator(logr.Discard(), c)
			_, err := validator.ValidateCreate(context.Background(), tt.incoming)

			if tt.wantErr {
				if err == nil {
					t.Errorf("expected error containing %q, got nil", tt.errMsg)
					return
				}
				if tt.errMsg != "" && !strings.Contains(err.Error(), tt.errMsg) {
					t.Errorf("error = %v, want error containing %q", err, tt.errMsg)
				}
			} else {
				if err != nil {
					t.Errorf("unexpected error = %v", err)
				}
			}
		})
	}
}

// ---------------------------------------------------------------------------
// Execution Override Validation Tests
// ---------------------------------------------------------------------------

func TestScheduleExceptionValidator_ValidateCreate_AwakeWithTargetOverrides_Accepted(t *testing.T) {
	plan := &hibernatorv1alpha1.HibernatePlan{
		ObjectMeta: metav1.ObjectMeta{Name: "test-plan", Namespace: "default"},
		Spec: hibernatorv1alpha1.HibernatePlanSpec{
			Schedule: hibernatorv1alpha1.Schedule{Timezone: "UTC", OffHours: []hibernatorv1alpha1.OffHourWindow{{Start: "20:00", End: "06:00", DaysOfWeek: []string{"MON"}}}},
			Targets:  []hibernatorv1alpha1.Target{{Name: "db", Type: "rds"}},
		},
	}
	exc := &hibernatorv1alpha1.ScheduleException{
		ObjectMeta: metav1.ObjectMeta{Name: "awake-exc", Namespace: "default"},
		Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
			PlanRef:    hibernatorv1alpha1.PlanReference{Name: "test-plan", Namespace: "default"},
			ValidFrom:  metav1.Time{Time: time.Now().Add(-24 * time.Hour)},
			ValidUntil: metav1.Time{Time: time.Now().Add(7 * 24 * time.Hour)},
			Type:       hibernatorv1alpha1.ExceptionAwake,
			Windows:    []hibernatorv1alpha1.OffHourWindow{{Start: "00:00", End: "23:59", DaysOfWeek: []string{"MON"}}},
			TargetOverrides: []hibernatorv1alpha1.TargetOverride{
				{TargetName: "db", Disabled: true},
			},
		},
	}
	c := setupTestClient(plan, exc)
	v := NewScheduleExceptionValidator(logr.Discard(), c)
	_, err := v.ValidateCreate(context.Background(), exc)
	require.NoError(t, err)
}

func TestScheduleExceptionValidator_ValidateCreate_AwakeWithUnknownTarget_Rejected(t *testing.T) {
	plan := &hibernatorv1alpha1.HibernatePlan{
		ObjectMeta: metav1.ObjectMeta{Name: "test-plan", Namespace: "default"},
		Spec: hibernatorv1alpha1.HibernatePlanSpec{
			Schedule: hibernatorv1alpha1.Schedule{Timezone: "UTC", OffHours: []hibernatorv1alpha1.OffHourWindow{{Start: "20:00", End: "06:00", DaysOfWeek: []string{"MON"}}}},
			Targets:  []hibernatorv1alpha1.Target{{Name: "db", Type: "rds"}},
		},
	}
	exc := &hibernatorv1alpha1.ScheduleException{
		ObjectMeta: metav1.ObjectMeta{Name: "awake-exc", Namespace: "default"},
		Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
			PlanRef:    hibernatorv1alpha1.PlanReference{Name: "test-plan", Namespace: "default"},
			ValidFrom:  metav1.Time{Time: time.Now().Add(-24 * time.Hour)},
			ValidUntil: metav1.Time{Time: time.Now().Add(7 * 24 * time.Hour)},
			Type:       hibernatorv1alpha1.ExceptionAwake,
			Windows:    []hibernatorv1alpha1.OffHourWindow{{Start: "00:00", End: "23:59", DaysOfWeek: []string{"MON"}}},
			TargetOverrides: []hibernatorv1alpha1.TargetOverride{
				{TargetName: "nonexistent", Disabled: true},
			},
		},
	}
	c := setupTestClient(plan, exc)
	v := NewScheduleExceptionValidator(logr.Discard(), c)

	_, err := v.ValidateCreate(context.Background(), exc)
	require.Error(t, err)
	assert.Contains(t, err.Error(), `Not found: "nonexistent"`)
}

func TestScheduleExceptionValidator_ValidateCreate_AwakeWithInvalidParams_Rejected(t *testing.T) {
	plan := &hibernatorv1alpha1.HibernatePlan{
		ObjectMeta: metav1.ObjectMeta{Name: "test-plan", Namespace: "default"},
		Spec: hibernatorv1alpha1.HibernatePlanSpec{
			Schedule: hibernatorv1alpha1.Schedule{Timezone: "UTC", OffHours: []hibernatorv1alpha1.OffHourWindow{{Start: "20:00", End: "06:00", DaysOfWeek: []string{"MON"}}}},
			Targets:  []hibernatorv1alpha1.Target{{Name: "compute", Type: "ec2"}},
		},
	}
	exc := &hibernatorv1alpha1.ScheduleException{
		ObjectMeta: metav1.ObjectMeta{Name: "awake-exc", Namespace: "default"},
		Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
			PlanRef:    hibernatorv1alpha1.PlanReference{Name: "test-plan", Namespace: "default"},
			ValidFrom:  metav1.Time{Time: time.Now().Add(-24 * time.Hour)},
			ValidUntil: metav1.Time{Time: time.Now().Add(7 * 24 * time.Hour)},
			Type:       hibernatorv1alpha1.ExceptionAwake,
			Windows:    []hibernatorv1alpha1.OffHourWindow{{Start: "00:00", End: "23:59", DaysOfWeek: []string{"MON"}}},
			TargetOverrides: []hibernatorv1alpha1.TargetOverride{
				{TargetName: "compute", Parameters: &hibernatorv1alpha1.Parameters{Raw: []byte(`{}`)}},
			},
		},
	}
	c := setupTestClient(plan, exc)
	v := NewScheduleExceptionValidator(logr.Discard(), c)

	_, err := v.ValidateCreate(context.Background(), exc)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "selector")
}

func TestScheduleExceptionValidator_ValidateCreate_AwakeDisableDAGDependency_Accepted(t *testing.T) {
	plan := &hibernatorv1alpha1.HibernatePlan{
		ObjectMeta: metav1.ObjectMeta{Name: "test-plan", Namespace: "default"},
		Spec: hibernatorv1alpha1.HibernatePlanSpec{
			Schedule: hibernatorv1alpha1.Schedule{Timezone: "UTC", OffHours: []hibernatorv1alpha1.OffHourWindow{{Start: "20:00", End: "06:00", DaysOfWeek: []string{"MON"}}}},
			Execution: hibernatorv1alpha1.Execution{
				Strategy: hibernatorv1alpha1.ExecutionStrategy{
					Type:         hibernatorv1alpha1.StrategyDAG,
					Dependencies: []hibernatorv1alpha1.Dependency{{From: "frontend", To: "backend"}},
				},
			},
			Targets: []hibernatorv1alpha1.Target{
				{Name: "frontend", Type: "ec2"},
				{Name: "backend", Type: "ec2"},
			},
		},
	}
	exc := &hibernatorv1alpha1.ScheduleException{
		ObjectMeta: metav1.ObjectMeta{Name: "awake-exc", Namespace: "default"},
		Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
			PlanRef:    hibernatorv1alpha1.PlanReference{Name: "test-plan", Namespace: "default"},
			ValidFrom:  metav1.Time{Time: time.Now().Add(-24 * time.Hour)},
			ValidUntil: metav1.Time{Time: time.Now().Add(7 * 24 * time.Hour)},
			Type:       hibernatorv1alpha1.ExceptionAwake,
			Windows:    []hibernatorv1alpha1.OffHourWindow{{Start: "00:00", End: "23:59", DaysOfWeek: []string{"MON"}}},
			TargetOverrides: []hibernatorv1alpha1.TargetOverride{
				{TargetName: "frontend", Disabled: true},
			},
		},
	}
	c := setupTestClient(plan, exc)
	v := NewScheduleExceptionValidator(logr.Discard(), c)

	// Disabled upstream is seeded instantly-completed at runtime (D1/D2),
	// so dependents proceed with ordering trivially preserved.
	_, err := v.ValidateCreate(context.Background(), exc)
	require.NoError(t, err)
}

func TestScheduleExceptionValidator_ValidateCreate_AwakeOverlappingReplaceOverride_Rejected(t *testing.T) {
	validFrom := metav1.Time{Time: time.Now().Add(-24 * time.Hour)}
	validUntil := metav1.Time{Time: time.Now().Add(7 * 24 * time.Hour)}

	existing := &hibernatorv1alpha1.ScheduleException{
		ObjectMeta: metav1.ObjectMeta{Name: "existing-override", Namespace: "default", Labels: map[string]string{wellknown.LabelPlan: "test-plan"}},
		Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
			PlanRef:    hibernatorv1alpha1.PlanReference{Name: "test-plan"},
			ValidFrom:  validFrom,
			ValidUntil: validUntil,
			Type:       hibernatorv1alpha1.ExceptionReplace,
			Windows:    []hibernatorv1alpha1.OffHourWindow{{Start: "06:00", End: "11:00", DaysOfWeek: []string{"MON"}}},
			ExecutionOverride: &hibernatorv1alpha1.ExecutionOverride{
				Strategy: &hibernatorv1alpha1.ExecutionStrategy{Type: hibernatorv1alpha1.StrategySequential},
			},
		},
		Status: hibernatorv1alpha1.ScheduleExceptionStatus{State: hibernatorv1alpha1.ExceptionStateActive},
	}

	incoming := &hibernatorv1alpha1.ScheduleException{
		ObjectMeta: metav1.ObjectMeta{Name: "awake-override", Namespace: "default"},
		Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
			PlanRef:    hibernatorv1alpha1.PlanReference{Name: "test-plan"},
			ValidFrom:  validFrom,
			ValidUntil: validUntil,
			Type:       hibernatorv1alpha1.ExceptionAwake,
			Windows:    []hibernatorv1alpha1.OffHourWindow{{Start: "12:00", End: "13:00", DaysOfWeek: []string{"TUE"}}},
			TargetOverrides: []hibernatorv1alpha1.TargetOverride{
				{TargetName: "db", Disabled: true},
			},
		},
	}

	plan := &hibernatorv1alpha1.HibernatePlan{
		ObjectMeta: metav1.ObjectMeta{Name: "test-plan", Namespace: "default"},
		Spec: hibernatorv1alpha1.HibernatePlanSpec{
			Schedule: hibernatorv1alpha1.Schedule{Timezone: "UTC", OffHours: []hibernatorv1alpha1.OffHourWindow{{Start: "20:00", End: "06:00", DaysOfWeek: []string{"MON"}}}},
			Targets: []hibernatorv1alpha1.Target{
				{Name: "db", Type: "rds"},
			},
		},
	}
	c := setupTestClient(plan, existing)
	v := NewScheduleExceptionValidator(logr.Discard(), c)

	_, err := v.ValidateCreate(context.Background(), incoming)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "only one active exception may have execution overrides")
}

func TestScheduleExceptionValidator_ValidateCreate_AwakeWithExecutionOverride_Rejected(t *testing.T) {
	exc := &hibernatorv1alpha1.ScheduleException{
		ObjectMeta: metav1.ObjectMeta{Name: "awake-exc", Namespace: "default"},
		Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
			PlanRef:    hibernatorv1alpha1.PlanReference{Name: "test-plan", Namespace: "default"},
			ValidFrom:  metav1.Time{Time: time.Now().Add(-24 * time.Hour)},
			ValidUntil: metav1.Time{Time: time.Now().Add(7 * 24 * time.Hour)},
			Type:       hibernatorv1alpha1.ExceptionAwake,
			Windows:    []hibernatorv1alpha1.OffHourWindow{{Start: "00:00", End: "23:59", DaysOfWeek: []string{"MON"}}},
			ExecutionOverride: &hibernatorv1alpha1.ExecutionOverride{
				Strategy: &hibernatorv1alpha1.ExecutionStrategy{Type: hibernatorv1alpha1.StrategySequential},
			},
		},
	}

	plan := &hibernatorv1alpha1.HibernatePlan{
		ObjectMeta: metav1.ObjectMeta{Name: "test-plan", Namespace: "default"},
		Spec: hibernatorv1alpha1.HibernatePlanSpec{
			Schedule: hibernatorv1alpha1.Schedule{Timezone: "UTC", OffHours: []hibernatorv1alpha1.OffHourWindow{{Start: "20:00", End: "06:00", DaysOfWeek: []string{"MON"}}}},
		},
	}
	c := setupTestClient(plan, exc)
	v := NewScheduleExceptionValidator(logr.Discard(), c)

	_, err := v.ValidateCreate(context.Background(), exc)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "executionOverride is not allowed")
}

func TestScheduleExceptionValidator_ValidateCreate_AwakeWithBothOverrides_ReportsAllErrors(t *testing.T) {
	plan := &hibernatorv1alpha1.HibernatePlan{
		ObjectMeta: metav1.ObjectMeta{Name: "test-plan", Namespace: "default"},
		Spec: hibernatorv1alpha1.HibernatePlanSpec{
			Schedule: hibernatorv1alpha1.Schedule{Timezone: "UTC", OffHours: []hibernatorv1alpha1.OffHourWindow{{Start: "20:00", End: "06:00", DaysOfWeek: []string{"MON"}}}},
			Targets:  []hibernatorv1alpha1.Target{{Name: "db", Type: "rds"}},
		},
	}
	exc := &hibernatorv1alpha1.ScheduleException{
		ObjectMeta: metav1.ObjectMeta{Name: "awake-exc", Namespace: "default"},
		Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
			PlanRef:    hibernatorv1alpha1.PlanReference{Name: "test-plan", Namespace: "default"},
			ValidFrom:  metav1.Time{Time: time.Now().Add(-24 * time.Hour)},
			ValidUntil: metav1.Time{Time: time.Now().Add(7 * 24 * time.Hour)},
			Type:       hibernatorv1alpha1.ExceptionAwake,
			Windows:    []hibernatorv1alpha1.OffHourWindow{{Start: "00:00", End: "23:59", DaysOfWeek: []string{"MON"}}},
			TargetOverrides: []hibernatorv1alpha1.TargetOverride{
				{TargetName: "nonexistent", Disabled: true},
			},
			ExecutionOverride: &hibernatorv1alpha1.ExecutionOverride{
				Strategy: &hibernatorv1alpha1.ExecutionStrategy{Type: hibernatorv1alpha1.StrategySequential},
			},
		},
	}
	c := setupTestClient(plan, exc)
	v := NewScheduleExceptionValidator(logr.Discard(), c)

	_, err := v.ValidateCreate(context.Background(), exc)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "executionOverride is not allowed")
	assert.Contains(t, err.Error(), `Not found: "nonexistent"`)
}

func TestScheduleExceptionValidator_ValidateCreate_ReplaceWithInvalidTargetName_Rejected(t *testing.T) {
	exc := &hibernatorv1alpha1.ScheduleException{
		ObjectMeta: metav1.ObjectMeta{Name: "override-exc", Namespace: "default"},
		Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
			PlanRef:    hibernatorv1alpha1.PlanReference{Name: "test-plan", Namespace: "default"},
			ValidFrom:  metav1.Time{Time: time.Now().Add(-24 * time.Hour)},
			ValidUntil: metav1.Time{Time: time.Now().Add(7 * 24 * time.Hour)},
			Type:       hibernatorv1alpha1.ExceptionReplace,
			Windows:    []hibernatorv1alpha1.OffHourWindow{{Start: "00:00", End: "23:59", DaysOfWeek: []string{"MON"}}},
			TargetOverrides: []hibernatorv1alpha1.TargetOverride{
				{TargetName: "nonexistent", Disabled: true},
			},
		},
	}

	plan := &hibernatorv1alpha1.HibernatePlan{
		ObjectMeta: metav1.ObjectMeta{Name: "test-plan", Namespace: "default"},
		Spec: hibernatorv1alpha1.HibernatePlanSpec{
			Schedule: hibernatorv1alpha1.Schedule{Timezone: "UTC", OffHours: []hibernatorv1alpha1.OffHourWindow{{Start: "20:00", End: "06:00", DaysOfWeek: []string{"MON"}}}},
			Targets: []hibernatorv1alpha1.Target{
				{Name: "db", Type: "rds"},
			},
		},
	}
	c := setupTestClient(plan, exc)
	v := NewScheduleExceptionValidator(logr.Discard(), c)

	_, err := v.ValidateCreate(context.Background(), exc)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "nonexistent")
}

func TestScheduleExceptionValidator_ValidateCreate_ReplaceWithInvalidStrategyType_Rejected(t *testing.T) {
	exc := &hibernatorv1alpha1.ScheduleException{
		ObjectMeta: metav1.ObjectMeta{Name: "override-exc", Namespace: "default"},
		Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
			PlanRef:    hibernatorv1alpha1.PlanReference{Name: "test-plan", Namespace: "default"},
			ValidFrom:  metav1.Time{Time: time.Now().Add(-24 * time.Hour)},
			ValidUntil: metav1.Time{Time: time.Now().Add(7 * 24 * time.Hour)},
			Type:       hibernatorv1alpha1.ExceptionReplace,
			Windows:    []hibernatorv1alpha1.OffHourWindow{{Start: "00:00", End: "23:59", DaysOfWeek: []string{"MON"}}},
			ExecutionOverride: &hibernatorv1alpha1.ExecutionOverride{
				Strategy: &hibernatorv1alpha1.ExecutionStrategy{Type: "Invalid"},
			},
		},
	}

	plan := &hibernatorv1alpha1.HibernatePlan{
		ObjectMeta: metav1.ObjectMeta{Name: "test-plan", Namespace: "default"},
		Spec: hibernatorv1alpha1.HibernatePlanSpec{
			Schedule: hibernatorv1alpha1.Schedule{Timezone: "UTC", OffHours: []hibernatorv1alpha1.OffHourWindow{{Start: "20:00", End: "06:00", DaysOfWeek: []string{"MON"}}}},
		},
	}
	c := setupTestClient(plan, exc)
	v := NewScheduleExceptionValidator(logr.Discard(), c)

	_, err := v.ValidateCreate(context.Background(), exc)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Invalid")
}

func TestScheduleExceptionValidator_ValidateCreate_ReplaceWithExistingOverride_Rejected(t *testing.T) {
	validFrom := metav1.Time{Time: time.Now().Add(-24 * time.Hour)}
	validUntil := metav1.Time{Time: time.Now().Add(7 * 24 * time.Hour)}

	existing := &hibernatorv1alpha1.ScheduleException{
		ObjectMeta: metav1.ObjectMeta{Name: "existing-override", Namespace: "default", Labels: map[string]string{wellknown.LabelPlan: "test-plan"}},
		Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
			PlanRef:    hibernatorv1alpha1.PlanReference{Name: "test-plan"},
			ValidFrom:  validFrom,
			ValidUntil: validUntil,
			Type:       hibernatorv1alpha1.ExceptionReplace,
			Windows:    []hibernatorv1alpha1.OffHourWindow{{Start: "06:00", End: "11:00", DaysOfWeek: []string{"MON"}}},
			ExecutionOverride: &hibernatorv1alpha1.ExecutionOverride{
				Strategy: &hibernatorv1alpha1.ExecutionStrategy{Type: hibernatorv1alpha1.StrategySequential},
			},
		},
		Status: hibernatorv1alpha1.ScheduleExceptionStatus{State: hibernatorv1alpha1.ExceptionStateActive},
	}

	incoming := &hibernatorv1alpha1.ScheduleException{
		ObjectMeta: metav1.ObjectMeta{Name: "new-override", Namespace: "default"},
		Spec: hibernatorv1alpha1.ScheduleExceptionSpec{
			PlanRef:    hibernatorv1alpha1.PlanReference{Name: "test-plan"},
			ValidFrom:  validFrom,
			ValidUntil: validUntil,
			Type:       hibernatorv1alpha1.ExceptionReplace,
			Windows:    []hibernatorv1alpha1.OffHourWindow{{Start: "06:00", End: "11:00", DaysOfWeek: []string{"TUE"}}},
			TargetOverrides: []hibernatorv1alpha1.TargetOverride{
				{TargetName: "db", Disabled: true},
			},
		},
	}

	plan := &hibernatorv1alpha1.HibernatePlan{
		ObjectMeta: metav1.ObjectMeta{Name: "test-plan", Namespace: "default"},
		Spec: hibernatorv1alpha1.HibernatePlanSpec{
			Schedule: hibernatorv1alpha1.Schedule{Timezone: "UTC", OffHours: []hibernatorv1alpha1.OffHourWindow{{Start: "20:00", End: "06:00", DaysOfWeek: []string{"MON"}}}},
			Targets: []hibernatorv1alpha1.Target{
				{Name: "db", Type: "rds"},
			},
		},
	}
	c := setupTestClient(plan, existing)
	v := NewScheduleExceptionValidator(logr.Discard(), c)

	_, err := v.ValidateCreate(context.Background(), incoming)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "only one active exception may have execution overrides")
}

func TestScheduleExceptionValidator_ValidateDelete_MidCycleBlocked(t *testing.T) {
	exc := validException()
	exc.Spec.TargetOverrides = []hibernatorv1alpha1.TargetOverride{
		{TargetName: "db", Disabled: true},
	}

	plan := &hibernatorv1alpha1.HibernatePlan{
		ObjectMeta: metav1.ObjectMeta{Name: "test-plan", Namespace: "default"},
		Status: hibernatorv1alpha1.HibernatePlanStatus{
			Phase:                    hibernatorv1alpha1.PhaseHibernating,
			AppliedExceptionOverride: exc.Name,
			CurrentCycleID:           "cycle-001",
		},
	}
	c := setupTestClient(plan, exc)
	v := NewScheduleExceptionValidator(logr.Discard(), c)

	_, err := v.ValidateDelete(context.Background(), exc)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cannot modify or delete")
}

func TestScheduleExceptionValidator_ValidateDelete_NotMidCycleAllowed(t *testing.T) {
	exc := validException()
	exc.Spec.TargetOverrides = []hibernatorv1alpha1.TargetOverride{
		{TargetName: "db", Disabled: true},
	}

	plan := &hibernatorv1alpha1.HibernatePlan{
		ObjectMeta: metav1.ObjectMeta{Name: "test-plan", Namespace: "default"},
		Status: hibernatorv1alpha1.HibernatePlanStatus{
			Phase:                    hibernatorv1alpha1.PhaseActive,
			AppliedExceptionOverride: "",
		},
	}
	c := setupTestClient(plan, exc)
	v := NewScheduleExceptionValidator(logr.Discard(), c)

	_, err := v.ValidateDelete(context.Background(), exc)
	require.NoError(t, err)
}

func TestScheduleExceptionValidator_ValidateUpdate_MidCycleOverrideChangeBlocked(t *testing.T) {
	oldExc := validException()
	oldExc.Spec.TargetOverrides = []hibernatorv1alpha1.TargetOverride{
		{TargetName: "db", Disabled: true},
	}

	newExc := validException()
	newExc.Spec.TargetOverrides = []hibernatorv1alpha1.TargetOverride{
		{TargetName: "db", Disabled: false},
	}

	plan := &hibernatorv1alpha1.HibernatePlan{
		ObjectMeta: metav1.ObjectMeta{Name: "test-plan", Namespace: "default"},
		Spec: hibernatorv1alpha1.HibernatePlanSpec{
			Targets: []hibernatorv1alpha1.Target{
				{Name: "db", Type: "rds"},
			},
		},
		Status: hibernatorv1alpha1.HibernatePlanStatus{
			Phase:                    hibernatorv1alpha1.PhaseHibernating,
			AppliedExceptionOverride: oldExc.Name,
			CurrentCycleID:           "cycle-001",
		},
	}
	c := setupTestClient(plan, oldExc)
	v := NewScheduleExceptionValidator(logr.Discard(), c)

	_, err := v.ValidateUpdate(context.Background(), oldExc, newExc)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cannot modify or delete")
}

func TestScheduleExceptionValidator_ValidateUpdate_MidCycleNonOverrideChangeAllowed(t *testing.T) {
	oldExc := validException()
	oldExc.Spec.TargetOverrides = []hibernatorv1alpha1.TargetOverride{
		{TargetName: "db", Disabled: true},
	}

	newExc := validException()
	newExc.Spec.ValidUntil = metav1.Time{Time: time.Now().Add(14 * 24 * time.Hour)}
	newExc.Spec.TargetOverrides = []hibernatorv1alpha1.TargetOverride{
		{TargetName: "db", Disabled: true},
	}

	plan := &hibernatorv1alpha1.HibernatePlan{
		ObjectMeta: metav1.ObjectMeta{Name: "test-plan", Namespace: "default"},
		Spec: hibernatorv1alpha1.HibernatePlanSpec{
			Targets: []hibernatorv1alpha1.Target{
				{Name: "db", Type: "rds"},
			},
		},
		Status: hibernatorv1alpha1.HibernatePlanStatus{
			Phase:                    hibernatorv1alpha1.PhaseHibernating,
			AppliedExceptionOverride: oldExc.Name,
			CurrentCycleID:           "cycle-001",
		},
	}
	c := setupTestClient(plan, oldExc)
	v := NewScheduleExceptionValidator(logr.Discard(), c)

	_, err := v.ValidateUpdate(context.Background(), oldExc, newExc)
	require.NoError(t, err)
}

func TestScheduleExceptionValidator_ValidateUpdate_MidCycleExecutionOverrideUnchangedAllowed(t *testing.T) {
	oldExc := validException()
	oldExc.Spec.ExecutionOverride = &hibernatorv1alpha1.ExecutionOverride{
		Strategy: &hibernatorv1alpha1.ExecutionStrategy{Type: hibernatorv1alpha1.StrategySequential},
	}

	newExc := validException()
	newExc.Spec.ExecutionOverride = &hibernatorv1alpha1.ExecutionOverride{
		Strategy: &hibernatorv1alpha1.ExecutionStrategy{Type: hibernatorv1alpha1.StrategySequential},
	}
	newExc.Spec.ValidUntil = metav1.Time{Time: time.Now().Add(14 * 24 * time.Hour)}

	plan := &hibernatorv1alpha1.HibernatePlan{
		ObjectMeta: metav1.ObjectMeta{Name: "test-plan", Namespace: "default"},
		Status: hibernatorv1alpha1.HibernatePlanStatus{
			Phase:                    hibernatorv1alpha1.PhaseHibernating,
			AppliedExceptionOverride: oldExc.Name,
			CurrentCycleID:           "cycle-001",
		},
	}
	c := setupTestClient(plan, oldExc)
	v := NewScheduleExceptionValidator(logr.Discard(), c)

	_, err := v.ValidateUpdate(context.Background(), oldExc, newExc)
	require.NoError(t, err)
}
