/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"

	hibernatorv1alpha1 "github.com/ardikabs/hibernator/api/v1alpha1"
	"github.com/ardikabs/hibernator/internal/api/auth"
	v1 "github.com/ardikabs/hibernator/internal/api/v1"
	"github.com/ardikabs/hibernator/internal/audit"
	"github.com/ardikabs/hibernator/internal/restore"
)

const (
	msgRestoreChanged = "This restore data changed since you opened it. Reload to see the latest, then try again."
	msgPlanBusy       = "Wait until the plan finishes hibernating or waking up."
	msgJobRunning     = "Wait until the runner job for this plan finishes."
	msgNoSavedState   = "This file has no saved state to import."
	msgNoRestoreData  = "This plan has no restore data yet."
)

// ChangePlanRestore applies one edit to a target's restore data, the edits `kubectl hibernator
// restore` makes, guarded by the ConfigMap's resourceVersion. Reads that gate the write go to
// the API server, not the cache, so a stale cache cannot let an edit through.
func (s *Server) ChangePlanRestore(w http.ResponseWriter, r *http.Request, namespace string, name string) {
	ctx := r.Context()

	principal, ok := auth.PrincipalFromContext(ctx)
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized", "authentication required", nil)
		return
	}
	var req v1.RestoreChangeRequest
	if !decodeJSON(w, r, &req) {
		return
	}

	var plan hibernatorv1alpha1.HibernatePlan
	if err := s.apiReader.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, &plan); err != nil {
		s.recordAPIAudit(r, principal, audit.OutcomeFailed, "restore.update", string(v1.AuditResourceKindHibernatePlan), namespace, name,
			fmt.Sprintf("Failed to update restore data for HibernatePlan %s/%s", namespace, name), err.Error())
		if apierrors.IsNotFound(err) {
			writeError(w, http.StatusNotFound, "not_found", fmt.Sprintf("HibernatePlan %s/%s not found", namespace, name), nil)
			return
		}
		writeError(w, http.StatusInternalServerError, "get_failed", err.Error(), nil)
		return
	}
	if busy := restorePlanBusy(&plan); busy != "" {
		s.recordAPIAudit(r, principal, audit.OutcomeFailed, "restore.update", string(v1.AuditResourceKindHibernatePlan), namespace, name,
			fmt.Sprintf("Failed to update restore data for HibernatePlan %s/%s", namespace, name), busy)
		writeError(w, http.StatusConflict, "plan_busy", busy, nil)
		return
	}

	var cm corev1.ConfigMap
	if err := s.apiReader.Get(ctx, types.NamespacedName{Namespace: namespace, Name: restore.GetRestoreConfigMap(name)}, &cm); err != nil {
		s.recordAPIAudit(r, principal, audit.OutcomeFailed, "restore.update", string(v1.AuditResourceKindHibernatePlan), namespace, name,
			fmt.Sprintf("Failed to update restore data for HibernatePlan %s/%s", namespace, name), err.Error())
		if apierrors.IsNotFound(err) {
			writeError(w, http.StatusNotFound, "not_found", msgNoRestoreData, nil)
			return
		}
		writeError(w, http.StatusInternalServerError, "get_failed", fmt.Sprintf("read restore data: %v", err), nil)
		return
	}
	if req.ResourceVersion != cm.ResourceVersion {
		s.recordAPIAudit(r, principal, audit.OutcomeFailed, "restore.update", string(v1.AuditResourceKindHibernatePlan), namespace, name,
			fmt.Sprintf("Failed to update restore data for HibernatePlan %s/%s", namespace, name), msgRestoreChanged)
		writeError(w, http.StatusConflict, "restore_changed", msgRestoreChanged, nil)
		return
	}

	if req.Target == "" {
		s.recordAPIAudit(r, principal, audit.OutcomeFailed, "restore.update", string(v1.AuditResourceKindHibernatePlan), namespace, name,
			fmt.Sprintf("Failed to update restore data for HibernatePlan %s/%s", namespace, name), "missing target")
		writeError(w, http.StatusBadRequest, "validation_failed", "Choose a target to change.", nil)
		return
	}
	entry, err := restore.LoadEntry(&cm, req.Target)
	switch {
	case errors.Is(err, restore.ErrTargetNotFound):
		msg := fmt.Sprintf("Target %s has no restore data.", req.Target)
		s.recordAPIAudit(r, principal, audit.OutcomeFailed, "restore.update", string(v1.AuditResourceKindHibernatePlan), namespace, name,
			fmt.Sprintf("Failed to update restore data for HibernatePlan %s/%s (target=%s)", namespace, name, req.Target), msg)
		writeError(w, http.StatusNotFound, "not_found", msg, nil)
		return
	case err != nil:
		msg := fmt.Sprintf("The saved data for %s can't be read, so it can't be changed here.", req.Target)
		s.recordAPIAudit(r, principal, audit.OutcomeFailed, "restore.update", string(v1.AuditResourceKindHibernatePlan), namespace, name,
			fmt.Sprintf("Failed to update restore data for HibernatePlan %s/%s (target=%s)", namespace, name, req.Target), msg)
		writeError(w, http.StatusBadRequest, "validation_failed", msg, nil)
		return
	}

	if err := applyRestoreChange(&entry, req); err != nil {
		msg := restoreChangeMessage(req.Target, err)
		s.recordAPIAudit(r, principal, audit.OutcomeFailed, "restore.update", string(v1.AuditResourceKindHibernatePlan), namespace, name,
			fmt.Sprintf("Failed to update restore data for HibernatePlan %s/%s (target=%s, op=%s)", namespace, name, req.Target, req.Op), msg)
		writeError(w, http.StatusBadRequest, "validation_failed", msg, nil)
		return
	}
	if err := restore.StoreEntry(&cm, req.Target, entry); err != nil {
		s.recordAPIAudit(r, principal, audit.OutcomeFailed, "restore.update", string(v1.AuditResourceKindHibernatePlan), namespace, name,
			fmt.Sprintf("Failed to update restore data for HibernatePlan %s/%s (target=%s, op=%s)", namespace, name, req.Target, req.Op), err.Error())
		writeError(w, http.StatusInternalServerError, "update_failed", err.Error(), nil)
		return
	}
	restore.StampModified(&cm, principal.Subject, s.clock.Now())

	if err := s.client.Update(ctx, &cm); err != nil {
		s.recordAPIAudit(r, principal, audit.OutcomeFailed, "restore.update", string(v1.AuditResourceKindHibernatePlan), namespace, name,
			fmt.Sprintf("Failed to update restore data for HibernatePlan %s/%s (target=%s, op=%s)", namespace, name, req.Target, req.Op), err.Error())
		switch {
		case apierrors.IsConflict(err):
			writeError(w, http.StatusConflict, "restore_changed", msgRestoreChanged, nil)
		case writeKubeRejection(w, err):
		default:
			writeError(w, http.StatusInternalServerError, "update_failed", fmt.Sprintf("save restore data: %v", err), nil)
		}
		return
	}

	s.recordAPIAudit(r, principal, audit.OutcomeAllowed, "restore.update", string(v1.AuditResourceKindHibernatePlan), namespace, name,
		formatRestoreChangeAuditSummary(namespace, name, req, len(entry.State)), "")

	// cm now holds the stored object, new resourceVersion included.
	writeJSON(w, http.StatusOK, toV1PlanRestore(&plan, &cm))
}

func formatRestoreChangeAuditSummary(namespace, name string, req v1.RestoreChangeRequest, stateKeys int) string {
	switch req.Op {
	case v1.RestoreChangeRequestOpImport:
		return fmt.Sprintf("Updated restore data for HibernatePlan %s/%s (target=%s, op=import, keys=%d)", namespace, name, req.Target, stateKeys)
	default:
		return fmt.Sprintf("Updated restore data for HibernatePlan %s/%s (target=%s, op=%s, keys=%d)", namespace, name, req.Target, req.Op, len(req.ResourceIds))
	}
}

// restorePlanBusy returns why a runner may still be writing the restore data, or "" when none
// is: the plan is hibernating or waking up, or a target's runner job is still running. The
// second case outlives the phase when a suspension deadline or an error moves the plan on with
// jobs in flight.
func restorePlanBusy(plan *hibernatorv1alpha1.HibernatePlan) string {
	if plan.Status.Phase == hibernatorv1alpha1.PhaseHibernating || plan.Status.Phase == hibernatorv1alpha1.PhaseWakingUp {
		return msgPlanBusy
	}
	for _, ex := range plan.Status.Executions {
		if ex.State == hibernatorv1alpha1.StateRunning {
			return msgJobRunning
		}
	}
	return ""
}

// applyRestoreChange applies one edit to a target's entry. It returns restore.Err* sentinels
// (wrapped) or a plain error for a request that lacks what its op needs; the caller maps all
// of them to a 400.
func applyRestoreChange(d *restore.Data, req v1.RestoreChangeRequest) error {
	switch req.Op {
	case v1.RestoreChangeRequestOpExclude:
		if err := requireResourceIDs(req, false); err != nil {
			return err
		}
		return d.SetExcluded(req.ResourceIds, true)
	case v1.RestoreChangeRequestOpInclude:
		if err := requireResourceIDs(req, false); err != nil {
			return err
		}
		return d.SetExcluded(req.ResourceIds, false)
	case v1.RestoreChangeRequestOpKeepOnly:
		if err := requireResourceIDs(req, false); err != nil {
			return err
		}
		return d.KeepOnly(req.ResourceIds)
	case v1.RestoreChangeRequestOpRemove:
		if err := requireResourceIDs(req, false); err != nil {
			return err
		}
		// Check every id first so a bad one leaves the entry untouched.
		for _, id := range req.ResourceIds {
			if _, ok := d.State[id]; !ok {
				return &restore.ResourceNotFoundError{ID: id}
			}
		}
		for _, id := range req.ResourceIds {
			if err := d.Drop(id); err != nil {
				return err
			}
		}
		return nil
	case v1.RestoreChangeRequestOpEditState:
		if err := requireResourceIDs(req, true); err != nil {
			return err
		}
		if req.State == nil {
			return requestError("Send the new saved state as an object.")
		}
		return d.ReplaceState(req.ResourceIds[0], req.State)
	case v1.RestoreChangeRequestOpImport:
		if req.Entry == nil {
			return requestError("Send the restore entry to import.")
		}
		raw, err := json.Marshal(req.Entry)
		if err != nil {
			return fmt.Errorf("%w: %w", restore.ErrNotAnEntry, err)
		}
		incoming, err := restore.ParseBackup(raw, req.Target)
		if err != nil {
			return err
		}
		// An entry with no state would empty the target. "state": {} is explicit and stays allowed.
		if _, ok := req.Entry["state"].(map[string]any); !ok {
			return requestError(msgNoSavedState)
		}
		*d = incoming
		return nil
	default:
		return requestError(fmt.Sprintf("Unknown change %q.", req.Op))
	}
}

// requestError is a validation failure worded for the person using the console.
type requestError string

func (e requestError) Error() string { return string(e) }

func requireResourceIDs(req v1.RestoreChangeRequest, single bool) error {
	switch {
	case len(req.ResourceIds) == 0:
		return requestError("Choose at least one resource.")
	case single && len(req.ResourceIds) != 1:
		return requestError("Choose exactly one resource to edit.")
	}
	return nil
}

// restoreChangeMessage words an applyRestoreChange failure for the person using the console.
// Go and JSON parser text never reaches the caller.
func restoreChangeMessage(target string, err error) string {
	var missing *restore.ResourceNotFoundError
	var cross *restore.CrossTargetError
	var plain requestError
	switch {
	case errors.As(err, &cross):
		return fmt.Sprintf("This file is for another target (%s), not %s.", cross.Backup, target)
	case errors.As(err, &missing):
		return fmt.Sprintf("Resource %s isn't in the saved data for %s.", missing.ID, target)
	case errors.Is(err, restore.ErrNotAnEntry):
		return "This isn't a restore data export."
	case errors.As(err, &plain):
		return plain.Error()
	default:
		return "This change can't be applied to the saved data."
	}
}

// ExportPlanRestoreTarget returns one target's restore entry exactly as stored, so it can be
// imported again. An unreadable entry is still exported: the raw text is what an operator
// needs to repair it.
func (s *Server) ExportPlanRestoreTarget(w http.ResponseWriter, r *http.Request, namespace string, name string, params v1.ExportPlanRestoreTargetParams) {
	ctx := r.Context()
	if params.Target == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "target is required", nil)
		return
	}

	var plan hibernatorv1alpha1.HibernatePlan
	if err := s.apiReader.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, &plan); err != nil {
		if apierrors.IsNotFound(err) {
			writeError(w, http.StatusNotFound, "not_found", fmt.Sprintf("HibernatePlan %s/%s not found", namespace, name), nil)
			return
		}
		writeError(w, http.StatusInternalServerError, "get_failed", err.Error(), nil)
		return
	}

	var cm corev1.ConfigMap
	if err := s.apiReader.Get(ctx, types.NamespacedName{Namespace: namespace, Name: restore.GetRestoreConfigMap(name)}, &cm); err != nil {
		if apierrors.IsNotFound(err) {
			writeError(w, http.StatusNotFound, "not_found", msgNoRestoreData, nil)
			return
		}
		writeError(w, http.StatusInternalServerError, "get_failed", fmt.Sprintf("read restore data: %v", err), nil)
		return
	}

	raw, ok := cm.Data[restore.EntryKey(params.Target)]
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", fmt.Sprintf("Target %s has no restore data.", params.Target), nil)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	// Same bytes as `kubectl hibernator restore export`: the entry, then one newline.
	_, _ = w.Write([]byte(raw + "\n"))
}
