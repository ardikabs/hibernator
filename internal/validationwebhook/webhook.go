/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package validationwebhook

import (
	"context"
	"strings"

	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/webhook"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	hibernatorv1alpha1 "github.com/ardikabs/hibernator/api/v1alpha1"
	"github.com/ardikabs/hibernator/internal/audit"
	"github.com/go-logr/logr"
)

// WebhookPath is the single admission endpoint for all Hibernator resources.
const WebhookPath = "/validate"

// Option configures optional behavior on the validation webhook mux handler.
type Option func(*muxHandler)

// WithAuditRecorder enables non-blocking audit capture for non-dry-run admission
// requests. Requests submitted by controllerSAUsername (the controller's own
// ServiceAccount, which includes hibernator-api writes and reconciler patches)
// are skipped so API writes are not duplicated and internal reconciliation does
// not pollute the audit trail.
func WithAuditRecorder(recorder *audit.AsyncRecorder, controllerSAUsername string) Option {
	return func(m *muxHandler) {
		m.auditRecorder = recorder
		m.controllerSAUsername = strings.TrimSpace(controllerSAUsername)
	}
}

// SetupWithManager registers a single multiplexing validation webhook that
// handles all Hibernator CRD types on one path. This avoids per-resource
// webhook entries in the ValidatingWebhookConfiguration.
func SetupWithManager(mgr ctrl.Manager, log logr.Logger, opts ...Option) error {
	mux := newMuxHandler(mgr.GetScheme(), mgr.GetClient(), log, opts...)
	mgr.GetWebhookServer().Register(WebhookPath, &webhook.Admission{Handler: mux})
	return nil
}

func newMuxHandler(s *runtime.Scheme, c client.Reader, log logr.Logger, opts ...Option) *muxHandler {
	mux := &muxHandler{
		log:      log.WithName("mux-validator"),
		handlers: make(map[schema.GroupVersionKind]admission.Handler),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(mux)
		}
	}

	mux.handlers[hibernatorv1alpha1.GroupVersion.WithKind("HibernatePlan")] =
		admission.WithValidator(s, NewHibernatePlanValidator(log))

	mux.handlers[hibernatorv1alpha1.GroupVersion.WithKind("ScheduleException")] =
		admission.WithValidator(s, NewScheduleExceptionValidator(log, c))

	mux.handlers[hibernatorv1alpha1.GroupVersion.WithKind("CloudProvider")] =
		admission.WithValidator(s, NewCloudProviderValidator(log))

	mux.handlers[hibernatorv1alpha1.GroupVersion.WithKind("K8SCluster")] =
		admission.WithValidator(s, &k8sClusterValidator{})

	mux.handlers[hibernatorv1alpha1.GroupVersion.WithKind("HibernateNotification")] =
		admission.WithValidator(s, NewHibernateNotificationValidator(log))

	return mux
}

// k8sClusterValidator is a lightweight pass-through validator so CREATE, UPDATE,
// and DELETE requests on K8SCluster are admitted cleanly and captured by the
// webhook audit hook.
type k8sClusterValidator struct{}

var _ admission.Validator[*hibernatorv1alpha1.K8SCluster] = &k8sClusterValidator{}

func (*k8sClusterValidator) ValidateCreate(context.Context, *hibernatorv1alpha1.K8SCluster) (admission.Warnings, error) {
	return nil, nil
}

func (*k8sClusterValidator) ValidateUpdate(context.Context, *hibernatorv1alpha1.K8SCluster, *hibernatorv1alpha1.K8SCluster) (admission.Warnings, error) {
	return nil, nil
}

func (*k8sClusterValidator) ValidateDelete(context.Context, *hibernatorv1alpha1.K8SCluster) (admission.Warnings, error) {
	return nil, nil
}

// muxHandler dispatches admission requests to per-resource validators based on
// the request's GroupVersionKind. controller-runtime decodes the body once;
// this handler only inspects the already-parsed request.
type muxHandler struct {
	log                  logr.Logger
	handlers             map[schema.GroupVersionKind]admission.Handler
	auditRecorder        *audit.AsyncRecorder
	controllerSAUsername string
}

var _ admission.Handler = &muxHandler{}

// Handle implements admission.Handler by routing to the registered per-kind handler.
func (m *muxHandler) Handle(ctx context.Context, req admission.Request) admission.Response {
	gvk := schema.GroupVersionKind{
		Group:   req.Kind.Group,
		Version: req.Kind.Version,
		Kind:    req.Kind.Kind,
	}

	var resp admission.Response
	handler, ok := m.handlers[gvk]
	if !ok {
		m.log.V(1).Info("no handler registered for kind", "gvk", gvk)
		resp = admission.Denied("no validation handler for " + gvk.String())
	} else {
		resp = handler.Handle(ctx, req)
	}

	m.recordAudit(req, resp)
	return resp
}
