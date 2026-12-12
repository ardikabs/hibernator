/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package karpenter

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/go-logr/logr"

	apierrors "k8s.io/apimachinery/pkg/api/errors"

	"github.com/ardikabs/hibernator/internal/executor"
	"github.com/ardikabs/hibernator/pkg/executorparams"
	"github.com/ardikabs/hibernator/pkg/k8sutil"
	"github.com/ardikabs/hibernator/pkg/waiter"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

const (
	ExecutorType       = "karpenter"
	DefaultWaitTimeout = "5m"

	labelNodePool     = "karpenter.sh/nodepool"
	labelInstanceType = "node.kubernetes.io/instance-type"
	labelCapacityType = "karpenter.sh/capacity-type"
	labelOS           = "kubernetes.io/os"
)

// Executor implements hibernation for Karpenter NodePools.
type Executor struct {
	clientFactory ClientFactory

	waitinglist  []string
	completionWg sync.WaitGroup
}

type operationOutcome string

const (
	operationOutcomeApplied      operationOutcome = "applied"
	operationOutcomeSkippedStale operationOutcome = "skipped_stale"
)

type operationStats struct {
	processed    int
	applied      int
	skippedStale int
}

func formatShutdownMessage(stats operationStats) string {
	msg := fmt.Sprintf("scaled down %d Karpenter NodePool(s)", stats.applied)
	return appendCountSegment(msg, "skipped", stats.skippedStale, "stale NodePool")
}

func formatWakeUpMessage(stats operationStats) string {
	msg := fmt.Sprintf("restored %d Karpenter NodePool(s)", stats.applied)
	return appendCountSegment(msg, "skipped", stats.skippedStale, "stale NodePool")
}

func appendCountSegment(msg, action string, count int, noun string) string {
	if count <= 0 {
		return msg
	}

	return fmt.Sprintf("%s, %s %d %s(s)", msg, action, count, noun)
}

// ClientFactory is a function type for creating Kubernetes clients.
type ClientFactory func(ctx context.Context, spec *executor.Spec) (Client, error)

// New creates a new Karpenter executor with real Kubernetes clients.
func New() *Executor {
	return &Executor{
		clientFactory: func(ctx context.Context, spec *executor.Spec) (Client, error) {
			dynamic, typed, err := k8sutil.BuildClients(ctx, spec.ConnectorConfig.K8S)
			if err != nil {
				return nil, err
			}

			return &client{
				Dynamic: dynamic,
				Typed:   typed,
			}, nil
		},
	}
}

// NewWithClients creates a new Karpenter executor with injected client factory.
// This is useful for testing with mock clients.
func NewWithClients(clientFactory ClientFactory) *Executor {
	return &Executor{
		clientFactory: clientFactory,
	}
}

var (
	_ executor.ConnectorRequirer = (*Executor)(nil)
	_ executor.CostFootprinter   = (*Executor)(nil)
)

// ExtractCostUnits translates captured Karpenter NodePool node snapshots into
// billable EC2 CostUnits for best-effort cost projection.
// Keys present in restore.Skipped, legacy states without CapturedNodes, and
// NodePools with zero running nodes at shutdown time emit no units.
func (e *Executor) ExtractCostUnits(restore executor.RestoreData) []executor.CostUnit {
	if len(restore.Data) == 0 {
		return nil
	}

	keys := make([]string, 0, len(restore.Data))
	for k := range restore.Data {
		if _, skipped := restore.Skipped[k]; skipped {
			continue
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var units []executor.CostUnit
	for _, key := range keys {
		var state NodePoolState
		if err := json.Unmarshal(restore.Data[key], &state); err != nil {
			continue
		}
		if len(state.CapturedNodes) == 0 {
			continue
		}

		for _, g := range state.CapturedNodes {
			if g.InstanceType == "" || g.Count <= 0 {
				continue
			}
			units = append(units, executor.CostUnit{
				ResourceKey: key,
				Provider:    executor.CostProviderAWS,
				Service:     executor.CostServiceEC2,
				SKU:         g.InstanceType,
				Quantity:    g.Count,
				Attributes: map[string]string{
					"os":           normalizeOS(g.OS),
					"capacityType": normalizeCapacityType(g.CapacityType),
				},
			})
		}
	}

	sort.SliceStable(units, func(i, j int) bool {
		if units[i].ResourceKey != units[j].ResourceKey {
			return units[i].ResourceKey < units[j].ResourceKey
		}
		if units[i].SKU != units[j].SKU {
			return units[i].SKU < units[j].SKU
		}
		if units[i].Attributes["capacityType"] != units[j].Attributes["capacityType"] {
			return units[i].Attributes["capacityType"] < units[j].Attributes["capacityType"]
		}
		return units[i].Attributes["os"] < units[j].Attributes["os"]
	})

	return units
}

func normalizeCapacityType(v string) string {
	if strings.EqualFold(v, "spot") {
		return "spot"
	}
	return "on-demand"
}

func normalizeOS(v string) string {
	if strings.EqualFold(v, "windows") {
		return "windows"
	}
	return "linux"
}

// Requires declares the Kubernetes permissions needed by each operation.
func (e *Executor) Requires() executor.AccessRequirement {
	return executor.AccessRequirement{
		ConnectorKind: executor.ConnectorKindK8SCluster,
		Shutdown: executor.OperationAccess{K8SRules: []executor.K8SRule{
			{Group: "karpenter.sh", Resource: "nodepools", Verbs: []string{"get", "list", "delete"}},
			{Resource: "nodes", Verbs: []string{"list"}},
		}},
		WakeUp: executor.OperationAccess{K8SRules: []executor.K8SRule{
			{Group: "karpenter.sh", Resource: "nodepools", Verbs: []string{"get", "create"}},
		}},
	}
}

// Type returns the executor type.
func (e *Executor) Type() string {
	return ExecutorType
}

// Validate validates the executor spec.
func (e *Executor) Validate(spec executor.Spec) error {
	if spec.ConnectorConfig.K8S == nil {
		return fmt.Errorf("K8S connector config is required")
	}
	if spec.ConnectorConfig.K8S.ClusterName == "" {
		return fmt.Errorf("cluster name is required")
	}
	if spec.ConnectorConfig.K8S.Region == "" {
		return fmt.Errorf("region is required")
	}

	// NodePools is optional - empty means all NodePools
	var params executorparams.KarpenterParameters
	if len(spec.Parameters) > 0 {
		if err := json.Unmarshal(spec.Parameters, &params); err != nil {
			return fmt.Errorf("parse parameters: %w", err)
		}
	}

	// NodePools and NodeSelector are mutually exclusive
	hasNodePools := len(params.NodePools) > 0
	hasNodeSelector := params.NodeSelector != nil && (len(params.NodeSelector.MatchLabels) > 0 || len(params.NodeSelector.MatchExpressions) > 0)

	if hasNodePools && hasNodeSelector {
		return fmt.Errorf("nodePools and nodeSelector are mutually exclusive")
	}

	return nil
}

// Shutdown scales Karpenter NodePools to zero by setting disruption budgets and resource limits.
func (e *Executor) Shutdown(ctx context.Context, log logr.Logger, spec executor.Spec) (*executor.Result, error) {

	log = log.WithName("karpenter").WithValues("target", spec.TargetName, "targetType", spec.TargetType)
	log.Info("executor starting shutdown")
	e.waitinglist = nil

	var params executorparams.KarpenterParameters
	if len(spec.Parameters) > 0 {
		if err := json.Unmarshal(spec.Parameters, &params); err != nil {
			log.Error(err, "failed to parse parameters")
			return nil, fmt.Errorf("parse parameters: %w", err)
		}
	}

	log.Info("parameters parsed",
		"nodePoolCount", len(params.NodePools),
		"hasNodeSelector", params.NodeSelector != nil,
		"isAllNodePools", len(params.NodePools) == 0 && params.NodeSelector == nil,
	)

	// Build clients using injected factory
	client, err := e.clientFactory(ctx, &spec)
	if err != nil {
		log.Error(err, "failed to build kubernetes client")
		return nil, fmt.Errorf("build kubernetes client: %w", err)
	}

	// Determine target NodePools
	targetNodePools := params.NodePools
	if params.NodeSelector != nil {
		// Use label selector to discover NodePools
		log.Info("discovering NodePools by label selector")
		selector, err := metav1.LabelSelectorAsSelector(params.NodeSelector)
		if err != nil {
			return nil, fmt.Errorf("invalid nodeSelector: %w", err)
		}
		discovered, err := e.listNodePoolsBySelector(ctx, client, selector.String())
		if err != nil {
			log.Error(err, "failed to list NodePools by selector")
			return nil, fmt.Errorf("list NodePools by selector: %w", err)
		}
		targetNodePools = discovered
	} else if len(targetNodePools) == 0 {
		// Empty nodePools means all NodePools in the cluster
		log.Info("discovering all NodePools in cluster")
		discovered, err := e.listAllNodePools(ctx, client)
		if err != nil {
			log.Error(err, "failed to list all NodePools")
			return nil, fmt.Errorf("list all NodePools: %w", err)
		}
		targetNodePools = discovered
	}

	log.Info("target NodePools determined", "count", len(targetNodePools))

	if len(targetNodePools) == 0 {
		log.Info("no NodePools found; they may have been deleted by a prior shutdown run or the selector matched nothing",
			"hasNodeSelector", params.NodeSelector != nil,
			"isAllNodePools", len(params.NodePools) == 0 && params.NodeSelector == nil,
		)
		return &executor.Result{Message: "shutdown completed for Karpenter (no NodePools found)"}, nil
	}

	stats := operationStats{processed: len(targetNodePools)}

	// Process each NodePool
	for _, nodePoolName := range targetNodePools {
		log.Info("scaling down NodePool", "nodePool", nodePoolName)
		outcome, err := e.scaleDownNodePool(ctx, log, client, nodePoolName, params, spec.ReportStateCallback)
		if err != nil {
			log.Error(err, "failed to scale down NodePool", "nodePool", nodePoolName)
			return nil, fmt.Errorf("scale down NodePool %s: %w", nodePoolName, err)
		}

		switch outcome {
		case operationOutcomeApplied:
			stats.applied++
		case operationOutcomeSkippedStale:
			stats.skippedStale++
		}
	}

	// Wait for all nodes corresponding to deleted NodePools to be removed if configured
	msg := formatShutdownMessage(stats)

	if params.AwaitCompletion.Enabled {
		timeout := params.AwaitCompletion.Timeout
		if timeout == "" {
			timeout = DefaultWaitTimeout
		}

		var timedOut atomic.Int32
		for _, nodePoolName := range e.waitinglist {
			e.completionWg.Add(1)

			go func(npName string) {
				defer e.completionWg.Done()
				if err := e.waitForNodePoolDeleted(ctx, log, client, npName, timeout); err != nil {
					timedOut.Add(1)
					log.Error(err, "failed to wait for NodePool deletion", "nodePool", npName)
				}
			}(nodePoolName)
		}

		e.completionWg.Wait()

		total := len(e.waitinglist)
		if failed := int(timedOut.Load()); failed > 0 {
			msg += fmt.Sprintf("; %d of %d NodePool(s) still have nodes after %s timeout", failed, total, timeout)
		} else {
			msg += "; all nodes terminated"
		}
	}

	log.Info("shutdown completed",
		"processed", stats.processed,
		"scaled", stats.applied,
		"skippedStale", stats.skippedStale,
	)

	return &executor.Result{Message: msg}, nil
}

// WakeUp restores Karpenter NodePools from hibernation.
func (e *Executor) WakeUp(ctx context.Context, log logr.Logger, spec executor.Spec, restore executor.RestoreData) (*executor.Result, error) {
	log = log.WithName("karpenter").WithValues("target", spec.TargetName, "targetType", spec.TargetType)
	log.Info("executor starting wakeup")
	e.waitinglist = nil

	if len(restore.Data) == 0 {
		log.Info("no restore data available, wakeup operation is no-op")
		return &executor.Result{Message: "wakeup completed for Karpenter (no restore data)"}, nil
	}

	// Parse parameters
	var params executorparams.KarpenterParameters
	if len(spec.Parameters) > 0 {
		if err := json.Unmarshal(spec.Parameters, &params); err != nil {
			return nil, fmt.Errorf("parse parameters: %w", err)
		}
	}

	log.Info("restore state loaded", "nodePoolCount", len(restore.Data))

	// Build clients using injected factory
	client, err := e.clientFactory(ctx, &spec)
	if err != nil {
		return nil, fmt.Errorf("build kubernetes client: %w", err)
	}

	stats := operationStats{processed: len(restore.Data)}

	// Restore each NodePool
	for nodePoolName, stateBytes := range restore.Data {
		var state NodePoolState
		if err := json.Unmarshal(stateBytes, &state); err != nil {
			return nil, fmt.Errorf("unmarshal NodePool state %s: %w", nodePoolName, err)
		}

		log.Info("restoring NodePool",
			"nodePool", nodePoolName,
			"hasSpec", state.Spec != nil,
			"hasLabels", len(state.Labels) > 0,
		)
		outcome, err := e.restoreNodePool(ctx, log, client, nodePoolName, state, params)
		if err != nil {
			return nil, fmt.Errorf("restore NodePool %s: %w", nodePoolName, err)
		}

		switch outcome {
		case operationOutcomeApplied:
			stats.applied++
		case operationOutcomeSkippedStale:
			stats.skippedStale++
		}
	}

	// Wait for all restored NodePools to be ready if configured
	msg := formatWakeUpMessage(stats)

	if params.AwaitCompletion.Enabled {
		timeout := params.AwaitCompletion.Timeout
		if timeout == "" {
			timeout = DefaultWaitTimeout
		}

		var timedOut atomic.Int32
		for _, nodePoolName := range e.waitinglist {
			e.completionWg.Add(1)
			go func(npName string) {
				defer e.completionWg.Done()

				if err := e.waitForNodePoolReady(ctx, log, client, npName, timeout); err != nil {
					timedOut.Add(1)
					log.Error(err, "failed to wait for NodePool ready", "nodePool", npName)
				}
			}(nodePoolName)

		}

		e.completionWg.Wait()

		total := len(e.waitinglist)
		if failed := int(timedOut.Load()); failed > 0 {
			msg += fmt.Sprintf("; %d of %d NodePool(s) not yet ready after %s timeout", failed, total, timeout)
		} else {
			msg += "; all NodePools ready"
		}
	}

	log.Info("wakeup completed",
		"processed", stats.processed,
		"restored", stats.applied,
		"skippedStale", stats.skippedStale,
	)
	return &executor.Result{Message: msg}, nil
}

// listAllNodePools discovers all Karpenter NodePools in the cluster.
func (e *Executor) listAllNodePools(ctx context.Context, client Client) ([]string, error) {
	nodePoolGVR := schema.GroupVersionResource{
		Group:    "karpenter.sh",
		Version:  "v1",
		Resource: "nodepools",
	}

	list, err := client.Resource(nodePoolGVR).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("list NodePools: %w", err)
	}

	var names []string
	for _, item := range list.Items {
		names = append(names, item.GetName())
	}

	return names, nil
}

// listNodePoolsBySelector discovers Karpenter NodePools matching the given label selector.
func (e *Executor) listNodePoolsBySelector(ctx context.Context, client Client, labelSelector string) ([]string, error) {
	nodePoolGVR := schema.GroupVersionResource{
		Group:    "karpenter.sh",
		Version:  "v1",
		Resource: "nodepools",
	}

	list, err := client.Resource(nodePoolGVR).List(ctx, metav1.ListOptions{LabelSelector: labelSelector})
	if err != nil {
		return nil, fmt.Errorf("list NodePools by selector: %w", err)
	}

	var names []string
	for _, item := range list.Items {
		names = append(names, item.GetName())
	}

	return names, nil
}

// CapturedNodeGroup summarizes running nodes managed by a Karpenter NodePool
// at shutdown time for best-effort cost projection.
type CapturedNodeGroup struct {
	InstanceType string `json:"instanceType"`
	CapacityType string `json:"capacityType,omitempty"` // "on-demand" | "spot"
	OS           string `json:"os,omitempty"`           // "linux" | "windows"
	Count        int    `json:"count"`
}

// NodePoolState stores the complete NodePool manifest for recreation after hibernation.
type NodePoolState struct {
	Name          string                 `json:"name"`
	Spec          map[string]interface{} `json:"spec"`
	Labels        map[string]string      `json:"labels,omitempty"`
	CapturedNodes []CapturedNodeGroup    `json:"capturedNodes,omitempty"`
}

// scaleDownNodePool deletes the NodePool to remove all managed nodes.
// Returns: (state, existed, error)
// - existed: true if NodePool was found and deleted, false if already NotFound
func (e *Executor) scaleDownNodePool(ctx context.Context, log logr.Logger, client Client, nodePoolName string, params executorparams.KarpenterParameters, callback executor.ReportStateCallback) (operationOutcome, error) {
	nodePoolGVR := schema.GroupVersionResource{
		Group:    "karpenter.sh",
		Version:  "v1",
		Resource: "nodepools",
	}

	// Get the NodePool
	nodePool, err := client.Resource(nodePoolGVR).Get(ctx, nodePoolName, metav1.GetOptions{})
	if err != nil {
		if apierrors.IsNotFound(err) {
			log.Info("NodePool not found, skipping stale shutdown entry", "nodePool", nodePoolName)
			return operationOutcomeSkippedStale, nil
		}

		return "", fmt.Errorf("get NodePool: %w", err)
	}

	// Save complete spec for recreation
	spec, found, err := unstructured.NestedMap(nodePool.Object, "spec")
	if err != nil || !found {
		return "", fmt.Errorf("get NodePool spec: %w", err)
	}

	// Save labels if present
	labels := nodePool.GetLabels()

	state := NodePoolState{
		Name:   nodePoolName,
		Spec:   spec,
		Labels: labels,
	}

	// Best-effort snapshot of live nodes managed by this NodePool before deletion
	// so cost projection can estimate compute savings accurately.
	if callback != nil {
		state.CapturedNodes = e.captureNodePoolNodes(ctx, log, client, nodePoolName)
	}

	log.Info("deleting NodePool to trigger node removal", "nodePool", nodePoolName)

	// Delete the NodePool - Karpenter will handle node cleanup
	if err := client.Resource(nodePoolGVR).Delete(ctx, nodePoolName, metav1.DeleteOptions{}); err != nil {
		if apierrors.IsNotFound(err) {
			log.Info("NodePool not found during delete, skipping stale shutdown entry", "nodePool", nodePoolName)
			return operationOutcomeSkippedStale, nil
		}

		return "", fmt.Errorf("delete NodePool: %w", err)
	}

	// Add to waiting list for awaiting completion if configured
	if params.AwaitCompletion.Enabled {
		e.waitinglist = append(e.waitinglist, nodePoolName)
	}

	log.Info("NodePool deleted successfully",
		"nodePool", nodePoolName,
		"hasSpec", state.Spec != nil,
		"hasLabels", len(state.Labels) > 0,
	)

	// Incremental save: persist this NodePool's restore data immediately
	if callback != nil {
		if err := callback(nodePoolName, state); err != nil {
			log.Error(err, "failed to save restore data incrementally", "nodePool", nodePoolName)
			// Continue processing - save at end as fallback
		}
	}

	return operationOutcomeApplied, nil
}

// captureNodePoolNodes lists live nodes currently managed by the given NodePool
// and groups them by (instanceType, capacityType, os) for best-effort cost projection.
// Any error listing nodes is logged at V(1) and treated as non-fatal.
func (e *Executor) captureNodePoolNodes(ctx context.Context, log logr.Logger, client Client, nodePoolName string) []CapturedNodeGroup {
	if client == nil {
		return nil
	}

	labelSelector := fmt.Sprintf("%s=%s", labelNodePool, nodePoolName)
	nodes, err := client.ListNode(ctx, labelSelector)
	if err != nil {
		log.V(1).Info("failed to list NodePool nodes for cost footprint capture; continuing shutdown",
			"nodePool", nodePoolName,
			"error", err.Error(),
		)
		return nil
	}
	if nodes == nil || len(nodes.Items) == 0 {
		return nil
	}

	type groupKey struct {
		instanceType string
		capacityType string
		os           string
	}

	counts := make(map[groupKey]int)
	for i := range nodes.Items {
		labels := nodes.Items[i].Labels
		instanceType := labels[labelInstanceType]
		if instanceType == "" {
			continue
		}

		k := groupKey{
			instanceType: instanceType,
			capacityType: normalizeCapacityType(labels[labelCapacityType]),
			os:           normalizeOS(labels[labelOS]),
		}
		counts[k]++
	}

	if len(counts) == 0 {
		return nil
	}

	groups := make([]CapturedNodeGroup, 0, len(counts))
	for k, count := range counts {
		groups = append(groups, CapturedNodeGroup{
			InstanceType: k.instanceType,
			CapacityType: k.capacityType,
			OS:           k.os,
			Count:        count,
		})
	}

	sort.Slice(groups, func(i, j int) bool {
		if groups[i].InstanceType != groups[j].InstanceType {
			return groups[i].InstanceType < groups[j].InstanceType
		}
		if groups[i].CapacityType != groups[j].CapacityType {
			return groups[i].CapacityType < groups[j].CapacityType
		}
		return groups[i].OS < groups[j].OS
	})

	return groups
}

// restoreNodePool recreates the NodePool from saved state.
func (e *Executor) restoreNodePool(ctx context.Context, log logr.Logger, client Client, nodePoolName string, state NodePoolState, params executorparams.KarpenterParameters) (operationOutcome, error) {
	nodePoolGVR := schema.GroupVersionResource{
		Group:    "karpenter.sh",
		Version:  "v1",
		Resource: "nodepools",
	}

	log.Info("recreating NodePool from saved state", "nodePool", nodePoolName)

	// Construct the NodePool object
	nodePool := &unstructured.Unstructured{
		Object: map[string]interface{}{
			"apiVersion": "karpenter.sh/v1",
			"kind":       "NodePool",
			"metadata": map[string]interface{}{
				"name": nodePoolName,
			},
			"spec": state.Spec,
		},
	}

	// Restore labels if present
	if len(state.Labels) > 0 {
		nodePool.SetLabels(state.Labels)
	}

	// Create the NodePool
	if _, err := client.Resource(nodePoolGVR).Create(ctx, nodePool, metav1.CreateOptions{}); err != nil {
		if apierrors.IsAlreadyExists(err) {
			log.Info("NodePool already exists, skipping stale restore entry", "nodePool", nodePoolName)
			return operationOutcomeSkippedStale, nil
		}

		return "", fmt.Errorf("create NodePool: %w", err)
	}

	log.Info("NodePool restored successfully", "nodePool", nodePoolName)

	// Add to waiting list for awaiting completion if configured
	if params.AwaitCompletion.Enabled {
		e.waitinglist = append(e.waitinglist, nodePoolName)
	}

	return operationOutcomeApplied, nil
}

// waitForNodePoolReady waits for a NodePool to reach ready status.
func (e *Executor) waitForNodePoolReady(ctx context.Context, log logr.Logger, client Client, nodePoolName string, timeout string) error {
	nodePoolGVR := schema.GroupVersionResource{
		Group:    "karpenter.sh",
		Version:  "v1",
		Resource: "nodepools",
	}

	log.Info("waiting for NodePool to be ready",
		"nodePool", nodePoolName,
		"timeout", timeout,
	)

	w, err := waiter.NewWaiter(ctx, log, waiter.WithTimeoutString(timeout))
	if err != nil {
		return fmt.Errorf("create waiter: %w", err)
	}

	checkFn := func() (bool, string, error) {
		nodePool, err := client.Resource(nodePoolGVR).Get(ctx, nodePoolName, metav1.GetOptions{})
		if err != nil {
			return false, "", fmt.Errorf("get NodePool: %w", err)
		}

		// Check status.conditions for Ready condition
		conditions, found, err := unstructured.NestedSlice(nodePool.Object, "status", "conditions")
		if err != nil {
			return false, "", fmt.Errorf("get conditions: %w", err)
		}
		if !found || len(conditions) == 0 {
			return false, "no conditions available", nil
		}

		// Look for Ready condition
		for _, condRaw := range conditions {
			cond, ok := condRaw.(map[string]interface{})
			if !ok {
				continue
			}
			condType, _, _ := unstructured.NestedString(cond, "type")
			if condType != "Ready" {
				continue
			}
			status, _, _ := unstructured.NestedString(cond, "status")
			reason, _, _ := unstructured.NestedString(cond, "reason")
			message, _, _ := unstructured.NestedString(cond, "message")

			if status == "True" {
				return true, fmt.Sprintf("Ready (reason: %s)", reason), nil
			}
			return false, fmt.Sprintf("not ready: %s - %s", reason, message), nil
		}

		return false, "Ready condition not yet found", nil
	}

	if err := w.Poll(fmt.Sprintf("NodePool %s to be ready", nodePoolName), checkFn); err != nil {
		return err
	}

	log.Info("NodePool is ready", "nodePool", nodePoolName)
	return nil
}

// waitForNodePoolDeleted waits for all Nodes managed by the NodePool to be deleted.
func (e *Executor) waitForNodePoolDeleted(ctx context.Context, log logr.Logger, client Client, nodePoolName string, timeout string) error {
	log.Info("waiting for NodePool nodes to be deleted",
		"nodePool", nodePoolName,
		"timeout", timeout,
	)

	w, err := waiter.NewWaiter(ctx, log, waiter.WithTimeoutString(timeout))
	if err != nil {
		return fmt.Errorf("create waiter: %w", err)
	}

	// List Nodes with the NodePool label
	labelSelector := fmt.Sprintf("karpenter.sh/nodepool=%s", nodePoolName)

	if err := w.Poll(fmt.Sprintf("NodePool %s nodes to be deleted", nodePoolName), func() (bool, string, error) {
		// List all nodes with the nodepool label
		nodes, err := client.ListNode(ctx, labelSelector)
		if err != nil {
			return false, "", fmt.Errorf("list nodes: %w", err)
		}

		nodeCount := len(nodes.Items)
		if nodeCount == 0 {
			return true, "all nodes deleted", nil
		}

		return false, fmt.Sprintf("%d node(s) still exist, waiting for deletion", nodeCount), nil
	}); err != nil {
		return err
	}

	log.Info("All NodePool nodes deleted successfully", "nodePool", nodePoolName)
	return nil
}
