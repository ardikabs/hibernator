/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package telegram

import (
	"bytes"
	"context"
	"encoding/json"
	"html"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"text/template"
	"time"

	"github.com/Masterminds/sprig/v3"

	"github.com/go-logr/logr"
	"github.com/go-telegram/bot/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/utils/ptr"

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

// stubRenderer implements sink.Renderer for tests.
type stubRenderer struct{}

func (r *stubRenderer) Render(_ context.Context, _ sink.Payload, _ ...sink.RenderOption) string {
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
		SinkType:  "telegram",
	}
}

// sendMessageOK is a canned Telegram Bot API sendMessage success response.
const sendMessageOK = `{"ok":true,"result":{"message_id":1,"date":0,"chat":{"id":12345,"type":"private"}}}`

// newTestServer creates a test HTTP server that routes sendMessage requests
// to the provided handler. The go-telegram/bot SDK uses multipart form data
// and sends to /bot{token}/sendMessage.
func newTestServer(t *testing.T, sendHandler http.HandlerFunc) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/sendMessage") {
			sendHandler(w, r)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
}

// parseMultipartField extracts a field value from a multipart form request.
func parseMultipartField(t *testing.T, r *http.Request, field string) string {
	t.Helper()
	err := r.ParseMultipartForm(1 << 20)
	require.NoError(t, err)
	return r.FormValue(field)
}

func TestSinkType(t *testing.T) {
	s := New(&stubRenderer{}, WithHTTPClient(newTestClient()))
	assert.Equal(t, "telegram", s.Type())
}

func TestSendSuccess(t *testing.T) {
	var (
		receivedChatID    string
		receivedText      string
		receivedParseMode string
	)

	server := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPost, r.Method)

		receivedChatID = parseMultipartField(t, r, "chat_id")
		receivedText = parseMultipartField(t, r, "text")
		receivedParseMode = parseMultipartField(t, r, "parse_mode")

		w.WriteHeader(http.StatusOK)
		w.Write([]byte(sendMessageOK)) //nolint:errcheck
	})
	defer server.Close()

	s := newWithServerURL(&stubRenderer{}, &http.Client{Timeout: 5 * time.Second}, server.URL)

	cfg, _ := json.Marshal(config{
		Token:     "my-test-token",
		ChatID:    "-100123456789",
		ParseMode: ptr.To("MarkdownV2"),
	})
	_, err := s.Send(context.Background(), testPayload(), sink.SendOptions{
		Config: cfg,
	})

	require.NoError(t, err)
	assert.Equal(t, "-100123456789", receivedChatID)
	assert.Equal(t, "rendered-content", receivedText)
	assert.Equal(t, "MarkdownV2", receivedParseMode)
}

func TestSendWithHTMLParseMode(t *testing.T) {
	var receivedParseMode string

	server := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		receivedParseMode = parseMultipartField(t, r, "parse_mode")
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(sendMessageOK)) //nolint:errcheck
	})
	defer server.Close()

	s := newWithServerURL(&stubRenderer{}, &http.Client{Timeout: 5 * time.Second}, server.URL)
	cfg, _ := json.Marshal(config{Token: "token", ChatID: "12345", ParseMode: ptr.To("HTML")})
	_, err := s.Send(context.Background(), testPayload(), sink.SendOptions{
		Config: cfg,
	})

	require.NoError(t, err)
	assert.Equal(t, "HTML", receivedParseMode)
}

func TestSendWithoutParseMode(t *testing.T) {
	var receivedParseMode string

	server := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		receivedParseMode = parseMultipartField(t, r, "parse_mode")
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(sendMessageOK)) //nolint:errcheck
	})
	defer server.Close()

	s := newWithServerURL(&stubRenderer{}, &http.Client{Timeout: 5 * time.Second}, server.URL)
	cfg, _ := json.Marshal(config{Token: "token", ChatID: "12345"})
	_, err := s.Send(context.Background(), testPayload(), sink.SendOptions{
		Config: cfg,
	})

	require.NoError(t, err)
	assert.Equal(t, string(models.ParseModeHTML), receivedParseMode)
}

func TestSendWithChannelUsername(t *testing.T) {
	var receivedChatID string

	server := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		receivedChatID = parseMultipartField(t, r, "chat_id")
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(sendMessageOK)) //nolint:errcheck
	})
	defer server.Close()

	s := newWithServerURL(&stubRenderer{}, &http.Client{Timeout: 5 * time.Second}, server.URL)
	cfg, _ := json.Marshal(config{Token: "token", ChatID: "@mychannel"})
	_, err := s.Send(context.Background(), testPayload(), sink.SendOptions{
		Config: cfg,
	})

	require.NoError(t, err)
	assert.Equal(t, "@mychannel", receivedChatID)
}

func TestSendMissingChatID(t *testing.T) {
	s := New(&stubRenderer{}, WithHTTPClient(newTestClient()))
	cfg, _ := json.Marshal(config{Token: "token"})
	_, err := s.Send(context.Background(), testPayload(), sink.SendOptions{Config: cfg})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "chat_id is required")
}

func TestSendMissingToken(t *testing.T) {
	s := New(&stubRenderer{}, WithHTTPClient(newTestClient()))
	cfg, _ := json.Marshal(config{ChatID: "12345"})
	_, err := s.Send(context.Background(), testPayload(), sink.SendOptions{Config: cfg})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "token is required")
}

func TestSendInvalidConfig(t *testing.T) {
	s := New(&stubRenderer{}, WithHTTPClient(newTestClient()))
	_, err := s.Send(context.Background(), testPayload(), sink.SendOptions{Config: []byte("not json")})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "parse telegram sink config")
}

func TestSendHTTPError(t *testing.T) {
	server := newTestServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"ok":false,"error_code":502,"description":"Bad Gateway"}`)) //nolint:errcheck
	})
	defer server.Close()

	s := newWithServerURL(&stubRenderer{}, &http.Client{Timeout: 5 * time.Second}, server.URL)
	cfg, _ := json.Marshal(config{Token: "token", ChatID: "12345"})
	_, err := s.Send(context.Background(), testPayload(), sink.SendOptions{
		Config: cfg,
	})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "Bad Gateway")
}

func TestSendAPIError(t *testing.T) {
	server := newTestServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"ok":false,"error_code":400,"description":"Bad Request: chat not found"}`)) //nolint:errcheck
	})
	defer server.Close()

	s := newWithServerURL(&stubRenderer{}, &http.Client{Timeout: 5 * time.Second}, server.URL)
	cfg, _ := json.Marshal(config{Token: "token", ChatID: "nonexistent"})
	_, err := s.Send(context.Background(), testPayload(), sink.SendOptions{
		Config: cfg,
	})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "chat not found")
}

func TestSendContextCanceled(t *testing.T) {
	server := newTestServer(t, func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(10 * time.Second)
		w.WriteHeader(http.StatusOK)
	})
	defer server.Close()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	s := newWithServerURL(&stubRenderer{}, &http.Client{Timeout: 5 * time.Second}, server.URL)
	cfg, _ := json.Marshal(config{Token: "token", ChatID: "12345"})
	_, err := s.Send(ctx, testPayload(), sink.SendOptions{
		Config: cfg,
	})

	require.Error(t, err)
}

func TestSendRateLimited(t *testing.T) {
	server := newTestServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		w.Write([]byte(`{"ok":false,"error_code":429,"description":"Too Many Requests: retry after 30","parameters":{"retry_after":30}}`)) //nolint:errcheck
	})
	defer server.Close()

	s := newWithServerURL(&stubRenderer{}, &http.Client{Timeout: 5 * time.Second}, server.URL)
	cfg, _ := json.Marshal(config{Token: "token", ChatID: "12345"})
	_, err := s.Send(context.Background(), testPayload(), sink.SendOptions{
		Config: cfg,
	})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "Too Many Requests")
}

func TestTelegram_New_PanicsWithoutClient(t *testing.T) {
	assert.PanicsWithValue(t,
		"telegram sink: an HTTP client is required (use WithHTTPClient)",
		func() { New(&stubRenderer{}) })
}

func renderDefaultTelegramTemplate(t *testing.T, p sink.Payload) string {
	t.Helper()
	fm := sprig.TxtFuncMap()
	fm["escapeHTML"] = html.EscapeString
	tmpl, err := template.New("default.gotmpl").Funcs(fm).ParseFS(sink.TemplateFS, "telegram/default.gotmpl")
	require.NoError(t, err)
	var buf bytes.Buffer
	require.NoError(t, tmpl.Execute(&buf, p))
	return buf.String()
}

func TestTelegramDefaultTemplateCostSummary(t *testing.T) {
	t.Run("nil omits cost text", func(t *testing.T) {
		p := testPayload()
		p.CostSummary = nil
		out := renderDefaultTelegramTemplate(t, p)
		assert.NotContains(t, out, "Est. Savings")
	})

	t.Run("projection in progress full", func(t *testing.T) {
		p := testPayload()
		p.Event = "ExecutionProgress"
		p.CostSummary = &sink.CostSummary{
			Kind:               "projection",
			Currency:           "USD",
			HourlySavingsUSD:   12.50,
			ProjectedWeeklyUSD: 600.00,
			CompletedTargets:   2,
			EstimatedTargets:   2,
			TotalTargets:       2,
		}
		out := renderDefaultTelegramTemplate(t, p)
		assert.Contains(t, out, "<b>Est. Savings Progress:</b> ≈$12.50/hr (≈$600.00/wk) • 2/2 targets")
		assert.NotContains(t, out, "(partial)")
	})

	t.Run("projection in progress without weekly omits partial suffix", func(t *testing.T) {
		p := testPayload()
		p.Event = "ExecutionProgress"
		p.CostSummary = &sink.CostSummary{
			Kind:             "projection",
			Currency:         "USD",
			HourlySavingsUSD: 4.25,
			EstimatedTargets: 1,
			TotalTargets:     3,
			Partial:          true,
		}
		out := renderDefaultTelegramTemplate(t, p)
		assert.Contains(t, out, "<b>Est. Savings Progress:</b> ≈$4.25/hr • 1/3 targets")
		assert.NotContains(t, out, "(partial)")
	})

	t.Run("projection completed omits target count and partial suffix", func(t *testing.T) {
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
		out := renderDefaultTelegramTemplate(t, p)
		assert.Contains(t, out, "<b>Est. Savings Projection:</b> ≈$7.79/hr (≈$802.79/wk)")
		assert.NotContains(t, out, "Est. Savings Progress")
		assert.NotContains(t, out, "5/5 targets")
		assert.NotContains(t, out, "(partial)")
	})

	t.Run("realization with escaped disclaimer omits partial suffix", func(t *testing.T) {
		p := testPayload()
		p.Event = "Success"
		p.Operation = "wakeup"
		p.CostSummary = &sink.CostSummary{
			Kind:               "realization",
			Currency:           "USD",
			HourlySavingsUSD:   10.25,
			HibernatedHours:    14.5,
			RealizedSavingsUSD: 148.625,
			Partial:            true,
			Disclaimer:         "AWS On-Demand <list> & prices",
		}
		out := renderDefaultTelegramTemplate(t, p)
		assert.Contains(t, out, "<b>Est. Savings Realized:</b> ≈$148.62 over 14.5h (≈$10.25/hr)")
		assert.NotContains(t, out, "(partial)")
		assert.Contains(t, out, "<i>AWS On-Demand &lt;list&gt; &amp; prices</i>")
	})
}

func TestTelegramDefaultTemplateTargetCost(t *testing.T) {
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

	out := renderDefaultTelegramTemplate(t, p)
	assert.Contains(t, out, "• eks-proj (eks): Completed (≈$4.50/hr) | Region: us-east-1")
	assert.Contains(t, out, "• rds-real (rds): Completed (≈$27.00)")
	assert.Contains(t, out, "• noop-unsup (noop): Completed\n")
	assert.Contains(t, out, "• ec2-nil (ec2): Completed\n")
	assert.NotContains(t, out, "unsupported")
}
