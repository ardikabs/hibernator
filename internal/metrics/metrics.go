/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package metrics

import (
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"

	ctrlmetrics "sigs.k8s.io/controller-runtime/pkg/metrics"
)

// factory registers all hibernator metrics with controller-runtime's registry.
// The manager's metrics server (/metrics) serves this registry automatically
// based on the --metrics-bind-address flag.
var factory = promauto.With(ctrlmetrics.Registry)

var (
	// ExecutionDuration tracks the duration of hibernation/wakeup operations
	ExecutionDuration = factory.NewHistogramVec(
		prometheus.HistogramOpts{
			Name:    "hibernator_execution_duration_seconds",
			Help:    "Duration of hibernation and wakeup operations",
			Buckets: prometheus.ExponentialBuckets(1, 2, 10), // 1s to ~17m
		},
		[]string{"plan", "operation", "target_type", "status"},
	)

	// ExecutionTotal counts total executions by operation and status
	ExecutionTotal = factory.NewCounterVec(
		prometheus.CounterOpts{
			Name: "hibernator_execution_total",
			Help: "Total number of hibernation and wakeup operations",
		},
		[]string{"plan", "operation", "target_type", "status"},
	)

	// ReconcileTotal counts HibernatePlan reconciliation loops
	ReconcileTotal = factory.NewCounterVec(
		prometheus.CounterOpts{
			Name: "hibernator_reconcile_total",
			Help: "Total number of HibernatePlan reconciliations",
		},
		[]string{"plan", "phase", "result"},
	)

	// ReconcileDuration tracks reconciliation duration
	ReconcileDuration = factory.NewHistogramVec(
		prometheus.HistogramOpts{
			Name:    "hibernator_reconcile_duration_seconds",
			Help:    "Duration of HibernatePlan reconciliation",
			Buckets: prometheus.DefBuckets,
		},
		[]string{"plan", "phase"},
	)

	// ActivePlanGauge tracks the number of active HibernatePlans
	ActivePlanGauge = factory.NewGaugeVec(
		prometheus.GaugeOpts{
			Name: "hibernator_active_plans",
			Help: "Number of active HibernatePlans by phase",
		},
		[]string{"phase"},
	)

	// JobsCreatedTotal counts Jobs created by the controller
	JobsCreatedTotal = factory.NewCounterVec(
		prometheus.CounterOpts{
			Name: "hibernator_jobs_created_total",
			Help: "Total number of runner Jobs created",
		},
		[]string{"plan", "target"},
	)

	// JobFailuresTotal counts Job failures
	JobFailuresTotal = factory.NewCounterVec(
		prometheus.CounterOpts{
			Name: "hibernator_job_failures_total",
			Help: "Total number of runner Job failures",
		},
		[]string{"plan", "target"},
	)

	// WatchableSubscribeTotal counts per-handler invocations on the internal watchable message bus.
	WatchableSubscribeTotal = factory.NewCounterVec(
		prometheus.CounterOpts{
			Name: "hibernator_watchable_subscribe_total",
			Help: "Total number of watchable subscription handler invocations",
		},
		[]string{"runner", "message", "status"}, // status: success | error | panic
	)

	// WatchableSubscribeDuration tracks watchable handler processing time.
	WatchableSubscribeDuration = factory.NewHistogramVec(
		prometheus.HistogramOpts{
			Name:    "hibernator_watchable_subscribe_duration_seconds",
			Help:    "Duration of watchable subscription handler processing",
			Buckets: prometheus.DefBuckets,
		},
		[]string{"runner", "message"},
	)

	// WorkerGoroutinesGauge tracks the number of live Worker goroutines in the Coordinator.
	// Essential for capacity planning and debugging goroutine leaks.
	WorkerGoroutinesGauge = factory.NewGauge(
		prometheus.GaugeOpts{
			Name: "hibernator_worker_goroutines",
			Help: "Number of live plan Worker goroutines managed by the Coordinator",
		},
	)

	// StatusWriterActiveGauge tracks how many objects currently have a live
	// status-writer goroutine. Labels: type (HibernatePlan | ScheduleException),
	// key (namespace/name). Drops to 0 after the idle-TTL grace period expires
	// and auto-removal reclaims the entry.
	//
	// TODO: The "key" label has unbounded cardinality (one
	// unique series per namespace/name). For clusters with many plans this can
	// cause Prometheus memory pressure. Consider removing "key" and relying on
	// the aggregate count per "type", or switching to a label-free gauge that
	// reads Pool.Len() on scrape.
	StatusWriterActiveGauge = factory.NewGaugeVec(
		prometheus.GaugeOpts{
			Name: "hibernator_status_writer_active_objects",
			Help: "Number of objects with an active status-writer goroutine",
		},
		[]string{"type", "key"},
	)

	// StatusWriterUpdatesTotal counts status writes that actually changed the
	// object (non-no-op). Labels: type.
	StatusWriterUpdatesTotal = factory.NewCounterVec(
		prometheus.CounterOpts{
			Name: "hibernator_status_writer_updates_total",
			Help: "Total number of status updates successfully written to the API server",
		},
		[]string{"type", "key"},
	)

	// StatusWriterNoopTotal counts status write attempts that were skipped
	// because the computed status was identical to the current server state.
	// Labels: type.
	StatusWriterNoopTotal = factory.NewCounterVec(
		prometheus.CounterOpts{
			Name: "hibernator_status_writer_noop_total",
			Help: "Total number of status update attempts skipped due to unchanged status",
		},
		[]string{"type", "key"},
	)

	// StatusWriterErrorsTotal counts errors encountered during status writes,
	// broken down by the event where the error occurred.
	// Labels: type, key, event (pre_hook | apply | post_hook).
	StatusWriterErrorsTotal = factory.NewCounterVec(
		prometheus.CounterOpts{
			Name: "hibernator_status_writer_errors_total",
			Help: "Total number of errors during status write operations, by phase",
		},
		[]string{"type", "key", "event"},
	)

	// EnqueueDropTotal counts GenericEvents dropped by channelEnqueuer when the
	// requeue channel buffer is full. A non-zero value signals backpressure on
	// the controller-runtime work queue. Affected plans are reconciled on the
	// next natural trigger (schedule tick, annotation change, etc.), but the
	// time-based requeue was silently skipped.
	// Labels: plan (namespace/name).
	EnqueueDropTotal = factory.NewCounterVec(
		prometheus.CounterOpts{
			Name: "hibernator_enqueue_drop_total",
			Help: "Total number of plan requeue events dropped because the enqueue channel was full",
		},
		[]string{"plan"},
	)

	// NotificationSentTotal counts successfully dispatched notifications.
	// Labels: sink_type (slack, telegram, webhook), event (Start, Success, Failure, Recovery, PhaseChange).
	NotificationSentTotal = factory.NewCounterVec(
		prometheus.CounterOpts{
			Name: "hibernator_notification_sent_total",
			Help: "Total number of notifications successfully sent",
		},
		[]string{"sink_type", "event"},
	)

	// NotificationErrorsTotal counts notification dispatch failures.
	// Labels: sink_type, event.
	NotificationErrorsTotal = factory.NewCounterVec(
		prometheus.CounterOpts{
			Name: "hibernator_notification_errors_total",
			Help: "Total number of notification dispatch failures",
		},
		[]string{"sink_type", "event"},
	)

	// NotificationLatency tracks end-to-end notification dispatch latency (Secret lookup + render + HTTP POST).
	// Labels: sink_type.
	NotificationLatency = factory.NewHistogramVec(
		prometheus.HistogramOpts{
			Name:    "hibernator_notification_latency_seconds",
			Help:    "Notification dispatch latency from submission to HTTP response",
			Buckets: prometheus.DefBuckets,
		},
		[]string{"sink_type"},
	)

	// NotificationDropTotal counts notifications dropped because the dispatcher's
	// dispatch channel was full (backpressure). A non-zero value signals the
	// notification system is overloaded.
	NotificationDropTotal = factory.NewCounterVec(
		prometheus.CounterOpts{
			Name: "hibernator_notification_drop_total",
			Help: "Total number of notifications dropped because the dispatch buffer was full",
		},
		[]string{"sink_type", "event"},
	)

	// NotificationWorkerGoroutinesGauge tracks the number of live keyed stream
	// workers in the notification dispatcher.
	NotificationWorkerGoroutinesGauge = factory.NewGauge(
		prometheus.GaugeOpts{
			Name: "hibernator_notification_worker_goroutines",
			Help: "Number of live per-stream notification worker goroutines",
		},
	)

	// NotificationRateLimitWaitDuration tracks time spent waiting for rate limiter tokens.
	// Labels: sink_name (e.g., "slack-team-channel", "slack-alerts").
	NotificationRateLimitWaitDuration = factory.NewHistogramVec(
		prometheus.HistogramOpts{
			Name:    "hibernator_notification_rate_limit_wait_duration_seconds",
			Help:    "Time spent waiting for rate limiter tokens per sink",
			Buckets: prometheus.DefBuckets,
		},
		[]string{"sink_name"},
	)

	// NotificationRateLimitDelayTotal counts notifications delayed due to rate limiting.
	// Labels: sink_name.
	NotificationRateLimitDelayTotal = factory.NewCounterVec(
		prometheus.CounterOpts{
			Name: "hibernator_notification_rate_limit_delay_total",
			Help: "Total number of notifications delayed due to rate limiting",
		},
		[]string{"sink_name"},
	)

	// PlanOperationTriggerGauge tracks the active OperationTrigger for each plan.
	// Labels: namespace, plan, trigger (Schedule|Revert|Retry|Override|Restart).
	// A plan with no active operation has trigger="none".
	//
	// This enables operators to monitor which control intents are active across the fleet.
	// Example: sum(hibernator_plan_operation_trigger{trigger="Override"}) tells you how
	// many plans are currently under manual override.
	PlanOperationTriggerGauge = factory.NewGaugeVec(
		prometheus.GaugeOpts{
			Name: "hibernator_plan_operation_trigger",
			Help: "Active OperationTrigger per HibernatePlan (1 = active, 0 = inactive)",
		},
		[]string{"namespace", "plan", "trigger"},
	)

	// APIAuthzDecisionsTotal counts Casbin RBAC authorization decisions made by hibernator-api.
	// Labels: resource, action, decision (allow | deny).
	APIAuthzDecisionsTotal = factory.NewCounterVec(
		prometheus.CounterOpts{
			Name: "hibernator_api_authz_decisions_total",
			Help: "Total number of API authorization decisions by resource, action, and decision",
		},
		[]string{"resource", "action", "decision"},
	)

	// APIRBACPolicyValid reports whether the latest Casbin RBAC ConfigMap load succeeded (1)
	// or failed while keeping the previous active policy (0).
	APIRBACPolicyValid = factory.NewGauge(
		prometheus.GaugeOpts{
			Name: "hibernator_api_rbac_policy_valid",
			Help: "Whether the latest Casbin RBAC policy loaded cleanly (1 = valid, 0 = reload failed)",
		},
	)

	// APIRBACReloadTotal counts Casbin RBAC policy reload attempts from the RBAC ConfigMap.
	// Labels: result (success | error).
	APIRBACReloadTotal = factory.NewCounterVec(
		prometheus.CounterOpts{
			Name: "hibernator_api_rbac_reload_total",
			Help: "Total number of Casbin RBAC policy reload attempts by result",
		},
		[]string{"result"},
	)

	// CostRatesDownloadTotal counts per-region rate downloads. The region label is
	// validated against the AWS region pattern before use, so its cardinality is
	// bounded by the regions that managed plans actually use.
	CostRatesDownloadTotal = factory.NewCounterVec(
		prometheus.CounterOpts{
			Name: "hibernator_cost_rates_download_total",
			Help: "Total number of AWS rate downloads by region and result (success|failure|persist_failed)",
		},
		[]string{"region", "result"},
	)

	// CostRatesDownloadBytes counts response bytes read from AWS (price lists and
	// the Spot Advisor), to show how much the runtime catalog downloads.
	CostRatesDownloadBytes = factory.NewCounter(
		prometheus.CounterOpts{
			Name: "hibernator_cost_rates_download_bytes_total",
			Help: "Total response bytes read from AWS for cost rates, after transparent decompression",
		},
	)

	// CostRatesPanicsTotal counts panics recovered on the best-effort pricing
	// path. The routine label is a fixed set (load, sync, price, set_slice), so a
	// non-zero rate means a bug to fix, not a condition the process had to survive.
	CostRatesPanicsTotal = factory.NewCounterVec(
		prometheus.CounterOpts{
			Name: "hibernator_cost_rates_panics_total",
			Help: "Total number of panics recovered in the cost rates path by routine",
		},
		[]string{"routine"},
	)

	// CostRatesLastSuccessTimestamp records when each region was last downloaded.
	// Regions are downloaded once and used as stored, so the value does not advance
	// by itself; a region that never gets a value has not been downloaded by this
	// replica.
	CostRatesLastSuccessTimestamp = factory.NewGaugeVec(
		prometheus.GaugeOpts{
			Name: "hibernator_cost_rates_last_success_timestamp_seconds",
			Help: "Unix time of the last successful rate download per region",
		},
		[]string{"region"},
	)
)
