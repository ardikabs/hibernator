# REST API Reference

`hibernator-api` serves a versioned REST and Server-Sent Events (SSE) API under `/api/v1`. It exists for the [Web UI](../user-guides/web-ui.md) and is described by an OpenAPI 3 contract, [`api/openapi/v1/openapi.yaml`](https://github.com/ardikabs/hibernator/blob/main/api/openapi/v1/openapi.yaml), from which the Go server types and the UI's TypeScript client are generated.

!!! note
    The API is meant to be called by `hibernator-ui`, but any Kubernetes ServiceAccount token for the audience `hibernator-api` works, so a script or pipeline can call it too. To automate Hibernator itself, `kubectl`, the [CLI](../user-guides/cli.md) or the Kubernetes API are usually the better fit.

## Authentication

Send a Kubernetes ServiceAccount token, issued for the audience `hibernator-api`, as a bearer token:

```
Authorization: Bearer <serviceaccount-token>
```

For example, `kubectl create token <serviceaccount> --audience hibernator-api`. The API validates it with a Kubernetes TokenReview. The caller is then:

- **The trusted UI ServiceAccount** (`apiServer.auth.trustedServiceAccount`, the UI's own by default): the end user, named by the `X-Hibernator-User` header (required), `X-Hibernator-Email` and `X-Hibernator-Groups` (comma-separated). A request without `X-Hibernator-User` is refused with `401`.
- **Any other ServiceAccount**: that ServiceAccount, with the subject `sa:<namespace>/<name>` and the group `sa-ns:<namespace>`. The `X-Hibernator-*` headers are ignored.

!!! warning
    Because `hibernator-api` trusts `X-Hibernator-*` headers from the trusted UI ServiceAccount, anyone who can obtain an `hibernator-api`-audience token for it (via UI pod compromise or Kubernetes `serviceaccounts/token` permission) can impersonate any user or group. Keep `serviceaccounts/token` and `pods/portforward` RBAC tight, dedicate that ServiceAccount exclusively to `hibernator-ui`, and restrict `hibernator-api:8090` ingress with a NetworkPolicy.

The subject and groups are what the [access policy](../user-guides/web-ui.md#access-control) matches. See [Sessions and API Authentication](../user-guides/web-ui.md#sessions-and-api-authentication).

| Status | Meaning |
|--------|---------|
| `401` | Token missing, invalid, expired, or for another audience. Also a trusted UI request that names no user. |
| `403` | The caller's role does not allow the request. |
| `503` | The token could not be checked because the Kubernetes API was unavailable. |

Errors from `/api/v1` return a JSON body with a machine-readable `code` and a `message`.

## Access Control

Each endpoint checks one permission, written as `resource action` in the [access policy](../user-guides/web-ui.md#access-control). List endpoints return only the objects the caller may `get`, so a restricted user sees a shorter list, not a `403`.

## Endpoints

### Session and health

| Method | Path | Permission | Description |
|--------|------|------------|-------------|
| `GET` | `/api/v1/healthz` | None, no token needed | API and Valkey readiness. |
| `GET` | `/api/v1/me` | Any signed-in user | The caller's identity and a summary of what they may do, per resource; for `plans` this includes the plan actions. |

### Views

| Method | Path | Permission | Description |
|--------|------|------------|-------------|
| `GET` | `/api/v1/status-board` | `statusboard get` | Every visible plan with phase, next event, active exceptions and targets. |
| `GET` | `/api/v1/timeline` | `timeline get` | Projected schedule segments for each plan between `from` and `to`. |
| `GET` | `/api/v1/events/upcoming` | `timeline get` | The next hibernate and wakeup events, soonest first. |

Query parameters:

| Endpoint | Parameters |
|----------|------------|
| `status-board` | `namespace`, `phase`, `availableNow`, `team`, `env`, `connector`, `executor` |
| `timeline` | `from`, `to` (RFC 3339), `namespace`, `plan` |
| `events/upcoming` | `namespace`, `limit` |

The `team` filter matches the value of the first non-empty label among `hibernator.ardikabs.com/team` and `team`. The `env` filter does the same across `hibernator.ardikabs.com/env`, `env` and `environment`.

### HibernatePlans

| Method | Path | Permission | Description |
|--------|------|------------|-------------|
| `GET` | `/api/v1/plans` | `plans get` | List plans, optionally for one `namespace`. |
| `POST` | `/api/v1/plans` | `plans create` | Create a plan. It is labelled `app.kubernetes.io/managed-by: hibernator`. |
| `GET` | `/api/v1/plans/{namespace}/{name}` | `plans get` | Plan with its readiness and ownership. |
| `PUT` | `/api/v1/plans/{namespace}/{name}` | `plans update` | Replace the plan spec. |
| `DELETE` | `/api/v1/plans/{namespace}/{name}` | `plans delete` | Delete the plan. |
| `GET` | `/api/v1/plans/{namespace}/{name}/restore` | `restore get` | The plan's restore data: per target, the resource state saved at hibernation. |
| `POST` | `/api/v1/plans/{namespace}/{name}/actions/{action}` | `plans <action>` | Run a manual action (`suspend`, `resume`, `override`, `cancel-override`, `restart`, `retry`, `revert`). Patches control annotations only. |

#### Plan actions

`POST /api/v1/plans/{namespace}/{name}/actions/{action}` runs the `kubectl hibernator` command of the same name. It sends a JSON merge patch of `metadata.annotations` and nothing else, so it is allowed on GitOps-managed plans: those annotations are not in the Git manifest and a GitOps tool does not revert them. Each action is its own permission on `plans` (`cancel-override` needs `override`), separate from `plans update`.

The body is optional and carries only the fields the action takes; any other field answers `400`.

| Action | Body | Annotations | Precondition |
|--------|------|-------------|--------------|
| `suspend` | `until` (RFC 3339) or `durationSeconds` (required), `reason` (optional, at most 256 characters, default `User initiated`) | sets `suspend-until` (UTC) and `suspend-reason` | not suspended through `spec.suspend` |
| `resume` | none | removes `suspend-until` and `suspend-reason` | a `suspend-until` annotation is set and `spec.suspend` is `false` |
| `override` | `target` (`hibernate` or `wakeup`, required), `until` or `durationSeconds` (optional), `fresh` (optional) | sets `override-action=true` and `override-phase-target`; sets `override-until`, or removes a stale one when no deadline is given; sets `fresh=true` when asked | phase `Active` or `Hibernated`, not suspended |
| `cancel-override` | none | removes `override-action`, `override-phase-target`, `override-until` | an override is active |
| `restart` | `fresh` (optional) | sets `restart=true`, and `fresh=true` when asked | phase `Active` or `Hibernated` with a recorded `status.currentOperation` |
| `retry` | none | sets `retry-now=true` | phase `Error` |
| `revert` | none | sets `revert=true` | phase `Error`, `Hibernating`, or annotation-only `Suspended` (with `suspended-at-phase: Hibernating`); `spec.suspend: true` returns `409 suspended_in_spec` |

```bash
curl -X POST -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" \
  -d '{"durationSeconds": 7200, "reason": "hotfix rollout"}' \
  https://hibernator-api.example.com/api/v1/plans/team-a/nightly/actions/suspend
```

A success answers `200` with `{"action", "message", "plan"}`, where `plan` is the plan after the patch. The controller acts on the change at its next reconcile.

| Status | Code | When |
|--------|------|------|
| `400` | `bad_request` | A missing or invalid parameter, a field the action does not take, or a deadline not in the future. |
| `400` | `validation_failed` | The admission webhook denied the annotations, for example `restart` while an override is active. |
| `409` | `suspended_in_spec` | `suspend`, `resume`, or `revert` on a plan suspended through `spec.suspend: true`. Change the spec instead (in Git when it is GitOps-managed). |
| `409` | `action_not_applicable` | The plan's state does not allow the action, for example `retry` outside `Error`. |

Plans returned by the API carry a `controls` object summarizing these annotations: `suspended` (effective: `spec.suspend` or a future `suspend-until`), `suspendedInSpec`, `suspendUntil`, `suspendReason`, `suspendedAtPhase`, `override` (`target`, `until`) and `pendingAction` (`restart`, `retry` or `revert` not yet picked up). Status board items carry it too.

#### Restore data

`GET /api/v1/plans/{namespace}/{name}/restore` shows what `kubectl hibernator restore list` and `restore inspect` show. It reads the plan's restore ConfigMap, `hibernator-restore-<plan>`, and never changes it. It needs `restore get`, not `plans get`, so a policy can show plans without showing the state of the resources behind them.

```json
{
  "namespace": "team-a",
  "plan": "nightly-shutdown",
  "targets": [
    {
      "target": "database",
      "executor": "rds",
      "inPlan": true,
      "isLive": true,
      "restored": false,
      "version": 2,
      "cycleId": "a1b2c3",
      "createdAt": "2026-12-01T13:00:00Z",
      "capturedAt": "2026-12-03T13:00:05Z",
      "resources": [
        {
          "id": "instance:orders-db",
          "state": {"instanceId": "orders-db", "wasRunning": true, "instanceType": "db.r6g.large"},
          "staleCount": 0,
          "excluded": false,
          "lastReportedAt": "2026-12-03T13:00:04Z"
        }
      ]
    }
  ]
}
```

| Field | Meaning |
|-------|---------|
| `inPlan` | `false` when the entry belongs to a target the plan no longer defines. |
| `isLive` | The data was saved from running resources and no wakeup has used it yet. A new hibernation, or a wakeup of the target, sets it to `false`. |
| `restored` | A wakeup in the current cycle restored this target. It clears when every target is restored. |
| `cycleId` | The hibernation cycle that saved the data. It clears when every target is restored. |
| `resources[].state` | The executor's saved state, as stored. A value that is not a JSON object comes back as `{"value": ...}`. |
| `resources[].staleCount` | Hibernations in a row in which the executor did not report this resource. |
| `resources[].excluded` | The resource is held back from wakeup, for example by `kubectl hibernator restore prune`. |
| `error` | The entry could not be read. The other fields are then empty. |
| `resourceVersion` | Top level. The ConfigMap's `resourceVersion` at read time. Send it back with a change; absent when the plan has no restore data yet. |
| `modifiedBy` | Top level. The subject that last changed the data through the API. Absent when it was never changed that way. |
| `modifiedAt` | Top level. When that change was made, in RFC 3339, UTC. Absent with `modifiedBy`. |

Targets the plan defines come first, in plan order, then any other entries by name. A plan that has never hibernated answers `200` with an empty `targets` list.

| Status | Code | When |
|--------|------|------|
| `401` | `unauthorized` | No valid credentials. |
| `403` | `forbidden` | The caller lacks `restore get` on the plan. |
| `404` | `not_found` | The plan does not exist. |
| `500` | `get_failed` | Reading the plan or its ConfigMap failed. |

| Method | Path | Permission | Description |
|--------|------|------------|-------------|
| `POST` | `/api/v1/plans/{namespace}/{name}/restore/changes` | `restore update` | Apply one edit to a target's restore data. Answers `200` with the same body as `GET .../restore`, read after the write. |
| `GET` | `/api/v1/plans/{namespace}/{name}/restore/export?target=<target>` | `restore get` | The target's entry as JSON, the same bytes `kubectl hibernator restore export` writes, so the CLI can import it. `target` is required. |

The permission object is `<namespace>/<name>`. Resource IDs contain `/`, so the change request names them in the body instead of the path.

```json
{
  "op": "exclude",
  "target": "database",
  "resourceIds": ["instance:orders-db"],
  "resourceVersion": "48213"
}
```

| Field | Meaning |
|-------|---------|
| `op` | One of the operations below. |
| `target` | The target whose entry changes. |
| `resourceVersion` | The `resourceVersion` of the last read. A stale value is refused with `409 restore_changed`. |
| `resourceIds` | The resources the change applies to. |
| `state` | The new saved state, a JSON object, for `editState`. |
| `entry` | The whole entry for the target, for `import`. |

| `op` | Needs | Effect |
|------|-------|--------|
| `exclude` | `resourceIds` | Holds the resources back from the next wakeup. |
| `include` | `resourceIds` | Lets the resources be restored again. |
| `keepOnly` | `resourceIds` | Includes these resources and excludes every other resource of the target, like `restore prune` without `--delete`. |
| `editState` | one `resourceIds` entry, `state` | Replaces the resource's saved state. |
| `remove` | `resourceIds` | Deletes the resources from the entry, like `restore drop`. The call fails without changing anything if one is not in the entry. |
| `import` | `entry` | Replaces the target's whole entry, like `restore import`. An entry that names another target is refused. |

A change is one ConfigMap update, so it applies entirely or not at all. The API reads the plan and the ConfigMap from the API server rather than its cache before it writes.

Errors of `POST .../restore/changes`:

| Status | Code | When |
|--------|------|------|
| `400` | `bad_request` | The body is not valid JSON, or has a field the request does not define. |
| `400` | `validation_failed` | The change cannot be applied: no `target`, a missing `resourceIds`, `state` or `entry` for the `op`, an unknown `op`, a resource not in the entry, an import for another target, not a restore export, or an entry with no `state` object (`"state": {}` is allowed), or a target entry that cannot be read. The Kubernetes API server or the admission webhook rejecting the write also answers `validation_failed`. The message says which. |
| `401` | `unauthorized` | No valid credentials. |
| `403` | `forbidden` | The caller lacks `restore update` on the plan. |
| `404` | `not_found` | The plan, its restore data or the target's entry does not exist. |
| `409` | `restore_changed` | `resourceVersion` is not the ConfigMap's current version, or it changed during the write. Read again and retry. |
| `409` | `plan_busy` | The runner may be reading or writing the data. The message is "Wait until the plan finishes hibernating or waking up." when the plan is `Hibernating` or `WakingUp`, and "Wait until the runner job for this plan finishes." when a target's runner job is still running (it can outlive the phase after a suspension deadline or an error). |
| `409` | `namespace_terminating` or `quota_exceeded` | The Kubernetes API server refused the write for that reason. |
| `413` | `payload_too_large` | The request body is too large. |
| `500` | `get_failed`, `update_failed` or `upstream_forbidden` | Reading the plan or its ConfigMap failed, the write failed, or Kubernetes RBAC denied the write to `hibernator-api`'s own ServiceAccount. |

Errors of `GET .../restore/export`:

| Status | Code | When |
|--------|------|------|
| `400` | `bad_request` | `target` is missing. |
| `401` | `unauthorized` | No valid credentials. |
| `403` | `forbidden` | The caller lacks `restore get` on the plan. |
| `404` | `not_found` | The plan, its restore data or the target's entry does not exist. |
| `500` | `get_failed` | Reading the plan or its ConfigMap failed. |

An `Active` plan can be changed: its data is replaced at the next hibernation. A GitOps-managed plan can be changed too, because the restore ConfigMap is written by the controller and is not in Git. Each change stamps the ConfigMap with these annotations, which `modifiedBy` and `modifiedAt` report:

| Annotation | Value |
|------------|-------|
| `hibernator.ardikabs.com/restore-modified-by` | The subject that made the change. |
| `hibernator.ardikabs.com/restore-modified-at` | When, in RFC 3339, UTC. |

The API writes with the controller's ServiceAccount, so these annotations, not the Kubernetes audit log, say which person made a change.

### ScheduleExceptions

| Method | Path | Permission | Description |
|--------|------|------------|-------------|
| `GET` | `/api/v1/exceptions` | `exceptions get` | List exceptions, filtered by `namespace`, `plan`, `state` or `type`. |
| `POST` | `/api/v1/exceptions` | `exceptions create` | Create an exception. |
| `GET` | `/api/v1/exceptions/{namespace}/{name}` | `exceptions get` | Exception with its ownership. |
| `PUT` | `/api/v1/exceptions/{namespace}/{name}` | `exceptions update` | Replace the exception spec. |
| `DELETE` | `/api/v1/exceptions/{namespace}/{name}` | `exceptions delete` | Delete the exception. |

### Write errors

Writes to plans, exceptions and connectors answer `409` in these cases, told apart by the error `code`:

| Code | When |
|------|------|
| `gitops_managed` | An Argo CD or Flux marker is present. The error carries `ownership`. |
| `already_exists` | A create names an existing object. |
| `conflict` | An update or delete was based on an older `resourceVersion` than the object now has. Reload the object and retry. |
| `connector_in_use` | A connector delete while a plan or `K8SCluster` still uses it. The error carries `usage`, as described under [Connectors](#connectors). |

A request body that is too large answers `413`.

When the Kubernetes API server rejects a create or update, the answer depends on why:

| Status | Code | When |
|--------|------|------|
| `400` | `validation_failed` | The object failed schema validation, or the Hibernator admission webhook denied it. The message carries the reason. |
| `500` | `upstream_forbidden` | Kubernetes RBAC denied the write to `hibernator-api`'s own ServiceAccount. Fix the ServiceAccount's permissions; changing the request does not help. |
| `500` | `create_failed` or `update_failed` | Any other failure. |

The `connector_in_use` check runs in `hibernator-api`, not in the admission webhook, so it only covers deletes made through the API and the Web UI. `kubectl delete` and a GitOps prune still delete a connector that plans use; those plans then report the connector as missing.

### Connectors

| Method | Path | Permission | Description |
|--------|------|------------|-------------|
| `GET` | `/api/v1/connectors` | `connectors get` | `CloudProvider` and `K8SCluster` resources with their readiness, ownership and `usedByCount`, filtered by `namespace` or `kind`. |
| `POST` | `/api/v1/connectors` | `connectors create` | Create a connector. The body names the `kind` and carries `spec.cloudProvider` or `spec.k8sCluster`. It is labelled `app.kubernetes.io/managed-by: hibernator`. |
| `GET` | `/api/v1/connectors/{kind}/{namespace}/{name}` | `connectors get` | Connector with its spec, probe status, conditions, executor access, ownership, usage and a YAML export. |
| `PUT` | `/api/v1/connectors/{kind}/{namespace}/{name}` | `connectors update` | Replace the connector spec. |
| `DELETE` | `/api/v1/connectors/{kind}/{namespace}/{name}` | `connectors delete` | Delete a connector that nothing uses. |

`kind` is `CloudProvider` or `K8SCluster`. The Casbin object is `namespace/name` for both kinds, as in the list.

Connectors reference credentials by Secret name and namespace only. The API never reads, writes or returns a Secret, and needs no `secrets` permission.

The API validates the spec before writing it: an AWS `CloudProvider` needs `accountId`, `region` and at least one of `auth.serviceAccount` (IRSA) or `auth.static.secretRef`; a `K8SCluster` needs exactly one of `eks`, `gke` or `k8s`; `k8s` needs exactly one of `kubeconfigRef` or `inCluster: true`; and `eks` needs `providerRef`. A failed check answers `400`.

`usage` in the response lists the objects that use the connector: HibernatePlans whose target `connectorRef` names it (an empty `connectorRef.namespace` means the plan's namespace) and, for a `CloudProvider`, `K8SCluster`s whose `providerRef` names it. Plans are found across all namespaces. Objects the caller may not `get` are counted in `hiddenCount` and not named. `usedByCount` in the list is the same total. The create and update responses carry `usage` too.

`usage` and `usedByCount` are left out when the API cannot list the plans and clusters that might reference the connector. A missing field means usage is unknown, not that nothing uses the connector. Reads and writes still succeed without it, but a delete answers `500` with code `list_failed` and keeps the connector, because the API cannot check that nothing uses it.

### Executors

| Method | Path | Permission | Description |
|--------|------|------------|-------------|
| `GET` | `/api/v1/executors` | Any signed-in user | Every executor type with its display name, description, the connector kinds it runs against, whether it is a preview, and the JSON Schema of its parameters. |
| `POST` | `/api/v1/executors/{type}/validate` | Any signed-in user | Check a target's `parameters` (the request body) and return `{"errors": [], "warnings": []}`. |

Neither endpoint reads the cluster, so they need no Casbin permission, like `/api/v1/me`.

`validate` runs the same validators as the admission webhook: errors are what it would reject, warnings are what it would admit with a warning, such as an unknown field. An empty body or `null` is checked as a target without `parameters`. `noop` has no validator and always returns no findings. An unknown type answers `404`, and a body that is not a JSON object answers `400`.

Each `schema` is JSON Schema (draft 2020-12), generated from the parameter structs in `pkg/executorparams` by `make generate-executor-schemas`, with a few `x-hibernator-*` keywords for the Web UI:

| Keyword | Meaning |
|---------|---------|
| `x-hibernator-widget` | `labelSelector` (a Kubernetes label selector), `tagSelector` (an AWS tag selector) or `keyValue` (a string map) |
| `x-hibernator-format: go-duration` | A Go duration string such as `10m`; `pattern` holds the accepted syntax |
| `x-hibernator-choices` | On an object: mutually exclusive groups of its fields, as `[{label, options: [{label, description, fields, deprecated}]}]`. Fields no option names are always used. |

The choices only shape the form. The validators decide what is valid.

## Live Streams

Both streams are `text/event-stream` responses. Browsers can use `EventSource`.

### Fleet events

`GET /api/v1/stream/events?namespace=<ns>`

Emits an event when a plan, exception or connector changes or is deleted.

| Event type | Needs permission |
|------------|------------------|
| `plan.updated`, `plan.deleted` | `statusboard get` |
| `exception.updated`, `exception.deleted` | `exceptions get` |
| `connector.updated`, `connector.deleted` | `connectors get` |

Each event carries the resource kind, namespace and name, a timestamp and the object's `resourceVersion`. Treat an event as a hint to reload, not as the new state. The stream only reports changes made while it is open, so reload after a reconnect.

### Runner logs

`GET /api/v1/stream/logs/{namespace}/{plan}/{executionId}` needs `logs get`.

Streams the log lines and progress of a running execution. It follows the execution live and does not replay finished ones.

## Contract Version

The OpenAPI document is at version `1.0.0` and every path is under `/api/v1`.
