/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package server

import (
	"errors"
	"net/http"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
)

// writeKubeRejection maps an API-server rejection of a create or update and reports whether it
// wrote a response. Webhook denials arrive as 403 Forbidden but are about the request, so they
// are validation failures. A namespace being deleted and a used-up ResourceQuota also arrive as
// Forbidden; both are cluster state the caller can resolve, so they are 409 conflicts with their
// own codes. Any other Forbidden means the API's own ServiceAccount lacks RBAC, which the caller
// cannot fix by changing input. Other errors are left to the handler.
func writeKubeRejection(w http.ResponseWriter, err error) bool {
	switch {
	case apierrors.IsInvalid(err), apierrors.IsBadRequest(err), isAdmissionWebhookDenial(err):
		writeError(w, http.StatusBadRequest, "validation_failed", err.Error(), nil)
	case apierrors.IsForbidden(err) && isNamespaceTerminating(err):
		writeError(w, http.StatusConflict, "namespace_terminating", err.Error(), nil)
	case apierrors.IsForbidden(err) && isQuotaExceeded(err):
		writeError(w, http.StatusConflict, "quota_exceeded", err.Error(), nil)
	case apierrors.IsForbidden(err):
		writeError(w, http.StatusInternalServerError, "upstream_forbidden", err.Error(), nil)
	default:
		return false
	}
	return true
}

// isAdmissionWebhookDenial reports whether err is a validating webhook's denial, which the API
// server words as `admission webhook "<name>" denied the request...` (k8s.io/apiserver ToStatusErr).
func isAdmissionWebhookDenial(err error) bool {
	var status apierrors.APIStatus
	if !errors.As(err, &status) {
		return false
	}
	msg := status.Status().Message
	return strings.HasPrefix(msg, "admission webhook ") && strings.Contains(msg, " denied the request")
}

// isNamespaceTerminating reports whether err is the NamespaceLifecycle admission plugin refusing
// new content in a namespace that is being deleted. The plugin sets a NamespaceTerminating
// cause; the message check covers API servers that predate it.
func isNamespaceTerminating(err error) bool {
	if apierrors.HasStatusCause(err, corev1.NamespaceTerminatingCause) {
		return true
	}
	var status apierrors.APIStatus
	if !errors.As(err, &status) {
		return false
	}
	return strings.Contains(status.Status().Message, "because it is being terminated")
}

// isQuotaExceeded reports whether err is the ResourceQuota admission plugin's denial, which the
// API server words as `... is forbidden: exceeded quota: <name>, requested: ...`.
func isQuotaExceeded(err error) bool {
	var status apierrors.APIStatus
	if !errors.As(err, &status) {
		return false
	}
	return strings.Contains(status.Status().Message, "exceeded quota")
}
