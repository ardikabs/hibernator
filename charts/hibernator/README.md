# Hibernator Operator Helm Chart

![Version: 1.14.0](https://img.shields.io/badge/Version-1.14.0-informational?style=flat-square) ![Type: application](https://img.shields.io/badge/Type-application-informational?style=flat-square) ![AppVersion: 1.14.0](https://img.shields.io/badge/AppVersion-1.14.0-informational?style=flat-square)

A Helm chart for Hibernator Operator - Kubernetes-native time-based infrastructure hibernation.

**Homepage:** <https://github.com/ardikabs/hibernator>

## Maintainers

| Name | Email | Url |
| ---- | ------ | --- |
| ardikabs | <me@ardikabs.com> | <https://github.com/ardikabs> |

## Prerequisites

- Kubernetes 1.33+
- Helm 3.0+
- (Optional) cert-manager 1.7+ for automatic webhook certificate management

## Installation

### Basic Installation

```bash
helm install oci://ghcr.io/ardikabs/charts/hibernator \
  --namespace hibernator-system \
  --create-namespace
```

### Installation with cert-manager

If you have cert-manager installed, the webhook certificates will be automatically managed:

```bash
helm install hibernator hibernator/hibernator \
  --namespace hibernator-system \
  --create-namespace \
  --set webhook.certManager.enabled=true
```

### Installation with Custom Image

```bash
helm install hibernator hibernator/hibernator \
  --namespace hibernator-system \
  --create-namespace \
  --set image.controller.repository=my-registry/hibernator \
  --set image.controller.tag=v0.2.0 \
  --set image.runner.repository=my-registry/hibernator-runner \
  --set image.runner.tag=v0.2.0
```

### Installation with Web UI & API Server

The API Server (`hibernator-api`) and Web UI (`hibernator-ui`) are opt-in. Create a Kubernetes Secret for the OAuth2 credentials, then enable both components:

```bash
kubectl -n hibernator-system create secret generic hibernator-oauth \
  --from-literal=GITHUB_CLIENT_ID="<github-client-id>" \
  --from-literal=GITHUB_CLIENT_SECRET="<github-client-secret>"

helm install hibernator oci://ghcr.io/ardikabs/charts/hibernator \
  --namespace hibernator-system \
  --create-namespace \
  --set valkey.addr=valkey.hibernator-system.svc:6379 \
  --set apiServer.enabled=true \
  --set ui.enabled=true \
  --set ui.publicUrl=https://hibernator.example.com \
  --set ui.oauth.existingSecret=hibernator-oauth
```

`hibernator-api` runs inside the controller pods (the chart passes `--enable-api-server`), so it uses the controller's ServiceAccount and scales with `replicaCount`. Every replica serves the API. With more than one replica, set `valkey.addr` so the cache, live updates and runner logs are shared across replicas; without it each replica only sees its own in-memory state.

There is no key to create or rotate between the UI and the API. The UI pod runs as its own ServiceAccount (`ui.serviceAccount`) and gets a short-lived projected token for the audience `hibernator-api`. `hibernator-api` checks that token with a Kubernetes TokenReview, and takes the names of end users from that one ServiceAccount only (`apiServer.auth.trustedServiceAccount`, which defaults to the UI's). Any other ServiceAccount that presents a token for the same audience signs in as itself, as `sa:<namespace>/<name>`; for example `kubectl create token <sa> --audience hibernator-api`. Because the UI ServiceAccount can name any user, keep the `serviceaccounts/token` permission on it tight. The controller needs `create` on `tokenreviews`, which the chart grants when `rbac.create` is true.

The UI signs its session cookie with a key of its own that nothing else uses (`ui.session`). The chart generates it on first install and keeps it across upgrades by reading it back from the cluster. `helm template` and Argo CD cannot read the cluster, so a new key would be generated on every render and sign everyone out: there, set `ui.session.existingSecret` to a Secret holding a key named `session-secret` (at least 32 characters).

To manage the key outside the chart entirely, set `ui.session.create=false` and leave `existingSecret` empty. The chart then creates no Secret and sets no `BFF_SESSION_SECRET`, so you supply it through `ui.extraEnv`, for example:

```yaml
ui:
  session:
    create: false
  extraEnv:
    - name: BFF_SESSION_SECRET
      valueFrom:
        secretKeyRef:
          name: my-ui-session
          key: session-secret
```

The chart fails to render if `BFF_SESSION_SECRET` is missing from `ui.extraEnv` in that mode.

#### Delegating sign-in to an auth proxy

If a gateway in front of the UI already owns single sign-on (for example oauth2-proxy with Dex), the UI can trust the Dex JWT it forwards instead of running GitHub or GitLab sign-in. Enable `ui.authProxy`:

```yaml
ui:
  authProxy:
    enabled: true
    jwksUrl: https://dex.example.com/keys
    jwtIssuer: https://dex.example.com
    jwtAudience: hibernator-gateway
    logoutUrl: https://hibernator.example.com/oauth2/sign_out
```

When `ui.authProxy.enabled` is `true`, the chart sets the `AUTH_PROXY_*` environment variables, skips creating the session Secret (`<ui fullname>-session`), and omits `ui.session` (`BFF_SESSION_*`) and `ui.oauth` environment variables. All four `ui.authProxy.*` fields are required unless supplied through `ui.extraEnv` (the chart fails to render otherwise). See [Delegating sign-in to an auth proxy](https://ardikabs.github.io/hibernator/user-guides/web-ui/#delegating-sign-in-to-an-auth-proxy) in the Web UI guide for the checks, the gateway's part and troubleshooting.

#### Deploying with a path prefix

The chart ships no Ingress or HTTPRoute for the UI (only the `hibernator-ui` Service on port 3000), so the routes are yours. To serve the console under a prefix such as `/team-a/hibernator`, you need **two** routes to the same Service:

| Route | Forward | Gateway must |
| --- | --- | --- |
| `/<prefix>/*` | `hibernator-ui:3000` | strip `/<prefix>`; set `X-Forwarded-Prefix: /<prefix>` (overwrite any client value) |
| `/_hibernator/*` | `hibernator-ui:3000` | nothing (no strip needed) |

Without the second route the page loads without JavaScript or CSS. The image is built once and works under any prefix because its assets always load from the fixed `/_hibernator` namespace. Details, caching and auth notes, and Gateway API and Traefik examples: [UI README](https://github.com/ardikabs/hibernator/blob/main/ui/README.md#serving-under-a-sub-path).

#### Session lifetime and Valkey

By default the UI issues one session cookie that lasts 15 minutes and nothing renews it, so users sign in again when it expires, and logout does not revoke a copied cookie. Give the UI a Valkey address (`ui.session.valkey`) and it switches to refresh mode: a short access cookie (5 minutes), renewed by the BFF through a **single-use rotating refresh token** that the server can revoke. Every refresh rotates the refresh token (with a 15-second grace window for concurrent browser tabs); replaying an already-used token outside the grace window revokes the entire session. A session expires after 1 day without use (`ui.session.idleTimeoutSeconds`) and never outlives 7 days (`ui.session.maxAgeSeconds`). `ui.session.valkey` is separate from the top-level `valkey` value, which configures the controller and `hibernator-api`; both can point at the same Valkey.

The address may carry credentials, so keep it in a Secret:

```bash
kubectl -n hibernator-system create secret generic hibernator-ui-valkey \
  --from-literal=valkey-addr="valkey.hibernator-system.svc:6379"
```

```yaml
ui:
  session:
    # enforceServerSession: false # set true to fail closed with 503 when the session store is down
    valkey:
      existingSecret: hibernator-ui-valkey
      # secretKey: valkey-addr
```

The UI takes the same address forms as the controller's `VALKEY_ADDR`: `valkey://user:password@host:port` (`valkeys://` turns on TLS). It also accepts `redis://` and `rediss://` URLs, `user:password@host:port`, `host:port` and a bare host (port `6379` by default), with credentials optionally percent-encoded and a `/<db>` path for the database number. An address that cannot be parsed makes the UI pod not Ready: the readiness probe answers 503 with `BFF_VALKEY_ADDR is not a valid Valkey address` (an unreachable but well-formed address does not affect readiness). For an address without credentials, `ui.session.valkey.addr` is enough. `ui.session.ttlSeconds`, `idleTimeoutSeconds` and `maxAgeSeconds` are empty by default so the UI's own defaults apply (300, 86400 and 604800 seconds in refresh mode; `ttlSeconds` is 900 in fixed mode and for best-effort fallback sessions). The UI pod is not Ready for an invalid value: `ttlSeconds` must be a positive integer of at most 86400 in both modes, and in refresh mode the idle timeout must not be shorter than the access lifetime, the cap at most 2592000 (30 days) and not shorter than the idle timeout. The readiness probe answers 503 and names the variable, for example `BFF_SESSION_TTL_SECONDS must be at most 86400`; it is also in the pod log.

By default (`ui.session.enforceServerSession: false`), the session store is **best-effort**: if it becomes unreachable, pods stay Ready, active users keep working until their access cookie expires, a page load whose access cookie expired clears the hint and shows the sign-in card, and sign-in falls back to a fixed-mode cookie (900 seconds by default, no refresh or server-side revoke) until the store returns. Set `ui.session.enforceServerSession: true` (`BFF_ENFORCE_SERVER_SESSION=true`) to **enforce fail-closed** behavior instead: sign-in, the refresh bounce (`GET /api/auth/refresh`) and logout revoke answer 503 while the store is down, never fall back to fixed mode, and reject sid-less cookies.

**The session store is a trust anchor.** The UI trusts the identity it reads from Valkey, so whoever can write `hibernator:ui:sess:*` can create sessions. On a Valkey shared with the controller and `hibernator-api`, use ACLs: a UI user limited to `~hibernator:ui:*`, and the other users denied that pattern. A Valkey ACL key pattern only allows, so the other users list the patterns they do use, and the `default` user is switched off. The controller and `hibernator-api` use the keys `hibernator:view*`, `hibernator:exec:*`, `hibernator:activity:*`, and `hibernator:audit:*`, and the channels `hibernator:*`. Keep controller credentials in a Secret via `valkey.existingSecret` (key `valkey-addr` by default, mirroring `ui.session.valkey.existingSecret`). Alternatively, set `valkey.deployment.enabled: true` to deploy an optional in-cluster Valkey managed by this chart—it automatically configures these two ACL-isolated users and wires both the controller (`VALKEY_ADDR`) and the Web UI (`BFF_VALKEY_ADDR`, when `ui.session.valkey` is unset); pass `valkey.deployment.auth.existingSecret` in GitOps/Argo CD setups so generated passwords do not rotate on render. The bundled Valkey is ephemeral by default (`--save "" --appendonly no --maxmemory 128mb --maxmemory-policy volatile-lru` on `emptyDir`); to enable persistence or custom tuning, opt out of the built-in flags with `valkey.deployment.args`, inject extra variables with `valkey.deployment.extraEnv`, and replace the `data` volume with a PVC via `valkey.deployment.volumes` (plus `valkey.deployment.strategy: { type: Recreate }` for RWO PVCs). For an external Valkey, configure ACLs as follows:

```
# UI: the session keys and nothing else. No pub/sub channels, no other commands.
ACL SETUSER hibernator-ui on >UI-PASSWORD ~hibernator:ui:* -@all +eval +hmget +hget +hset +del +pexpire +time +info
# Controller and hibernator-api: their own keys and channels, not hibernator:ui:*.
ACL SETUSER hibernator on >CONTROLLER-PASSWORD ~hibernator:view* ~hibernator:exec:* ~hibernator:activity:* ~hibernator:audit:* &hibernator:* +@all -@dangerous
ACL SETUSER default off
```

The UI user's command list is the whole set the session store runs (`EVAL` for two Lua scripts that call `TIME`, `HMGET`, `HSET`, `DEL` and `PEXPIRE`, plus `DEL`); `INFO` is only the driver's connection check. It is tested against `valkey/valkey:8`. This is guidance, not enforcement. Adjust the controller user to the keys and commands your deployment uses, and pair the ACL with a NetworkPolicy and TLS to Valkey. Never expose Valkey.

Key risks to know before you rely on this:

- **A copied refresh token works until the next refresh, then reuse revokes the session.** Single-use rotation detects replay of any previously rotated token (outside the 15-second multi-tab grace window) and deletes `hibernator:ui:sess:<sid>`, signing out both attacker and user. While the user is completely idle (up to `idleTimeoutSeconds`), a stolen token is undetected until either side refreshes again; delete the key manually (`valkey-cli DEL hibernator:ui:sess:<sid>`) to revoke immediately.
- **A leaked `BFF_SESSION_SECRET` can mint sessions.** Anyone holding the signing key can sign an access cookie for any user and any groups; the design does not mitigate this. Keep it in a Secret and restrict who can read it.
- **Best-effort session store fallback (default):** If the store is down at sign-in and `ui.session.enforceServerSession` is `false`, the BFF issues a fixed cookie that cannot be revoked server-side. Set `ui.session.enforceServerSession: true` if you prefer failing closed with 503.

**Recommended production setup:** Enable refresh mode via `ui.session.valkey.existingSecret` over TLS (`valkeys://`/`rediss://`) with the ACL above (shortens access cookie exposure to 5 min, adds single-use rotation and real revocation, and isolates session keys); supply `ui.session.existingSecret` (prevents Argo CD/`helm template` from rotating the signing key on every sync); set `ui.publicUrl` to your HTTPS origin (pins OAuth callbacks and CSRF `Origin` checks); set `apiServer.rbacPolicy.defaultRole: ""` (avoids granting cluster-wide read access by default); and set `ui.session.enforceServerSession: true` if strict fail-closed revocation matters more than surviving a best-effort cache outage.

The UI is meant as an internal service, reachable only from your network or a VPN, served over TLS. See [Sessions and security](https://github.com/ardikabs/hibernator/blob/main/ui/README.md#sessions-and-security) in the UI README for the full table of considerations and how to revoke a session.

See the [Web UI guide](https://ardikabs.github.io/hibernator/user-guides/web-ui/) for sign-in, access control and troubleshooting.

Access is governed by the Casbin policy in `apiServer.rbacPolicy.policyCSV`. Bind roles in `g` lines using the subjects `hibernator-ui` puts in the session token:

| Subject | Source |
|---------|--------|
| `team:<org>/<team-slug>` | GitHub team membership |
| `org:<org>` | GitHub organization membership |
| `group:<full/group/path>` | GitLab group membership |
| `github:<login>` / `gitlab:<username>` | A single user |

```yaml
apiServer:
  rbacPolicy:
    policyCSV: |
      p, role:admin, *, *, */*, allow
      g, team:my-org/platform-admins, role:admin
```

## Values

| Key | Type | Default | Description |
|-----|------|---------|-------------|
| affinity | object | `{}` | Affinity rules for the operator pods. Adjust this to control pod placement based on node labels, topology, etc. |
| annotations | object | `{}` | Additional annotations to apply to all resources |
| apiServer | object | See values.yaml | Configuration for the optional Hibernator API Server (hibernator-api) providing REST & SSE endpoints for the Web UI. It runs inside the controller pods (--enable-api-server) on every replica and uses the controller's ServiceAccount, resources and scheduling settings. |
| apiServer.auth | object | `{"audience":"hibernator-api","trustedServiceAccount":{"name":"","namespace":""}}` | How hibernator-api authenticates callers: with a Kubernetes ServiceAccount token that it checks with a TokenReview, so no key is shared with the UI. |
| apiServer.auth.trustedServiceAccount | object | This chart's Web UI ServiceAccount | The only ServiceAccount allowed to name end users in request headers. Any other ServiceAccount authenticates as itself, as `sa:<namespace>/<name>`. |
| apiServer.auth.trustedServiceAccount.name | string | `""` | Name of the trusted ServiceAccount. Defaults to the Web UI ServiceAccount; set it to use an externally deployed UI. |
| apiServer.auth.trustedServiceAccount.namespace | string | `""` | Namespace of the trusted ServiceAccount. Defaults to the release namespace. |
| apiServer.costDefaultRegion | string | `"us-east-1"` | Default AWS region used for best-effort cost projections when a target's connector does not specify one, or when the connector's region is absent from the cost model. |
| apiServer.costModel | object | `{"dir":"/var/lib/hibernator/cost-model","emptyDirSizeLimit":"32Mi","enabled":true,"image":{"pullPolicy":"Always","repository":"ghcr.io/ardikabs/hibernator-cost-model","tag":"v1"},"mountMode":"initContainer"}` | Pre-built curated cost model data (manifest.json + per-region aws/<region>.json) read from local disk at startup. The controller never downloads pricing data from AWS at runtime. |
| apiServer.costModel.dir | string | `"/var/lib/hibernator/cost-model"` | Directory where the cost model is mounted inside the controller container. |
| apiServer.costModel.emptyDirSizeLimit | string | `"32Mi"` | Size limit of the emptyDir volume used when apiServer.costModel.mountMode is "initContainer". |
| apiServer.costModel.image | object | `{"pullPolicy":"Always","repository":"ghcr.io/ardikabs/hibernator-cost-model","tag":"v1"}` | OCI image holding the pre-built cost model under /rates. |
| apiServer.costModel.image.pullPolicy | string | `"Always"` | Image pull policy for hibernator-cost-model. |
| apiServer.costModel.image.repository | string | `"ghcr.io/ardikabs/hibernator-cost-model"` | Container/OCI image repository for hibernator-cost-model. |
| apiServer.costModel.image.tag | string | `"v1"` | Container/OCI image tag for hibernator-cost-model. Uses the floating "v1" tag by default; pin a dated snapshot such as "v1-20261215" for deterministic GitOps deployments. |
| apiServer.costModel.mountMode | string | `"initContainer"` | How the cost model OCI image is mounted into the controller pod: - "initContainer": (K8s < 1.35) copies /rates from the cost-model image into an emptyDir volume. - "imageVolume": (K8s 1.35+ / containerd 2.2+ KEP-4639) mounts the OCI image directly as a read-only image volume. - "none": skip mounting a volume (provide the directory via another mechanism). |
| apiServer.enabled | bool | `false` | Serve hibernator-api from the controller pods and create its Service and Casbin policy ConfigMap. It needs the UI ServiceAccount to trust (see apiServer.auth.trustedServiceAccount); rendering fails when that cannot be determined. |
| apiServer.port | int | `8090` | Controller container port that hibernator-api binds to (named http-api). |
| apiServer.rbacPolicy | object | See values.yaml | Casbin RBAC policy ConfigMap configuration (hot-reloaded by hibernator-api). |
| apiServer.rbacPolicy.configMapName | string | `"hibernator-rbac-cm"` | Name of the Casbin RBAC policy ConfigMap. |
| apiServer.rbacPolicy.create | bool | `true` | Whether to create the Casbin RBAC policy ConfigMap. |
| apiServer.rbacPolicy.defaultRole | string | `"role:readonly"` | Baseline role granted to every authenticated user, in addition to any roles bound to them. Set it to an empty string to grant nothing by default. |
| apiServer.rbacPolicy.policyCSV | string | See values.yaml | Casbin RBAC policy rules in Argo CD-style CSV format (p, sub, res, act, obj, eft and g, sub, role). Subjects in `g` lines must match the claims minted by hibernator-ui: `team:<org>/<team-slug>` and `org:<org>` (GitHub), `group:<full/group/path>` (GitLab), or a single user as `github:<login>` / `gitlab:<username>`. |
| apiServer.service | object | `{"port":8090,"type":"ClusterIP"}` | Kubernetes Service configuration for hibernator-api. |
| apiServer.service.port | int | `8090` | Kubernetes Service port for hibernator-api. |
| apiServer.service.type | string | `"ClusterIP"` | Kubernetes Service type for hibernator-api. |
| autoscaling | object | `{"enabled":false,"maxReplicas":4,"minReplicas":2,"targetCPUUtilizationPercentage":80,"targetMemoryUtilizationPercentage":80}` | Enable Horizontal Pod Autoscaler for the operator deployment. Adjust the parameters based on your expected load and cluster capacity. |
| controlPlane | object | `{"endpoint":"hibernator.hibernator-system.svc","logging":{"format":"json","level":"info","time":"epoch"},"scheduleBufferDuration":"1m"}` | The Control plane configuration |
| controlPlane.endpoint | string | `"hibernator.hibernator-system.svc"` | Endpoint for the runner to connect to the control plane. This should be the service DNS name of the control plane service (e.g., hibernator-control-plane.hibernator-system.svc) or an external endpoint if using a remote control plane. |
| controlPlane.logging | object | `{"format":"json","level":"info","time":"epoch"}` | Logging configuration for the control plane, including log level, format, and time encoding. |
| controlPlane.scheduleBufferDuration | string | `"1m"` | Buffer duration to add to scheduled times to account for scheduling delays (e.g., 1m for 1 minute) |
| crds | object | `{"create":true,"upgrade":true}` | Custom Resource Definitions configuration |
| extraEnv | list | `[]` | Additional environment variables for the controller container. hibernator-api runs in this container, so this covers both. |
| fullnameOverride | string | `""` | Optional override for the full resource names generated by the chart. This can be used to set a specific name for all resources created by the chart, bypassing the default naming convention that includes the release name and chart name. |
| image.controller.pullPolicy | string | `"IfNotPresent"` |  |
| image.controller.repository | string | `"ghcr.io/ardikabs/hibernator"` |  |
| image.controller.tag | string | `""` |  |
| image.runner.pullPolicy | string | `"Always"` |  |
| image.runner.repository | string | `"ghcr.io/ardikabs/hibernator-runner"` |  |
| image.runner.tag | string | `""` |  |
| image.ui | object | `{"pullPolicy":"IfNotPresent","repository":"ghcr.io/ardikabs/hibernator-ui","tag":""}` | Container image configuration for hibernator-ui (used when ui.enabled=true). |
| image.ui.pullPolicy | string | `"IfNotPresent"` | Image pull policy for hibernator-ui. |
| image.ui.repository | string | `"ghcr.io/ardikabs/hibernator-ui"` | Container image repository for hibernator-ui. |
| image.ui.tag | string | `""` | Image tag for hibernator-ui (defaults to chart appVersion when empty). |
| imagePullSecrets | list | `[]` | Optional array of image pull secrets for private registries. Example: |
| labels | object | `{}` | Additional labels to apply to all resources |
| nameOverride | string | `""` | Optional overrides for the resource names generated by the chart. This can be useful to avoid naming conflicts or to follow specific naming conventions in your cluster. |
| nodeSelector | object | `{}` | Node selector for the operator pods. Adjust this to target specific nodes in your cluster if needed. |
| operator | object | `{"connector":{"maxConcurrentProbes":5,"probeTimeout":"30s","probeUnreferenced":false,"resyncInterval":"15m"},"jobResources":{"connectorProbe":{},"default":{"limits":{"memory":"512Mi"},"requests":{"cpu":"50m","memory":"128Mi"}},"hibernatePlan":{}},"leaderElection":{"enabled":true,"namespace":""},"runner":{"activeDeadline":"1h","podStartupTimeout":"5m"},"syncPeriod":"10h","workers":1}` | The Operator configuration |
| operator.connector | object | `{"maxConcurrentProbes":5,"probeTimeout":"30s","probeUnreferenced":false,"resyncInterval":"15m"}` | Connector readiness probe configuration |
| operator.connector.maxConcurrentProbes | int | `5` | Maximum number of probe Jobs running at once |
| operator.connector.probeTimeout | string | `"30s"` | Timeout for a single probe |
| operator.connector.probeUnreferenced | bool | `false` | Probe connectors that no active HibernatePlan uses. By default they are skipped and report NotInUse |
| operator.connector.resyncInterval | string | `"15m"` | How often each CloudProvider/K8SCluster is re-probed |
| operator.jobResources | object | `{"connectorProbe":{},"default":{"limits":{"memory":"512Mi"},"requests":{"cpu":"50m","memory":"128Mi"}},"hibernatePlan":{}}` | Shared resource defaults and optional workload overrides for runner Jobs. Invalid JSON or quantities are logged and fall back to built-in defaults. |
| operator.jobResources.connectorProbe | object | `{}` | Optional resource overrides for connector probe Jobs. Omitted resource entries inherit from `operator.jobResources.default`. |
| operator.jobResources.default | object | `{"limits":{"memory":"512Mi"},"requests":{"cpu":"50m","memory":"128Mi"}}` | Shared runner Job resource defaults. CPU limits are unset unless explicitly set in a workload override. |
| operator.jobResources.hibernatePlan | object | `{}` | Optional resource overrides for HibernatePlan execution Jobs. Omitted resource entries inherit from `operator.jobResources.default`. |
| operator.leaderElection | object | `{"enabled":true,"namespace":""}` | Leader election configuration |
| operator.leaderElection.enabled | bool | `true` | Set to true to enable leader election for the operator. This is required when running multiple replicas to ensure only one active controller. |
| operator.runner | object | `{"activeDeadline":"1h","podStartupTimeout":"5m"}` | Runner Job reliability and timeout configuration |
| operator.runner.activeDeadline | string | `"1h"` | Hard execution deadline (ActiveDeadlineSeconds) for HibernatePlan runner Jobs |
| operator.runner.podStartupTimeout | string | `"5m"` | Maximum time a runner Job's Pod may remain unstarted before failing |
| operator.syncPeriod | string | `"10h"` | Sync period for reconciliation |
| operator.workers | int | `1` | Number of concurrent reconciliations |
| podAnnotations | object | `{}` | Additional annotations to add to the operator pods |
| podSecurityContext | object | `{"fsGroup":65532,"runAsNonRoot":true,"runAsUser":65532}` | Security context for the operator pods. By default, it runs as non-root with a specific user and group ID for better security. |
| rbac.create | bool | `true` |  |
| replicaCount | int | `3` | set to 3 for HA deployment, but can be set to 1 for development or testing environments. When using replicaCount > 1, ensure that leaderElection.enabled is set to true to avoid multiple active controllers. |
| resources | object | `{"controller":{"limits":{"cpu":"500m","memory":"512Mi"},"requests":{"cpu":"250m","memory":"256Mi"}},"runner":{"limits":{"cpu":"1000m","memory":"1Gi"},"requests":{"cpu":"500m","memory":"512Mi"}}}` | Resource requests and limits for the operator containers. Adjust these based on your cluster size and expected workload. |
| runnerServiceAccount | object | `{"annotations":{},"create":true,"name":"hibernator-runner"}` | Configuration for the Service Account used by the runner pods. Similar to serviceAccount but for the runner. |
| runnerServiceAccount.annotations | object | `{}` | An extras annotations for the runner Service Account For example, if you want to use IRSA for the runner, you can add the following annotation:   eks.amazonaws.com/role-arn: arn:aws:iam::ACCOUNT_ID:role/hibernator-runner |
| runnerServiceAccount.create | bool | `true` | Whether to create a Service Account for the runner pods. |
| runnerServiceAccount.name | string | `"hibernator-runner"` | The name of the Service Account to use for the runner pods. If create is true, this will be the name of the created Service Account. If create is false, this must be set to an existing Service Account name. |
| securityContext | object | `{"allowPrivilegeEscalation":false,"capabilities":{"drop":["ALL"]},"readOnlyRootFilesystem":true}` | Security context for the operator containers. |
| serviceAccount | object | `{"annotations":{},"create":true,"name":""}` | Configuration for the Service Account used by the controller. This includes options for creating a new Service Account, adding annotations (e.g., for IRSA on AWS), and specifying an existing Service Account name if not creating a new one. |
| serviceAccount.annotations | object | `{}` | IRSA annotations for AWS (uncomment and fill if using AWS) eks.amazonaws.com/role-arn: arn:aws:iam::ACCOUNT_ID:role/hibernator-controller |
| serviceAccount.create | bool | `true` | Whether to create a Service Account for the controller. If false, you must provide an existing Service Account name in serviceAccount.name. |
| serviceAccount.name | string | `""` | The name of the Service Account to use for the controller. If create is true, this will be the name of the created Service Account. If create is false, this must be set to an existing Service Account name. |
| tolerations | list | `[]` | Tolerations for the operator pods. Adjust this to allow the operator to run on tainted nodes if needed. |
| ui | object | `{"affinity":{},"apiToken":{"expirationSeconds":3600},"apiUrl":"","authProxy":{"enabled":false,"jwksUrl":"","jwtAudience":"","jwtIssuer":"","logoutUrl":""},"enabled":false,"extraEnv":[],"nodeSelector":{},"oauth":{"existingSecret":"","github":{"apiUrl":"https://api.github.com","baseUrl":"https://github.com"},"gitlab":{"baseUrl":"https://gitlab.com"}},"podAnnotations":{},"port":3000,"publicUrl":"","replicaCount":2,"resources":{"limits":{"cpu":"500m","memory":"512Mi"},"requests":{"cpu":"100m","memory":"128Mi"}},"service":{"port":3000,"type":"ClusterIP"},"serviceAccount":{"annotations":{},"create":true,"name":""},"session":{"create":true,"enforceServerSession":false,"existingSecret":"","idleTimeoutSeconds":"","maxAgeSeconds":"","secretKey":"session-secret","ttlSeconds":"","valkey":{"addr":"","existingSecret":"","secretKey":"valkey-addr"}},"tolerations":[]}` | Configuration for the optional Hibernator Web UI (hibernator-ui Next.js BFF). |
| ui.affinity | object | `{}` | Affinity rules for hibernator-ui pods. |
| ui.apiToken | object | `{"expirationSeconds":3600}` | The ServiceAccount token the BFF presents to hibernator-api. |
| ui.apiToken.expirationSeconds | int | `3600` | Lifetime of the projected token. The kubelet rotates it before it expires. At least 600. |
| ui.apiUrl | string | `""` | Upstream hibernator-api URL (server-side only). Defaults to the in-cluster apiserver Service URL when empty. |
| ui.authProxy | object | `{"enabled":false,"jwksUrl":"","jwtAudience":"","jwtIssuer":"","logoutUrl":""}` | Delegate sign-in to an external auth proxy (e.g. oauth2-proxy with Dex) that forwards a verified JWT in `Authorization: Bearer`. When enabled, the chart sets `AUTH_PROXY_*`, skips creating the session Secret and `BFF_SESSION_SECRET`, and omits `ui.session` and `ui.oauth` env vars. |
| ui.authProxy.enabled | bool | `false` | Enable auth proxy mode (`AUTH_PROXY_ENABLED=true`). Takes precedence over `ui.oauth` and disables BFF cookie sessions. |
| ui.authProxy.jwksUrl | string | `""` | URL of the JWKS endpoint used to verify forwarded JWTs (`AUTH_PROXY_JWKS_URL`). Required when `ui.authProxy.enabled` is true (unless provided via `ui.extraEnv`). |
| ui.authProxy.jwtAudience | string | `""` | Audience value that the forwarded JWT's `aud` claim must contain (`AUTH_PROXY_JWT_AUDIENCE`). Required when `ui.authProxy.enabled` is true (unless provided via `ui.extraEnv`). |
| ui.authProxy.jwtIssuer | string | `""` | Exact `iss` claim expected on forwarded JWTs (`AUTH_PROXY_JWT_ISSUER`). Required when `ui.authProxy.enabled` is true (unless provided via `ui.extraEnv`). |
| ui.authProxy.logoutUrl | string | `""` | URL where Sign out redirects the browser, e.g. oauth2-proxy's `sign_out` endpoint (`AUTH_PROXY_LOGOUT_URL`). Required when `ui.authProxy.enabled` is true (unless provided via `ui.extraEnv`). |
| ui.enabled | bool | `false` | Enable the Hibernator Web UI Deployment and Service. |
| ui.extraEnv | list | `[]` | Additional environment variables to pass to the hibernator-ui container. |
| ui.nodeSelector | object | `{}` | Node selector for hibernator-ui pods. |
| ui.oauth | object | `{"existingSecret":"","github":{"apiUrl":"https://api.github.com","baseUrl":"https://github.com"},"gitlab":{"baseUrl":"https://gitlab.com"}}` | OAuth2 provider configuration for GitHub and/or GitLab login. |
| ui.oauth.existingSecret | string | `""` | Name of an existing Kubernetes Secret containing optional keys GITHUB_CLIENT_ID, GITHUB_CLIENT_SECRET, GITLAB_CLIENT_ID, GITLAB_CLIENT_SECRET. |
| ui.oauth.github | object | `{"apiUrl":"https://api.github.com","baseUrl":"https://github.com"}` | GitHub OAuth2 endpoints (override for GitHub Enterprise Server). |
| ui.oauth.github.apiUrl | string | `"https://api.github.com"` | GitHub API base URL. |
| ui.oauth.github.baseUrl | string | `"https://github.com"` | GitHub web base URL. |
| ui.oauth.gitlab | object | `{"baseUrl":"https://gitlab.com"}` | GitLab OAuth2 endpoints (override for self-managed GitLab). |
| ui.oauth.gitlab.baseUrl | string | `"https://gitlab.com"` | GitLab base URL. |
| ui.podAnnotations | object | `{}` | Additional annotations to add to hibernator-ui pods. |
| ui.port | int | `3000` | Container HTTP port for hibernator-ui. |
| ui.publicUrl | string | `""` | External origin of the Web UI (used to construct OAuth2 callback URLs behind proxies, e.g., "https://hibernator.example.com"). Give the origin only, with no path. To serve the UI under a path prefix such as "/hibernator", have your gateway strip the prefix and send X-Forwarded-Prefix; see "Deploying with a path prefix" above. |
| ui.replicaCount | int | `2` | Number of hibernator-ui replicas. |
| ui.resources | object | `{"limits":{"cpu":"500m","memory":"512Mi"},"requests":{"cpu":"100m","memory":"128Mi"}}` | Resource requests and limits for the hibernator-ui container. |
| ui.service | object | `{"port":3000,"type":"ClusterIP"}` | Kubernetes Service configuration for hibernator-ui. |
| ui.service.port | int | `3000` | Kubernetes Service port for hibernator-ui. |
| ui.service.type | string | `"ClusterIP"` | Kubernetes Service type for hibernator-ui. |
| ui.serviceAccount | object | `{"annotations":{},"create":true,"name":""}` | ServiceAccount the Web UI pod runs as. hibernator-api trusts it (and only it) to name end users, so it is dedicated to the UI. |
| ui.serviceAccount.annotations | object | `{}` | Annotations for the ServiceAccount. |
| ui.serviceAccount.create | bool | `true` | Create the ServiceAccount. |
| ui.serviceAccount.name | string | `""` | ServiceAccount name. Defaults to the Web UI fullname; required when create is false. |
| ui.session | object | `{"create":true,"enforceServerSession":false,"existingSecret":"","idleTimeoutSeconds":"","maxAgeSeconds":"","secretKey":"session-secret","ttlSeconds":"","valkey":{"addr":"","existingSecret":"","secretKey":"valkey-addr"}}` | The BFF's session cookie. Its key is private to the UI and shared with nothing else. |
| ui.session.create | bool | `true` | Create the session Secret with a random key. Set to false, with `existingSecret` empty, to have the chart create no Secret and set no `BFF_SESSION_SECRET`; you must then provide `BFF_SESSION_SECRET` (at least 32 characters) through `ui.extraEnv`, for example with `valueFrom.secretKeyRef`. The chart fails to render if you do not. Ignored when `existingSecret` is set or `ui.authProxy.enabled` is true. |
| ui.session.enforceServerSession | bool | `false` | Refresh mode only. When false (default), an unreachable session store falls back to fixed-mode sign-in and clean logout. When true, sets `BFF_ENFORCE_SERVER_SESSION=true` so sign-in, refresh bounce and logout revoke fail closed with 503 and sid-less cookies are rejected. |
| ui.session.existingSecret | string | `""` | Name of an existing Secret holding the cookie signing key (at least 32 characters). When empty the chart creates `<ui fullname>-session` with a random key and keeps it across upgrades by reading it back from the cluster. `helm template` and Argo CD cannot read the cluster, so they would generate a new key on every render and sign everyone out: set this there. |
| ui.session.idleTimeoutSeconds | string | `""` | Refresh mode only. How long a session survives without a refresh, so how long a user can be away and return without signing in. Must not be shorter than the access cookie lifetime, or the UI pod is not Ready (the probe names `BFF_SESSION_IDLE_TIMEOUT_SECONDS`). When empty the UI's default of 86400 (1 day) applies. |
| ui.session.maxAgeSeconds | string | `""` | Refresh mode only. Absolute lifetime of a session from sign-in, at most 2592000 (30 days). Must not be shorter than the idle timeout, or the UI pod is not Ready (the probe names `BFF_SESSION_MAX_AGE_SECONDS`). When empty the UI's default of 604800 (7 days) applies. |
| ui.session.secretKey | string | `"session-secret"` | Key within the session Secret holding the signing key. |
| ui.session.ttlSeconds | string | `""` | Lifetime of the access cookie in seconds. A positive integer, at most 86400 in both modes; a value outside that makes the UI pod not Ready (the readiness probe names `BFF_SESSION_TTL_SECONDS`). When empty the UI's own default applies: 300 when `valkey` is configured (refresh mode), 900 otherwise (and for best-effort fallback sessions). |
| ui.session.valkey | object | `{"addr":"","existingSecret":"","secretKey":"valkey-addr"}` | Valkey/Redis store that holds the server-side sessions. When neither `addr`, `existingSecret`, nor `valkey.deployment.enabled` is set, the UI stays in fixed mode: one cookie, no refresh, and logout does not revoke a copied cookie. When configured (or automatically wired from `valkey.deployment.enabled: true` using the isolated `hibernator-ui` ACL user), the UI refreshes the short access cookie through a single-use rotating refresh token (15 s multi-tab grace window; replay outside grace revokes the session). By default the store is best-effort: if it is unreachable, sign-in falls back to a fixed cookie; set `ui.session.enforceServerSession: true` to fail closed with 503 instead. External `ui.session.valkey` settings are separate from the top-level `valkey.addr` / `valkey.existingSecret`. See the Valkey ACL example and the security considerations in the chart README. |
| ui.session.valkey.addr | string | `""` | Valkey/Redis address, in the same forms as the controller's `VALKEY_ADDR`: `valkey://user:password@host:port` (`valkeys://` for TLS). Also accepted: `redis://` and `rediss://` URLs, `user:password@host:port`, `host:port` and a bare host (port 6379 by default); a `/<db>` path selects the database. An address that cannot be parsed makes the UI pod not Ready (the probe reports `BFF_VALKEY_ADDR is not a valid Valkey address`); an unreachable but well-formed address does not. The address may carry credentials, so prefer `existingSecret`, which keeps them out of the pod spec and values. The UI does not read the top-level `valkey.addr`; it can point at the same Valkey, see the ACL example in the chart README. |
| ui.session.valkey.existingSecret | string | `""` | Name of an existing Secret holding the Valkey address. Takes precedence over `addr`. |
| ui.session.valkey.secretKey | string | `"valkey-addr"` | Key within `existingSecret` holding the Valkey address. |
| ui.tolerations | list | `[]` | Tolerations for hibernator-ui pods. |
| valkey | object | `{"addr":"","deployment":{"affinity":{},"args":[],"auth":{"controllerPasswordKey":"controller-password","enabled":true,"existingSecret":"","uiPasswordKey":"ui-password"},"enabled":false,"extraEnv":[],"image":{"pullPolicy":"IfNotPresent","repository":"valkey/valkey","tag":"8-alpine"},"maxmemory":"128mb","maxmemoryPolicy":"volatile-lru","nodeSelector":{},"podAnnotations":{},"port":6379,"resources":{"limits":{"cpu":"250m","memory":"256Mi"},"requests":{"cpu":"50m","memory":"64Mi"}},"strategy":{},"tolerations":[],"volumeMounts":[],"volumes":[]},"existingSecret":"","secretKey":"valkey-addr"}` | Optional Valkey configuration shared between the controller (streaming pub/sub fan-out, webhook audit trail) and hibernator-api (view caching, SSE pub/sub, activity feed, and audit trail). |
| valkey.addr | string | `""` | External Valkey server address in host:port format (e.g., "valkey.hibernator-system.svc:6379"), or a `valkey://user:password@host:port` (`valkeys://` for TLS) URL. Sets the `--valkey-addr` flag when `existingSecret` is empty and `deployment.enabled` is false. Prefer `existingSecret` when the address carries credentials so they stay out of Helm values and pod specs. Leave empty to disable Valkey integration (unless `existingSecret`, `deployment.enabled`, or `VALKEY_ADDR` through `extraEnv` is set). Required with apiServer.enabled and more than one controller replica (replicaCount > 1 or autoscaling): every replica serves the API, so the cache, activity feed, audit trail and SSE fan-out must be shared, and runner logs reach only the replica that received them; without it each replica only sees its own in-memory state. |
| valkey.deployment | object | `{"affinity":{},"args":[],"auth":{"controllerPasswordKey":"controller-password","enabled":true,"existingSecret":"","uiPasswordKey":"ui-password"},"enabled":false,"extraEnv":[],"image":{"pullPolicy":"IfNotPresent","repository":"valkey/valkey","tag":"8-alpine"},"maxmemory":"128mb","maxmemoryPolicy":"volatile-lru","nodeSelector":{},"podAnnotations":{},"port":6379,"resources":{"limits":{"cpu":"250m","memory":"256Mi"},"requests":{"cpu":"50m","memory":"64Mi"}},"strategy":{},"tolerations":[],"volumeMounts":[],"volumes":[]}` | Optional bundled in-cluster Valkey Deployment managed by this chart (disabled by default). Automatically wires the controller (`VALKEY_ADDR`)—and the Web UI session store (`BFF_VALKEY_ADDR`) when `ui.enabled=true` and `ui.session.valkey` is unset—using separate ACL-isolated users (`hibernator` and `hibernator-ui`). Mutually exclusive with `valkey.addr` and `valkey.existingSecret`. |
| valkey.deployment.affinity | object | `{}` | Affinity rules for the bundled Valkey pod. |
| valkey.deployment.args | list | `[]` | Custom `valkey-server` arguments that replace the built-in ephemeral flags (`--port`, `--save ""`, `--appendonly no`, `--maxmemory`, `--maxmemory-policy`, `--dir`). When `auth.enabled` is true, `--aclfile /tmp/users.acl` is still appended automatically (so a mounted `.conf` file may be passed as the first argument). Keep `--port` aligned with `valkey.deployment.port` so Service, probes, and client URLs match. |
| valkey.deployment.auth | object | `{"controllerPasswordKey":"controller-password","enabled":true,"existingSecret":"","uiPasswordKey":"ui-password"}` | Authentication and ACL configuration for the bundled Valkey instance. |
| valkey.deployment.auth.controllerPasswordKey | string | `"controller-password"` | Key in `existingSecret` holding the `hibernator` ACL user password. |
| valkey.deployment.auth.enabled | bool | `true` | Enable Valkey ACL authentication with isolated `hibernator` and `hibernator-ui` users (`default` user disabled). |
| valkey.deployment.auth.existingSecret | string | `""` | Optional existing Secret holding `controller-password` and `ui-password` (recommended for Argo CD / GitOps so passwords do not rotate on `helm template`). Use alphanumeric passwords to avoid URL-encoding issues. |
| valkey.deployment.auth.uiPasswordKey | string | `"ui-password"` | Key in `existingSecret` holding the `hibernator-ui` ACL user password. |
| valkey.deployment.enabled | bool | `false` | Deploy an ephemeral in-cluster Valkey instance managed by this chart. |
| valkey.deployment.extraEnv | list | `[]` | Additional environment variables for the bundled Valkey container (for example secret-backed values referenced via `$(VAR)` in custom `args`). |
| valkey.deployment.image | object | `{"pullPolicy":"IfNotPresent","repository":"valkey/valkey","tag":"8-alpine"}` | Container image for the bundled Valkey Deployment. |
| valkey.deployment.image.pullPolicy | string | `"IfNotPresent"` | Image pull policy for the bundled Valkey Deployment. |
| valkey.deployment.image.repository | string | `"valkey/valkey"` | Container image repository for the bundled Valkey Deployment. |
| valkey.deployment.image.tag | string | `"8-alpine"` | Container image tag for the bundled Valkey Deployment. |
| valkey.deployment.maxmemory | string | `"128mb"` | Memory cap enforced by Valkey (`--maxmemory`) when `args` is empty. |
| valkey.deployment.maxmemoryPolicy | string | `"volatile-lru"` | Eviction policy enforced by Valkey (`--maxmemory-policy`) when `args` is empty. Defaults to `volatile-lru` so non-TTL keys like `hibernator:view:epoch` are never evicted. |
| valkey.deployment.nodeSelector | object | `{}` | Node selector for the bundled Valkey pod. |
| valkey.deployment.podAnnotations | object | `{}` | Additional pod annotations for the bundled Valkey pod. |
| valkey.deployment.port | int | `6379` | Container and Service port for the bundled Valkey instance. |
| valkey.deployment.resources | object | `{"limits":{"cpu":"250m","memory":"256Mi"},"requests":{"cpu":"50m","memory":"64Mi"}}` | Resource requests and limits for the bundled Valkey container. |
| valkey.deployment.strategy | object | `{}` | Optional Deployment update strategy for the bundled Valkey pod (e.g., `{ type: Recreate }` when attaching a ReadWriteOnce PVC via `volumes`). |
| valkey.deployment.tolerations | list | `[]` | Tolerations for the bundled Valkey pod. |
| valkey.deployment.volumeMounts | list | `[]` | Custom volume mounts for the bundled Valkey container. Providing a mount for `/data` or `/tmp` replaces the corresponding built-in mount. |
| valkey.deployment.volumes | list | `[]` | Custom volumes for the bundled Valkey pod. Providing a volume named `data` or `tmp` replaces the corresponding built-in `emptyDir` volume (e.g., to attach a PersistentVolumeClaim for RDB/AOF persistence). |
| valkey.existingSecret | string | `""` | Name of an existing Secret holding an external Valkey address. Takes precedence over `addr` and injects `VALKEY_ADDR` via `secretKeyRef`, keeping credentials out of pod args. |
| valkey.secretKey | string | `"valkey-addr"` | Key within `existingSecret` holding the Valkey address. |
| webhook | object | `{"certGen":{"annotations":{"helm.sh/hook":"pre-install,pre-upgrade","helm.sh/hook-delete-policy":"before-hook-creation,hook-succeeded"},"duration":87600,"image":{"pullPolicy":"IfNotPresent","repository":"registry.k8s.io/ingress-nginx/kube-webhook-certgen","tag":"v1.4.0"},"resources":{"limits":{"cpu":"100m","memory":"128Mi"},"requests":{"cpu":"50m","memory":"64Mi"}},"ttlSecondsAfterFinished":300,"useJob":true},"certManager":{"enabled":false,"issuer":"selfsigned-issuer"},"certs":{"caBundle":"","certDir":"/tmp/k8s-webhook-server/serving-certs","secretName":"webhook-server-cert"},"enabled":true,"port":9443}` | Configuration for the admission webhook server used for validating and mutating webhooks. This includes settings for enabling the webhook, configuring TLS certificates (either with cert-manager or manual generation), and additional parameters for certificate generation if cert-manager is not used. |
| webhook.certGen | object | `{"annotations":{"helm.sh/hook":"pre-install,pre-upgrade","helm.sh/hook-delete-policy":"before-hook-creation,hook-succeeded"},"duration":87600,"image":{"pullPolicy":"IfNotPresent","repository":"registry.k8s.io/ingress-nginx/kube-webhook-certgen","tag":"v1.4.0"},"resources":{"limits":{"cpu":"100m","memory":"128Mi"},"requests":{"cpu":"50m","memory":"64Mi"}},"ttlSecondsAfterFinished":300,"useJob":true}` | Configuration for automatic certificate generation when certManager.enabled is false. This includes settings for using a Job-based approach, certificate duration, and the image used for generation. |
| webhook.certGen.annotations | object | `{"helm.sh/hook":"pre-install,pre-upgrade","helm.sh/hook-delete-policy":"before-hook-creation,hook-succeeded"}` | Additional annotations for the certificate generation Job/Pod |
| webhook.certGen.duration | int | `87600` | A duration in second used for the helm to generate certificate when webhook.certGen.useJob is false. Defaults to 87600 hours (10 years) for Helm-generated certs, but can be adjusted as needed. |
| webhook.certGen.image | object | `{"pullPolicy":"IfNotPresent","repository":"registry.k8s.io/ingress-nginx/kube-webhook-certgen","tag":"v1.4.0"}` | Image used for automatic certificate generation via Job (when certManager.enabled=false, certGen.useJob=true) |
| webhook.certGen.resources | object | `{"limits":{"cpu":"100m","memory":"128Mi"},"requests":{"cpu":"50m","memory":"64Mi"}}` | Resource requests and limits for the certificate generation Job. Adjust these based on your cluster size and expected load during certificate generation. |
| webhook.certGen.ttlSecondsAfterFinished | int | `300` | TTL for the Job to be cleaned up after finishing (in seconds). Defaults to 300 seconds (5 minutes) |
| webhook.certGen.useJob | bool | `true` | Set to true to use Job-based generation (doesn't work with helm template/Kustomize) |
| webhook.certManager.enabled | bool | `false` | Set to true to use cert-manager for managing TLS certificates for the webhook server. If false, the operator will handle certificate generation and management internally. |
| webhook.certs | object | `{"caBundle":"","certDir":"/tmp/k8s-webhook-server/serving-certs","secretName":"webhook-server-cert"}` | If webhook.certManager.enabled is false, provide custom certs or let auto-generation create them |
| webhook.certs.caBundle | string | `""` | Optional: Manually provided CA bundle (base64 encoded). |
| webhook.certs.certDir | string | `"/tmp/k8s-webhook-server/serving-certs"` | The directory where the operator will store the generated TLS certificate and key for the webhook server when certManager is disabled. |
| webhook.certs.secretName | string | `"webhook-server-cert"` | The name of the Kubernetes Secret where the TLS certificate and key for the webhook server are stored. This is required if certManager.enabled is false and you want to provide your own certificates. |

### Runner Job resources

The controller applies the shared defaults to newly created HibernatePlan execution Jobs and connector probe Jobs. A workload profile overrides only the resource entries it specifies; all omitted entries inherit the shared default. For example, this raises the memory limit only for HibernatePlan execution Jobs:

```yaml
operator:
  jobResources:
    hibernatePlan:
      limits:
        memory: 1Gi
```

Resource changes take effect for new Jobs after the controller Deployment rolls out. Existing Jobs keep their current pod specs. The chart passes these values to the controller as JSON in `RUNNER_JOB_RESOURCES`. If that configuration is invalid, the controller logs an error and uses the built-in defaults for both workloads.
