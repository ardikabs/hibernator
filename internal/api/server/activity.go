/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package server

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/go-logr/logr"

	"github.com/ardikabs/hibernator/internal/api/auth"
	v1 "github.com/ardikabs/hibernator/internal/api/v1"
)

const (
	defaultActivityListLimit = 50
	maxActivityListLimit     = 200
)

// ListActivity returns recent fleet activity events visible to the authenticated user.
func (s *Server) ListActivity(w http.ResponseWriter, r *http.Request, params v1.ListActivityParams) {
	principal, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized", "missing authenticated principal", nil)
		return
	}

	if params.Category != nil && *params.Category != "" && !params.Category.Valid() {
		writeError(w, http.StatusBadRequest, "bad_request", fmt.Sprintf("invalid category %q", *params.Category), nil)
		return
	}
	if params.Severity != nil && *params.Severity != "" && !params.Severity.Valid() {
		writeError(w, http.StatusBadRequest, "bad_request", fmt.Sprintf("invalid severity %q", *params.Severity), nil)
		return
	}

	limit := defaultActivityListLimit
	if params.Limit != nil {
		if *params.Limit < 1 || *params.Limit > maxActivityListLimit {
			writeError(w, http.StatusBadRequest, "bad_request",
				fmt.Sprintf("limit must be between 1 and %d", maxActivityListLimit), nil)
			return
		}
		limit = *params.Limit
	}

	all, err := s.activity.List(r.Context())
	if err != nil {
		s.log.Error(err, "failed to list activity events")
		writeError(w, http.StatusServiceUnavailable, "service_unavailable",
			"activity feed backend is temporarily unavailable", nil)
		return
	}

	nsFilter := ""
	if params.Namespace != nil {
		nsFilter = strings.TrimSpace(*params.Namespace)
	}

	items := make([]v1.ActivityEvent, 0, min(limit, len(all)))
	hasMore := false
	for _, ev := range all {
		res, ok := fleetEventResource(&ev.ResourceKind)
		if !ok || !s.enforcer.Enforce(principal, res, auth.ActionGet, ev.Namespace+"/"+ev.Name) {
			continue
		}
		if nsFilter != "" && ev.Namespace != nsFilter {
			continue
		}
		if params.Category != nil && *params.Category != "" && ev.Category != *params.Category {
			continue
		}
		if params.Severity != nil && *params.Severity != "" && ev.Severity != *params.Severity {
			continue
		}
		if params.Since != nil && !ev.Timestamp.After(*params.Since) {
			continue
		}
		if len(items) >= limit {
			hasMore = true
			break
		}
		items = append(items, ev)
	}

	writeJSON(w, http.StatusOK, v1.ActivityResponse{
		GeneratedAt:       s.clock.Now().UTC(),
		Items:             items,
		HasMore:           hasMore,
		RetentionCapacity: s.activity.Capacity(),
	})
}

func (s *Server) recordActivity(ctx context.Context, ev v1.ActivityEvent, dedupeKey string) {
	recordActivity(ctx, s.activity, s.bus, s.log, ev, dedupeKey)
}

func recordActivity(
	ctx context.Context,
	store ActivityStore,
	bus StreamBus,
	log logr.Logger,
	ev v1.ActivityEvent,
	dedupeKey string,
) {
	if store == nil {
		return
	}
	inserted, err := store.Record(ctx, ev, dedupeKey)
	if err != nil {
		log.Error(err, "failed to record activity event",
			"kind", ev.Kind, "namespace", ev.Namespace, "name", ev.Name)
	}
	if !inserted || bus == nil {
		return
	}

	evCopy := ev
	if err := bus.PublishFleetEvent(ctx, v1.FleetStreamEvent{
		Type:         v1.FleetStreamEventTypeActivity,
		ResourceKind: &evCopy.ResourceKind,
		Namespace:    &evCopy.Namespace,
		Name:         &evCopy.Name,
		Timestamp:    evCopy.Timestamp,
		Activity:     &evCopy,
	}); err != nil {
		log.Error(err, "failed to publish activity stream event",
			"kind", ev.Kind, "namespace", ev.Namespace, "name", ev.Name)
	}
}
