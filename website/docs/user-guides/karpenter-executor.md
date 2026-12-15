# Hibernating Karpenter NodePools

This guide covers how to hibernate Karpenter-managed NodePools using the `karpenter` executor.

## Prerequisites

- A `K8SCluster` resource configured for the target cluster
- Karpenter v1 (`karpenter.sh/v1`) installed on the target cluster
- RBAC on the target cluster, see [Required Permissions](#required-permissions)

## Required Permissions

The identity the `K8SCluster` authenticates as needs these Kubernetes permissions. [Connector status](connectors.md#executor-access-on-kubernetes) checks them with `SelfSubjectAccessReview` and reports `allowed: false` for `karpenter` when one is missing.

| Operation | API group | Resource | Verbs |
|-----------|-----------|----------|-------|
| Shutdown | `karpenter.sh` | `nodepools` | `get`, `list`, `delete` |
| Shutdown | core | `nodes` | `list` |
| Wakeup | `karpenter.sh` | `nodepools` | `get`, `create` |

```yaml
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata:
  name: hibernator-karpenter
rules:
  - apiGroups: ["karpenter.sh"]
    resources: ["nodepools"]
    verbs: ["get", "list", "delete", "create"]
  - apiGroups: [""]
    resources: ["nodes"]
    verbs: ["list"]
```

Bind it with a `ClusterRoleBinding`. The access review is cluster-wide, so an identity that only has namespaced bindings shows `AccessDenied`. NodePools are cluster-scoped, so this is the usual setup.

## Basic Setup

### 1. Create the K8SCluster Connector

```yaml
apiVersion: hibernator.ardikabs.com/v1alpha1
kind: K8SCluster
metadata:
  name: eks-production
  namespace: hibernator-system
spec:
  providerRef:
    name: aws-production
  eks:
    name: production-cluster
    region: us-west-2
```

### 2. Create the HibernatePlan

```yaml
apiVersion: hibernator.ardikabs.com/v1alpha1
kind: HibernatePlan
metadata:
  name: karpenter-hibernate
  namespace: hibernator-system
spec:
  schedule:
    timezone: America/New_York
    offHours:
      - start: "20:00"
        end: "06:00"
        daysOfWeek: ["MON", "TUE", "WED", "THU", "FRI"]
  execution:
    strategy:
      type: Sequential
  behavior:
    mode: Strict
  targets:
    - name: karpenter-pools
      type: karpenter
      connectorRef:
        kind: K8SCluster
        name: eks-production
      parameters:
        nodePools:
          - default
          - gpu-pool
        awaitCompletion:
          enabled: true
          timeout: "5m"
```

## Use Cases

### Hibernate All NodePools

Leave `nodePools` empty to discover and hibernate every NodePool:

```yaml
targets:
  - name: all-karpenter
    type: karpenter
    connectorRef:
      kind: K8SCluster
      name: eks-production
    parameters:
      nodePools: []  # discovers all NodePools
      awaitCompletion:
        enabled: true
```

### Hibernate Specific NodePools

Target only named pools:

```yaml
targets:
  - name: dev-pools
    type: karpenter
    connectorRef:
      kind: K8SCluster
      name: eks-dev
    parameters:
      nodePools:
        - batch-processing
        - dev-workloads
      awaitCompletion:
        enabled: true
        timeout: "10m"
```

### Select NodePools by Labels

Use `nodeSelector` to dynamically discover NodePools by their Kubernetes labels, just like `workloadSelector` in the WorkloadScaler executor:

```yaml
targets:
  - name: hibernatable-pools
    type: karpenter
    connectorRef:
      kind: K8SCluster
      name: eks-production
    parameters:
      nodeSelector:
        matchLabels:
          hibernator.ardikabs.com/enabled: "true"
        matchExpressions:
          - key: karpenter.sh/capacity-type
            operator: In
            values: ["spot", "on-demand"]
      awaitCompletion:
        enabled: true
```

!!! note
    `nodePools` and `nodeSelector` are mutually exclusive — use one or the other.

### Protect Critical NodePools

To hibernate most pools while keeping a critical one running, list only the non-critical pools explicitly:

```yaml
targets:
  - name: non-critical-pools
    type: karpenter
    connectorRef:
      kind: K8SCluster
      name: eks-production
    parameters:
      nodePools:
        - batch-workers
        - dev-workloads
        # "monitoring" pool is NOT listed — stays running
      awaitCompletion:
        enabled: true
```

### Combined EKS + Karpenter with Dependencies

A common pattern is to hibernate Karpenter pools before EKS managed node groups to prevent Karpenter from rescheduling pods onto managed nodes:

```yaml
apiVersion: hibernator.ardikabs.com/v1alpha1
kind: HibernatePlan
metadata:
  name: full-cluster-hibernate
  namespace: hibernator-system
spec:
  schedule:
    timezone: Asia/Jakarta
    offHours:
      - start: "20:00"
        end: "06:00"
        daysOfWeek: ["MON", "TUE", "WED", "THU", "FRI"]
  execution:
    strategy:
      type: DAG
      dependencies:
        - from: karpenter-pools
          to: eks-nodegroups
  targets:
    - name: karpenter-pools
      type: karpenter
      connectorRef:
        kind: K8SCluster
        name: eks-production
      parameters:
        nodePools: []
        awaitCompletion:
          enabled: true
          timeout: "5m"

    - name: eks-nodegroups
      type: eks
      connectorRef:
        kind: CloudProvider
        name: aws-production
      parameters:
        clusterName: production-cluster
        nodeGroups: []
        awaitCompletion:
          enabled: true
          timeout: "10m"
```

## What Happens During Hibernation

1. The executor retrieves the full NodePool spec (template, limits, disruption budget, labels)
2. The NodePool resource is deleted from the cluster
3. Karpenter detects the deleted pool and begins draining nodes managed by that pool
4. Nodes are cordoned, pods are evicted, and underlying EC2 instances are terminated
5. The complete NodePool definition is stored in restore data for exact reconstruction

## What Happens During Wakeup

1. The executor recreates each NodePool with the exact spec and labels from the restore data
2. Karpenter detects the new pool and begins provisioning nodes based on pending pod requirements
3. New nodes register with the cluster and pods are scheduled

## Cost Projection

Hibernator uses the state saved at shutdown to estimate the compute cost this target avoids while it is hibernated, as described in [Cost Projection](../concepts/cost-projection.md).

**What the executor records for pricing:** before it deletes a NodePool, it lists the nodes that carry the `karpenter.sh/nodepool` label of that pool and groups them by instance type (`node.kubernetes.io/instance-type`), capacity type (`karpenter.sh/capacity-type`) and operating system (`kubernetes.io/os`), with a count for each group. Each group is priced at the on-demand rate for its instance type, or at the Spot Advisor discount when the capacity type is `spot`, in the region of the connector (the `K8SCluster` EKS region, or its `CloudProvider` region).

**What it cannot see:**

- Only the nodes that existed at shutdown are counted. A NodePool with no nodes at that moment, and nodes without an instance type label, contribute nothing, and neither does restore data captured before this recording existed.
- Any capacity type other than `spot` is priced on-demand.
- Reserved Instances, Savings Plans and other discounts, and the EKS control plane fee.

## Troubleshooting

### Nodes not draining within timeout

- Check for Pod Disruption Budgets blocking eviction
- Verify Karpenter's disruption budget settings on the NodePool
- Increase timeout: `awaitCompletion.timeout: "15m"`
- Inspect Karpenter controller logs for eviction errors

### NodePool recreation fails

- Check if a NodePool with the same name already exists
- Verify RBAC grants `create` permission for `karpenter.sh nodepools`
- Review Karpenter webhook logs for admission errors

### Wrong Karpenter API version

- This executor uses `karpenter.sh/v1`. If your cluster runs an older Karpenter version using `v1beta1`, the executor may fail to discover or recreate pools.
