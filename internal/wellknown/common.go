package wellknown

import "time"

const (
	// AppName is the canonical Hibernator application identifier for standard labels.
	AppName = "hibernator"

	// PlanFinalizerName is the finalizer for HibernatePlan resources.
	PlanFinalizerName = "hibernator.ardikabs.com/finalizer"

	// ExceptionFinalizerName is the finalizer for ScheduleException resources.
	ExceptionFinalizerName = "hibernator.ardikabs.com/exception-finalizer"

	// NotificationFinalizerName is the finalizer for HibernateNotification resources.
	NotificationFinalizerName = "hibernator.ardikabs.com/notification-finalizer"

	// FieldIndexExceptionPlanRef is the field index path for ScheduleException.spec.planRef.name.
	// Used by the field indexer to enable efficient lookups of exceptions by plan name.
	FieldIndexExceptionPlanRef = ".spec.planRef.name"

	// FieldIndexPlanConnectorRef is the field index path for active HibernatePlan
	// targets' connector references, valued "<Kind>/<namespace>/<name>".
	// Used by the connector reconciler to find the plans that use a connector.
	FieldIndexPlanConnectorRef = ".spec.targets.connectorRef"

	// RunnerImage is the default runner image.
	RunnerImage = "ghcr.io/ardikabs/hibernator-runner:latest"

	// StreamTokenAudience is the audience for projected SA tokens.
	StreamTokenAudience = "hibernator-control-plane"

	// StreamTokenExpirationSeconds is the token expiration time.
	StreamTokenExpirationSeconds = 600

	// DefaultJobTTLSeconds is the TTL for completed runner jobs (1 hour).
	DefaultJobTTLSeconds = 3600

	// DefaultJobBackoffLimit is the maximum retries for runner jobs.
	DefaultJobBackoffLimit = 3

	// DefaultJobActiveDeadline is the hard execution deadline (ActiveDeadlineSeconds) for runner jobs.
	DefaultJobActiveDeadline = time.Hour

	// DefaultPodStartupTimeout is the maximum time a runner Job's Pod may remain unstarted
	// (Pending, ContainerCreating, ImagePullBackOff, or 0-Pod) before the controller fails
	// the execution and deletes the Job.
	DefaultPodStartupTimeout = 5 * time.Minute

	// RunnerDeadlineGrace is subtracted from JobActiveDeadline when computing the runner
	// container's --timeout flag so the runner attempts graceful cancellation before
	// Kubernetes forcefully terminates the Pod.
	RunnerDeadlineGrace = 90 * time.Second

	// DefaultRecoveryMaxRetryAttempts is the default max retry attempts for recovery.
	DefaultRecoveryMaxRetryAttempts = int32(3)

	// TerminationLogPath is the path where the runner writes its termination message.
	// Ref: https://kubernetes.io/docs/tasks/debug/debug-application/determine-reason-pod-failure/#customizing-the-termination-message
	TerminationLogPath = "/dev/termination-log"

	// ExecutionIDLogPrefix is the prefix used in runner logs to indicate the execution ID.
	ExecutionIDLogPrefix = "execution-id://"

	// MaxCycleHistorySize is the maximum number of past execution cycles to retain in the plan status.
	MaxCycleHistorySize = 5
)
