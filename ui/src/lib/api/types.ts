import type { components, operations } from "./schema";

export type Schema = components["schemas"];

export type PageInfo = Schema["PageInfo"];
export type ErrorResponse = Schema["ErrorResponse"];
export type HealthResponse = Schema["HealthResponse"];
export type CurrentUserResponse = Schema["CurrentUserResponse"];
export type PermissionRule = Schema["PermissionRule"];

export type OwnershipSource = Schema["OwnershipSource"];
export type OwnershipInfo = Schema["OwnershipInfo"];

export type ReadinessStatus = Schema["ReadinessStatus"];
export type TargetReadiness = Schema["TargetReadiness"];
export type PlanReadiness = Schema["PlanReadiness"];

export type PlanPhase = Schema["PlanPhase"];
export type PlanOperation = Schema["PlanOperation"];
export type OperationTrigger = Schema["OperationTrigger"];
export type ExecutionStrategyType = Schema["ExecutionStrategyType"];
export type BehaviorMode = Schema["BehaviorMode"];
export type ExecutionState = Schema["ExecutionState"];
export type ConnectorKind = Schema["ConnectorKind"];
export type DayOfWeek = Schema["DayOfWeek"];

export type OffHourWindow = Schema["OffHourWindow"];
export type Schedule = Schema["Schedule"];
export type Dependency = Schema["Dependency"];
export type Stage = Schema["Stage"];
export type ExecutionStrategy = Schema["ExecutionStrategy"];
export type Execution = Schema["Execution"];
export type Behavior = Schema["Behavior"];
export type ConnectorRef = Schema["ConnectorRef"];
export type Target = Schema["Target"];
export type HibernatePlanSpec = Schema["HibernatePlanSpec"];
export type ExecutionStatus = Schema["ExecutionStatus"];
export type TargetExecutionResult = Schema["TargetExecutionResult"];
export type ExecutionOperationSummary = Schema["ExecutionOperationSummary"];
export type ExecutionCycle = Schema["ExecutionCycle"];
export type HibernatePlanStatus = Schema["HibernatePlanStatus"];
export type HibernatePlan = Schema["HibernatePlan"];
export type RestoreResource = Schema["RestoreResource"];
export type RestoreTarget = Schema["RestoreTarget"];
export type PlanRestoreResponse = Schema["PlanRestoreResponse"];
export type RestoreChangeRequest = Schema["RestoreChangeRequest"];
export type CreatePlanRequest = Schema["CreatePlanRequest"];
export type PlanAction = Schema["PlanAction"];
export type OverridePhaseTarget = Schema["OverridePhaseTarget"];
export type PlanActionRequest = Schema["PlanActionRequest"];
export type PlanActionResponse = Schema["PlanActionResponse"];
export type PlanControls = Schema["PlanControls"];
export type PlanOverrideControl = Schema["PlanOverrideControl"];
export type UpdatePlanRequest = Schema["UpdatePlanRequest"];

export type ExceptionType = Schema["ExceptionType"];
export type ExceptionState = Schema["ExceptionState"];
export type ExceptionReference = Schema["ExceptionReference"];
export type TargetOverride = Schema["TargetOverride"];
export type ExecutionOverride = Schema["ExecutionOverride"];
export type ScheduleExceptionSpec = Schema["ScheduleExceptionSpec"];
export type ScheduleExceptionStatus = Schema["ScheduleExceptionStatus"];
export type ScheduleException = Schema["ScheduleException"];
export type PlanExceptionCount = Schema["PlanExceptionCount"];
export type ExceptionSummary = Schema["ExceptionSummary"];
export type ExceptionFacets = Schema["ExceptionFacets"];
export type ExceptionListResponse = Schema["ExceptionListResponse"];
export type CreateExceptionRequest = Schema["CreateExceptionRequest"];
export type UpdateExceptionRequest = Schema["UpdateExceptionRequest"];

export type ScheduleEventOperation = Schema["ScheduleEventOperation"];
export type NextScheduleEvent = Schema["NextScheduleEvent"];
export type ActiveExceptionSummary = Schema["ActiveExceptionSummary"];
export type StatusBoardTarget = Schema["StatusBoardTarget"];
export type StatusBoardItem = Schema["StatusBoardItem"];
export type FleetSummary = Schema["FleetSummary"];
export type StatusBoardGroupBy = Schema["StatusBoardGroupBy"];
export type StatusBoardFacets = Schema["StatusBoardFacets"];
export type StatusBoardResponse = Schema["StatusBoardResponse"];

export type CostPriceSource = Schema["CostPriceSource"];
export type CostTargetStatus = Schema["CostTargetStatus"];
export type CostDataFreshness = Schema["CostDataFreshness"];
export type CostUnitEstimate = Schema["CostUnitEstimate"];
export type TargetCostProjection = Schema["TargetCostProjection"];
export type CostCycleProgress = Schema["CostCycleProgress"];
export type PricingData = Schema["PricingData"];
export type PlanCostProjection = Schema["PlanCostProjection"];
export type PlanCostSummary = Schema["PlanCostSummary"];
export type FleetCostSummary = Schema["FleetCostSummary"];

export type TimelineEffectiveState = Schema["TimelineEffectiveState"];
export type TimelineLayer = Schema["TimelineLayer"];
export type TimelineSegment = Schema["TimelineSegment"];
export type TimelineTargetSummary = Schema["TimelineTargetSummary"];
export type TimelinePlanRow = Schema["TimelinePlanRow"];
export type TimelineResponse = Schema["TimelineResponse"];

export type UpcomingEvent = Schema["UpcomingEvent"];
export type UpcomingEventsResponse = Schema["UpcomingEventsResponse"];

export type ConnectorSummary = Schema["ConnectorSummary"];
export type ConnectorSummaryCounts = Schema["ConnectorSummaryCounts"];
export type ConnectorFacets = Schema["ConnectorFacets"];
export type ConnectorListResponse = Schema["ConnectorListResponse"];
export type CloudProviderType = Schema["CloudProviderType"];
export type K8SClusterType = Schema["K8SClusterType"];
export type ExecutorAccess = Schema["ExecutorAccess"];
export type SecretReference = Schema["SecretReference"];
export type ConnectorSpec = Schema["ConnectorSpec"];
export type ConnectorStatus = Schema["ConnectorStatus"];
export type ConnectorReference = Schema["ConnectorReference"];
export type ConnectorUsage = Schema["ConnectorUsage"];
export type Connector = Schema["Connector"];
export type CreateConnectorRequest = Schema["CreateConnectorRequest"];
export type UpdateConnectorRequest = Schema["UpdateConnectorRequest"];

export type ExecutorParameters = Schema["ExecutorParameters"];
export type ExecutorInfo = Schema["ExecutorInfo"];
export type ExecutorListResponse = Schema["ExecutorListResponse"];
export type ExecutorValidationResult = Schema["ExecutorValidationResult"];

export type ActivityCategory = Schema["ActivityCategory"];
export type ActivitySeverity = Schema["ActivitySeverity"];
export type ActivityEventKind = Schema["ActivityEventKind"];
export type ActivityEvent = Schema["ActivityEvent"];
export type ActivityResponse = Schema["ActivityResponse"];
export type ActivityQueryParams = NonNullable<operations["ListActivity"]["parameters"]["query"]>;

export type AuditSource = Schema["AuditSource"];
export type AuditOutcome = Schema["AuditOutcome"];
export type AuditResourceKind = Schema["AuditResourceKind"];
export type AuditEntry = Schema["AuditEntry"];
export type AuditStoreMeta = Schema["AuditStoreMeta"];
export type AuditFacets = Schema["AuditFacets"];
export type AuditListResponse = Schema["AuditListResponse"];
export type AuditQueryParams = NonNullable<operations["ListAuditEntries"]["parameters"]["query"]>;
export type AuditExportFormat = NonNullable<
  NonNullable<operations["ExportAuditEntries"]["parameters"]["query"]>["format"]
>;

export type FleetStreamResourceKind = Schema["FleetStreamResourceKind"];
export type FleetStreamEventType = Schema["FleetStreamEventType"];
export type FleetStreamEvent = Schema["FleetStreamEvent"];
export type ExecutionStreamEventType = Schema["ExecutionStreamEventType"];
export type ExecutionStreamEvent = Schema["ExecutionStreamEvent"];

export interface ParsedApiError {
  status: number;
  code: string;
  message: string;
  ownership?: OwnershipInfo;
  usage?: ConnectorUsage;
}

export function parseApiError(error: unknown, status = 500): ParsedApiError {
  if (error && typeof error === "object") {
    const err = error as Partial<ErrorResponse>;
    if (typeof err.message === "string") {
      return {
        status,
        code: typeof err.code === "string" ? err.code : "api_error",
        message: err.message,
        ownership: err.ownership,
        usage: err.usage,
      };
    }
  }
  return {
    status,
    code: "api_error",
    message: status === 401 ? "Authentication required. Please sign in again." : "Request failed.",
  };
}
