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
| `GET` | `/api/v1/me` | Any signed-in user | The caller's identity and a summary of what they may do. |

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

### ScheduleExceptions

| Method | Path | Permission | Description |
|--------|------|------------|-------------|
| `GET` | `/api/v1/exceptions` | `exceptions get` | List exceptions, filtered by `namespace`, `plan`, `state` or `type`. |
| `POST` | `/api/v1/exceptions` | `exceptions create` | Create an exception. |
| `GET` | `/api/v1/exceptions/{namespace}/{name}` | `exceptions get` | Exception with its ownership. |
| `PUT` | `/api/v1/exceptions/{namespace}/{name}` | `exceptions update` | Replace the exception spec. |
| `DELETE` | `/api/v1/exceptions/{namespace}/{name}` | `exceptions delete` | Delete the exception. |

### Write errors

Writes to plans and exceptions answer `409` in three cases, told apart by the error `code`: `gitops_managed` when an Argo CD or Flux marker is present, `already_exists` when a create names an existing object, and `conflict` when an update or delete was based on an older `resourceVersion` than the object now has. Reload the object and retry on `conflict`. A request body that is too large answers `413`.

### Connectors

| Method | Path | Permission | Description |
|--------|------|------------|-------------|
| `GET` | `/api/v1/connectors` | `connectors get` | `CloudProvider` and `K8SCluster` resources with their readiness. |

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
