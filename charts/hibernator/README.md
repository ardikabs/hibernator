# Hibernator Operator Helm Chart

![Version: 1.6.0](https://img.shields.io/badge/Version-1.6.0-informational?style=flat-square) ![Type: application](https://img.shields.io/badge/Type-application-informational?style=flat-square) ![AppVersion: 1.8.0-rc.3](https://img.shields.io/badge/AppVersion-1.8.0--rc.3-informational?style=flat-square)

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
| extraEnv | list | `[]` | Additional environment variables for the controller container. hibernator-api runs in this container, so this covers both. Use it to take a value from a Secret, for example `VALKEY_ADDR` with `valueFrom.secretKeyRef` when the address carries credentials (`valkey://user:password@host:6379`); leave `valkey.addr` empty in that case, because the `--valkey-addr` flag it sets takes precedence over the variable and would put the credentials in the pod spec. |
| fullnameOverride | string | `""` | Optional override for the full resource names generated by the chart. This can be used to set a specific name for all resources created by the chart, bypassing the default naming convention that includes the release name and chart name. |
| image.controller.pullPolicy | string | `"IfNotPresent"` |  |
| image.controller.repository | string | `"ghcr.io/ardikabs/hibernator"` |  |
| image.controller.tag | string | `""` |  |
| image.runner.pullPolicy | string | `"Always"` |  |
| image.runner.repository | string | `"ghcr.io/ardikabs/hibernator-runner"` |  |
| image.runner.tag | string | `""` |  |
| imagePullSecrets | list | `[]` | Optional array of image pull secrets for private registries. Example: |
| labels | object | `{}` | Additional labels to apply to all resources |
| nameOverride | string | `""` | Optional overrides for the resource names generated by the chart. This can be useful to avoid naming conflicts or to follow specific naming conventions in your cluster. |
| nodeSelector | object | `{}` | Node selector for the operator pods. Adjust this to target specific nodes in your cluster if needed. |
| operator | object | `{"connector":{"maxConcurrentProbes":5,"probeTimeout":"30s","probeUnreferenced":false,"resyncInterval":"15m"},"jobResources":{"connectorProbe":{},"default":{"limits":{"memory":"512Mi"},"requests":{"cpu":"50m","memory":"128Mi"}},"hibernatePlan":{}},"leaderElection":{"enabled":true,"namespace":""},"syncPeriod":"10h","workers":1}` | The Operator configuration |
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
| ui | object | `{"affinity":{},"apiToken":{"expirationSeconds":3600},"apiUrl":"","enabled":false,"extraEnv":[],"image":{"pullPolicy":"IfNotPresent","repository":"ghcr.io/ardikabs/hibernator-ui","tag":""},"nodeSelector":{},"oauth":{"existingSecret":"","github":{"apiUrl":"https://api.github.com","baseUrl":"https://github.com"},"gitlab":{"baseUrl":"https://gitlab.com"}},"podAnnotations":{},"port":3000,"publicUrl":"","replicaCount":2,"resources":{"limits":{"cpu":"500m","memory":"512Mi"},"requests":{"cpu":"100m","memory":"128Mi"}},"service":{"port":3000,"type":"ClusterIP"},"serviceAccount":{"annotations":{},"create":true,"name":""},"session":{"create":true,"existingSecret":"","secretKey":"session-secret","ttlSeconds":900},"tolerations":[]}` | Configuration for the optional Hibernator Web UI (hibernator-ui Next.js BFF). |
| ui.affinity | object | `{}` | Affinity rules for hibernator-ui pods. |
| ui.apiToken | object | `{"expirationSeconds":3600}` | The ServiceAccount token the BFF presents to hibernator-api. |
| ui.apiToken.expirationSeconds | int | `3600` | Lifetime of the projected token. The kubelet rotates it before it expires. At least 600. |
| ui.apiUrl | string | `""` | Upstream hibernator-api URL (server-side only). Defaults to the in-cluster apiserver Service URL when empty. |
| ui.enabled | bool | `false` | Enable the Hibernator Web UI Deployment and Service. |
| ui.extraEnv | list | `[]` | Additional environment variables to pass to the hibernator-ui container. |
| ui.image | object | `{"pullPolicy":"IfNotPresent","repository":"ghcr.io/ardikabs/hibernator-ui","tag":""}` | Container image configuration for hibernator-ui. |
| ui.image.pullPolicy | string | `"IfNotPresent"` | Image pull policy for hibernator-ui. |
| ui.image.repository | string | `"ghcr.io/ardikabs/hibernator-ui"` | Container image repository for hibernator-ui. |
| ui.image.tag | string | `""` | Image tag for hibernator-ui (defaults to chart appVersion when empty). |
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
| ui.publicUrl | string | `""` | External origin of the Web UI (used to construct OAuth2 callback URLs behind proxies, e.g., "https://hibernator.example.com"). The UI must be served from the root of its own host; a path prefix such as "https://example.com/hibernator" is not supported. |
| ui.replicaCount | int | `2` | Number of hibernator-ui replicas. |
| ui.resources | object | `{"limits":{"cpu":"500m","memory":"512Mi"},"requests":{"cpu":"100m","memory":"128Mi"}}` | Resource requests and limits for the hibernator-ui container. |
| ui.service | object | `{"port":3000,"type":"ClusterIP"}` | Kubernetes Service configuration for hibernator-ui. |
| ui.service.port | int | `3000` | Kubernetes Service port for hibernator-ui. |
| ui.service.type | string | `"ClusterIP"` | Kubernetes Service type for hibernator-ui. |
| ui.serviceAccount | object | `{"annotations":{},"create":true,"name":""}` | ServiceAccount the Web UI pod runs as. hibernator-api trusts it (and only it) to name end users, so it is dedicated to the UI. |
| ui.serviceAccount.annotations | object | `{}` | Annotations for the ServiceAccount. |
| ui.serviceAccount.create | bool | `true` | Create the ServiceAccount. |
| ui.serviceAccount.name | string | `""` | ServiceAccount name. Defaults to the Web UI fullname; required when create is false. |
| ui.session | object | `{"create":true,"existingSecret":"","secretKey":"session-secret","ttlSeconds":900}` | The BFF's session cookie. Its key is private to the UI and shared with nothing else. |
| ui.session.create | bool | `true` | Create the session Secret with a random key. Set to false, with `existingSecret` empty, to have the chart create no Secret and set no `BFF_SESSION_SECRET`; you must then provide `BFF_SESSION_SECRET` (at least 32 characters) through `ui.extraEnv`, for example with `valueFrom.secretKeyRef`. The chart fails to render if you do not. Ignored when `existingSecret` is set. |
| ui.session.existingSecret | string | `""` | Name of an existing Secret holding the cookie signing key (at least 32 characters). When empty the chart creates `<ui fullname>-session` with a random key and keeps it across upgrades by reading it back from the cluster. `helm template` and Argo CD cannot read the cluster, so they would generate a new key on every render and sign everyone out: set this there. |
| ui.session.secretKey | string | `"session-secret"` | Key within the session Secret holding the signing key. |
| ui.session.ttlSeconds | int | `900` | Lifetime of the session cookie in seconds. |
| ui.tolerations | list | `[]` | Tolerations for hibernator-ui pods. |
| valkey | object | `{"addr":""}` | Optional Valkey configuration shared between the controller (streaming pub/sub fan-out) and hibernator-api (caching and SSE pub/sub). |
| valkey.addr | string | `""` | Valkey server address in host:port format (e.g., "valkey.hibernator-system.svc:6379"), or a `valkey://user:password@host:port` URL. Sets the `--valkey-addr` flag. Leave empty to disable Valkey integration, unless `VALKEY_ADDR` is set on the controller container (for example through `extraEnv` from a Secret), which enables it just the same; the flag takes precedence when both are set. Required with apiServer.enabled and more than one controller replica (replicaCount > 1 or autoscaling): every replica serves the API, so the cache and SSE fan-out must be shared, and runner logs reach only the replica that received them; without it each replica only sees its own in-memory state. |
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
