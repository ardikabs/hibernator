/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package webhook

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/types"

	hibernatorv1alpha1 "github.com/ardikabs/hibernator/api/v1alpha1"
	"github.com/ardikabs/hibernator/internal/notification/sink"
	"github.com/ardikabs/hibernator/pkg/httpclient"
)

// newTestClient returns a no-retry factory client so sink tests never sleep on
// backoff and never touch a default client.
func newTestClient() *http.Client {
	return httpclient.NewFactory(logr.Discard(), httpclient.Config{}).
		New(httpclient.Config{NoRetry: true, Timeout: 5 * time.Second})
}

type stubRenderer struct {
	renderFunc func(ctx context.Context, payload sink.Payload, opts ...sink.RenderOption) string
}

func (r *stubRenderer) Render(ctx context.Context, payload sink.Payload, opts ...sink.RenderOption) string {
	if r.renderFunc != nil {
		return r.renderFunc(ctx, payload, opts...)
	}
	return "rendered-content"
}

func testPayload() sink.Payload {
	return sink.Payload{
		Plan: sink.PlanInfo{
			Name:      "test-plan",
			Namespace: "default",
		},
		Event:     "Start",
		Timestamp: time.Date(2026, 3, 28, 10, 0, 0, 0, time.UTC),
		Phase:     string(hibernatorv1alpha1.PhaseHibernating),
		Operation: string(hibernatorv1alpha1.OperationHibernate),
		CycleID:   "abc123",
		SinkName:  "test-sink",
		SinkType:  "webhook",
	}
}

func TestSinkType(t *testing.T) {
	s := New(nil, WithHTTPClient(newTestClient()))
	assert.Equal(t, "webhook", s.Type())
}

func TestSendWithoutRenderer(t *testing.T) {
	var receivedBody webhookBody
	var receivedContentType string

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPost, r.Method)
		receivedContentType = r.Header.Get("Content-Type")

		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(body, &receivedBody))

		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	cfg, _ := json.Marshal(config{URL: server.URL})
	s := New(nil, WithHTTPClient(&http.Client{Timeout: 5 * time.Second}))

	_, err := s.Send(context.Background(), testPayload(), sink.SendOptions{Config: cfg})

	require.NoError(t, err)
	assert.Equal(t, "application/json", receivedContentType)
	assert.Equal(t, "test-plan", receivedBody.Context.Plan.Name)
	assert.Equal(t, "Start", receivedBody.Context.Event)
	assert.Empty(t, receivedBody.Rendered, "rendered field should be empty when enable_renderer is false")
}

func TestSendWithRendererEnabled(t *testing.T) {
	var receivedBody webhookBody

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(body, &receivedBody))
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	cfg, _ := json.Marshal(config{URL: server.URL, EnableRenderer: true})
	s := New(&stubRenderer{}, WithHTTPClient(&http.Client{Timeout: 5 * time.Second}))

	_, err := s.Send(context.Background(), testPayload(), sink.SendOptions{Config: cfg})

	require.NoError(t, err)
	assert.Equal(t, "rendered-content", receivedBody.Rendered)
	assert.Equal(t, "Start", receivedBody.Context.Event)
}

func TestSendWithRendererEnabledAndCustomTemplate(t *testing.T) {
	var receivedOpts []sink.RenderOption

	renderer := &stubRenderer{
		renderFunc: func(_ context.Context, _ sink.Payload, opts ...sink.RenderOption) string {
			receivedOpts = opts
			return "custom-rendered"
		},
	}

	var receivedBody webhookBody
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(body, &receivedBody))
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	cfg, _ := json.Marshal(config{URL: server.URL, EnableRenderer: true})
	ct := &sink.CustomTemplate{
		Content: "{{ .Plan.Name }} custom",
		Key:     types.NamespacedName{Namespace: "default", Name: "custom-tmpl"},
	}
	s := New(renderer, WithHTTPClient(&http.Client{Timeout: 5 * time.Second}))

	_, err := s.Send(context.Background(), testPayload(), sink.SendOptions{
		Config:         cfg,
		CustomTemplate: ct,
	})

	require.NoError(t, err)
	assert.Len(t, receivedOpts, 1, "should pass WithCustomTemplate option")
	assert.Equal(t, "custom-rendered", receivedBody.Rendered)
}

func TestSendWithCustomHeaders(t *testing.T) {
	var receivedAuth string
	var receivedCustom string

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedAuth = r.Header.Get("Authorization")
		receivedCustom = r.Header.Get("X-Custom-Header")
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	cfg, _ := json.Marshal(config{
		URL: server.URL,
		Headers: map[string]string{
			"Authorization":   "Bearer test-token",
			"X-Custom-Header": "custom-value",
		},
	})
	s := New(nil, WithHTTPClient(&http.Client{Timeout: 5 * time.Second}))

	_, err := s.Send(context.Background(), testPayload(), sink.SendOptions{Config: cfg})

	require.NoError(t, err)
	assert.Equal(t, "Bearer test-token", receivedAuth)
	assert.Equal(t, "custom-value", receivedCustom)
}

func TestSendMissingURL(t *testing.T) {
	cfg, _ := json.Marshal(config{})
	s := New(nil, WithHTTPClient(newTestClient()))

	_, err := s.Send(context.Background(), testPayload(), sink.SendOptions{Config: cfg})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "url is required")
}

func TestSendInvalidConfig(t *testing.T) {
	s := New(nil, WithHTTPClient(newTestClient()))
	_, err := s.Send(context.Background(), testPayload(), sink.SendOptions{Config: []byte("not json")})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "parse webhook sink config")
}

func TestSendNon2xxStatus(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()

	cfg, _ := json.Marshal(config{URL: server.URL})
	s := New(nil, WithHTTPClient(&http.Client{Timeout: 5 * time.Second}))

	_, err := s.Send(context.Background(), testPayload(), sink.SendOptions{Config: cfg})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "non-2xx status: 500")
}

func TestSendRendererEnabledButNilRenderer(t *testing.T) {
	var receivedBody webhookBody

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(body, &receivedBody))
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	cfg, _ := json.Marshal(config{URL: server.URL, EnableRenderer: true})
	s := New(nil, WithHTTPClient(&http.Client{Timeout: 5 * time.Second}))

	_, err := s.Send(context.Background(), testPayload(), sink.SendOptions{Config: cfg})

	require.NoError(t, err)
	assert.Empty(t, receivedBody.Rendered, "rendered should be empty when renderer is nil")
}

func TestSendContextCancellation(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(5 * time.Second)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	cfg, _ := json.Marshal(config{URL: server.URL})
	s := New(nil, WithHTTPClient(&http.Client{Timeout: 5 * time.Second}))

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	_, err := s.Send(ctx, testPayload(), sink.SendOptions{Config: cfg})
	require.Error(t, err)
}

func TestSendWithConnectorInfo(t *testing.T) {
	var receivedBody webhookBody

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(body, &receivedBody))
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	cfg, _ := json.Marshal(config{URL: server.URL})
	s := New(nil, WithHTTPClient(&http.Client{Timeout: 5 * time.Second}))

	p := testPayload()
	p.Targets = []sink.TargetInfo{
		{
			Name:     "eks-prod",
			Executor: "eks",
			State:    "Completed",
			Connector: sink.ConnectorInfo{
				Kind:        "K8SCluster",
				Name:        "prod-cluster",
				Provider:    "aws",
				AccountID:   "123456789012",
				Region:      "us-east-1",
				ClusterName: "prod-eks",
			},
		},
	}

	_, err := s.Send(context.Background(), p, sink.SendOptions{Config: cfg})

	require.NoError(t, err)
	require.Len(t, receivedBody.Context.Targets, 1)

	target := receivedBody.Context.Targets[0]
	assert.Equal(t, "eks-prod", target.Name)
	assert.Equal(t, "K8SCluster", target.Connector.Kind)
	assert.Equal(t, "prod-cluster", target.Connector.Name)
	assert.Equal(t, "aws", target.Connector.Provider)
	assert.Equal(t, "123456789012", target.Connector.AccountID)
	assert.Equal(t, "us-east-1", target.Connector.Region)
	assert.Equal(t, "prod-eks", target.Connector.ClusterName)
}

func TestSendWithTargetExecution(t *testing.T) {
	var receivedBody webhookBody

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(body, &receivedBody))
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	cfg, _ := json.Marshal(config{URL: server.URL})
	s := New(nil, WithHTTPClient(&http.Client{Timeout: 5 * time.Second}))

	p := testPayload()
	p.Event = "ExecutionProgress"
	te := sink.TargetInfo{
		Name:     "rds-main",
		Executor: "rds",
		State:    "Running",
		Message:  "job active",
		Connector: sink.ConnectorInfo{
			Kind:      "CloudProvider",
			Name:      "aws-prod",
			Provider:  "aws",
			AccountID: "111222333444",
			Region:    "eu-west-1",
		},
	}
	p.TargetExecution = &te

	_, err := s.Send(context.Background(), p, sink.SendOptions{Config: cfg})
	require.NoError(t, err)

	require.NotNil(t, receivedBody.Context.TargetExecution)
	assert.Equal(t, "rds-main", receivedBody.Context.TargetExecution.Name)
	assert.Equal(t, "rds", receivedBody.Context.TargetExecution.Executor)
	assert.Equal(t, "Running", receivedBody.Context.TargetExecution.State)
	assert.Equal(t, "job active", receivedBody.Context.TargetExecution.Message)
	assert.Equal(t, "CloudProvider", receivedBody.Context.TargetExecution.Connector.Kind)
	assert.Equal(t, "aws-prod", receivedBody.Context.TargetExecution.Connector.Name)
	assert.Equal(t, "111222333444", receivedBody.Context.TargetExecution.Connector.AccountID)
}

func TestSendWithoutTargetExecution_OmitsField(t *testing.T) {
	var receivedBody webhookBody

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(body, &receivedBody))
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	cfg, _ := json.Marshal(config{URL: server.URL})
	s := New(nil, WithHTTPClient(&http.Client{Timeout: 5 * time.Second}))

	p := testPayload()
	p.TargetExecution = nil

	_, err := s.Send(context.Background(), p, sink.SendOptions{Config: cfg})
	require.NoError(t, err)
	assert.Nil(t, receivedBody.Context.TargetExecution)
}

func TestWebhook_New_PanicsWithoutClient(t *testing.T) {
	assert.PanicsWithValue(t,
		"webhook sink: an HTTP client is required (use WithHTTPClient)",
		func() { New(nil) })
}

func TestSendWithCostSummaryProjection(t *testing.T) {
	var rawBody []byte

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var err error
		rawBody, err = io.ReadAll(r.Body)
		require.NoError(t, err)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	cfg, _ := json.Marshal(config{URL: server.URL})
	s := New(nil, WithHTTPClient(&http.Client{Timeout: 5 * time.Second}))

	p := testPayload()
	p.CostSummary = &sink.CostSummary{
		Kind:                "projection",
		Currency:            "USD",
		HourlySavingsUSD:    12.50,
		ProjectedWeeklyUSD:  600.00,
		ProjectedMonthlyUSD: 2571.43,
		CompletedTargets:    2,
		EstimatedTargets:    2,
		TotalTargets:        3,
		Partial:             true,
		Disclaimer:          "AWS On-Demand list prices",
	}

	_, err := s.Send(context.Background(), p, sink.SendOptions{Config: cfg})
	require.NoError(t, err)

	var receivedBody webhookBody
	require.NoError(t, json.Unmarshal(rawBody, &receivedBody))
	require.NotNil(t, receivedBody.Context.CostSummary)
	cs := receivedBody.Context.CostSummary
	assert.Equal(t, "projection", cs.Kind)
	assert.Equal(t, "USD", cs.Currency)
	assert.InDelta(t, 12.50, cs.HourlySavingsUSD, 0.001)
	assert.InDelta(t, 600.00, cs.ProjectedWeeklyUSD, 0.001)
	assert.InDelta(t, 2571.43, cs.ProjectedMonthlyUSD, 0.001)
	assert.Equal(t, 2, cs.CompletedTargets)
	assert.Equal(t, 2, cs.EstimatedTargets)
	assert.Equal(t, 3, cs.TotalTargets)
	assert.True(t, cs.Partial)
	assert.Equal(t, "AWS On-Demand list prices", cs.Disclaimer)
}

func TestSendWithCostSummaryRealization(t *testing.T) {
	var receivedBody webhookBody

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(body, &receivedBody))
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	cfg, _ := json.Marshal(config{URL: server.URL})
	s := New(nil, WithHTTPClient(&http.Client{Timeout: 5 * time.Second}))

	p := testPayload()
	p.Operation = string(hibernatorv1alpha1.OperationWakeUp)
	p.CostSummary = &sink.CostSummary{
		Kind:               "realization",
		Currency:           "USD",
		HourlySavingsUSD:   10.25,
		EstimatedTargets:   3,
		TotalTargets:       3,
		HibernatedHours:    14.5,
		RealizedSavingsUSD: 148.625,
		Partial:            false,
		Disclaimer:         "Best-effort AWS On-Demand list prices",
	}

	_, err := s.Send(context.Background(), p, sink.SendOptions{Config: cfg})
	require.NoError(t, err)

	require.NotNil(t, receivedBody.Context.CostSummary)
	cs := receivedBody.Context.CostSummary
	assert.Equal(t, "realization", cs.Kind)
	assert.Equal(t, "USD", cs.Currency)
	assert.InDelta(t, 10.25, cs.HourlySavingsUSD, 0.001)
	assert.InDelta(t, 14.5, cs.HibernatedHours, 0.001)
	assert.InDelta(t, 148.625, cs.RealizedSavingsUSD, 0.001)
	assert.Equal(t, 3, cs.EstimatedTargets)
	assert.Equal(t, 3, cs.TotalTargets)
	assert.False(t, cs.Partial)
	assert.Equal(t, "Best-effort AWS On-Demand list prices", cs.Disclaimer)
}

func TestSendWithoutCostSummary_OmitsField(t *testing.T) {
	var rawBody []byte

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var err error
		rawBody, err = io.ReadAll(r.Body)
		require.NoError(t, err)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	cfg, _ := json.Marshal(config{URL: server.URL})
	s := New(nil, WithHTTPClient(&http.Client{Timeout: 5 * time.Second}))

	p := testPayload()
	p.CostSummary = nil

	_, err := s.Send(context.Background(), p, sink.SendOptions{Config: cfg})
	require.NoError(t, err)
	assert.NotContains(t, string(rawBody), "costSummary")
}

func TestSendWithTargetCost(t *testing.T) {
	var rawBody []byte

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var err error
		rawBody, err = io.ReadAll(r.Body)
		require.NoError(t, err)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	cfg, _ := json.Marshal(config{URL: server.URL})
	s := New(nil, WithHTTPClient(&http.Client{Timeout: 5 * time.Second}))

	p := testPayload()
	p.Targets = []sink.TargetInfo{
		{
			Name:     "eks-prod",
			Executor: "eks",
			State:    "Completed",
			Cost: &sink.TargetCost{
				Status:              "estimated",
				HourlySavingsUSD:    4.50,
				ProjectedMonthlyUSD: 900.00,
			},
		},
		{
			Name:     "rds-main",
			Executor: "rds",
			State:    "Completed",
			Cost: &sink.TargetCost{
				Status:             "partial",
				HourlySavingsUSD:   2.25,
				RealizedSavingsUSD: 27.00,
			},
		},
		{
			Name:     "custom-job",
			Executor: "noop",
			State:    "Completed",
			Cost: &sink.TargetCost{
				Status: "unsupported",
			},
		},
		{
			Name:     "ec2-no-cost",
			Executor: "ec2",
			State:    "Completed",
			Cost:     nil,
		},
	}
	p.TargetExecution = &sink.TargetInfo{
		Name:     "eks-prod",
		Executor: "eks",
		State:    "Completed",
		Cost: &sink.TargetCost{
			Status:              "estimated",
			HourlySavingsUSD:    4.50,
			ProjectedMonthlyUSD: 900.00,
		},
	}

	_, err := s.Send(context.Background(), p, sink.SendOptions{Config: cfg})
	require.NoError(t, err)

	var receivedBody webhookBody
	require.NoError(t, json.Unmarshal(rawBody, &receivedBody))

	require.Len(t, receivedBody.Context.Targets, 4)

	require.NotNil(t, receivedBody.Context.Targets[0].Cost)
	assert.Equal(t, "estimated", receivedBody.Context.Targets[0].Cost.Status)
	assert.InDelta(t, 4.50, receivedBody.Context.Targets[0].Cost.HourlySavingsUSD, 0.001)
	assert.InDelta(t, 900.00, receivedBody.Context.Targets[0].Cost.ProjectedMonthlyUSD, 0.001)
	assert.Zero(t, receivedBody.Context.Targets[0].Cost.RealizedSavingsUSD)

	require.NotNil(t, receivedBody.Context.Targets[1].Cost)
	assert.Equal(t, "partial", receivedBody.Context.Targets[1].Cost.Status)
	assert.InDelta(t, 2.25, receivedBody.Context.Targets[1].Cost.HourlySavingsUSD, 0.001)
	assert.InDelta(t, 27.00, receivedBody.Context.Targets[1].Cost.RealizedSavingsUSD, 0.001)

	require.NotNil(t, receivedBody.Context.Targets[2].Cost)
	assert.Equal(t, "unsupported", receivedBody.Context.Targets[2].Cost.Status)
	assert.Zero(t, receivedBody.Context.Targets[2].Cost.HourlySavingsUSD)

	assert.Nil(t, receivedBody.Context.Targets[3].Cost)

	require.NotNil(t, receivedBody.Context.TargetExecution)
	require.NotNil(t, receivedBody.Context.TargetExecution.Cost)
	assert.Equal(t, "estimated", receivedBody.Context.TargetExecution.Cost.Status)
	assert.InDelta(t, 4.50, receivedBody.Context.TargetExecution.Cost.HourlySavingsUSD, 0.001)

	var rawMap map[string]any
	require.NoError(t, json.Unmarshal(rawBody, &rawMap))
	ctxMap := rawMap["context"].(map[string]any)
	rawTargets := ctxMap["targets"].([]any)
	_, hasCost := rawTargets[3].(map[string]any)["cost"]
	assert.False(t, hasCost, "nil cost field must be omitted from JSON")
	unsupportedCost := rawTargets[2].(map[string]any)["cost"].(map[string]any)
	assert.Equal(t, "unsupported", unsupportedCost["status"])
	_, hasHourly := unsupportedCost["hourlySavingsUSD"]
	assert.False(t, hasHourly, "zero hourlySavingsUSD must be omitted from JSON")
}
