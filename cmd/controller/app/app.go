/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package app

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
	_ "time/tzdata"

	"github.com/go-logr/logr"
	"github.com/valkey-io/valkey-go"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	"k8s.io/client-go/kubernetes"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/tools/events"
	"k8s.io/klog/v2"
	"k8s.io/utils/clock"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
	"sigs.k8s.io/controller-runtime/pkg/webhook"

	hibernatorv1alpha1 "github.com/ardikabs/hibernator/api/v1alpha1"
	"github.com/ardikabs/hibernator/internal/api/auth"
	"github.com/ardikabs/hibernator/internal/api/server"
	"github.com/ardikabs/hibernator/internal/audit"
	"github.com/ardikabs/hibernator/internal/cost"
	"github.com/ardikabs/hibernator/internal/cost/catalog"
	"github.com/ardikabs/hibernator/internal/jobresources"
	"github.com/ardikabs/hibernator/internal/metrics"
	"github.com/ardikabs/hibernator/internal/notification"
	"github.com/ardikabs/hibernator/internal/provider"
	"github.com/ardikabs/hibernator/internal/streaming"
	"github.com/ardikabs/hibernator/internal/streaming/pubsub"
	"github.com/ardikabs/hibernator/internal/validationwebhook"
	"github.com/ardikabs/hibernator/internal/version"
	"github.com/ardikabs/hibernator/internal/wellknown"
	"github.com/ardikabs/hibernator/pkg/envutil"
	"github.com/ardikabs/hibernator/pkg/httpclient"
)

const (
	defaultRBACConfigMapNamespace  = "hibernator-system"
	defaultRBACConfigMapName       = "hibernator-rbac-cm"
	defaultServiceAccountTokenPath = "/var/run/secrets/kubernetes.io/serviceaccount/token"
)

var (
	scheme   = runtime.NewScheme()
	setupLog = ctrl.Log.WithName("setup")
)

func init() {
	utilruntime.Must(clientgoscheme.AddToScheme(scheme))
	utilruntime.Must(hibernatorv1alpha1.AddToScheme(scheme))
}

// Options contains configuration for the controller app.
type Options struct {
	MetricsAddr             string
	ProbeAddr               string
	EnableLeaderElection    bool
	LeaderElectionNamespace string
	ControlPlaneEndpoint    string
	ControlPlaneNamespace   string
	RunnerImage             string
	RunnerServiceAccount    string
	JobResources            string
	RunnerJobActiveDeadline time.Duration
	RunnerPodStartupTimeout time.Duration
	GRPCServerAddr          string
	WebSocketServerAddr     string
	EnableStreaming         bool
	ValkeyAddr              string
	EnableWebhook           bool
	WebhookCertDir          string
	Workers                 int
	SyncPeriod              time.Duration
	ScheduleBufferDuration  string
	ConnectorResync         time.Duration
	ConnectorMaxProbes      int
	ConnectorProbeTimeout   time.Duration
	ConnectorProbeUnused    bool
	EnableAPIServer         bool
	APIBindAddress          string
	APIAuthAudience         string
	APITrustedSANamespace   string
	APITrustedSAName        string
	RBACConfigMapNamespace           string
	RBACConfigMapName                string
	ControllerServiceAccountUsername string
	CostDefaultRegion                string
	CostRatesDir                     string
}

// ParseFlags parses command-line flags and environment variables.
func ParseFlags() Options {
	var opts Options
	var showVersion bool

	zapOpts := registerFlags(flag.CommandLine, &opts, &showVersion)
	flag.Parse()
	resolveEnvFallbacks(&opts)

	// Check if version flag is set
	if showVersion {
		fmt.Println("hibernator-controller", version.GetVersion())
		os.Exit(0)
	}

	logger := zap.New(zap.UseFlagOptions(zapOpts))
	ctrl.SetLogger(logger)
	klog.SetLogger(logger)

	return opts
}

func registerFlags(fs *flag.FlagSet, opts *Options, showVersion *bool) *zap.Options {
	fs.BoolVar(showVersion, "version", false, "Print version and exit.")
	fs.StringVar(&opts.MetricsAddr, "metrics-bind-address", ":8080", "The address the metric endpoint binds to.")
	fs.StringVar(&opts.ProbeAddr, "health-probe-bind-address", ":8081", "The address the probe endpoint binds to.")
	fs.BoolVar(&opts.EnableLeaderElection, "leader-elect", envutil.GetBool("LEADER_ELECTION_ENABLED", true),
		"Enable leader election for controller manager. "+
			"Enabling this will ensure there is only one active controller manager.")
	fs.StringVar(&opts.LeaderElectionNamespace, "leader-election-namespace", envutil.GetString("LEADER_ELECTION_NAMESPACE", "hibernator-system"),
		"The namespace in which the leader election resource will be created.")
	fs.StringVar(&opts.RunnerImage, "runner-image", envutil.GetString("RUNNER_IMAGE", "ghcr.io/ardikabs/hibernator-runner:latest"),
		"The runner container image to use for execution jobs.")
	fs.StringVar(&opts.JobResources, "runner-job-resources", envutil.GetString("RUNNER_JOB_RESOURCES", ""),
		"JSON resource requirements for runner Jobs.")
	fs.DurationVar(&opts.RunnerJobActiveDeadline, "runner-job-active-deadline", envutil.GetDuration("RUNNER_JOB_ACTIVE_DEADLINE", wellknown.DefaultJobActiveDeadline),
		"Hard execution deadline (ActiveDeadlineSeconds) for HibernatePlan runner Jobs.")
	fs.DurationVar(&opts.RunnerPodStartupTimeout, "runner-pod-startup-timeout", envutil.GetDuration("RUNNER_POD_STARTUP_TIMEOUT", wellknown.DefaultPodStartupTimeout),
		"Maximum time a runner Job's Pod may remain unstarted (Pending/ContainerCreating/ImagePullBackOff) before failing.")
	fs.StringVar(&opts.RunnerServiceAccount, "runner-service-account", "hibernator-runner",
		"The ServiceAccount name used by runner pods.")
	fs.StringVar(&opts.ControlPlaneEndpoint, "control-plane-endpoint", envutil.GetString("CONTROL_PLANE_ENDPOINT", ""),
		"The endpoint for runner streaming callbacks.")
	fs.StringVar(&opts.ControlPlaneNamespace, "control-plane-namespace", envutil.GetString("CONTROL_PLANE_NAMESPACE", "hibernator-system"),
		"The namespace of the runner ServiceAccount.")
	fs.StringVar(&opts.GRPCServerAddr, "grpc-server-address", ":9444",
		"The address for the gRPC streaming server.")
	fs.StringVar(&opts.WebSocketServerAddr, "websocket-server-address", ":8082",
		"The address for the WebSocket streaming server.")
	fs.BoolVar(&opts.EnableStreaming, "enable-streaming", true,
		"Enable gRPC and WebSocket streaming servers for runner communication.")
	fs.StringVar(&opts.ValkeyAddr, "valkey-addr", "",
		"Optional Valkey address for streaming pub/sub event fan-out and API Server backends (falls back to VALKEY_ADDR env var).")
	fs.BoolVar(&opts.EnableWebhook, "enable-webhook", envutil.GetBool("ENABLE_WEBHOOK", true),
		"Serve the validating admission webhooks. Disable for local runs without serving certificates; "+
			"the cluster's webhook configuration keeps pointing at the in-cluster Service either way.")
	fs.StringVar(&opts.WebhookCertDir, "webhook-cert-dir", "/tmp/k8s-webhook-server/serving-certs",
		"The directory where webhook certificates are stored.")
	fs.IntVar(&opts.Workers, "workers", envutil.GetInt("WORKERS", 1),
		"The number of concurrent reconcile workers. Controls MaxConcurrentReconciles for controllers.")
	fs.DurationVar(&opts.SyncPeriod, "sync-period", envutil.GetDuration("SYNC_PERIOD", 10*time.Hour),
		"The minimum interval at which watched resources are reconciled. Default is 10 hours.")
	fs.StringVar(&opts.ScheduleBufferDuration, "schedule-buffer-duration", envutil.GetString("SCHEDULE_BUFFER_DURATION", "1m"),
		"The buffer duration added to schedule evaluation windows. Defaults to 1m (1-minute) buffer duration to allow full-day operation both for shutdown and wakeup.")
	fs.DurationVar(&opts.ConnectorResync, "connector-resync-interval", envutil.GetDuration("CONNECTOR_RESYNC_INTERVAL", 15*time.Minute),
		"The interval between probes of an unchanged CloudProvider or K8SCluster.")
	fs.IntVar(&opts.ConnectorMaxProbes, "connector-max-concurrent-probes", envutil.GetInt("CONNECTOR_MAX_CONCURRENT_PROBES", 5),
		"The maximum number of connector probe Jobs running at once.")
	fs.DurationVar(&opts.ConnectorProbeTimeout, "connector-probe-timeout", envutil.GetDuration("CONNECTOR_PROBE_TIMEOUT", 30*time.Second),
		"The timeout of a single connector probe.")
	fs.BoolVar(&opts.ConnectorProbeUnused, "connector-probe-unreferenced", envutil.GetBool("CONNECTOR_PROBE_UNREFERENCED", false),
		"Probe CloudProvider and K8SCluster connectors that no active HibernatePlan uses. By default they are skipped and report NotInUse.")
	fs.BoolVar(&opts.EnableAPIServer, "enable-api-server", envutil.GetBool("ENABLE_API_SERVER", false),
		"Serve the hibernator-api HTTP/SSE server for hibernator-ui on every replica, alongside the controller.")
	fs.StringVar(&opts.APIBindAddress, "api-bind-address", envutil.GetString("API_BIND_ADDRESS", ":8090"),
		"The address the hibernator-api HTTP server binds to.")
	fs.StringVar(&opts.APIAuthAudience, "api-auth-audience", envutil.GetString("API_AUTH_AUDIENCE", auth.DefaultKubernetesAudience),
		"Audience a ServiceAccount token must be issued for.")
	fs.StringVar(&opts.APITrustedSANamespace, "api-trusted-sa-namespace", envutil.GetString("API_TRUSTED_SA_NAMESPACE", ""),
		"Namespace of the hibernator-ui ServiceAccount allowed to act on behalf of end users (required with --enable-api-server).")
	fs.StringVar(&opts.APITrustedSAName, "api-trusted-sa-name", envutil.GetString("API_TRUSTED_SA_NAME", ""),
		"Name of the hibernator-ui ServiceAccount allowed to act on behalf of end users (required with --enable-api-server).")
	fs.StringVar(&opts.RBACConfigMapNamespace, "rbac-configmap-namespace", envutil.GetString("RBAC_CONFIGMAP_NAMESPACE", defaultRBACConfigMapNamespace),
		"Namespace of the Casbin RBAC policy ConfigMap.")
	fs.StringVar(&opts.RBACConfigMapName, "rbac-configmap-name", envutil.GetString("RBAC_CONFIGMAP_NAME", defaultRBACConfigMapName),
		"Name of the Casbin RBAC policy ConfigMap.")
	fs.StringVar(&opts.ControllerServiceAccountUsername, "controller-service-account-username", envutil.GetString("CONTROLLER_SERVICE_ACCOUNT_USERNAME", ""),
		"Optional Kubernetes ServiceAccount username (system:serviceaccount:<ns>:<sa>) of this controller excluded from webhook audit capture.")
	fs.StringVar(&opts.CostDefaultRegion, "cost-default-region", envutil.GetString("COST_DEFAULT_REGION", cost.DefaultBaselineRegion),
		"Default AWS region used for best-effort cost projections when a target's connector does not specify one.")
	fs.StringVar(&opts.CostRatesDir, "cost-rates-dir", envutil.GetString("COST_RATES_DIR", defaultCostRatesDir()),
		"Directory holding the curated pre-built cost model (manifest.json and per-region files under aws/<region>.json), "+
			"mounted from the hibernator-cost-model image volume or initContainer. "+
			"Defaults to a cost-rates directory next to the controller binary.")

	zapOpts := &zap.Options{
		Development: true,
	}
	zapOpts.BindFlags(fs)
	return zapOpts
}

// resolveEnvFallbacks populates sensitive options from environment variables
// after flag parsing so their values are never embedded in flag defaults or
// printed by --help / flag usage output.
func resolveEnvFallbacks(opts *Options) {
	if strings.TrimSpace(opts.ValkeyAddr) == "" {
		opts.ValkeyAddr = envutil.GetString("VALKEY_ADDR", "")
	}
	opts.ValkeyAddr = strings.TrimSpace(opts.ValkeyAddr)
}

// defaultCostRatesDir is the cost-rates directory next to the controller binary,
// where the container image puts it. The working directory is only the fallback
// because it is not stable across how the process is started.
func defaultCostRatesDir() string {
	exe, err := os.Executable()
	if err != nil {
		return "cost-rates"
	}
	return filepath.Join(filepath.Dir(exe), "cost-rates")
}

// Run starts the hibernator controller manager, optionally with hibernator-api.
func Run(opts Options) error {
	mgr, err := ctrl.NewManager(ctrl.GetConfigOrDie(), buildManagerOptions(opts))
	if err != nil {
		setupLog.Error(err, "unable to start manager")
		return err
	}

	if err := mgr.AddHealthzCheck("healthz", healthz.Ping); err != nil {
		setupLog.Error(err, "unable to set up health check")
		return err
	}
	if err := mgr.AddReadyzCheck("readyz", healthz.Ping); err != nil {
		setupLog.Error(err, "unable to set up ready check")
		return err
	}

	clk := clock.RealClock{}
	signalCtx := ctrl.SetupSignalHandler()

	// The only place the controller creates the HTTP client factory; every
	// consumer receives clients derived from it, so none can fall back to a
	// default client.
	httpClients := httpclient.NewFactory(ctrl.Log.WithName("http-client"), httpclient.Config{})

	// Load the curated pre-built cost model once so both the controller
	// (notification cost savings) and the API server (cost-projection endpoint)
	// share the same catalog without reading disk twice.
	costDefaultRegion, costCatalog, costProjector := initCostModel(opts, ctrl.Log.WithName("cost-model"))

	// The API server is set up before streaming so the runner publisher can
	// bridge onto the API's in-process bus when there is no Valkey.
	var apiBus server.StreamBus
	var auditStore audit.Store
	if opts.EnableAPIServer {
		bus, store, cleanup, err := setupAPIServerWithCost(signalCtx, mgr, opts, clk, costDefaultRegion, costCatalog, ctrl.Log.WithName("api-server"))
		if err != nil {
			setupLog.Error(err, "unable to initialize API server")
			return err
		}
		defer cleanup()
		apiBus = bus
		auditStore = store
	}

	var webhookOpts []validationwebhook.Option
	if opts.EnableWebhook && auditStore != nil {
		recorder := audit.NewAsyncRecorder(auditStore, ctrl.Log.WithName("audit-webhook"))
		defer func() {
			drainCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := recorder.Close(drainCtx); err != nil {
				setupLog.Error(err, "failed to drain webhook audit recorder on shutdown")
			}
		}()
		controllerSA := resolveControllerSAUsername(opts, defaultServiceAccountTokenPath)
		if controllerSA == "" {
			setupLog.Info("WARNING: controller ServiceAccount username could not be resolved; webhook audit deduplication against controller writes is inactive",
				"hint", "set --controller-service-account-username or CONTROLLER_SERVICE_ACCOUNT")
		}
		webhookOpts = append(webhookOpts, validationwebhook.WithAuditRecorder(recorder, controllerSA))
	}

	if err := setupControllerComponents(mgr, opts, clk, httpClients, costProjector, webhookOpts...); err != nil {
		return err
	}

	if opts.EnableStreaming {
		pub := initStreamingPublisher(opts.ValkeyAddr, apiBus, setupLog)
		defer func() {
			if err := pub.Close(); err != nil {
				setupLog.Error(err, "failed to close streaming publisher")
			}
		}()

		if err := streaming.SetupStreamingServerWithManager(mgr, streaming.Options{
			GRPCAddr:                      opts.GRPCServerAddr,
			WebSocketAddr:                 opts.WebSocketServerAddr,
			Clock:                         clk,
			RunnerServiceAccount:          opts.RunnerServiceAccount,
			RunnerServiceAccountNamespace: opts.ControlPlaneNamespace,
			Publisher:                     pub,
		}); err != nil {
			setupLog.Error(err, "unable to initialize streaming servers")
			return err
		}
	}

	setupLog.Info("starting manager", "apiServerEnabled", opts.EnableAPIServer, "streamingEnabled", opts.EnableStreaming)
	if err := mgr.Start(signalCtx); err != nil {
		setupLog.Error(err, "problem running manager")
		return err
	}

	return nil
}

func buildManagerOptions(opts Options) ctrl.Options {
	mgrOpts := ctrl.Options{
		Scheme: scheme,
		Logger: ctrl.Log.WithName("controller-runtime"),
		Metrics: metricsserver.Options{
			BindAddress: opts.MetricsAddr,
		},
		HealthProbeBindAddress: opts.ProbeAddr,
	}
	if opts.SyncPeriod > 0 {
		syncPeriod := opts.SyncPeriod
		mgrOpts.Cache = cache.Options{
			SyncPeriod: &syncPeriod,
		}
	}

	mgrOpts.LeaderElection = opts.EnableLeaderElection
	mgrOpts.LeaderElectionID = "hibernator.ardikabs.com"
	mgrOpts.LeaderElectionNamespace = opts.LeaderElectionNamespace
	if opts.EnableWebhook {
		mgrOpts.WebhookServer = webhook.NewServer(webhook.Options{
			Port:    9443,
			CertDir: opts.WebhookCertDir,
		})
	}
	return mgrOpts
}

// rbacConfigMapRef resolves the Casbin policy ConfigMap location, falling back
// to the chart defaults when the flags are blank.
func rbacConfigMapRef(opts Options) (namespace, name string) {
	namespace = strings.TrimSpace(opts.RBACConfigMapNamespace)
	if namespace == "" {
		namespace = defaultRBACConfigMapNamespace
	}
	name = strings.TrimSpace(opts.RBACConfigMapName)
	if name == "" {
		name = defaultRBACConfigMapName
	}
	return namespace, name
}

func setupControllerComponents(mgr ctrl.Manager, opts Options, clk clock.Clock, httpClients *httpclient.Factory, costProjector *cost.Projector, webhookOpts ...validationwebhook.Option) error {
	jobResources := loadJobResources(opts.JobResources, setupLog)

	setupLog.Info("setting up providers")
	if err := provider.Setup(mgr, clk, provider.ProviderOptions{
		Logger:                 ctrl.Log.WithName("provider"),
		Workers:                opts.Workers,
		ScheduleBufferDuration: opts.ScheduleBufferDuration,
		ControlPlaneEndpoint:   opts.ControlPlaneEndpoint,
		RunnerImage:            opts.RunnerImage,
		RunnerServiceAccount:   opts.RunnerServiceAccount,
		JobResources:           jobResources,
		JobActiveDeadline:      opts.RunnerJobActiveDeadline,
		PodStartupTimeout:      opts.RunnerPodStartupTimeout,
		NotificationOptions: []notification.Option{
			notification.WithHTTPClientFactory(httpClients),
		},
		CostProjector: costProjector,
		Probe: provider.ProbeOptions{
			Resync:        opts.ConnectorResync,
			MaxConcurrent: opts.ConnectorMaxProbes,
			Timeout:       opts.ConnectorProbeTimeout,
			Unreferenced:  opts.ConnectorProbeUnused,
		},
	}); err != nil {
		return err
	}

	if err := setupValidationWebhooks(mgr, opts.EnableWebhook, webhookOpts...); err != nil {
		setupLog.Error(err, "unable to setup webhooks")
		return err
	}

	return nil
}

// setupValidationWebhooks registers the admission webhooks unless disabled.
// Skipping registration matters on its own: mgr.GetWebhookServer lazily adds a
// default TLS server that fails the whole manager when no certificates exist.
func setupValidationWebhooks(mgr ctrl.Manager, enabled bool, opts ...validationwebhook.Option) error {
	if !enabled {
		setupLog.Info("validating admission webhooks disabled")
		return nil
	}
	return validationwebhook.SetupWithManager(mgr, ctrl.Log.WithName("validationwebhook"), opts...)
}

// resolveControllerSAUsername determines the controller's own Kubernetes
// ServiceAccount username (system:serviceaccount:<ns>:<sa>) so the validating
// admission webhook can exclude internal reconciler and hibernator-api writes.
func resolveControllerSAUsername(opts Options, tokenPath string) string {
	if override := strings.TrimSpace(opts.ControllerServiceAccountUsername); override != "" {
		return override
	}
	if sa := strings.TrimSpace(os.Getenv("CONTROLLER_SERVICE_ACCOUNT")); sa != "" {
		ns := strings.TrimSpace(opts.ControlPlaneNamespace)
		if ns == "" {
			ns = defaultRBACConfigMapNamespace
		}
		return fmt.Sprintf("system:serviceaccount:%s:%s", ns, sa)
	}
	return parseServiceAccountTokenSubject(tokenPath)
}

func parseServiceAccountTokenSubject(tokenPath string) string {
	if strings.TrimSpace(tokenPath) == "" {
		return ""
	}
	raw, err := os.ReadFile(tokenPath)
	if err != nil {
		return ""
	}
	parts := strings.Split(strings.TrimSpace(string(raw)), ".")
	if len(parts) < 2 {
		return ""
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return ""
	}
	var claims struct {
		Sub string `json:"sub"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil {
		return ""
	}
	return strings.TrimSpace(claims.Sub)
}

type apiBackends struct {
	cache    server.ViewCache
	bus      server.StreamBus
	activity server.ActivityStore
	audit    audit.Store
}

// newTokenReviewer builds the client that validates ServiceAccount tokens. It is a variable so
// tests can substitute a fake clientset for the in-cluster one.
var newTokenReviewer = func(mgr ctrl.Manager) (auth.TokenReviewer, error) {
	cs, err := kubernetes.NewForConfig(mgr.GetConfig())
	if err != nil {
		return nil, err
	}
	return cs.AuthenticationV1().TokenReviews(), nil
}

// buildAPIAuthenticator configures TokenReview authentication. It fails closed: without a trusted
// UI ServiceAccount the server would have no way to name end users, so it refuses to start.
func buildAPIAuthenticator(mgr ctrl.Manager, opts Options, clk clock.Clock, log logr.Logger) (auth.Authenticator, error) {
	reviewer, err := newTokenReviewer(mgr)
	if err != nil {
		return nil, fmt.Errorf("create TokenReview client: %w", err)
	}
	authenticator, err := auth.NewKubernetesAuthenticator(auth.KubernetesAuthConfig{
		Reviewer:              reviewer,
		Audience:              opts.APIAuthAudience,
		TrustedNamespace:      strings.TrimSpace(opts.APITrustedSANamespace),
		TrustedServiceAccount: strings.TrimSpace(opts.APITrustedSAName),
		Clock:                 clk,
		Logger:                log.WithName("kubernetes-auth"),
	})
	if err != nil {
		return nil, fmt.Errorf("configure API authentication: %w", err)
	}
	return authenticator, nil
}

// initCostModel resolves the default pricing region, loads the curated pre-built
// cost model from local disk once, and constructs the shared Projector. Any region
// absent from disk reports StatusUnavailable cleanly.
func initCostModel(opts Options, log logr.Logger) (string, *catalog.Catalog, *cost.Projector) {
	costDefaultRegion := resolveCostDefaultRegion(opts.CostDefaultRegion, log)
	costCatalog := catalog.NewCatalog(costDefaultRegion)
	costCatalog.LoadFromStore(catalog.Store{Dir: opts.CostRatesDir}, log)
	costProjector := cost.NewProjector(costCatalog, cost.DefaultExecutorRegistry())
	return costDefaultRegion, costCatalog, costProjector
}

// setupAPIServer registers hibernator-api with mgr and returns its stream bus
// so the runner streaming publisher can bridge events onto it.
func setupAPIServer(ctx context.Context, mgr ctrl.Manager, opts Options, clk clock.Clock, log logr.Logger) (server.StreamBus, func(), error) {
	costDefaultRegion, costCatalog, _ := initCostModel(opts, log.WithName("cost-model"))
	bus, _, cleanup, err := setupAPIServerWithCost(ctx, mgr, opts, clk, costDefaultRegion, costCatalog, log)
	return bus, cleanup, err
}

func setupAPIServerWithCost(ctx context.Context, mgr ctrl.Manager, opts Options, clk clock.Clock, costDefaultRegion string, costCatalog *catalog.Catalog, log logr.Logger) (server.StreamBus, audit.Store, func(), error) {
	authenticator, err := buildAPIAuthenticator(mgr, opts, clk, log)
	if err != nil {
		return nil, nil, nil, err
	}

	enforcer, err := auth.NewEnforcer("", "")
	if err != nil {
		return nil, nil, nil, fmt.Errorf("create Casbin enforcer: %w", err)
	}

	rbacNS, rbacName := rbacConfigMapRef(opts)
	loadInitialRBACPolicy(ctx, mgr, enforcer, rbacNS, rbacName, mgr.GetEventRecorder("hibernator-api"), log)

	backends, cleanup := initAPIBackends(opts.ValkeyAddr, log.WithName("backends"))

	authMW, err := auth.NewMiddleware(auth.MiddlewareConfig{
		Authenticator: authenticator,
		Enforcer:      enforcer,
		Logger:        log.WithName("auth"),
		OnAuthzDenied: server.NewAuditDenialRecorder(backends.audit, clk, log.WithName("audit")),
	})
	if err != nil {
		cleanup()
		return nil, nil, nil, fmt.Errorf("create auth middleware: %w", err)
	}

	apiSrv, err := server.New(server.Config{
		BindAddr:              opts.APIBindAddress,
		Client:                mgr.GetClient(),
		APIReader:             mgr.GetAPIReader(),
		Auth:                  authMW,
		Enforcer:              enforcer,
		Cache:                 backends.cache,
		Bus:                   backends.bus,
		Activity:              backends.activity,
		Audit:                 backends.audit,
		WebhookCaptureEnabled: opts.EnableWebhook,
		Clock:                 clk,
		Logger:                log.WithName("http"),
		ValkeyConfigured:      strings.TrimSpace(opts.ValkeyAddr) != "",
		CostPricer:            costCatalog,
		CostDefaultRegion:     costDefaultRegion,
	})
	if err != nil {
		cleanup()
		return nil, nil, nil, fmt.Errorf("create API server: %w", err)
	}

	if err := server.SetupInformerWatchers(ctx, mgr, backends.cache, backends.bus, backends.activity, enforcer, rbacNS, rbacName, log.WithName("watch")); err != nil {
		cleanup()
		return nil, nil, nil, fmt.Errorf("setup API informer watchers: %w", err)
	}

	// Start only fails on a listener bind error, which is a misconfiguration, so
	// it stops the process like any other runnable instead of being retried (D9).
	if err := mgr.Add(apiSrv); err != nil {
		cleanup()
		return nil, nil, nil, fmt.Errorf("register API server with manager: %w", err)
	}
	// The API Service selects controller pods, so readiness must wait for the
	// API listener; otherwise rollouts route UI traffic to an unbound port.
	if err := mgr.AddReadyzCheck("api-server", apiSrv.ReadyCheck); err != nil {
		cleanup()
		return nil, nil, nil, fmt.Errorf("register API server readiness check: %w", err)
	}

	return backends.bus, backends.audit, cleanup, nil
}

// resolveCostDefaultRegion applies the flag's default and replaces a value that
// could not be used in a download URL or a file path with the baseline region.
// Pricing is optional and best effort, so a typo in this flag must degrade cost
// projections to the baseline region rather than stop the controller, which also
// runs scheduling. The catalog does not validate its default region itself.
func resolveCostDefaultRegion(region string, log logr.Logger) string {
	region = strings.TrimSpace(region)
	if region == "" {
		return cost.DefaultBaselineRegion
	}
	if !catalog.ValidRegion(region) {
		log.Error(fmt.Errorf("invalid --cost-default-region %q: expected an AWS region such as %s", region, cost.DefaultBaselineRegion),
			"invalid --cost-default-region; using "+cost.DefaultBaselineRegion+" instead, cost projections are served for that region",
			"flag", "--cost-default-region", "value", region, "fallback", cost.DefaultBaselineRegion)
		return cost.DefaultBaselineRegion
	}
	return region
}

func loadInitialRBACPolicy(ctx context.Context, mgr ctrl.Manager, enforcer *auth.Enforcer, namespace, name string, recorder events.EventRecorder, log logr.Logger) {
	readCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	var cm corev1.ConfigMap
	if err := mgr.GetAPIReader().Get(readCtx, types.NamespacedName{Namespace: namespace, Name: name}, &cm); err != nil {
		if apierrors.IsNotFound(err) {
			// An absent ConfigMap means an empty policy, which is valid (matching deletion in watch.go).
			metrics.APIRBACPolicyValid.Set(1)
			log.Info("RBAC ConfigMap not found at startup; continuing with empty policy until created", "namespace", namespace, "name", name)
			return
		}
		metrics.APIRBACPolicyValid.Set(0)
		metrics.APIRBACReloadTotal.WithLabelValues("error").Inc()
		log.Error(err, "failed to read initial RBAC ConfigMap; continuing with empty policy until synced", "namespace", namespace, "name", name)
		return
	}

	if err := enforcer.LoadFromConfigMap(&cm); err != nil {
		metrics.APIRBACPolicyValid.Set(0)
		metrics.APIRBACReloadTotal.WithLabelValues("error").Inc()
		if recorder != nil {
			recorder.Eventf(&cm, nil, corev1.EventTypeWarning, "RBACPolicyReloadFailed", "ReloadRBACPolicy",
				"failed to load Casbin RBAC policy; keeping previous policy: %v", err)
		}
		log.Error(err, "failed to load initial Casbin RBAC policy from ConfigMap", "namespace", namespace, "name", name)
		return
	}
	metrics.APIRBACPolicyValid.Set(1)
	metrics.APIRBACReloadTotal.WithLabelValues("success").Inc()
	log.Info("loaded initial Casbin RBAC policy from ConfigMap", "namespace", namespace, "name", name)
}

func initAPIBackends(addr string, log logr.Logger) (apiBackends, func()) {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return fallbackAPIBackends()
	}

	safeAddr := redactValkeyAddr(addr)

	client, err := newValkeyClient(addr)
	if err != nil {
		log.Error(err, "failed to initialize Valkey API backends; falling back to in-memory/no-op backends", "valkeyAddr", safeAddr)
		return fallbackAPIBackends()
	}

	viewCache, err := server.NewValkeyViewCache(client)
	if err != nil {
		client.Close()
		log.Error(err, "failed to initialize Valkey view cache; falling back to in-memory/no-op backends", "valkeyAddr", safeAddr)
		return fallbackAPIBackends()
	}

	streamBus, err := server.NewValkeyStreamBus(client, log.WithName("streambus"))
	if err != nil {
		_ = viewCache.Close()
		client.Close()
		log.Error(err, "failed to initialize Valkey stream bus; falling back to in-memory/no-op backends", "valkeyAddr", safeAddr)
		return fallbackAPIBackends()
	}

	activityStore, err := server.NewValkeyActivityStore(client)
	if err != nil {
		_ = streamBus.Close()
		_ = viewCache.Close()
		client.Close()
		log.Error(err, "failed to initialize Valkey activity store; falling back to in-memory/no-op backends", "valkeyAddr", safeAddr)
		return fallbackAPIBackends()
	}

	auditStore, err := audit.NewValkeyStore(client)
	if err != nil {
		_ = activityStore.Close()
		_ = streamBus.Close()
		_ = viewCache.Close()
		client.Close()
		log.Error(err, "failed to initialize Valkey audit store; falling back to in-memory/no-op backends", "valkeyAddr", safeAddr)
		return fallbackAPIBackends()
	}

	log.Info("initialized Valkey API backends", "valkeyAddr", safeAddr)
	return apiBackends{
			cache:    viewCache,
			bus:      streamBus,
			activity: activityStore,
			audit:    auditStore,
		}, func() {
			if err := auditStore.Close(); err != nil {
				log.Error(err, "failed to close API audit store")
			}
			if err := activityStore.Close(); err != nil {
				log.Error(err, "failed to close API activity store")
			}
			if err := streamBus.Close(); err != nil {
				log.Error(err, "failed to close API stream bus")
			}
			if err := viewCache.Close(); err != nil {
				log.Error(err, "failed to close API view cache")
			}
			client.Close()
		}
}

func newValkeyClient(addr string) (valkey.Client, error) {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return nil, fmt.Errorf("valkey address must not be empty")
	}
	if !strings.Contains(addr, "://") && strings.Contains(addr, "@") {
		return nil, fmt.Errorf("invalid valkey address: include a scheme such as valkey:// or valkeys:// when supplying credentials")
	}
	var clientOpt valkey.ClientOption
	if strings.Contains(addr, "://") {
		var err error
		clientOpt, err = valkey.ParseURL(addr)
		if err != nil {
			return nil, fmt.Errorf("invalid valkey URL %q", redactValkeyAddr(addr))
		}
	} else {
		clientOpt = valkey.ClientOption{
			InitAddress: []string{addr},
		}
	}
	clientOpt.DisableCache = true
	return valkey.NewClient(clientOpt)
}

// redactValkeyAddr masks credentials in a Valkey URL or host string before logging.
func redactValkeyAddr(addr string) string {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return ""
	}
	if schemeIdx := strings.Index(addr, "://"); schemeIdx >= 0 {
		rest := addr[schemeIdx+3:]
		if u, err := url.Parse(addr); err == nil && u.Host != "" && (u.User != nil || !strings.Contains(rest, "@")) {
			if u.RawQuery != "" {
				u.RawQuery = scrubSensitiveQuery(u.RawQuery)
			}
			return u.Redacted()
		}
		if atIdx := strings.LastIndex(rest, "@"); atIdx >= 0 {
			return addr[:schemeIdx+3] + "xxxxx@" + scrubTailQuery(rest[atIdx+1:])
		}
		return addr[:schemeIdx+3] + scrubTailQuery(rest)
	}
	if atIdx := strings.LastIndex(addr, "@"); atIdx >= 0 {
		return "xxxxx@" + scrubTailQuery(addr[atIdx+1:])
	}
	return scrubTailQuery(addr)
}

func scrubTailQuery(tail string) string {
	beforeFrag, frag, hasFrag := strings.Cut(tail, "#")
	pathPart, rawQuery, hasQuery := strings.Cut(beforeFrag, "?")
	if !hasQuery {
		return tail
	}
	res := pathPart + "?" + scrubSensitiveQuery(rawQuery)
	if hasFrag {
		res += "#" + frag
	}
	return res
}

func scrubSensitiveQuery(rawQuery string) string {
	if rawQuery == "" {
		return ""
	}
	parts := strings.Split(rawQuery, "&")
	for i, part := range parts {
		k, _, hasEq := strings.Cut(part, "=")
		if !hasEq {
			continue
		}
		decodedKey, err := url.QueryUnescape(k)
		if err != nil {
			decodedKey = k
		}
		if isSensitiveQueryKey(strings.ToLower(decodedKey)) {
			parts[i] = k + "=xxxxx"
		}
	}
	return strings.Join(parts, "&")
}

func isSensitiveQueryKey(lowerKey string) bool {
	return strings.Contains(lowerKey, "pass") ||
		strings.Contains(lowerKey, "pwd") ||
		strings.Contains(lowerKey, "auth") ||
		strings.Contains(lowerKey, "token") ||
		strings.Contains(lowerKey, "secret")
}

func fallbackAPIBackends() (apiBackends, func()) {
	bus := server.NewMemoryStreamBus()
	activity := server.NewMemoryActivityStore(0)
	auditStore := audit.NewMemoryStore(0)
	return apiBackends{
			cache:    server.NoopViewCache{},
			bus:      bus,
			activity: activity,
			audit:    auditStore,
		}, func() {
			_ = auditStore.Close()
			_ = activity.Close()
			_ = bus.Close()
		}
}

func loadJobResources(raw string, log logr.Logger) jobresources.Profiles {
	profiles, err := jobresources.Parse(raw)
	if err != nil {
		log.Error(err, "invalid RUNNER_JOB_RESOURCES; using built-in defaults")
		return jobresources.DefaultProfiles()
	}
	return profiles
}

// initStreamingPublisher picks where runner events go. localBus is the API
// server's bus when --enable-api-server is set and nil otherwise.
func initStreamingPublisher(addr string, localBus server.StreamBus, log logr.Logger) pubsub.Publisher {
	addr = strings.TrimSpace(addr)
	// An in-memory API bus means the API side runs without Valkey (unset, or it
	// fell back after a failed connect). Its subscribers only listen in-process,
	// so publishing to Valkey would lose every event even if Valkey is now up.
	if addr == "" || isMemoryBus(localBus) {
		return localPublisher(localBus, log)
	}

	safeAddr := redactValkeyAddr(addr)
	pub, err := pubsub.NewValkeyPublisher(addr, log.WithName("pubsub"))
	if err != nil {
		log.Error(err, "failed to initialize Valkey streaming publisher; falling back to in-process delivery", "valkeyAddr", safeAddr)
		return localPublisher(localBus, log)
	}

	log.Info("initialized Valkey streaming publisher", "valkeyAddr", safeAddr)
	return pub
}

// localPublisher bridges onto an in-memory API bus, which only exists when the
// API server shares this process and has no Valkey. A Valkey-backed API bus is
// left alone: its subscribers listen on Valkey, not in-process.
func localPublisher(localBus server.StreamBus, log logr.Logger) pubsub.Publisher {
	if memBus, ok := localBus.(*server.MemoryStreamBus); ok {
		log.Info("streaming runner events to the in-process hibernator-api stream bus")
		return server.NewMemoryBusPublisher(memBus)
	}
	return pubsub.NoopPublisher{}
}

func isMemoryBus(bus server.StreamBus) bool {
	_, ok := bus.(*server.MemoryStreamBus)
	return ok
}
