# Runner Job Resource Configuration Design

## Intent

Give operators a deployment-level way to set resource requests and limits on the runner containers used by HibernatePlan execution Jobs and connector probe Jobs. These Jobs currently do not set resource requirements, which can make scheduling and resource consumption unpredictable.

## Goals

- Set the default CPU request to `50m`.
- Set the default memory request to `128Mi`.
- Set the default memory limit to `512Mi`.
- Leave the CPU limit unset by default.
- Allow operators to tune the shared defaults and optionally override them separately for HibernatePlan Jobs and connector probe Jobs.
- Keep resource policy in operator deployment configuration, not in HibernatePlan or connector CRDs.

## Non-goals

- Configure resources for the controller Deployment or unrelated Jobs such as webhook certificate generation.
- Allow individual HibernatePlan or connector objects to select resources.
- Change resource requirements of already-created Jobs; changes apply to Jobs created after the controller restarts with the new configuration.

## Approved behavior

Both Job types use a shared default profile. Optional `hibernatePlan` and `connectorProbe` profiles override individual resource entries from that default; entries not specified by a workload profile inherit the shared value. The CPU limit is absent in the default profile, but an operator may set one in a workload override.

Only the runner container is configured. The default profile contains:

```yaml
requests:
  cpu: 50m
  memory: 128Mi
limits:
  memory: 512Mi
```

## Control-plane configuration

Expose the configuration through Helm values under `operator.jobResources`. The chart passes this structured configuration to the controller using a `RUNNER_JOB_RESOURCES` environment variable. This keeps the Helm values readable while also supporting non-Helm installations that set the environment variable directly. The controller reads and resolves it at startup. If the JSON or a resource quantity is invalid, Hibernator logs the error and uses the built-in defaults for both Job types instead of failing startup.

No CRD schema changes are required.

## Implementation calls

- Use Kubernetes resource requirements and quantities so values follow Kubernetes quantity syntax.
- Merge workload overrides by resource name, so a partial override does not erase unrelated default requests or limits.
- Support CPU and memory requests and limits. CPU limits are opt-in and are not present in built-in defaults.
- Treat invalid JSON or resource quantities as invalid configuration: log an error and fall back to built-in defaults for both workloads.
- Update the chart's values documentation along with its values and Deployment template.
