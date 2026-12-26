/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package slack

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"text/template"
	"time"

	"github.com/Masterminds/sprig/v3"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	hibernatorv1alpha1 "github.com/ardikabs/hibernator/api/v1alpha1"
	"github.com/ardikabs/hibernator/internal/notification/sink"
)

func TestSendJSONPresetWithoutTemplate(t *testing.T) {
	var payload map[string]any

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(body, &payload))
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("ok")) //nolint:errcheck
	}))
	defer server.Close()

	cfg, _ := json.Marshal(config{WebhookURL: server.URL, Format: "json", BlockLayout: "default"})
	s := New(&stubRenderer{defaultText: "rendered:slack"}, WithHTTPClient(&http.Client{Timeout: 5 * time.Second}))
	_, err := s.Send(context.Background(), testPayload(), sink.SendOptions{Config: cfg})

	require.NoError(t, err)
	text, _ := payload["text"].(string)
	assert.Contains(t, text, "[Start]")
	assert.Contains(t, text, "default/test-plan")

	blocks, ok := payload["blocks"].([]any)
	require.True(t, ok)
	assert.NotEmpty(t, blocks)
}

func TestSendJSONTemplateMessageObject(t *testing.T) {
	var payload map[string]any

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(body, &payload))
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("ok")) //nolint:errcheck
	}))
	defer server.Close()

	tmpl := `{"text":"custom fallback","blocks":[{"type":"section","text":{"type":"mrkdwn","text":"hello"}}]}`
	cfg, _ := json.Marshal(config{WebhookURL: server.URL, Format: "json"})
	s := New(&stubRenderer{defaultText: "rendered:slack"}, WithHTTPClient(&http.Client{Timeout: 5 * time.Second}))
	_, err := s.Send(context.Background(), testPayload(), sink.SendOptions{
		Config: cfg,
		CustomTemplate: &sink.CustomTemplate{
			Content: tmpl,
		},
	})

	require.NoError(t, err)
	assert.Equal(t, "custom fallback", payload["text"])
	blocks, ok := payload["blocks"].([]any)
	require.True(t, ok)
	assert.Len(t, blocks, 1)
}

func TestSendJSONTemplateArrayPayload(t *testing.T) {
	var payload map[string]any

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(body, &payload))
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("ok")) //nolint:errcheck
	}))
	defer server.Close()

	tmpl := `[{"type":"section","text":{"type":"mrkdwn","text":"from array"}}]`
	cfg, _ := json.Marshal(config{WebhookURL: server.URL, Format: "json"})
	s := New(&stubRenderer{defaultText: "rendered:slack"}, WithHTTPClient(&http.Client{Timeout: 5 * time.Second}))
	_, err := s.Send(context.Background(), testPayload(), sink.SendOptions{
		Config:         cfg,
		CustomTemplate: &sink.CustomTemplate{Content: tmpl},
	})

	require.NoError(t, err)
	text, _ := payload["text"].(string)
	assert.Contains(t, text, "[Start]")
	blocks, ok := payload["blocks"].([]any)
	require.True(t, ok)
	assert.Len(t, blocks, 1)
}

func TestSendJSONTemplateInvalidFallsBackToPreset(t *testing.T) {
	var payload map[string]any

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(body, &payload))
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("ok")) //nolint:errcheck
	}))
	defer server.Close()

	cfg, _ := json.Marshal(config{WebhookURL: server.URL, Format: "json", BlockLayout: "compact"})
	s := New(&stubRenderer{defaultText: "rendered:slack"}, WithHTTPClient(&http.Client{Timeout: 5 * time.Second}))
	_, err := s.Send(context.Background(), testPayload(), sink.SendOptions{
		Config:         cfg,
		CustomTemplate: &sink.CustomTemplate{Content: "not-json"},
	})

	require.NoError(t, err)
	text, _ := payload["text"].(string)
	assert.Contains(t, text, "[Start]")
	blocks, ok := payload["blocks"].([]any)
	require.True(t, ok)
	assert.NotEmpty(t, blocks)
}

func TestSendJSONAutoLayoutFallsBackForNonProgressEvent(t *testing.T) {
	var bodyRaw string

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		bodyRaw = string(body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"ok":true,"channel":"C123","ts":"99999.00001"}`)) //nolint:errcheck
	}))
	defer server.Close()

	cfg, _ := json.Marshal(config{WebhookURL: server.URL, Format: "json", BlockLayout: "auto"})
	s := New(&stubRenderer{defaultText: "rendered:slack"}, WithHTTPClient(&http.Client{Timeout: 5 * time.Second}))
	_, err := s.Send(context.Background(), testPayload(), sink.SendOptions{Config: cfg})

	require.NoError(t, err)
	assert.Contains(t, bodyRaw, "Hibernation Starting")
	assert.NotContains(t, bodyRaw, "Execution Progress")
}

func TestSendJSONPresetMaxTargets(t *testing.T) {
	var bodyRaw string

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		bodyRaw = string(body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"ok":true,"channel":"C123","ts":"99999.00001"}`)) //nolint:errcheck
	}))
	defer server.Close()

	p := testPayload()
	p.Event = "Failure"
	p.Phase = string(hibernatorv1alpha1.PhaseError)
	p.ErrorMessage = "boom"
	p.Targets = []sink.TargetInfo{
		{Name: "zeta", Executor: "rds", State: "Completed"},
		{Name: "alpha", Executor: "eks", State: "Failed"},
		{Name: "beta", Executor: "ec2", State: "Completed"},
	}

	cfg, _ := json.Marshal(config{WebhookURL: server.URL, Format: "json", BlockLayout: "default", MaxTargets: 2})
	s := New(&stubRenderer{defaultText: "rendered:slack"}, WithHTTPClient(&http.Client{Timeout: 5 * time.Second}))
	_, err := s.Send(context.Background(), p, sink.SendOptions{Config: cfg})

	require.NoError(t, err)
	assert.Contains(t, bodyRaw, "... and 1 more target(s)")
	assert.Contains(t, bodyRaw, "alpha")
}

func TestSendJSONPresetDefaultLayoutDoesNotIncludeScopeLine(t *testing.T) {
	var bodyRaw string

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		bodyRaw = string(body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"ok":true,"channel":"C123","ts":"99999.00001"}`)) //nolint:errcheck
	}))
	defer server.Close()

	p := testPayload()
	p.Event = "Failure"
	p.Targets = []sink.TargetInfo{{
		Name:     "rds-main",
		Executor: "rds",
		State:    "Failed",
		Connector: sink.ConnectorInfo{
			AccountID:   "123456789012",
			ClusterName: "prod-eks",
		},
	}}

	cfg, _ := json.Marshal(config{WebhookURL: server.URL, Format: formatJSON, BlockLayout: blockLayoutDefault})
	s := New(&stubRenderer{defaultText: "rendered:slack"}, WithHTTPClient(&http.Client{Timeout: 5 * time.Second}))
	_, err := s.Send(context.Background(), p, sink.SendOptions{Config: cfg})

	require.NoError(t, err)
	assert.NotContains(t, bodyRaw, "*Account:* `123456789012`")
	assert.NotContains(t, bodyRaw, "*Cluster:* `prod-eks`")
}

func TestSendJSONPresetCompactLayoutDoesNotIncludeAdditionalScopes(t *testing.T) {
	var bodyRaw string

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		bodyRaw = string(body)
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("ok")) //nolint:errcheck
	}))
	defer server.Close()

	p := testPayload()
	p.Plan.Labels = map[string]string{"env": "prod"}
	p.Targets = []sink.TargetInfo{{
		Name:     "rds-main",
		Executor: "rds",
		State:    "Failed",
		Connector: sink.ConnectorInfo{
			AccountID:   "123456789012",
			ClusterName: "prod-eks",
			Region:      "us-east-1",
			Provider:    "aws",
		},
	}}

	cfg, _ := json.Marshal(config{WebhookURL: server.URL, Format: formatJSON, BlockLayout: blockLayoutCompact, AdditionalScopes: []string{"environment", "region", "provider"}})
	s := New(&stubRenderer{defaultText: "rendered:slack"}, WithHTTPClient(&http.Client{Timeout: 5 * time.Second}))
	_, err := s.Send(context.Background(), p, sink.SendOptions{Config: cfg})

	require.NoError(t, err)
	assert.NotContains(t, bodyRaw, "*Account:* `123456789012`")
	assert.NotContains(t, bodyRaw, "*Cluster:* `prod-eks`")
	assert.NotContains(t, bodyRaw, "*Environment:* `prod`")
	assert.NotContains(t, bodyRaw, "*Region:* `us-east-1`")
	assert.NotContains(t, bodyRaw, "*Provider:* `aws`")
}

func TestSendJSONPresetDefaultLayoutDoesNotIncludeEnvScopeAlias(t *testing.T) {
	var bodyRaw string

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		bodyRaw = string(body)
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("ok")) //nolint:errcheck
	}))
	defer server.Close()

	p := testPayload()
	p.Plan.Annotations = map[string]string{"environment": "staging"}
	p.Targets = []sink.TargetInfo{{
		Name:     "eks-app",
		Executor: "eks",
		State:    "Completed",
		Connector: sink.ConnectorInfo{
			AccountID:   "111111111111",
			ClusterName: "staging-eks",
		},
	}}

	cfg, _ := json.Marshal(config{WebhookURL: server.URL, Format: formatJSON, BlockLayout: blockLayoutDefault, AdditionalScopes: []string{"env"}})
	s := New(&stubRenderer{defaultText: "rendered:slack"}, WithHTTPClient(&http.Client{Timeout: 5 * time.Second}))
	_, err := s.Send(context.Background(), p, sink.SendOptions{Config: cfg})

	require.NoError(t, err)
	assert.NotContains(t, bodyRaw, "*Environment:* `staging`")
}

func TestSendJSONAutoLayoutIncludesScopeLine(t *testing.T) {
	var bodyRaw string

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		bodyRaw = string(body)
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("ok")) //nolint:errcheck
	}))
	defer server.Close()

	p := testPayload()
	p.Event = "ExecutionProgress"
	p.TargetExecution = &sink.TargetInfo{
		Name:     "rds-main",
		Executor: "rds",
		State:    "Running",
		Connector: sink.ConnectorInfo{
			AccountID:   "123456789012",
			ClusterName: "prod-eks",
			Region:      "us-east-1",
			Provider:    "aws",
		},
	}
	p.Plan.Labels = map[string]string{"env": "prod"}

	cfg, _ := json.Marshal(config{WebhookURL: server.URL, Format: formatJSON, BlockLayout: blockLayoutAuto, AdditionalScopes: []string{"environment", "region", "provider"}})
	s := New(&stubRenderer{defaultText: "rendered:slack"}, WithHTTPClient(&http.Client{Timeout: 5 * time.Second}))
	_, err := s.Send(context.Background(), p, sink.SendOptions{Config: cfg})

	require.NoError(t, err)
	assert.Contains(t, bodyRaw, "Execution Progress")
	assert.Contains(t, bodyRaw, "*Account:* `123456789012`")
	assert.Contains(t, bodyRaw, "*Cluster:* `prod-eks`")
	assert.Contains(t, bodyRaw, "*Environment:* `prod`")
	assert.Contains(t, bodyRaw, "*Region:* `us-east-1`")
	assert.Contains(t, bodyRaw, "*Provider:* `aws`")
}

func TestSendJSONPresetContextTime_SlackDynamic(t *testing.T) {
	var bodyRaw string

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		bodyRaw = string(body)
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("ok")) //nolint:errcheck
	}))
	defer server.Close()

	p := testPayload()
	p.Timestamp = time.Date(2026, 1, 20, 15, 4, 5, 0, time.UTC)

	cfg, _ := json.Marshal(config{WebhookURL: server.URL, Format: formatJSON, BlockLayout: blockLayoutDefault, TimeDisplay: timeDisplaySlackDynamic})
	s := New(&stubRenderer{defaultText: "rendered:slack"}, WithHTTPClient(&http.Client{Timeout: 5 * time.Second}))
	_, err := s.Send(context.Background(), p, sink.SendOptions{Config: cfg})

	require.NoError(t, err)
	assert.Contains(t, bodyRaw, "\\u003c!date^")
	assert.Contains(t, bodyRaw, "{time_secs}")
}

func TestSendJSONPresetContextTime_FixedTimezone(t *testing.T) {
	var bodyRaw string

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		bodyRaw = string(body)
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("ok")) //nolint:errcheck
	}))
	defer server.Close()

	p := testPayload()
	p.Timestamp = time.Date(2026, 1, 20, 15, 4, 5, 0, time.UTC)

	cfg, _ := json.Marshal(config{WebhookURL: server.URL, Format: formatJSON, BlockLayout: blockLayoutDefault, TimeDisplay: timeDisplayFixed, Timezone: "Asia/Jakarta"})
	s := New(&stubRenderer{defaultText: "rendered:slack"}, WithHTTPClient(&http.Client{Timeout: 5 * time.Second}))
	_, err := s.Send(context.Background(), p, sink.SendOptions{Config: cfg})

	require.NoError(t, err)
	assert.Contains(t, bodyRaw, "Tue, 20 Jan 2026 22:04:05 WIB")
}

func TestSendJSONPresetContextTime_UTC(t *testing.T) {
	var bodyRaw string

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		bodyRaw = string(body)
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("ok")) //nolint:errcheck
	}))
	defer server.Close()

	p := testPayload()
	p.Timestamp = time.Date(2026, 1, 20, 15, 4, 5, 0, time.UTC)

	cfg, _ := json.Marshal(config{WebhookURL: server.URL, Format: formatJSON, BlockLayout: blockLayoutDefault, TimeDisplay: timeDisplayUTC})
	s := New(&stubRenderer{defaultText: "rendered:slack"}, WithHTTPClient(&http.Client{Timeout: 5 * time.Second}))
	_, err := s.Send(context.Background(), p, sink.SendOptions{Config: cfg})

	require.NoError(t, err)
	assert.Contains(t, bodyRaw, "Tue, 20 Jan 2026 15:04:05 UTC")
}

func TestSendJSONPresetContextUsesCycleReference(t *testing.T) {
	var bodyRaw string

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		bodyRaw = string(body)
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("ok")) //nolint:errcheck
	}))
	defer server.Close()

	p := testPayload()
	p.Event = "ExecutionProgress"
	p.CycleID = "cycle-0001"
	p.TargetExecution = &sink.TargetInfo{Name: "rds-main", Executor: "rds", State: "Running"}

	cfg, _ := json.Marshal(config{WebhookURL: server.URL, Format: formatJSON, BlockLayout: blockLayoutAuto, TimeDisplay: timeDisplayUTC})
	s := New(&stubRenderer{defaultText: "rendered:slack"}, WithHTTPClient(&http.Client{Timeout: 5 * time.Second}))
	_, err := s.Send(context.Background(), p, sink.SendOptions{Config: cfg})

	require.NoError(t, err)
	assert.Contains(t, bodyRaw, "Event: *ExecutionProgress*")
	assert.Contains(t, bodyRaw, "Cycle: `cycle-0001`")
}

func TestSendTextIgnoresInvalidBlockLayout(t *testing.T) {
	var payload map[string]any

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(body, &payload))
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("ok")) //nolint:errcheck
	}))
	defer server.Close()

	cfg, _ := json.Marshal(config{WebhookURL: server.URL, Format: "text", BlockLayout: "oncall"})
	s := New(&stubRenderer{defaultText: "rendered:slack"}, WithHTTPClient(&http.Client{Timeout: 5 * time.Second}))
	_, err := s.Send(context.Background(), testPayload(), sink.SendOptions{Config: cfg})

	require.NoError(t, err)
	assert.Equal(t, "rendered:slack", payload["text"])
	_, hasBlocks := payload["blocks"]
	assert.False(t, hasBlocks)
}

func renderDefaultSlackTemplate(t *testing.T, p sink.Payload) string {
	t.Helper()
	fm := sprig.TxtFuncMap()
	tmpl, err := template.New("default.gotmpl").Funcs(fm).ParseFS(sink.TemplateFS, "slack/default.gotmpl")
	require.NoError(t, err)
	var buf bytes.Buffer
	require.NoError(t, tmpl.Execute(&buf, p))
	return buf.String()
}

func TestFormatCostSummary(t *testing.T) {
	t.Run("nil", func(t *testing.T) {
		assert.Empty(t, formatCostSummary("ExecutionProgress", nil))
	})

	t.Run("projection in progress with weekly", func(t *testing.T) {
		got := formatCostSummary("ExecutionProgress", &sink.CostSummary{
			Kind:               "projection",
			Currency:           "USD",
			HourlySavingsUSD:   12.50,
			ProjectedWeeklyUSD: 600.00,
			CompletedTargets:   2,
			EstimatedTargets:   2,
			TotalTargets:       2,
		})
		assert.Equal(t, "*Est. Savings Progress:* ≈$12.50/hr (≈$600.00/wk) • 2/2 targets", got)
		assert.NotContains(t, got, "~")
	})

	t.Run("projection in progress without weekly omits partial suffix and uses estimatedTargets when completedTargets is zero", func(t *testing.T) {
		got := formatCostSummary("ExecutionProgress", &sink.CostSummary{
			Kind:             "projection",
			Currency:         "USD",
			HourlySavingsUSD: 4.25,
			EstimatedTargets: 1,
			TotalTargets:     3,
			Partial:          true,
		})
		assert.Equal(t, "*Est. Savings Progress:* ≈$4.25/hr • 1/3 targets", got)
		assert.NotContains(t, got, "(partial)")
	})

	t.Run("projection completed with weekly omits target count and partial suffix", func(t *testing.T) {
		got := formatCostSummary("Success", &sink.CostSummary{
			Kind:               "projection",
			Currency:           "USD",
			HourlySavingsUSD:   7.79,
			ProjectedWeeklyUSD: 802.79,
			CompletedTargets:   5,
			EstimatedTargets:   3,
			TotalTargets:       5,
			Partial:            true,
		})
		assert.Equal(t, "*Est. Savings Projection:* ≈$7.79/hr (≈$802.79/wk)", got)
		assert.NotContains(t, got, "targets")
		assert.NotContains(t, got, "(partial)")
	})

	t.Run("projection completed without weekly", func(t *testing.T) {
		got := formatCostSummary("Success", &sink.CostSummary{
			Kind:             "projection",
			Currency:         "USD",
			HourlySavingsUSD: 7.79,
			CompletedTargets: 5,
			EstimatedTargets: 5,
			TotalTargets:     5,
		})
		assert.Equal(t, "*Est. Savings Projection:* ≈$7.79/hr", got)
	})

	t.Run("realization omits partial suffix", func(t *testing.T) {
		got := formatCostSummary("Success", &sink.CostSummary{
			Kind:               "realization",
			Currency:           "USD",
			HourlySavingsUSD:   10.25,
			HibernatedHours:    14.5,
			RealizedSavingsUSD: 148.625,
			Partial:            true,
		})
		assert.Equal(t, "*Est. Savings Realized:* ≈$148.62 over 14.5h (≈$10.25/hr)", got)
		assert.NotContains(t, got, "(partial)")
		assert.NotContains(t, got, "~")
	})

	t.Run("unknown kind", func(t *testing.T) {
		assert.Empty(t, formatCostSummary("Success", &sink.CostSummary{Kind: "other"}))
	})
}

func TestLayoutComposerCostSummary(t *testing.T) {
	cfg := config{BlockLayout: blockLayoutDefault, TimeDisplay: timeDisplayUTC, TimeLayout: defaultTimeLayout}

	t.Run("nil cost summary emits no cost text", func(t *testing.T) {
		p := testPayload()
		p.CostSummary = nil
		c := newLayoutComposer(p, cfg)

		defaultJSON, err := json.Marshal(c.buildDefault())
		require.NoError(t, err)
		assert.NotContains(t, string(defaultJSON), "Est. Savings")

		rootJSON, err := json.Marshal(c.buildThreadRoot())
		require.NoError(t, err)
		assert.NotContains(t, string(rootJSON), "Est. Savings")

		p.Event = "ExecutionProgress"
		p.TargetExecution = &sink.TargetInfo{Name: "rds-1", Executor: "rds", State: "Completed"}
		progressJSON, err := json.Marshal(newLayoutComposer(p, cfg).buildProgress())
		require.NoError(t, err)
		assert.NotContains(t, string(progressJSON), "Est. Savings")
	})

	t.Run("projection in progress appears in thread root and default, but not in ExecutionProgress reply", func(t *testing.T) {
		p := testPayload()
		p.Event = "ExecutionProgress"
		p.TargetExecution = &sink.TargetInfo{
			Name:     "rds-1",
			Executor: "rds",
			State:    "Completed",
			Cost: &sink.TargetCost{
				Status:           "estimated",
				HourlySavingsUSD: 5.50,
			},
		}
		p.CostSummary = &sink.CostSummary{
			Kind:               "projection",
			Currency:           "USD",
			HourlySavingsUSD:   5.50,
			ProjectedWeeklyUSD: 264.00,
			CompletedTargets:   1,
			EstimatedTargets:   1,
			TotalTargets:       2,
			Partial:            true,
		}
		c := newLayoutComposer(p, cfg)

		for _, blocks := range [][]any{
			{c.buildDefault()},
			{c.buildThreadRoot()},
		} {
			raw, err := json.Marshal(blocks)
			require.NoError(t, err)
			assert.Contains(t, string(raw), "*Est. Savings Progress:* ≈$5.50/hr (≈$264.00/wk) • 1/2 targets")
			assert.NotContains(t, string(raw), "(partial)")
		}

		progressRaw, err := json.Marshal(c.buildProgress())
		require.NoError(t, err)
		assert.Contains(t, string(progressRaw), "*Est. Target Savings:* ≈$5.50/hr")
		assert.NotContains(t, string(progressRaw), "Est. Savings Progress")
		assert.NotContains(t, string(progressRaw), "Est. Savings Projection")
	})

	t.Run("projection completed uses Est. Savings Projection in default and thread root", func(t *testing.T) {
		p := testPayload()
		p.Event = "Success"
		p.Operation = "shutdown"
		p.CostSummary = &sink.CostSummary{
			Kind:               "projection",
			Currency:           "USD",
			HourlySavingsUSD:   7.79,
			ProjectedWeeklyUSD: 802.79,
			CompletedTargets:   5,
			EstimatedTargets:   3,
			TotalTargets:       5,
			Partial:            true,
		}
		c := newLayoutComposer(p, cfg)

		for _, blocks := range [][]any{
			{c.buildDefault()},
			{c.buildThreadRoot()},
		} {
			raw, err := json.Marshal(blocks)
			require.NoError(t, err)
			assert.Contains(t, string(raw), "*Est. Savings Projection:* ≈$7.79/hr (≈$802.79/wk)")
			assert.NotContains(t, string(raw), "Est. Savings Progress")
			assert.NotContains(t, string(raw), "5/5 targets")
			assert.NotContains(t, string(raw), "(partial)")
		}
	})

	t.Run("realization with disclaimer appears in default and thread root", func(t *testing.T) {
		p := testPayload()
		p.Event = "Success"
		p.Operation = "wakeup"
		p.CostSummary = &sink.CostSummary{
			Kind:               "realization",
			Currency:           "USD",
			HourlySavingsUSD:   8.00,
			HibernatedHours:    10.0,
			RealizedSavingsUSD: 80.00,
			Partial:            true,
			Disclaimer:         "AWS On-Demand list prices",
		}
		c := newLayoutComposer(p, cfg)

		for _, blocks := range [][]any{
			{c.buildDefault()},
			{c.buildThreadRoot()},
		} {
			raw, err := json.Marshal(blocks)
			require.NoError(t, err)
			assert.Contains(t, string(raw), "*Est. Savings Realized:* ≈$80.00 over 10.0h (≈$8.00/hr)")
			assert.NotContains(t, string(raw), "(partial)")
			assert.Contains(t, string(raw), "_AWS On-Demand list prices_")
		}

		compactRaw, err := json.Marshal(c.buildCompact())
		require.NoError(t, err)
		assert.NotContains(t, string(compactRaw), "AWS On-Demand list prices")
	})
}

func TestSlackDefaultTemplateCostSummary(t *testing.T) {
	t.Run("nil omits cost text", func(t *testing.T) {
		p := testPayload()
		p.CostSummary = nil
		out := renderDefaultSlackTemplate(t, p)
		assert.NotContains(t, out, "Est. Savings")
	})

	t.Run("projection in progress", func(t *testing.T) {
		p := testPayload()
		p.Event = "ExecutionProgress"
		p.CostSummary = &sink.CostSummary{
			Kind:               "projection",
			Currency:           "USD",
			HourlySavingsUSD:   3.75,
			ProjectedWeeklyUSD: 180.00,
			CompletedTargets:   1,
			EstimatedTargets:   1,
			TotalTargets:       2,
			Partial:            true,
		}
		out := renderDefaultSlackTemplate(t, p)
		assert.Contains(t, out, "*Est. Savings Progress:* ≈$3.75/hr (≈$180.00/wk) • 1/2 targets")
		assert.NotContains(t, out, "(partial)")
	})

	t.Run("projection completed", func(t *testing.T) {
		p := testPayload()
		p.Event = "Success"
		p.Operation = "shutdown"
		p.CostSummary = &sink.CostSummary{
			Kind:               "projection",
			Currency:           "USD",
			HourlySavingsUSD:   7.79,
			ProjectedWeeklyUSD: 802.79,
			CompletedTargets:   5,
			EstimatedTargets:   3,
			TotalTargets:       5,
			Partial:            true,
		}
		out := renderDefaultSlackTemplate(t, p)
		assert.Contains(t, out, "*Est. Savings Projection:* ≈$7.79/hr (≈$802.79/wk)")
		assert.NotContains(t, out, "Est. Savings Progress")
		assert.NotContains(t, out, "5/5 targets")
		assert.NotContains(t, out, "(partial)")
	})

	t.Run("realization with disclaimer", func(t *testing.T) {
		p := testPayload()
		p.Event = "Success"
		p.Operation = "wakeup"
		p.CostSummary = &sink.CostSummary{
			Kind:               "realization",
			Currency:           "USD",
			HourlySavingsUSD:   6.00,
			HibernatedHours:    12.5,
			RealizedSavingsUSD: 75.00,
			Partial:            true,
			Disclaimer:         "Estimated using AWS On-Demand list prices",
		}
		out := renderDefaultSlackTemplate(t, p)
		assert.Contains(t, out, "*Est. Savings Realized:* ≈$75.00 over 12.5h (≈$6.00/hr)")
		assert.NotContains(t, out, "(partial)")
		assert.Contains(t, out, "_Estimated using AWS On-Demand list prices_")
	})
}

func TestFormatTargetCostTag(t *testing.T) {
	assert.Empty(t, formatTargetCostTag(nil))
	assert.Empty(t, formatTargetCostTag(&sink.TargetCost{Status: "unsupported"}))
	assert.Empty(t, formatTargetCostTag(&sink.TargetCost{Status: "no_data", HourlySavingsUSD: 0, RealizedSavingsUSD: 0}))
	assert.Equal(t, "(≈$4.50/hr)", formatTargetCostTag(&sink.TargetCost{Status: "estimated", HourlySavingsUSD: 4.50}))
	assert.Equal(t, "(≈$27.00)", formatTargetCostTag(&sink.TargetCost{Status: "estimated", HourlySavingsUSD: 2.25, RealizedSavingsUSD: 27.00}))
}

func TestTargetLinesWithCost(t *testing.T) {
	targets := []sink.TargetInfo{
		{
			Name:     "eks-proj",
			Executor: "eks",
			State:    "Completed",
			Message:  "scaled to zero",
			Cost: &sink.TargetCost{
				Status:           "estimated",
				HourlySavingsUSD: 4.50,
			},
		},
		{
			Name:     "rds-real",
			Executor: "rds",
			State:    "Completed",
			Cost: &sink.TargetCost{
				Status:             "partial",
				HourlySavingsUSD:   2.25,
				RealizedSavingsUSD: 27.00,
			},
		},
		{
			Name:     "noop-unsup",
			Executor: "noop",
			State:    "Completed",
			Message:  "done",
			Cost: &sink.TargetCost{
				Status: "unsupported",
			},
		},
		{
			Name:     "ec2-nil",
			Executor: "ec2",
			State:    "Completed",
			Cost:     nil,
		},
	}

	got := targetLines(targets, 10)
	assert.Contains(t, got, "- eks-proj (eks) -> `Completed` (≈$4.50/hr) — scaled to zero")
	assert.Contains(t, got, "- rds-real (rds) -> `Completed` (≈$27.00)")
	assert.Contains(t, got, "- noop-unsup (noop) -> `Completed` — done")
	assert.Contains(t, got, "- ec2-nil (ec2) -> `Completed`")
	assert.NotContains(t, got, "unsupported")
	assert.NotContains(t, got, "~")
}

func TestLayoutComposerProgressTargetCost(t *testing.T) {
	cfg := config{BlockLayout: blockLayoutAuto, TimeDisplay: timeDisplayUTC, TimeLayout: defaultTimeLayout}

	t.Run("hourly savings shown in progress detail fields", func(t *testing.T) {
		p := testPayload()
		p.Event = "ExecutionProgress"
		p.TargetExecution = &sink.TargetInfo{
			Name:     "eks-prod",
			Executor: "eks",
			State:    "Completed",
			Cost: &sink.TargetCost{
				Status:           "estimated",
				HourlySavingsUSD: 3.25,
			},
		}
		raw, err := json.Marshal(newLayoutComposer(p, cfg).buildProgress())
		require.NoError(t, err)
		assert.Contains(t, string(raw), "*Est. Target Savings:* ≈$3.25/hr")
	})

	t.Run("nil or unsupported/zero omitted from progress detail fields", func(t *testing.T) {
		for _, tc := range []*sink.TargetCost{nil, {Status: "unsupported"}, {Status: "no_data"}} {
			p := testPayload()
			p.Event = "ExecutionProgress"
			p.TargetExecution = &sink.TargetInfo{
				Name:     "eks-prod",
				Executor: "eks",
				State:    "Completed",
				Cost:     tc,
			}
			raw, err := json.Marshal(newLayoutComposer(p, cfg).buildProgress())
			require.NoError(t, err)
			assert.NotContains(t, string(raw), "Est. Target Savings")
		}
	})
}

func TestSlackDefaultTemplateTargetCost(t *testing.T) {
	p := testPayload()
	p.Targets = []sink.TargetInfo{
		{
			Name:     "eks-proj",
			Executor: "eks",
			State:    "Completed",
			Cost: &sink.TargetCost{
				Status:           "estimated",
				HourlySavingsUSD: 4.50,
			},
			Connector: sink.ConnectorInfo{Region: "us-east-1"},
		},
		{
			Name:     "rds-real",
			Executor: "rds",
			State:    "Completed",
			Cost: &sink.TargetCost{
				Status:             "partial",
				HourlySavingsUSD:   2.25,
				RealizedSavingsUSD: 27.00,
			},
		},
		{
			Name:     "noop-unsup",
			Executor: "noop",
			State:    "Completed",
			Cost:     &sink.TargetCost{Status: "unsupported"},
		},
		{
			Name:     "ec2-nil",
			Executor: "ec2",
			State:    "Completed",
			Cost:     nil,
		},
	}

	out := renderDefaultSlackTemplate(t, p)
	assert.Contains(t, out, "• eks-proj (eks): Completed (≈$4.50/hr) | Region: us-east-1")
	assert.Contains(t, out, "• rds-real (rds): Completed (≈$27.00)")
	assert.Contains(t, out, "• noop-unsup (noop): Completed\n")
	assert.Contains(t, out, "• ec2-nil (ec2): Completed\n")
	assert.NotContains(t, out, "unsupported")
}
