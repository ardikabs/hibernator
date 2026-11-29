/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package app

import (
	"flag"
	"fmt"
	"os"
	"time"
	_ "time/tzdata"

	"github.com/go-logr/logr"
	"k8s.io/apimachinery/pkg/runtime"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/klog/v2"
	"k8s.io/utils/clock"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
	"sigs.k8s.io/controller-runtime/pkg/webhook"

	hibernatorv1alpha1 "github.com/ardikabs/hibernator/api/v1alpha1"
	"github.com/ardikabs/hibernator/internal/jobresources"
	"github.com/ardikabs/hibernator/internal/provider"
	"github.com/ardikabs/hibernator/internal/streaming"
	"github.com/ardikabs/hibernator/internal/validationwebhook"
	"github.com/ardikabs/hibernator/internal/version"
	"github.com/ardikabs/hibernator/pkg/envutil"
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
	GRPCServerAddr          string
	WebSocketServerAddr     string
	EnableStreaming         bool
	WebhookCertDir          string
	Workers                 int
	SyncPeriod              time.Duration
	ScheduleBufferDuration  string
	ConnectorResync         time.Duration
	ConnectorMaxProbes      int
	ConnectorProbeTimeout   time.Duration
	ConnectorProbeUnused    bool
}

// ParseFlags parses command-line flags and environment variables.
func ParseFlags() Options {
	var opts Options
	var showVersion bool

	flag.BoolVar(&showVersion, "version", false, "Print version and exit.")
	flag.StringVar(&opts.MetricsAddr, "metrics-bind-address", ":8080", "The address the metric endpoint binds to.")
	flag.StringVar(&opts.ProbeAddr, "health-probe-bind-address", ":8081", "The address the probe endpoint binds to.")
	flag.BoolVar(&opts.EnableLeaderElection, "leader-elect", envutil.GetBool("LEADER_ELECTION_ENABLED", true),
		"Enable leader election for controller manager. "+
			"Enabling this will ensure there is only one active controller manager.")
	flag.StringVar(&opts.LeaderElectionNamespace, "leader-election-namespace", envutil.GetString("LEADER_ELECTION_NAMESPACE", "hibernator-system"),
		"The namespace in which the leader election resource will be created.")
	flag.StringVar(&opts.RunnerImage, "runner-image", envutil.GetString("RUNNER_IMAGE", "ghcr.io/ardikabs/hibernator-runner:latest"),
		"The runner container image to use for execution jobs.")
	flag.StringVar(&opts.JobResources, "runner-job-resources", envutil.GetString("RUNNER_JOB_RESOURCES", ""),
		"JSON resource requirements for runner Jobs.")
	flag.StringVar(&opts.RunnerServiceAccount, "runner-service-account", "hibernator-runner",
		"The ServiceAccount name used by runner pods.")
	flag.StringVar(&opts.ControlPlaneEndpoint, "control-plane-endpoint", envutil.GetString("CONTROL_PLANE_ENDPOINT", ""),
		"The endpoint for runner streaming callbacks.")
	flag.StringVar(&opts.ControlPlaneNamespace, "control-plane-namespace", envutil.GetString("CONTROL_PLANE_NAMESPACE", "hibernator-system"),
		"The namespace of the runner ServiceAccount.")
	flag.StringVar(&opts.GRPCServerAddr, "grpc-server-address", ":9444",
		"The address for the gRPC streaming server.")
	flag.StringVar(&opts.WebSocketServerAddr, "websocket-server-address", ":8082",
		"The address for the WebSocket streaming server.")
	flag.BoolVar(&opts.EnableStreaming, "enable-streaming", true,
		"Enable gRPC and WebSocket streaming servers for runner communication.")
	flag.StringVar(&opts.WebhookCertDir, "webhook-cert-dir", "/tmp/k8s-webhook-server/serving-certs",
		"The directory where webhook certificates are stored.")
	flag.IntVar(&opts.Workers, "workers", envutil.GetInt("WORKERS", 1),
		"The number of concurrent reconcile workers. Controls MaxConcurrentReconciles for controllers.")
	flag.DurationVar(&opts.SyncPeriod, "sync-period", envutil.GetDuration("SYNC_PERIOD", 10*time.Hour),
		"The minimum interval at which watched resources are reconciled. Default is 10 hours.")
	flag.StringVar(&opts.ScheduleBufferDuration, "schedule-buffer-duration", envutil.GetString("SCHEDULE_BUFFER_DURATION", "1m"),
		"The buffer duration added to schedule evaluation windows. Defaults to 1m (1-minute) buffer duration to allow full-day operation both for shutdown and wakeup.")
	flag.DurationVar(&opts.ConnectorResync, "connector-resync-interval", envutil.GetDuration("CONNECTOR_RESYNC_INTERVAL", 15*time.Minute),
		"The interval between probes of an unchanged CloudProvider or K8SCluster.")
	flag.IntVar(&opts.ConnectorMaxProbes, "connector-max-concurrent-probes", envutil.GetInt("CONNECTOR_MAX_CONCURRENT_PROBES", 5),
		"The maximum number of connector probe Jobs running at once.")
	flag.DurationVar(&opts.ConnectorProbeTimeout, "connector-probe-timeout", envutil.GetDuration("CONNECTOR_PROBE_TIMEOUT", 30*time.Second),
		"The timeout of a single connector probe.")
	flag.BoolVar(&opts.ConnectorProbeUnused, "connector-probe-unreferenced", envutil.GetBool("CONNECTOR_PROBE_UNREFERENCED", false),
		"Probe CloudProvider and K8SCluster connectors that no active HibernatePlan uses. By default they are skipped and report NotInUse.")

	zapOpts := zap.Options{
		Development: true,
	}
	zapOpts.BindFlags(flag.CommandLine)
	flag.Parse()

	// Check if version flag is set
	if showVersion {
		fmt.Println("hibernator-controller", version.GetVersion())
		os.Exit(0)
	}

	logger := zap.New(zap.UseFlagOptions(&zapOpts))
	ctrl.SetLogger(logger)
	klog.SetLogger(logger)

	return opts
}

// Run starts the hibernator controller manager.
func Run(opts Options) error {
	jobResources := loadJobResources(opts.JobResources, setupLog)

	mgr, err := ctrl.NewManager(ctrl.GetConfigOrDie(), ctrl.Options{
		Scheme: scheme,
		Logger: ctrl.Log.WithName("controller-runtime"),
		Cache: cache.Options{
			SyncPeriod: &opts.SyncPeriod,
		},
		Metrics: metricsserver.Options{
			BindAddress: opts.MetricsAddr,
		},
		WebhookServer: webhook.NewServer(webhook.Options{
			Port:    9443,
			CertDir: opts.WebhookCertDir,
		}),
		HealthProbeBindAddress:  opts.ProbeAddr,
		LeaderElection:          opts.EnableLeaderElection,
		LeaderElectionID:        "hibernator.ardikabs.com",
		LeaderElectionNamespace: opts.LeaderElectionNamespace,
	})
	if err != nil {
		setupLog.Error(err, "unable to start manager")
		return err
	}

	clk := clock.RealClock{}

	setupLog.Info("setting up providers")
	if err := provider.Setup(mgr, clk, provider.ProviderOptions{
		Logger:                 ctrl.Log.WithName("provider"),
		Workers:                opts.Workers,
		ScheduleBufferDuration: opts.ScheduleBufferDuration,
		ControlPlaneEndpoint:   opts.ControlPlaneEndpoint,
		RunnerImage:            opts.RunnerImage,
		RunnerServiceAccount:   opts.RunnerServiceAccount,
		JobResources:           jobResources,
		Probe: provider.ProbeOptions{
			Resync:        opts.ConnectorResync,
			MaxConcurrent: opts.ConnectorMaxProbes,
			Timeout:       opts.ConnectorProbeTimeout,
			Unreferenced:  opts.ConnectorProbeUnused,
		},
	}); err != nil {
		return err
	}

	// Set up validation webhooks
	if err = validationwebhook.SetupWithManager(mgr, ctrl.Log.WithName("validationwebhook")); err != nil {
		setupLog.Error(err, "unable to setup webhooks")
		return err
	}

	// Add health checks
	if err := mgr.AddHealthzCheck("healthz", healthz.Ping); err != nil {
		setupLog.Error(err, "unable to set up health check")
		return err
	}
	if err := mgr.AddReadyzCheck("readyz", healthz.Ping); err != nil {
		setupLog.Error(err, "unable to set up ready check")
		return err
	}

	// Start streaming servers if enabled
	if opts.EnableStreaming {
		if err := streaming.SetupStreamingServerWithManager(mgr, streaming.Options{
			GRPCAddr:                      opts.GRPCServerAddr,
			WebSocketAddr:                 opts.WebSocketServerAddr,
			Clock:                         clk,
			RunnerServiceAccount:          opts.RunnerServiceAccount,
			RunnerServiceAccountNamespace: opts.ControlPlaneNamespace,
		}); err != nil {
			setupLog.Error(err, "unable to initialize streaming servers")
			return err
		}
	}

	setupLog.Info("starting manager")
	if err := mgr.Start(ctrl.SetupSignalHandler()); err != nil {
		setupLog.Error(err, "problem running manager")
		return err
	}

	return nil
}

func loadJobResources(raw string, log logr.Logger) jobresources.Profiles {
	profiles, err := jobresources.Parse(raw)
	if err != nil {
		log.Error(err, "invalid RUNNER_JOB_RESOURCES; using built-in defaults")
		return jobresources.DefaultProfiles()
	}
	return profiles
}
