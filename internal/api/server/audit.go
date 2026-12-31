/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package server

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/go-logr/logr"
	"k8s.io/utils/clock"

	"github.com/ardikabs/hibernator/internal/api/auth"
	v1 "github.com/ardikabs/hibernator/internal/api/v1"
	"github.com/ardikabs/hibernator/internal/audit"
)

const (
	defaultAuditListLimit = 50
	maxAuditListLimit     = 200
	auditAppendTimeout    = 2 * time.Second
)

type auditFilter struct {
	source       string
	outcome      string
	resourceKind string
	namespace    string
	actionNeedle string
	actorNeedle  string
	searchNeedle string
	from         *time.Time
	to           *time.Time
}

func parseAuditFilter(
	source *v1.AuditSource,
	outcome *v1.AuditOutcome,
	resourceKind *v1.AuditResourceKind,
	namespace *string,
	action *string,
	actor *string,
	search *string,
	from *time.Time,
	to *time.Time,
) (auditFilter, error) {
	var f auditFilter
	if source != nil && *source != "" {
		if !source.Valid() {
			return f, fmt.Errorf("invalid source %q", *source)
		}
		f.source = string(*source)
	}
	if outcome != nil && *outcome != "" {
		if !outcome.Valid() {
			return f, fmt.Errorf("invalid outcome %q", *outcome)
		}
		f.outcome = string(*outcome)
	}
	if resourceKind != nil && *resourceKind != "" {
		if !resourceKind.Valid() {
			return f, fmt.Errorf("invalid resourceKind %q", *resourceKind)
		}
		f.resourceKind = string(*resourceKind)
	}
	if namespace != nil {
		f.namespace = strings.TrimSpace(*namespace)
	}
	if action != nil {
		f.actionNeedle = strings.ToLower(strings.TrimSpace(*action))
	}
	if actor != nil {
		f.actorNeedle = strings.ToLower(strings.TrimSpace(*actor))
	}
	if search != nil {
		f.searchNeedle = strings.ToLower(strings.TrimSpace(*search))
	}
	if from != nil && to != nil && from.After(*to) {
		return f, fmt.Errorf("from must be before or equal to to")
	}
	f.from = from
	f.to = to
	return f, nil
}

func matchesAuditFilter(e audit.Entry, f auditFilter) bool {
	if f.source != "" && e.Source != f.source {
		return false
	}
	if f.outcome != "" && e.Outcome != f.outcome {
		return false
	}
	if f.resourceKind != "" && e.ResourceKind != f.resourceKind {
		return false
	}
	if f.namespace != "" && e.Namespace != f.namespace {
		return false
	}
	if f.actionNeedle != "" && !containsFold(e.Action, f.actionNeedle) {
		return false
	}
	if f.actorNeedle != "" && !containsFold(e.Actor, f.actorNeedle) && !containsFold(e.ActorEmail, f.actorNeedle) {
		return false
	}
	if f.searchNeedle != "" {
		if !containsFold(e.Actor, f.searchNeedle) &&
			!containsFold(e.ActorEmail, f.searchNeedle) &&
			!containsFold(e.Namespace, f.searchNeedle) &&
			!containsFold(e.Name, f.searchNeedle) &&
			!containsFold(e.Action, f.searchNeedle) &&
			!containsFold(e.Summary, f.searchNeedle) &&
			!containsFold(e.Reason, f.searchNeedle) {
			return false
		}
	}
	if f.from != nil && e.Timestamp.Before(*f.from) {
		return false
	}
	if f.to != nil && e.Timestamp.After(*f.to) {
		return false
	}
	return true
}

func computeAuditFacets(entries []audit.Entry) v1.AuditFacets {
	nsSet := make(map[string]struct{})
	actorSet := make(map[string]struct{})
	for _, e := range entries {
		if e.Namespace != "" {
			nsSet[e.Namespace] = struct{}{}
		}
		if e.Actor != "" {
			actorSet[e.Actor] = struct{}{}
		}
	}
	return v1.AuditFacets{
		Namespaces: sortedKeys(nsSet),
		Actors:     sortedKeys(actorSet),
	}
}

func filterAuditEntries(entries []audit.Entry, f auditFilter) []audit.Entry {
	out := make([]audit.Entry, 0, len(entries))
	for _, e := range entries {
		if matchesAuditFilter(e, f) {
			out = append(out, e)
		}
	}
	return out
}

func toV1AuditEntry(e audit.Entry) v1.AuditEntry {
	out := v1.AuditEntry{
		Id:         e.ID,
		Timestamp:  e.Timestamp.UTC(),
		Source:     v1.AuditSource(e.Source),
		Outcome:    v1.AuditOutcome(e.Outcome),
		Actor:      e.Actor,
		ActorEmail: optString(e.ActorEmail),
		Action:     e.Action,
		Namespace:  optString(e.Namespace),
		Name:       optString(e.Name),
		Summary:    e.Summary,
		Reason:     optString(e.Reason),
		HttpMethod: optString(e.HTTPMethod),
		HttpPath:   optString(e.HTTPPath),
	}
	if len(e.ActorGroups) > 0 {
		out.ActorGroups = slices.Clone(e.ActorGroups)
	}
	if e.ResourceKind != "" {
		rk := v1.AuditResourceKind(e.ResourceKind)
		if rk.Valid() {
			out.ResourceKind = &rk
		}
	}
	return out
}

func toV1AuditEntries(entries []audit.Entry) []v1.AuditEntry {
	items := make([]v1.AuditEntry, 0, len(entries))
	for _, e := range entries {
		items = append(items, toV1AuditEntry(e))
	}
	return items
}

func (s *Server) auditStoreMeta() v1.AuditStoreMeta {
	return v1.AuditStoreMeta{
		Backend:               v1.AuditStoreMetaBackend(s.audit.Backend()),
		Capacity:              s.audit.Capacity(),
		RetentionDays:         s.audit.RetentionDays(),
		WebhookCaptureEnabled: s.webhookCaptureEnabled,
	}
}

// ListAuditEntries returns cluster-wide audit trail entries filtered and paginated.
func (s *Server) ListAuditEntries(w http.ResponseWriter, r *http.Request, params v1.ListAuditEntriesParams) {
	if _, ok := auth.PrincipalFromContext(r.Context()); !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized", "missing authenticated principal", nil)
		return
	}

	filter, err := parseAuditFilter(
		params.Source, params.Outcome, params.ResourceKind,
		params.Namespace, params.Action, params.Actor, params.Search,
		params.From, params.To,
	)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error(), nil)
		return
	}

	limit := defaultAuditListLimit
	if params.Limit != nil {
		if *params.Limit < 1 || *params.Limit > maxAuditListLimit {
			writeError(w, http.StatusBadRequest, "bad_request",
				fmt.Sprintf("limit must be between 1 and %d", maxAuditListLimit), nil)
			return
		}
		limit = *params.Limit
	}

	offset := 0
	if params.Offset != nil {
		if *params.Offset < 0 {
			writeError(w, http.StatusBadRequest, "bad_request", "offset must be non-negative", nil)
			return
		}
		offset = *params.Offset
	}

	all, err := s.audit.List(r.Context())
	if err != nil {
		s.log.Error(err, "failed to list audit entries")
		writeError(w, http.StatusServiceUnavailable, "service_unavailable",
			"audit store backend is temporarily unavailable", nil)
		return
	}

	facets := computeAuditFacets(all)
	matched := filterAuditEntries(all, filter)

	total := len(matched)
	start := min(offset, total)
	end := min(start+limit, total)

	writeJSON(w, http.StatusOK, v1.AuditListResponse{
		GeneratedAt: s.clock.Now().UTC(),
		Items:       toV1AuditEntries(matched[start:end]),
		Total:       total,
		Limit:       limit,
		Offset:      offset,
		HasMore:     end < total,
		Store:       s.auditStoreMeta(),
		Facets:      facets,
	})
}

// ExportAuditEntries exports all matching retained audit entries as JSON or formula-safe CSV.
func (s *Server) ExportAuditEntries(w http.ResponseWriter, r *http.Request, params v1.ExportAuditEntriesParams) {
	if _, ok := auth.PrincipalFromContext(r.Context()); !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized", "missing authenticated principal", nil)
		return
	}

	format := v1.ExportAuditEntriesParamsFormatJson
	if params.Format != nil && *params.Format != "" {
		if !params.Format.Valid() {
			writeError(w, http.StatusBadRequest, "bad_request",
				fmt.Sprintf("invalid format %q (expected json or csv)", *params.Format), nil)
			return
		}
		format = *params.Format
	}

	filter, err := parseAuditFilter(
		params.Source, params.Outcome, params.ResourceKind,
		params.Namespace, params.Action, params.Actor, params.Search,
		params.From, params.To,
	)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error(), nil)
		return
	}

	all, err := s.audit.List(r.Context())
	if err != nil {
		s.log.Error(err, "failed to export audit entries")
		writeError(w, http.StatusServiceUnavailable, "service_unavailable",
			"audit store backend is temporarily unavailable", nil)
		return
	}

	facets := computeAuditFacets(all)
	matched := filterAuditEntries(all, filter)
	now := s.clock.Now().UTC()
	filename := fmt.Sprintf("hibernator-audit-%s.%s", now.Format("20060102-150405"), string(format))

	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filename))

	if format == v1.ExportAuditEntriesParamsFormatCsv {
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.WriteHeader(http.StatusOK)

		cw := csv.NewWriter(w)
		_ = cw.Write([]string{
			"id", "timestamp", "source", "outcome", "actor", "actorEmail", "actorGroups",
			"action", "resourceKind", "namespace", "name", "summary", "reason", "httpMethod", "httpPath",
		})
		for _, e := range matched {
			_ = cw.Write([]string{
				sanitizeCSVCell(e.ID),
				sanitizeCSVCell(e.Timestamp.UTC().Format(time.RFC3339)),
				sanitizeCSVCell(e.Source),
				sanitizeCSVCell(e.Outcome),
				sanitizeCSVCell(e.Actor),
				sanitizeCSVCell(e.ActorEmail),
				sanitizeCSVCell(strings.Join(e.ActorGroups, ";")),
				sanitizeCSVCell(e.Action),
				sanitizeCSVCell(e.ResourceKind),
				sanitizeCSVCell(e.Namespace),
				sanitizeCSVCell(e.Name),
				sanitizeCSVCell(e.Summary),
				sanitizeCSVCell(e.Reason),
				sanitizeCSVCell(e.HTTPMethod),
				sanitizeCSVCell(e.HTTPPath),
			})
		}
		cw.Flush()
		return
	}

	items := toV1AuditEntries(matched)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(v1.AuditListResponse{
		GeneratedAt: now,
		Items:       items,
		Total:       len(items),
		Limit:       len(items),
		Offset:      0,
		HasMore:     false,
		Store:       s.auditStoreMeta(),
		Facets:      facets,
	})
}

// sanitizeCSVCell neutralizes spreadsheet formula injection by prefixing cells
// starting with control whitespace ('\t', '\r', '\n') or formula triggers
// ('=', '+', '-', '@'), including after leading whitespace, with a single quote.
func sanitizeCSVCell(s string) string {
	if s == "" {
		return s
	}
	trimmed := strings.TrimLeft(s, " \t\r\n")
	if s[0] == '\t' || s[0] == '\r' || s[0] == '\n' ||
		(trimmed != "" && strings.ContainsRune("=+-@", rune(trimmed[0]))) {
		return "'" + s
	}
	return s
}

// NewAuditDenialRecorder builds an auth.MiddlewareConfig.OnAuthzDenied callback
// that persists 403 Forbidden authorization denials into store.
func NewAuditDenialRecorder(store audit.Store, clk clock.Clock, log logr.Logger) func(r *http.Request, principal *auth.Principal, resource, action, object string) {
	if clk == nil {
		clk = clock.RealClock{}
	}
	if log.GetSink() == nil {
		log = logr.Discard()
	}
	return func(r *http.Request, principal *auth.Principal, resource, action, object string) {
		if store == nil {
			return
		}
		entry := buildAuthzDeniedAuditEntry(clk.Now().UTC(), r, principal, resource, action, object)
		ctx := context.Background()
		if r != nil {
			ctx = r.Context()
		}
		appendCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), auditAppendTimeout)
		defer cancel()
		if err := store.Append(appendCtx, entry); err != nil {
			log.Error(err, "failed to record authz denial audit entry",
				"resource", resource, "action", action, "object", object)
		}
	}
}

func auditActionPrefixForResource(resource string) string {
	switch resource {
	case auth.ResourcePlans:
		return "plan"
	case auth.ResourceExceptions:
		return "exception"
	case auth.ResourceConnectors:
		return "connector"
	default:
		return resource
	}
}

func buildAuthzDeniedAuditEntry(now time.Time, r *http.Request, principal *auth.Principal, resource, action, object string) audit.Entry {
	res := strings.TrimSpace(resource)
	if res == "" {
		res = "unknown"
	}
	act := strings.TrimSpace(action)
	if act == "" {
		act = "unknown"
	}
	obj := strings.TrimSpace(object)
	if obj == "" {
		obj = "*/*"
	}

	var ns, name string
	if !strings.HasPrefix(obj, "/") && strings.Count(obj, "/") == 1 {
		left, right, _ := strings.Cut(obj, "/")
		if left != "" && left != "*" {
			ns = left
		}
		if right != "" && right != "*" {
			name = right
		}
	}

	var httpMethod, httpPath string
	if r != nil {
		httpMethod = r.Method
		httpPath = r.URL.Path
	}

	actionPrefix := auditActionPrefixForResource(res)
	auditAct := act
	if res == auth.ResourcePlans && strings.HasSuffix(httpPath, "/actions/cancel-override") {
		auditAct = "cancel-override"
	}
	auditAction := actionPrefix + "." + auditAct

	entry := audit.Entry{
		Timestamp:    now.UTC(),
		Source:       audit.SourceAPI,
		Outcome:      audit.OutcomeDenied,
		Action:       auditAction,
		ResourceKind: resourceKindForAuthzDenial(res, httpPath),
		Namespace:    ns,
		Name:         name,
		Summary:      fmt.Sprintf("Denied %s on %s", auditAction, obj),
		Reason:       "forbidden",
		HTTPMethod:   httpMethod,
		HTTPPath:     httpPath,
	}
	if principal != nil {
		entry.Actor = principal.Subject
		entry.ActorEmail = principal.Email
		entry.ActorGroups = slices.Clone(principal.Groups)
	}
	return entry
}

func resourceKindForAuthzDenial(resource, httpPath string) string {
	switch resource {
	case auth.ResourcePlans, auth.ResourceRestore, auth.ResourceLogs:
		return string(v1.AuditResourceKindHibernatePlan)
	case auth.ResourceExceptions:
		return string(v1.AuditResourceKindScheduleException)
	case auth.ResourceConnectors:
		if strings.Contains(httpPath, "/connectors/CloudProvider/") {
			return string(v1.AuditResourceKindCloudProvider)
		}
		if strings.Contains(httpPath, "/connectors/K8SCluster/") {
			return string(v1.AuditResourceKindK8SCluster)
		}
		return ""
	default:
		return ""
	}
}

func (s *Server) notifyOrRecordAuthzDenial(r *http.Request, principal *auth.Principal, resource, action, object string) {
	if s.auth != nil && s.auth.HasDenialHook() {
		s.auth.NotifyAuthzDenied(r, principal, resource, action, object)
		return
	}
	entry := buildAuthzDeniedAuditEntry(s.clock.Now().UTC(), r, principal, resource, action, object)
	ctx := context.Background()
	if r != nil {
		ctx = r.Context()
	}
	s.recordAudit(ctx, entry)
}

func (s *Server) recordAPIAudit(
	r *http.Request,
	principal *auth.Principal,
	outcome string,
	action string,
	resourceKind string,
	namespace string,
	name string,
	summary string,
	reason string,
) {
	entry := audit.Entry{
		Timestamp:    s.clock.Now().UTC(),
		Source:       audit.SourceAPI,
		Outcome:      outcome,
		Action:       action,
		ResourceKind: resourceKind,
		Namespace:    namespace,
		Name:         name,
		Summary:      summary,
		Reason:       reason,
	}
	if principal != nil {
		entry.Actor = principal.Subject
		entry.ActorEmail = principal.Email
		entry.ActorGroups = slices.Clone(principal.Groups)
	}
	ctx := context.Background()
	if r != nil {
		entry.HTTPMethod = r.Method
		entry.HTTPPath = r.URL.Path
		ctx = r.Context()
	}
	s.recordAudit(ctx, entry)
}

func (s *Server) recordAudit(ctx context.Context, entry audit.Entry) {
	if s.audit == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	appendCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), auditAppendTimeout)
	defer cancel()
	if err := s.audit.Append(appendCtx, entry); err != nil {
		s.log.Error(err, "failed to record audit entry",
			"action", entry.Action, "outcome", entry.Outcome,
			"namespace", entry.Namespace, "name", entry.Name)
	}
}
