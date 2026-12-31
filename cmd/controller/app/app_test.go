package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"flag"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	authv1 "k8s.io/api/authentication/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	k8sfake "k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/events"
	"k8s.io/utils/clock"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/cache/informertest"
	"sigs.k8s.io/controller-runtime/pkg/client"
	fakeclient "sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	ctrlmetrics "sigs.k8s.io/controller-runtime/pkg/metrics"
	"sigs.k8s.io/controller-runtime/pkg/recorder"
	"sigs.k8s.io/controller-runtime/pkg/webhook"

	hibernatorv1alpha1 "github.com/ardikabs/hibernator/api/v1alpha1"
	"github.com/ardikabs/hibernator/internal/api/auth"
	"github.com/ardikabs/hibernator/internal/api/server"
	v1 "github.com/ardikabs/hibernator/internal/api/v1"
	"github.com/ardikabs/hibernator/internal/audit"
	"github.com/ardikabs/hibernator/internal/cost"
	"github.com/ardikabs/hibernator/internal/cost/catalog"
	"github.com/ardikabs/hibernator/internal/jobresources"
	"github.com/ardikabs/hibernator/internal/metrics"
	"github.com/ardikabs/hibernator/internal/streaming/pubsub"
)

func TestLoadJobResources_InvalidFallsBackAndLogs(t *testing.T) {
	sink := &captureErrorSink{}
	profiles := loadJobResources(`{"default":`, logr.New(sink))

	defaults := jobresources.DefaultProfiles()
	require.Equal(t, defaults.HibernatePlan.Requests.Cpu().String(), profiles.HibernatePlan.Requests.Cpu().String())
	require.Equal(t, defaults.HibernatePlan.Requests.Memory().String(), profiles.HibernatePlan.Requests.Memory().String())
	require.Equal(t, defaults.HibernatePlan.Limits.Memory().String(), profiles.HibernatePlan.Limits.Memory().String())
	require.Equal(t, defaults.ConnectorProbe.Requests.Cpu().String(), profiles.ConnectorProbe.Requests.Cpu().String())
	require.Equal(t, defaults.ConnectorProbe.Requests.Memory().String(), profiles.ConnectorProbe.Requests.Memory().String())
	require.Equal(t, defaults.ConnectorProbe.Limits.Memory().String(), profiles.ConnectorProbe.Limits.Memory().String())
	require.Len(t, sink.errors, 1)
	assert.Contains(t, sink.errors[0].Error(), "decode runner job resources")
	assert.Equal(t, "invalid RUNNER_JOB_RESOURCES; using built-in defaults", sink.messages[0])
}

type captureErrorSink struct {
	errors   []error
	messages []string
	kvs      [][]any
}

func (s *captureErrorSink) Init(logr.RuntimeInfo)            {}
func (s *captureErrorSink) Enabled(int) bool                 { return true }
func (s *captureErrorSink) Info(int, string, ...interface{}) {}
func (s *captureErrorSink) Error(err error, msg string, keysAndValues ...interface{}) {
	s.errors = append(s.errors, err)
	s.messages = append(s.messages, msg)
	s.kvs = append(s.kvs, keysAndValues)
}
func (s *captureErrorSink) WithValues(...interface{}) logr.LogSink { return s }
func (s *captureErrorSink) WithName(string) logr.LogSink           { return s }

func TestInitStreamingPublisher_EmptyAddrReturnsNoop(t *testing.T) {
	sink := &captureErrorSink{}
	pub := initStreamingPublisher("", nil, logr.New(sink))

	assert.IsType(t, pubsub.NoopPublisher{}, pub)
	assert.Empty(t, sink.errors)
	assert.NoError(t, pub.Close())
}

func TestInitStreamingPublisher_InvalidAddrFallsBackToNoop(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	closedAddr := ln.Addr().String()
	require.NoError(t, ln.Close())

	tests := []struct {
		name string
		addr string
	}{
		{name: "invalid URL scheme", addr: "http://127.0.0.1:6379"},
		{name: "unreachable loopback address", addr: closedAddr},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sink := &captureErrorSink{}
			pub := initStreamingPublisher(tt.addr, nil, logr.New(sink))

			assert.IsType(t, pubsub.NoopPublisher{}, pub)
			require.Len(t, sink.errors, 1)
			assert.Contains(t, sink.messages[0], "failed to initialize Valkey streaming publisher")
			assert.NoError(t, pub.Close())
		})
	}
}

func TestInitStreamingPublisher_BridgesToInProcessBus(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	closedAddr := ln.Addr().String()
	require.NoError(t, ln.Close())

	for _, tt := range []struct {
		name string
		addr string
	}{
		{name: "valkey unset", addr: ""},
		{name: "valkey unreachable", addr: closedAddr},
	} {
		t.Run(tt.name, func(t *testing.T) {
			bus := server.NewMemoryStreamBus()
			t.Cleanup(func() { _ = bus.Close() })

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			sub, err := bus.SubscribeExecutionLogs(ctx, "team-a", "nightly", "exec-1")
			require.NoError(t, err)

			pub := initStreamingPublisher(tt.addr, bus, logr.Discard())
			defer func() { assert.NoError(t, pub.Close()) }()
			assert.NotEqual(t, pubsub.NoopPublisher{}, pub)

			pub.Publish(ctx, pubsub.ChannelForExecution("team-a", "nightly", "exec-1"), pubsub.Event{
				Type: pubsub.EventTypeLog, Namespace: "team-a", PlanName: "nightly", ExecutionID: "exec-1", Message: "hello",
			})
			select {
			case ev := <-sub:
				assert.Equal(t, "exec-1", ev.ExecutionId)
			case <-time.After(time.Second):
				t.Fatal("runner event did not reach the in-process API stream bus")
			}
		})
	}

	// The API fell back to memory, so its subscribers listen in-process; a
	// Valkey publisher, even a healthy one, would never reach them.
	t.Run("in-memory API bus wins over a configured valkey", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)
		t.Cleanup(func() { _ = ln.Close() })
		var dials atomic.Int32
		go func() {
			for {
				conn, err := ln.Accept()
				if err != nil {
					return
				}
				dials.Add(1)
				_ = conn.Close()
			}
		}()

		bus := server.NewMemoryStreamBus()
		t.Cleanup(func() { _ = bus.Close() })
		sink := &captureErrorSink{}

		pub := initStreamingPublisher(ln.Addr().String(), bus, logr.New(sink))
		defer func() { assert.NoError(t, pub.Close()) }()

		assert.NotEqual(t, pubsub.NoopPublisher{}, pub)
		_, isValkey := pub.(*pubsub.ValkeyPublisher)
		assert.False(t, isValkey, "expected the in-process bridge, got a Valkey publisher")
		assert.Zero(t, dials.Load(), "controller must not dial valkey when the API bus is in-memory")
		assert.Empty(t, sink.errors)
	})

	t.Run("valkey-backed API bus is not bridged", func(t *testing.T) {
		pub := initStreamingPublisher("", fakeStreamBus{}, logr.Discard())
		assert.IsType(t, pubsub.NoopPublisher{}, pub)
	})
}

// fakeStreamBus stands in for a Valkey-backed bus, which the controller must
// reach through its own Valkey publisher rather than an in-process bridge.
type fakeStreamBus struct{ server.StreamBus }

// apiSpyManager provides just enough of a manager for setupAPIServer: a fake
// client for the RBAC read and handlers, fake informers for the watchers, and
// a record of every runnable handed to Add.
type apiSpyManager struct {
	ctrl.Manager
	client    client.Client
	informers *informertest.FakeInformers
	recorder  *events.FakeRecorder
	added     []manager.Runnable
	readyz    map[string]healthz.Checker
}

func newAPISpyManager() *apiSpyManager {
	return &apiSpyManager{
		client:    fakeclient.NewClientBuilder().WithScheme(scheme).Build(),
		informers: &informertest.FakeInformers{Scheme: scheme},
		recorder:  events.NewFakeRecorder(16),
		readyz:    map[string]healthz.Checker{},
	}
}

func (m *apiSpyManager) AddReadyzCheck(name string, check healthz.Checker) error {
	m.readyz[name] = check
	return nil
}

func (m *apiSpyManager) GetConfig() *rest.Config                        { return &rest.Config{} }
func (m *apiSpyManager) GetScheme() *runtime.Scheme                     { return scheme }
func (m *apiSpyManager) GetClient() client.Client                       { return m.client }
func (m *apiSpyManager) GetAPIReader() client.Reader                    { return m.client }
func (m *apiSpyManager) GetCache() cache.Cache                             { return m.informers }
func (m *apiSpyManager) GetEventRecorder(string) recorder.EventRecorder    { return m.recorder }
func (m *apiSpyManager) Add(r manager.Runnable) error                      { m.added = append(m.added, r); return nil }

func TestSetupAPIServer(t *testing.T) {
	clk := clock.RealClock{}

	t.Run("registers the API server on every replica", func(t *testing.T) {
		restore := stubTokenReviewer(t)
		defer restore()

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		mgr := newAPISpyManager()
		ratesDir := t.TempDir()
		bus, cleanup, err := setupAPIServer(ctx, mgr, Options{
			EnableAPIServer:       true,
			APITrustedSANamespace: "hibernator-system",
			APITrustedSAName:      "hibernator-ui",
			APIBindAddress:        "127.0.0.1:0",
			CostRatesDir:          ratesDir,
		}, clk, logr.Discard())
		require.NoError(t, err)
		defer cleanup()

		require.Len(t, mgr.added, 1)
		apiSrv, ok := mgr.added[0].(*server.Server)
		require.True(t, ok, "the API server must be added directly, not wrapped; got %T", mgr.added[0])
		assert.False(t, apiSrv.NeedLeaderElection())

		// Readiness is gated on the API listener, not on /api/v1/healthz.
		check, ok := mgr.readyz["api-server"]
		require.True(t, ok, "api-server readyz check must be registered")
		assert.Error(t, check(nil), "pod must not be ready before the API listener binds")
		srvCtx, stopSrv := context.WithCancel(ctx)
		startErr := make(chan error, 1)
		go func() { startErr <- apiSrv.Start(srvCtx) }()
		require.Eventually(t, func() bool { return check(nil) == nil }, 2*time.Second, 5*time.Millisecond)
		stopSrv()
		require.NoError(t, <-startErr)
		assert.Error(t, check(nil), "readiness must drop once the listener closes")

		// Without Valkey the runner publisher must feed the API's bus in-process,
		// or live logs never reach SSE subscribers.
		require.IsType(t, &server.MemoryStreamBus{}, bus)
		sub, err := bus.SubscribeExecutionLogs(ctx, "team-a", "nightly", "exec-1")
		require.NoError(t, err)

		pub := initStreamingPublisher("", bus, logr.Discard())
		defer func() { assert.NoError(t, pub.Close()) }()
		pub.Publish(ctx, pubsub.ChannelForExecution("team-a", "nightly", "exec-1"), pubsub.Event{
			Type: pubsub.EventTypeLog, Namespace: "team-a", PlanName: "nightly", ExecutionID: "exec-1", Message: "hello",
		})
		select {
		case ev := <-sub:
			assert.Equal(t, "exec-1", ev.ExecutionId)
		case <-time.After(time.Second):
			t.Fatal("runner event did not reach the in-process API stream bus")
		}
	})

	t.Run("loads curated cost model from CostRatesDir and degrades cleanly when empty", func(t *testing.T) {
		origReviewer := newTokenReviewer
		newTokenReviewer = func(ctrl.Manager) (auth.TokenReviewer, error) {
			return stubAuthenticatedReviewer{}, nil
		}
		t.Cleanup(func() { newTokenReviewer = origReviewer })

		rbacCM := &corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{Namespace: "hibernator-system", Name: "hibernator-rbac-cm"},
			Data:       map[string]string{auth.ConfigMapPolicyCSVKey: "p, role:admin, *, *, */*, allow\ng, user:alice, role:admin"},
		}
		plan := &hibernatorv1alpha1.HibernatePlan{
			ObjectMeta: metav1.ObjectMeta{Namespace: "team-a", Name: "nightly"},
			Spec: hibernatorv1alpha1.HibernatePlanSpec{
				Schedule: hibernatorv1alpha1.Schedule{OffHours: []hibernatorv1alpha1.OffHourWindow{{Start: "20:00", End: "06:00", DaysOfWeek: []string{"MON"}}}},
				Targets:  []hibernatorv1alpha1.Target{{Name: "ec2", Type: "ec2", ConnectorRef: hibernatorv1alpha1.ConnectorRef{Kind: "CloudProvider", Name: "aws"}}},
			},
		}
		cp := &hibernatorv1alpha1.CloudProvider{
			ObjectMeta: metav1.ObjectMeta{Namespace: "team-a", Name: "aws"},
			Spec:       hibernatorv1alpha1.CloudProviderSpec{Type: hibernatorv1alpha1.CloudProviderAWS, AWS: &hibernatorv1alpha1.AWSConfig{Region: "us-east-1"}},
		}

		restoreCM := &corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{Namespace: "team-a", Name: "hibernator-restore-nightly"},
			Data: map[string]string{
				"ec2.json": `{"executor":"ec2","isLive":true,"state":{"i-1":{"instanceId":"i-1","wasRunning":true,"instanceType":"m6i.large"}}}`,
			},
		}

		// Case 1: valid pre-built cost model directory on disk.
		ratesDir := t.TempDir()
		require.NoError(t, os.MkdirAll(filepath.Join(ratesDir, "aws"), 0o755))
		manifestBytes, err := json.Marshal(cost.Manifest{
			SchemaVersion: cost.CostModelSchemaVersion,
			Version:       "2026-12-15",
			GeneratedAt:   "2026-12-15T12:00:00Z",
			Providers: map[string]cost.ProviderManifest{
				"aws": {Regions: []string{"us-east-1"}},
			},
		})
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(ratesDir, "manifest.json"), manifestBytes, 0o644))

		cardBytes, err := json.Marshal(cost.RateCard{
			SchemaVersion: cost.CostModelSchemaVersion,
			Provider:      "aws",
			Version:       "2026-12-15",
			Currency:      "USD",
			DefaultRegion: "us-east-1",
			Services: map[string]cost.ServiceRates{
				"ec2": {
					VariantDimensions: []string{"os"},
					VariantDefaults:   map[string]string{"os": "linux"},
					Variants: map[string]map[string]map[string]float64{
						"os=linux": {"us-east-1": {"m6i.large": 0.096}},
					},
				},
			},
			Source: &cost.RateCardSource{Entries: []cost.SourceEntry{
				{Offer: catalog.OfferEC2, URL: "https://pricing.example/ec2", Version: "e1", PublishedAt: "2026-12-15T00:00:00Z"},
			}},
		})
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(ratesDir, "aws", "us-east-1.json"), cardBytes, 0o644))

		newProjReq := func() *http.Request {
			r := httptest.NewRequest(http.MethodGet, "/api/v1/plans/team-a/nightly/cost-projection", nil)
			r.Header.Set("Authorization", "Bearer test-token")
			r.Header.Set(auth.HeaderUser, "user:alice")
			return r
		}

		mgr := newAPISpyManager()
		mgr.client = fakeclient.NewClientBuilder().WithScheme(scheme).WithObjects(rbacCM, plan, cp, restoreCM).Build()
		_, cleanup, err := setupAPIServer(context.Background(), mgr, Options{
			EnableAPIServer:       true,
			APITrustedSANamespace: "hibernator-system",
			APITrustedSAName:      "hibernator-ui",
			APIBindAddress:        "127.0.0.1:0",
			CostRatesDir:          ratesDir,
		}, clk, logr.Discard())
		require.NoError(t, err)
		defer cleanup()

		apiSrv := mgr.added[0].(*server.Server)
		rec := httptest.NewRecorder()
		apiSrv.Handler().ServeHTTP(rec, newProjReq())
		require.Equal(t, http.StatusOK, rec.Code)

		var proj v1.PlanCostProjection
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &proj))
		assert.Equal(t, []string{"us-east-1"}, proj.SupportedRegions)
		assert.Equal(t, "2026-12-15", proj.RateCardVersion)
		assert.Equal(t, 1, proj.EstimatedTargets)
		assert.Equal(t, 0.096, proj.HourlySavingsUSD)
		assert.Equal(t, v1.PricingDataStatusReady, proj.PricingData.Status)

		// Case 2: empty/missing directory starts cleanly and reports unavailable (not loading).
		emptyMgr := newAPISpyManager()
		emptyMgr.client = fakeclient.NewClientBuilder().WithScheme(scheme).WithObjects(rbacCM, plan, cp, restoreCM).Build()
		_, emptyCleanup, err := setupAPIServer(context.Background(), emptyMgr, Options{
			EnableAPIServer:       true,
			APITrustedSANamespace: "hibernator-system",
			APITrustedSAName:      "hibernator-ui",
			APIBindAddress:        "127.0.0.1:0",
			CostRatesDir:          filepath.Join(t.TempDir(), "missing"),
		}, clk, logr.Discard())
		require.NoError(t, err)
		defer emptyCleanup()

		emptySrv := emptyMgr.added[0].(*server.Server)
		emptyRec := httptest.NewRecorder()
		emptySrv.Handler().ServeHTTP(emptyRec, newProjReq())
		require.Equal(t, http.StatusOK, emptyRec.Code)

		var emptyProj v1.PlanCostProjection
		require.NoError(t, json.Unmarshal(emptyRec.Body.Bytes(), &emptyProj))
		assert.Empty(t, emptyProj.SupportedRegions)
		assert.Equal(t, 0, emptyProj.EstimatedTargets)
		assert.Equal(t, v1.PricingDataStatusUnavailable, emptyProj.PricingData.Status)
	})

	t.Run("a misconfigured trusted ServiceAccount refuses to start before registering anything", func(t *testing.T) {
		restore := stubTokenReviewer(t)
		defer restore()

		base := Options{EnableAPIServer: true, APIBindAddress: "127.0.0.1:0"}
		for name, tc := range map[string]struct {
			mutate func(*Options)
			want   string
		}{
			"no trusted SA":           {func(o *Options) {}, "trusted"},
			"trusted SA no name":      {func(o *Options) { o.APITrustedSANamespace = "ns" }, "trusted"},
			"trusted SA no namespace": {func(o *Options) { o.APITrustedSAName = "hibernator-ui" }, "trusted"},
			"invalid SA name": {func(o *Options) {
				o.APITrustedSANamespace = "ns"
				o.APITrustedSAName = "Bad Name"
			}, "not a valid"},
		} {
			opts := base
			tc.mutate(&opts)
			mgr := newAPISpyManager()
			_, _, err := setupAPIServer(context.Background(), mgr, opts, clk, logr.Discard())
			require.Error(t, err, name)
			assert.Contains(t, err.Error(), tc.want, name)
			assert.Empty(t, mgr.added, name)
		}
	})
}

type stubAuthenticatedReviewer struct{}

func (stubAuthenticatedReviewer) Create(_ context.Context, tr *authv1.TokenReview, _ metav1.CreateOptions) (*authv1.TokenReview, error) {
	out := tr.DeepCopy()
	out.Status = authv1.TokenReviewStatus{
		Authenticated: true,
		User:          authv1.UserInfo{Username: "system:serviceaccount:hibernator-system:hibernator-ui"},
		Audiences:     []string{auth.DefaultKubernetesAudience},
	}
	return out, nil
}

// stubTokenReviewer replaces the in-cluster TokenReview client with a fake clientset.
func stubTokenReviewer(t *testing.T) func() {
	t.Helper()
	orig := newTokenReviewer
	newTokenReviewer = func(ctrl.Manager) (auth.TokenReviewer, error) {
		return k8sfake.NewClientset().AuthenticationV1().TokenReviews(), nil
	}
	return func() { newTokenReviewer = orig }
}

type webhookSpyManager struct {
	ctrl.Manager
	webhookServerCalls int
}

func (m *webhookSpyManager) GetScheme() *runtime.Scheme { return scheme }
func (m *webhookSpyManager) GetClient() client.Client   { return nil }
func (m *webhookSpyManager) GetWebhookServer() webhook.Server {
	m.webhookServerCalls++
	return webhook.NewServer(webhook.Options{})
}

func TestSetupValidationWebhooksHonorsEnableFlag(t *testing.T) {
	disabled := &webhookSpyManager{}
	require.NoError(t, setupValidationWebhooks(disabled, false))
	// GetWebhookServer lazily adds a TLS server to the manager, so it must not even be touched.
	assert.Zero(t, disabled.webhookServerCalls)

	enabled := &webhookSpyManager{}
	require.NoError(t, setupValidationWebhooks(enabled, true))
	assert.Equal(t, 1, enabled.webhookServerCalls)
}

func TestRegisterFlagsDefaultsAndEnv(t *testing.T) {
	t.Run("flag defaults", func(t *testing.T) {
		fs := flag.NewFlagSet("test-defaults", flag.ContinueOnError)
		var opts Options
		var showVersion bool
		registerFlags(fs, &opts, &showVersion)
		require.NoError(t, fs.Parse(nil))

		assert.False(t, opts.EnableAPIServer)
		assert.Equal(t, ":8090", opts.APIBindAddress)
		assert.Equal(t, "hibernator-api", opts.APIAuthAudience)
		assert.Empty(t, opts.APITrustedSANamespace)
		assert.Empty(t, opts.APITrustedSAName)
		assert.True(t, opts.EnableWebhook)
		assert.Equal(t, defaultRBACConfigMapNamespace, opts.RBACConfigMapNamespace)
		assert.Equal(t, defaultRBACConfigMapName, opts.RBACConfigMapName)
		assert.Equal(t, time.Hour, opts.RunnerJobActiveDeadline)
		assert.Equal(t, 5*time.Minute, opts.RunnerPodStartupTimeout)
	})

	t.Run("env overrides", func(t *testing.T) {
		t.Setenv("ENABLE_API_SERVER", "true")
		t.Setenv("API_BIND_ADDRESS", ":9090")
		t.Setenv("RBAC_CONFIGMAP_NAMESPACE", "custom-ns")
		t.Setenv("RBAC_CONFIGMAP_NAME", "custom-rbac")
		t.Setenv("API_AUTH_AUDIENCE", "custom-aud")
		t.Setenv("API_TRUSTED_SA_NAMESPACE", "ui-ns")
		t.Setenv("API_TRUSTED_SA_NAME", "ui-sa")
		t.Setenv("RUNNER_JOB_ACTIVE_DEADLINE", "30m")
		t.Setenv("RUNNER_POD_STARTUP_TIMEOUT", "3m")

		fs := flag.NewFlagSet("test-env", flag.ContinueOnError)
		var opts Options
		var showVersion bool
		registerFlags(fs, &opts, &showVersion)
		require.NoError(t, fs.Parse(nil))

		assert.True(t, opts.EnableAPIServer)
		assert.Equal(t, ":9090", opts.APIBindAddress)
		assert.Equal(t, "custom-ns", opts.RBACConfigMapNamespace)
		assert.Equal(t, "custom-rbac", opts.RBACConfigMapName)
		assert.Equal(t, "custom-aud", opts.APIAuthAudience)
		assert.Equal(t, "ui-ns", opts.APITrustedSANamespace)
		assert.Equal(t, "ui-sa", opts.APITrustedSAName)
		assert.Equal(t, 30*time.Minute, opts.RunnerJobActiveDeadline)
		assert.Equal(t, 3*time.Minute, opts.RunnerPodStartupTimeout)
	})

	t.Run("runner timeout flags override env", func(t *testing.T) {
		t.Setenv("RUNNER_JOB_ACTIVE_DEADLINE", "30m")
		t.Setenv("RUNNER_POD_STARTUP_TIMEOUT", "3m")

		fs := flag.NewFlagSet("test-runner-flags", flag.ContinueOnError)
		var opts Options
		var showVersion bool
		registerFlags(fs, &opts, &showVersion)
		require.NoError(t, fs.Parse([]string{
			"--runner-job-active-deadline=45m",
			"--runner-pod-startup-timeout=2m",
		}))

		assert.Equal(t, 45*time.Minute, opts.RunnerJobActiveDeadline)
		assert.Equal(t, 2*time.Minute, opts.RunnerPodStartupTimeout)
	})

	t.Run("removed JWT flags are rejected", func(t *testing.T) {
		for _, flagName := range []string{"api-auth-mode", "api-jwt-secret", "api-jwt-public-key-file", "api-jwt-issuer", "api-jwt-audience", "api-revocation-fail-closed"} {
			fs := flag.NewFlagSet("test-removed", flag.ContinueOnError)
			fs.SetOutput(io.Discard)
			var opts Options
			var showVersion bool
			registerFlags(fs, &opts, &showVersion)
			assert.Error(t, fs.Parse([]string{"--" + flagName + "=x"}), flagName)
		}
	})

	t.Run("enable-api-server flag overrides env", func(t *testing.T) {
		t.Setenv("ENABLE_API_SERVER", "true")

		fs := flag.NewFlagSet("test-api-flag", flag.ContinueOnError)
		var opts Options
		var showVersion bool
		registerFlags(fs, &opts, &showVersion)
		require.NoError(t, fs.Parse([]string{"--enable-api-server=false"}))

		assert.False(t, opts.EnableAPIServer)
	})

	t.Run("VALKEY_ADDR is never exposed in flag usage and resolves after parsing", func(t *testing.T) {
		const secret = "valkey-env-s3cr3t!"
		t.Setenv("VALKEY_ADDR", "  valkeys://hibernator:"+secret+"@valkey:6379/0  ")

		var usageBuf bytes.Buffer
		fs := flag.NewFlagSet("test-valkey-env", flag.ContinueOnError)
		fs.SetOutput(&usageBuf)
		var opts Options
		var showVersion bool
		registerFlags(fs, &opts, &showVersion)

		fs.PrintDefaults()
		assert.NotContains(t, usageBuf.String(), secret, "flag defaults output must never leak VALKEY_ADDR credentials")

		usageBuf.Reset()
		assert.Error(t, fs.Parse([]string{"--unknown-flag-for-test"}))
		assert.NotContains(t, usageBuf.String(), secret, "invalid flag error output must never leak VALKEY_ADDR credentials")

		// Without --valkey-addr flag, resolveEnvFallbacks populates and trims VALKEY_ADDR.
		fs2 := flag.NewFlagSet("test-valkey-fallback", flag.ContinueOnError)
		var opts2 Options
		registerFlags(fs2, &opts2, &showVersion)
		require.NoError(t, fs2.Parse(nil))
		assert.Empty(t, opts2.ValkeyAddr, "flag default itself must remain empty before fallback resolution")
		resolveEnvFallbacks(&opts2)
		assert.Equal(t, "valkeys://hibernator:"+secret+"@valkey:6379/0", opts2.ValkeyAddr)

		// Explicit --valkey-addr flag overrides VALKEY_ADDR env var.
		fs3 := flag.NewFlagSet("test-valkey-override", flag.ContinueOnError)
		var opts3 Options
		registerFlags(fs3, &opts3, &showVersion)
		require.NoError(t, fs3.Parse([]string{"--valkey-addr=  valkey:6379  "}))
		resolveEnvFallbacks(&opts3)
		assert.Equal(t, "valkey:6379", opts3.ValkeyAddr)
	})
}

func TestApp_CostRatesFlagsDefaults(t *testing.T) {
	parse := func(t *testing.T, args ...string) Options {
		t.Helper()
		fs := flag.NewFlagSet("test-cost-rates", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		var opts Options
		var showVersion bool
		registerFlags(fs, &opts, &showVersion)
		require.NoError(t, fs.Parse(args))
		return opts
	}

	t.Run("defaults", func(t *testing.T) {
		opts := parse(t)

		assert.True(t, filepath.IsAbs(opts.CostRatesDir), "the default must not depend on the working directory: %s", opts.CostRatesDir)
		assert.Equal(t, "cost-rates", filepath.Base(opts.CostRatesDir))
		assert.Equal(t, "us-east-1", opts.CostDefaultRegion)
	})

	t.Run("env overrides", func(t *testing.T) {
		t.Setenv("COST_RATES_DIR", "/var/lib/hibernator/rates")

		opts := parse(t)

		assert.Equal(t, "/var/lib/hibernator/rates", opts.CostRatesDir)
	})

	t.Run("flags override env", func(t *testing.T) {
		t.Setenv("COST_RATES_DIR", "/var/lib/hibernator/rates")

		opts := parse(t, "--cost-rates-dir=/data/rates")

		assert.Equal(t, "/data/rates", opts.CostRatesDir)
	})

	t.Run("removed cost-rates-download flag is rejected", func(t *testing.T) {
		fs := flag.NewFlagSet("test-removed-cost-download", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		var opts Options
		var showVersion bool
		registerFlags(fs, &opts, &showVersion)
		assert.Error(t, fs.Parse([]string{"--cost-rates-download=false"}))
	})

	t.Run("an invalid default region degrades to the baseline instead of stopping startup", func(t *testing.T) {
		restore := stubTokenReviewer(t)
		defer restore()

		for _, region := range []string{"us east 1", "../etc", "US-EAST-1", "us-east"} {
			sink := &captureErrorSink{}
			mgr := newAPISpyManager()
			ratesDir := t.TempDir()
			_, cleanup, err := setupAPIServer(context.Background(), mgr, Options{
				EnableAPIServer:       true,
				APITrustedSANamespace: "hibernator-system",
				APITrustedSAName:      "hibernator-ui",
				APIBindAddress:        "127.0.0.1:0",
				CostDefaultRegion:     region,
				CostRatesDir:          ratesDir,
			}, clock.RealClock{}, logr.New(sink))
			require.NoError(t, err, "a bad pricing flag must not abort startup: %q", region)
			cleanup()

			require.Len(t, mgr.added, 1, "the API server is still registered: %q", region)
			assert.IsType(t, &server.Server{}, mgr.added[0])

			require.Len(t, sink.errors, 1, region)
			assert.Contains(t, sink.errors[0].Error(), "--cost-default-region")
			assert.Contains(t, sink.errors[0].Error(), region)
			assert.Contains(t, sink.messages[0], "us-east-1")
		}
	})

	t.Run("a valid default region is kept without a warning", func(t *testing.T) {
		sink := &captureErrorSink{}
		assert.Equal(t, "eu-west-1", resolveCostDefaultRegion(" eu-west-1 ", logr.New(sink)))
		assert.Equal(t, "us-east-1", resolveCostDefaultRegion("  ", logr.New(sink)))
		assert.Empty(t, sink.errors)
	})
}

func TestBuildManagerOptions(t *testing.T) {
	baseOpts := Options{
		MetricsAddr:             ":8080",
		ProbeAddr:               ":8081",
		EnableLeaderElection:    true,
		LeaderElectionNamespace: "hibernator-system",
		WebhookCertDir:          "/tmp/certs",
		EnableWebhook:           true,
	}

	mgrOpts := buildManagerOptions(baseOpts)
	assert.True(t, mgrOpts.LeaderElection)
	assert.Equal(t, "hibernator.ardikabs.com", mgrOpts.LeaderElectionID)
	assert.Equal(t, "hibernator-system", mgrOpts.LeaderElectionNamespace)
	assert.NotNil(t, mgrOpts.WebhookServer)
	assert.Equal(t, ":8080", mgrOpts.Metrics.BindAddress)
	assert.Equal(t, ":8081", mgrOpts.HealthProbeBindAddress)

	noWebhookOpts := baseOpts
	noWebhookOpts.EnableWebhook = false
	noWebhookMgrOpts := buildManagerOptions(noWebhookOpts)
	assert.Nil(t, noWebhookMgrOpts.WebhookServer)
	assert.True(t, noWebhookMgrOpts.LeaderElection)

	t.Run("sync period without per-object cache scoping", func(t *testing.T) {
		withSync := baseOpts
		withSync.SyncPeriod = 5 * time.Minute
		mgrOpts := buildManagerOptions(withSync)
		require.NotNil(t, mgrOpts.Cache.SyncPeriod)
		assert.Equal(t, 5*time.Minute, *mgrOpts.Cache.SyncPeriod)
		// The plan reconciler Owns ConfigMaps, so a scoped ConfigMap cache could
		// hide an unlabeled restore ConfigMap and turn Get into a failing Create.
		assert.Empty(t, mgrOpts.Cache.ByObject)
	})
}

func TestInitAPIBackends_GracefulFallbackWhenValkeyUnreachable(t *testing.T) {
	t.Run("empty and whitespace addr falls back cleanly without error", func(t *testing.T) {
		for _, addr := range []string{"", "   \t\n  "} {
			sink := &captureErrorSink{}
			backends, cleanup := initAPIBackends(addr, logr.New(sink))
			cleanup()

			assert.IsType(t, server.NoopViewCache{}, backends.cache)
			assert.IsType(t, &server.MemoryStreamBus{}, backends.bus)
			assert.IsType(t, &server.MemoryActivityStore{}, backends.activity)
			assert.IsType(t, &audit.MemoryStore{}, backends.audit)
			assert.Empty(t, sink.errors)
		}
	})

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	closedAddr := ln.Addr().String()
	require.NoError(t, ln.Close())

	for _, tt := range []struct {
		name string
		addr string
	}{
		{name: "invalid URL scheme", addr: "http://127.0.0.1:6379"},
		{name: "unreachable loopback address", addr: closedAddr},
	} {
		t.Run(tt.name, func(t *testing.T) {
			sink := &captureErrorSink{}
			backends, cleanup := initAPIBackends(tt.addr, logr.New(sink))
			defer cleanup()

			assert.IsType(t, server.NoopViewCache{}, backends.cache)
			assert.IsType(t, &server.MemoryStreamBus{}, backends.bus)
			assert.IsType(t, &server.MemoryActivityStore{}, backends.activity)
			assert.IsType(t, &audit.MemoryStore{}, backends.audit)
			require.Len(t, sink.errors, 1)
			assert.Contains(t, sink.messages[0], "failed to initialize Valkey API backends")
		})
	}

	t.Run("redacts credentials from logs and errors on failure", func(t *testing.T) {
		const secret = "s3cr3t-passw0rd!"
		cases := []string{
			"valkey://hibernator:" + secret + "@" + closedAddr + "/0",
			"valkeys://:" + secret + "@" + closedAddr,
			"http://hibernator:" + secret + "@bad host:6379",
			"valkeys://hibernator:my/" + secret + "@valkey:6379/0",
			"valkeys://hibernator:my?" + secret + "@valkey:6379/0",
			"valkeys://hibernator:my#" + secret + "@valkey:6379/0",
			"valkeys://" + closedAddr + "/0?password=" + secret,
			"hibernator:" + secret + "@valkey:6379",
		}
		for _, raw := range cases {
			sink := &captureErrorSink{}
			_, cleanup := initAPIBackends(raw, logr.New(sink))
			cleanup()
			require.Len(t, sink.errors, 1, raw)
			assert.NotContains(t, sink.errors[0].Error(), secret, raw)
			for _, kv := range sink.kvs {
				for _, v := range kv {
					if s, ok := v.(string); ok {
						assert.NotContains(t, s, secret, raw)
					}
				}
			}

			pubSink := &captureErrorSink{}
			_ = initStreamingPublisher(raw, nil, logr.New(pubSink))
			require.Len(t, pubSink.errors, 1, raw)
			assert.NotContains(t, pubSink.errors[0].Error(), secret, raw)
			for _, kv := range pubSink.kvs {
				for _, v := range kv {
					if s, ok := v.(string); ok {
						assert.NotContains(t, s, secret, raw)
					}
				}
			}
		}
	})
}

func TestRedactValkeyAddr(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{in: "", want: ""},
		{in: "   ", want: ""},
		{in: "valkey.hibernator-system.svc:6379", want: "valkey.hibernator-system.svc:6379"},
		{in: "  valkey://valkey.hibernator-system.svc:6379/0  ", want: "valkey://valkey.hibernator-system.svc:6379/0"},
		{in: "valkey://hibernator:supersecret@valkey:6379/0", want: "valkey://hibernator:xxxxx@valkey:6379/0"},
		{in: "valkeys://:supersecret@valkey:6379", want: "valkeys://:xxxxx@valkey:6379"},
		{in: "valkey://hibernator:supersecret@bad host:6379", want: "valkey://xxxxx@bad host:6379"},
		{in: "valkeys://hibernator:my/secret@valkey:6379/0", want: "valkeys://xxxxx@valkey:6379/0"},
		{in: "valkeys://hibernator:my?secret@valkey:6379/0", want: "valkeys://xxxxx@valkey:6379/0"},
		{in: "valkeys://hibernator:my#secret@valkey:6379/0", want: "valkeys://xxxxx@valkey:6379/0"},
		{in: "valkeys://host:6379/0?password=mysecret", want: "valkeys://host:6379/0?password=xxxxx"},
		{in: "valkeys://host:6379/0?db=0&token=mysecret&auth=other", want: "valkeys://host:6379/0?db=0&token=xxxxx&auth=xxxxx"},
		{in: "valkeys://hibernator:s1@host:6379/0?password=s2", want: "valkeys://hibernator:xxxxx@host:6379/0?password=xxxxx"},
		{in: "hibernator:supersecret@valkey:6379", want: "xxxxx@valkey:6379"},
	}
	for _, tt := range tests {
		got := redactValkeyAddr(tt.in)
		assert.Equal(t, tt.want, got, tt.in)
		assert.NotContains(t, got, "secret", tt.in)
	}
}

func gatherAppMetricValue(t *testing.T, name string, wantLabels map[string]string) float64 {
	t.Helper()
	families, err := ctrlmetrics.Registry.Gather()
	require.NoError(t, err)
	for _, fam := range families {
		if fam.GetName() != name {
			continue
		}
		for _, m := range fam.GetMetric() {
			if len(wantLabels) > 0 {
				matched := 0
				for _, lp := range m.GetLabel() {
					if v, ok := wantLabels[lp.GetName()]; ok && v == lp.GetValue() {
						matched++
					}
				}
				if matched != len(wantLabels) {
					continue
				}
			}
			if c := m.GetCounter(); c != nil {
				return c.GetValue()
			}
			if g := m.GetGauge(); g != nil {
				return g.GetValue()
			}
		}
	}
	return 0
}

func TestLoadInitialRBACPolicy_EventsAndMetrics(t *testing.T) {
	t.Run("malformed ConfigMap emits Warning event and marks policy invalid", func(t *testing.T) {
		badCM := &corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{Namespace: "hibernator-system", Name: "hibernator-rbac-cm"},
			Data:       map[string]string{auth.ConfigMapPolicyCSVKey: "p, bad-rule"},
		}
		mgr := newAPISpyManager()
		mgr.client = fakeclient.NewClientBuilder().WithScheme(scheme).WithObjects(badCM).Build()

		enf, err := auth.NewEnforcer("", "")
		require.NoError(t, err)

		beforeErr := gatherAppMetricValue(t, "hibernator_api_rbac_reload_total", map[string]string{"result": "error"})
		loadInitialRBACPolicy(context.Background(), mgr, enf, "hibernator-system", "hibernator-rbac-cm", mgr.recorder, logr.Discard())

		assert.Equal(t, float64(0), gatherAppMetricValue(t, "hibernator_api_rbac_policy_valid", nil))
		assert.Equal(t, beforeErr+1, gatherAppMetricValue(t, "hibernator_api_rbac_reload_total", map[string]string{"result": "error"}))

		select {
		case ev := <-mgr.recorder.Events:
			assert.Contains(t, ev, "Warning RBACPolicyReloadFailed")
		case <-time.After(time.Second):
			t.Fatal("expected Warning RBACPolicyReloadFailed event")
		}
	})

	t.Run("valid ConfigMap loads cleanly and marks policy valid", func(t *testing.T) {
		goodCM := &corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{Namespace: "hibernator-system", Name: "hibernator-rbac-cm"},
			Data:       map[string]string{auth.ConfigMapPolicyCSVKey: "p, user:alice, plans, get, */*, allow"},
		}
		mgr := newAPISpyManager()
		mgr.client = fakeclient.NewClientBuilder().WithScheme(scheme).WithObjects(goodCM).Build()

		enf, err := auth.NewEnforcer("", "")
		require.NoError(t, err)

		beforeSuccess := gatherAppMetricValue(t, "hibernator_api_rbac_reload_total", map[string]string{"result": "success"})
		loadInitialRBACPolicy(context.Background(), mgr, enf, "hibernator-system", "hibernator-rbac-cm", mgr.recorder, logr.Discard())

		assert.True(t, enf.Enforce(&auth.Principal{Subject: "user:alice"}, auth.ResourcePlans, auth.ActionGet, "team-a/app"))
		assert.Equal(t, float64(1), gatherAppMetricValue(t, "hibernator_api_rbac_policy_valid", nil))
		assert.Equal(t, beforeSuccess+1, gatherAppMetricValue(t, "hibernator_api_rbac_reload_total", map[string]string{"result": "success"}))
		assert.Empty(t, mgr.recorder.Events)
	})

	t.Run("missing ConfigMap at startup marks empty policy valid", func(t *testing.T) {
		mgr := newAPISpyManager()
		mgr.client = fakeclient.NewClientBuilder().WithScheme(scheme).Build()

		enf, err := auth.NewEnforcer("", "")
		require.NoError(t, err)

		metrics.APIRBACPolicyValid.Set(0)
		loadInitialRBACPolicy(context.Background(), mgr, enf, "hibernator-system", "hibernator-rbac-cm", mgr.recorder, logr.Discard())

		assert.Equal(t, float64(1), gatherAppMetricValue(t, "hibernator_api_rbac_policy_valid", nil))
		assert.Empty(t, mgr.recorder.Events)
	})
}

func TestResolveControllerSAUsername(t *testing.T) {
	tokenDir := t.TempDir()
	tokenPath := filepath.Join(tokenDir, "token")
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256"}`))
	payload := base64.RawURLEncoding.EncodeToString([]byte(`{"sub":"system:serviceaccount:kube-ns:token-sa"}`))
	require.NoError(t, os.WriteFile(tokenPath, []byte(header+"."+payload+".sig"), 0o600))

	t.Run("explicit CLI override takes precedence", func(t *testing.T) {
		t.Setenv("CONTROLLER_SERVICE_ACCOUNT", "env-sa")
		got := resolveControllerSAUsername(Options{
			ControllerServiceAccountUsername: "system:serviceaccount:custom:override-sa",
			ControlPlaneNamespace:            "hibernator-system",
		}, tokenPath)
		assert.Equal(t, "system:serviceaccount:custom:override-sa", got)
	})

	t.Run("CONTROLLER_SERVICE_ACCOUNT env plus ControlPlaneNamespace", func(t *testing.T) {
		t.Setenv("CONTROLLER_SERVICE_ACCOUNT", "hibernator-controller")
		got := resolveControllerSAUsername(Options{
			ControlPlaneNamespace: "ops-ns",
		}, tokenPath)
		assert.Equal(t, "system:serviceaccount:ops-ns:hibernator-controller", got)
	})

	t.Run("falls back to unverified JWT sub claim from serviceaccount token", func(t *testing.T) {
		t.Setenv("CONTROLLER_SERVICE_ACCOUNT", "")
		got := resolveControllerSAUsername(Options{}, tokenPath)
		assert.Equal(t, "system:serviceaccount:kube-ns:token-sa", got)
	})

	t.Run("returns empty string when no source is available", func(t *testing.T) {
		t.Setenv("CONTROLLER_SERVICE_ACCOUNT", "")
		got := resolveControllerSAUsername(Options{}, filepath.Join(tokenDir, "missing"))
		assert.Empty(t, got)
	})
}

func TestSetupAPIServerWiresAuditAndDenialHook(t *testing.T) {
	origReviewer := newTokenReviewer
	newTokenReviewer = func(ctrl.Manager) (auth.TokenReviewer, error) {
		return stubAuthenticatedReviewer{}, nil
	}
	t.Cleanup(func() { newTokenReviewer = origReviewer })

	rbacCM := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Namespace: "hibernator-system", Name: "hibernator-rbac-cm"},
		Data: map[string]string{
			auth.ConfigMapPolicyCSVKey: "" +
				"p, role:readonly, statusboard, get, */*, allow\n" +
				"p, role:auditor, audit, get, */*, allow\n" +
				"g, user:reader, role:readonly\n" +
				"g, user:auditor, role:auditor\n",
		},
	}

	mgr := newAPISpyManager()
	mgr.client = fakeclient.NewClientBuilder().WithScheme(scheme).WithObjects(rbacCM).Build()

	_, auditStore, cleanup, err := setupAPIServerWithCost(
		context.Background(), mgr,
		Options{
			EnableAPIServer:       true,
			EnableWebhook:         true,
			APITrustedSANamespace: "hibernator-system",
			APITrustedSAName:      "hibernator-ui",
			APIBindAddress:        "127.0.0.1:0",
			CostRatesDir:          t.TempDir(),
		},
		clock.RealClock{}, cost.DefaultBaselineRegion, catalog.NewCatalog(cost.DefaultBaselineRegion), logr.Discard(),
	)
	require.NoError(t, err)
	defer cleanup()
	require.NotNil(t, auditStore)

	apiSrv := mgr.added[0].(*server.Server)

	// Readonly user probing /api/v1/audit gets 403 and records a denial into auditStore.
	denyReq := httptest.NewRequest(http.MethodGet, "/api/v1/audit", nil)
	denyReq.Header.Set("Authorization", "Bearer test-token")
	denyReq.Header.Set(auth.HeaderUser, "user:reader")
	denyRec := httptest.NewRecorder()
	apiSrv.Handler().ServeHTTP(denyRec, denyReq)
	require.Equal(t, http.StatusForbidden, denyRec.Code)

	// Auditor reads /api/v1/audit and sees the recorded denial + webhookCaptureEnabled=true.
	listReq := httptest.NewRequest(http.MethodGet, "/api/v1/audit", nil)
	listReq.Header.Set("Authorization", "Bearer test-token")
	listReq.Header.Set(auth.HeaderUser, "user:auditor")
	listRec := httptest.NewRecorder()
	apiSrv.Handler().ServeHTTP(listRec, listReq)
	require.Equal(t, http.StatusOK, listRec.Code)

	var resp v1.AuditListResponse
	require.NoError(t, json.Unmarshal(listRec.Body.Bytes(), &resp))
	assert.True(t, resp.Store.WebhookCaptureEnabled)
	assert.Equal(t, v1.AuditStoreMetaBackendMemory, resp.Store.Backend)
	require.Len(t, resp.Items, 1)
	assert.Equal(t, "audit.get", resp.Items[0].Action)
	assert.Equal(t, v1.AuditOutcomeDenied, resp.Items[0].Outcome)
	assert.Equal(t, "user:reader", resp.Items[0].Actor)
}
