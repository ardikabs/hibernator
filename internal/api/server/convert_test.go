/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package server

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/utils/ptr"

	hibernatorv1alpha1 "github.com/ardikabs/hibernator/api/v1alpha1"
	"github.com/ardikabs/hibernator/internal/wellknown"
)

func TestToV1PlanStatusExecutionID(t *testing.T) {
	tests := []struct {
		name            string
		logsRef         string
		wantExecutionID *string
	}{
		{
			name:            "strips execution-id scheme from logsRef",
			logsRef:         wellknown.ExecutionIDLogPrefix + "nightly-db-1764496800",
			wantExecutionID: ptr.To("nightly-db-1764496800"),
		},
		{
			name:            "keeps a logsRef without the scheme",
			logsRef:         "nightly-db-1764496800",
			wantExecutionID: ptr.To("nightly-db-1764496800"),
		},
		{
			name:            "omits executionId when logsRef is empty",
			logsRef:         "",
			wantExecutionID: nil,
		},
		{
			name:            "omits executionId when logsRef is only the scheme",
			logsRef:         wellknown.ExecutionIDLogPrefix,
			wantExecutionID: nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			st := toV1PlanStatus(hibernatorv1alpha1.HibernatePlanStatus{
				Executions: []hibernatorv1alpha1.ExecutionStatus{{
					Target:  "rds/db",
					State:   hibernatorv1alpha1.StateRunning,
					JobRef:  "team-a/runner-nightly-db-x7k2q",
					LogsRef: tt.logsRef,
				}},
			})

			require.Len(t, st.Executions, 1)
			ex := st.Executions[0]
			assert.Equal(t, tt.wantExecutionID, ex.ExecutionId)
			// logsRef stays verbatim for clients that still read it.
			assert.Equal(t, tt.logsRef, ptr.Deref(ex.LogsRef, ""))
		})
	}
}
