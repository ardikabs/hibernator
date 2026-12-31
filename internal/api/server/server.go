/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-logr/logr"
	"k8s.io/utils/clock"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/manager"

	"github.com/ardikabs/hibernator/internal/api/auth"
	v1 "github.com/ardikabs/hibernator/internal/api/v1"
	"github.com/ardikabs/hibernator/internal/audit"
	"github.com/ardikabs/hibernator/internal/cost"
	"github.com/ardikabs/hibernator/internal/cost/catalog"
	"github.com/ardikabs/hibernator/internal/version"
)

const (
	defaultBindAddr        = ":8090"
	defaultShutdownTimeout = 10 * time.Second
)

// Config configures the hibernator-api HTTP server.
type Config struct {
	BindAddr string
	// Client is the manager's cached client. Reads through it may lag recent writes.
	Client client.Client
	// APIReader reads straight from the API server (mgr.GetAPIReader()). Write handlers use
	// it for the read that guards an update or delete, so a resourceVersion check never
	// compares against a cache that has not yet seen the caller's previous save. Defaults
	// to Client when nil.
	APIReader         client.Reader
	Auth              *auth.Middleware
	Enforcer          *auth.Enforcer
	Cache             ViewCache
	Bus               StreamBus
	Activity          ActivityStore
	Audit             audit.Store
	// WebhookCaptureEnabled reports whether the controller's validating admission
	// webhook is active and feeding direct kube-apiserver writes into Audit.
	WebhookCaptureEnabled bool
	Clock                 clock.Clock
	Logger            logr.Logger
	KeepAliveInterval time.Duration
	// ValkeyConfigured reports that an operator asked for Valkey. When Cache and
	// Bus are nonetheless the in-memory fallbacks (Valkey was unreachable at
	// startup), healthz must say degraded rather than claim Valkey is disabled.
	ValkeyConfigured bool
	// CostProjector computes best-effort cost savings projections. When nil, New
	// builds one over CostPricer.
	CostProjector *cost.Projector
	// CostPricer prices the default projector. When nil too, New uses an empty
	// rate catalog, so every unit is reported unpriced with its region still
	// loading instead of the server refusing to start.
	CostPricer cost.Pricer
	// CostDefaultRegion sets the default pricing region of the empty catalog used
	// when neither CostProjector nor CostPricer is set (defaults to us-east-1).
	CostDefaultRegion string
	// ControllerVersion overrides the controller display version advertised in
	// SSE heartbeat events. Defaults to version.DisplayVersion().
	ControllerVersion string
}

// Server implements v1.ServerInterface and controller-runtime manager.Runnable.
type Server struct {
	bindAddr          string
	client            client.Client
	apiReader         client.Reader
	auth              *auth.Middleware
	enforcer          *auth.Enforcer
	cache                 ViewCache
	bus                   StreamBus
	activity              ActivityStore
	audit                 audit.Store
	webhookCaptureEnabled bool
	clock                 clock.Clock
	log               logr.Logger
	keepAliveInterval time.Duration
	valkeyConfigured  bool
	costProjector     *cost.Projector
	controllerVersion string
	// listening is true only while the HTTP listener is bound and serving.
	listening atomic.Bool
	// draining is closed when shutdown begins. SSE streams never end on their
	// own, so they watch it to let http.Server.Shutdown finish instead of waiting
	// out its timeout. Ordinary requests keep their own context and finish.
	draining     chan struct{}
	drainingOnce sync.Once
	// handler is built once in New, after the route policy has been checked against the
	// routes the router registered.
	handler http.Handler
}

var (
	_ v1.ServerInterface             = (*Server)(nil)
	_ manager.Runnable               = (*Server)(nil)
	_ manager.LeaderElectionRunnable = (*Server)(nil)
)

// New validates cfg and constructs a Server instance.
func New(cfg Config) (*Server, error) {
	if cfg.Client == nil {
		return nil, errors.New("api server requires a non-nil Kubernetes client")
	}
	if cfg.Auth == nil {
		return nil, errors.New("api server requires a non-nil Auth middleware")
	}
	if cfg.Enforcer == nil {
		return nil, errors.New("api server requires a non-nil Casbin Enforcer")
	}

	bindAddr := cfg.BindAddr
	if bindAddr == "" {
		bindAddr = defaultBindAddr
	}
	viewCache := cfg.Cache
	if viewCache == nil {
		viewCache = NoopViewCache{}
	}
	bus := cfg.Bus
	if bus == nil {
		bus = NewMemoryStreamBus()
	}
	activity := cfg.Activity
	if activity == nil {
		activity = NewMemoryActivityStore(defaultActivityCapacity)
	}
	auditStore := cfg.Audit
	if auditStore == nil {
		auditStore = audit.NewMemoryStore(audit.DefaultMemoryCapacity)
	}
	clk := cfg.Clock
	if clk == nil {
		clk = clock.RealClock{}
	}
	logger := cfg.Logger
	if logger.GetSink() == nil {
		logger = logr.Discard()
	}
	apiReader := cfg.APIReader
	if apiReader == nil {
		apiReader = cfg.Client
	}
	keepAlive := cfg.KeepAliveInterval
	if keepAlive <= 0 {
		keepAlive = defaultKeepAliveInterval
	}
	costProjector := cfg.CostProjector
	if costProjector == nil {
		costProjector = cost.NewProjector(resolveCostPricer(cfg), cost.DefaultExecutorRegistry())
	}
	controllerVersion := version.FormatDisplayVersion(cfg.ControllerVersion)
	if cfg.ControllerVersion == "" {
		controllerVersion = version.DisplayVersion()
	}

	srv := &Server{
		bindAddr:          bindAddr,
		client:            cfg.Client,
		apiReader:         apiReader,
		auth:              cfg.Auth,
		enforcer:          cfg.Enforcer,
		cache:                 viewCache,
		bus:                   bus,
		activity:              activity,
		audit:                 auditStore,
		webhookCaptureEnabled: cfg.WebhookCaptureEnabled,
		clock:                 clk,
		log:               logger,
		keepAliveInterval: keepAlive,
		valkeyConfigured:  cfg.ValkeyConfigured,
		costProjector:     costProjector,
		controllerVersion: controllerVersion,
		draining:          make(chan struct{}),
	}
	handler, err := srv.buildHandler()
	if err != nil {
		return nil, err
	}
	srv.handler = handler
	return srv, nil
}

// resolveCostPricer returns the configured pricer, or an empty catalog when none
// was given. An empty catalog is a deliberate degraded mode: rates arrive from the
// background runner after startup, so the server must be able to answer (as
// "loading") before any rate data exists.
func resolveCostPricer(cfg Config) cost.Pricer {
	if cfg.CostPricer != nil {
		return cfg.CostPricer
	}
	return catalog.NewCatalog(cfg.CostDefaultRegion)
}

// NeedLeaderElection returns false so hibernator-api can scale horizontally across replicas.
func (s *Server) NeedLeaderElection() bool {
	return false
}

// Handler returns the complete HTTP handler with OpenAPI routing and AuthN/AuthZ middleware.
func (s *Server) Handler() http.Handler {
	return s.handler
}

// recordingMux is the OpenAPI router, noting each pattern the generated code registers.
type recordingMux struct {
	*http.ServeMux
	patterns []string
}

func (m *recordingMux) HandleFunc(pattern string, handler func(http.ResponseWriter, *http.Request)) {
	m.patterns = append(m.patterns, pattern)
	m.ServeMux.HandleFunc(pattern, handler)
}

// buildHandler wires authentication around the router and authorization around every route,
// then fails if the router serves a route the auth policy does not know, or the reverse.
func (s *Server) buildHandler() (http.Handler, error) {
	mux := &recordingMux{ServeMux: http.NewServeMux()}
	apiHandler := v1.HandlerWithOptions(s, v1.StdHTTPServerOptions{
		BaseRouter:  mux,
		Middlewares: []v1.MiddlewareFunc{s.auth.Authorize},
		ErrorHandlerFunc: func(w http.ResponseWriter, _ *http.Request, err error) {
			writeError(w, http.StatusBadRequest, "bad_request", err.Error(), nil)
		},
	})
	if err := auth.VerifyPolicy(mux.patterns); err != nil {
		return nil, err
	}
	return s.auth.Handler(apiHandler), nil
}

// ReadyCheck is a controller-runtime readyz checker that passes only while the
// listener is bound. It deliberately ignores Valkey: the controller's webhook
// Service shares these pods, so a Valkey outage must not mark them unready.
func (s *Server) ReadyCheck(_ *http.Request) error {
	if !s.listening.Load() {
		return errors.New("hibernator-api listener is not bound")
	}
	return nil
}

// Start runs the HTTP server until ctx is cancelled and then shuts down gracefully.
func (s *Server) Start(ctx context.Context) error {
	httpSrv := &http.Server{
		Handler:           s.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	// Listening before serving lets ReadyCheck flip only once the port accepts
	// connections, and a bind error still returns so the manager stops.
	ln, err := net.Listen("tcp", s.bindAddr)
	if err != nil {
		return fmt.Errorf("listen on hibernator-api address %q: %w", s.bindAddr, err)
	}
	s.listening.Store(true)

	errCh := make(chan error, 1)
	go func() {
		s.log.Info("starting hibernator-api HTTP server", "addr", ln.Addr().String())
		err := httpSrv.Serve(ln)
		// Cleared before signalling errCh so Start never returns while still
		// reporting ready.
		s.listening.Store(false)
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		// Drop readiness before draining so the Service stops routing here
		// while in-flight requests finish.
		s.listening.Store(false)
		s.drainingOnce.Do(func() { close(s.draining) })
		shutdownCtx, cancel := context.WithTimeout(context.Background(), defaultShutdownTimeout)
		defer cancel()
		if err := httpSrv.Shutdown(shutdownCtx); err != nil {
			return fmt.Errorf("shutdown hibernator-api HTTP server: %w", err)
		}
		return nil
	}
}

// GetHealthz checks API Server and Valkey readiness.
func (s *Server) GetHealthz(w http.ResponseWriter, r *http.Request) {
	status := v1.HealthStatusOk
	valkeyHealth := v1.ValkeyHealth{
		Status: v1.ValkeyHealthStatusDisabled,
	}

	switch {
	case s.cache.Enabled() || s.bus.Enabled():
		pingCtx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()

		var pingErr error
		if s.cache.Enabled() {
			pingErr = s.cache.Ping(pingCtx)
		}
		if pingErr == nil && s.bus.Enabled() {
			pingErr = s.bus.Ping(pingCtx)
		}

		if pingErr != nil {
			status = v1.HealthStatusDegraded
			valkeyHealth.Status = v1.ValkeyHealthStatusUnavailable
			valkeyHealth.Message = optString(pingErr.Error())
		} else {
			valkeyHealth.Status = v1.ValkeyHealthStatusOk
		}
	case s.valkeyConfigured:
		// Backends are chosen once at startup, so this state lasts until restart:
		// SSE fan-out is pod-local and cached views are not shared between replicas.
		status = v1.HealthStatusDegraded
		valkeyHealth.Status = v1.ValkeyHealthStatusUnavailable
		valkeyHealth.Message = optString("Valkey is configured but not connected; serving in-memory fallback backends until restart")
	}

	writeJSON(w, http.StatusOK, v1.HealthResponse{
		Status: status,
		Valkey: valkeyHealth,
	})
}

// GetCurrentUser returns the authenticated principal and effective Casbin capability summary.
func (s *Server) GetCurrentUser(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized", "missing authenticated principal", nil)
		return
	}

	resources := []string{
		auth.ResourcePlans,
		auth.ResourceExceptions,
		auth.ResourceConnectors,
		auth.ResourceLogs,
		auth.ResourceTimeline,
		auth.ResourceStatusBoard,
		auth.ResourceRestore,
	}
	actions := []string{
		auth.ActionGet,
		auth.ActionCreate,
		auth.ActionUpdate,
		auth.ActionDelete,
	}

	rules := make([]v1.PermissionRule, 0, len(resources))
	for _, res := range resources {
		var allowed []string
		allWildcard := true
		resActions := actions
		if res == auth.ResourcePlans {
			// Plan actions (suspend, resume, ...) are listed so the UI can hide the ones a
			// user cannot run. They exist on plans only.
			resActions = append(slices.Clone(actions), auth.PlanActions()...)
		}
		for _, act := range resActions {
			if s.enforcer.CanAccessAny(principal, res, act) {
				allowed = append(allowed, act)
				// Probing Enforce with a literal "*/*" object only finds deny rules whose
				// pattern matches that string, so a prod/* deny would still advertise */*.
				if !s.enforcer.CanAccessAll(principal, res, act) {
					allWildcard = false
				}
			}
		}
		if len(allowed) > 0 {
			scope := "scoped"
			if allWildcard {
				scope = "*/*"
			}
			rules = append(rules, v1.PermissionRule{
				Resource: res,
				Actions:  allowed,
				Scope:    &scope,
			})
		}
	}

	if s.enforcer.Enforce(principal, auth.ResourceAudit, auth.ActionGet, "*/*") {
		scope := "*/*"
		rules = append(rules, v1.PermissionRule{
			Resource: auth.ResourceAudit,
			Actions:  []string{auth.ActionGet},
			Scope:    &scope,
		})
	}

	groups := slices.Clone(principal.Groups)
	if groups == nil {
		groups = []string{}
	}
	roles := s.enforcer.EffectiveRoles(principal)

	writeJSON(w, http.StatusOK, v1.CurrentUserResponse{
		Subject: principal.Subject,
		Email:   optString(principal.Email),
		Groups:  groups,
		Roles:   roles,
		Permissions: v1.UserPermissions{
			Rules: rules,
		},
	})
}

func (s *Server) enforceAndAudit(r *http.Request, principal *auth.Principal, resource, action, object string) bool {
	allowed := s.enforcer.Enforce(principal, resource, action, object)
	auth.RecordAuthzDecision(s.log, r, principal, resource, action, object, allowed)
	if !allowed {
		s.notifyOrRecordAuthzDenial(r, principal, resource, action, object)
	}
	return allowed
}

func writeJSON(w http.ResponseWriter, statusCode int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(statusCode)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, statusCode int, code, message string, own *v1.OwnershipInfo) {
	writeJSON(w, statusCode, v1.ErrorResponse{
		Code:      code,
		Message:   message,
		Ownership: own,
	})
}

// maxJSONBodyBytes caps write request bodies. Plan and exception payloads are a
// few KiB; 1 MiB leaves ample room while stopping a client from making the
// server buffer an arbitrarily large body.
const maxJSONBodyBytes = 1 << 20

// decodeJSON decodes a size-capped request body into dst. On failure it writes
// the error response (413 when over the cap, 400 otherwise) and returns false.
func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	body := http.MaxBytesReader(w, r.Body, maxJSONBodyBytes)
	defer func() { _ = body.Close() }()
	dec := json.NewDecoder(body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeError(w, http.StatusRequestEntityTooLarge, "payload_too_large",
				fmt.Sprintf("request body exceeds %d bytes", tooLarge.Limit), nil)
			return false
		}
		writeError(w, http.StatusBadRequest, "bad_request", fmt.Sprintf("invalid JSON body: %v", err), nil)
		return false
	}
	return true
}
