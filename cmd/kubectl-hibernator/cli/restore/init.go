/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package restore

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/samber/lo"
	"github.com/spf13/cobra"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	hibernatorv1alpha1 "github.com/ardikabs/hibernator/api/v1alpha1"
	"github.com/ardikabs/hibernator/cmd/kubectl-hibernator/common"
	"github.com/ardikabs/hibernator/cmd/kubectl-hibernator/output"
	"github.com/ardikabs/hibernator/internal/restore"
	"github.com/ardikabs/hibernator/internal/wellknown"
)

type initOptions struct {
	root     *common.RootOptions
	target   string
	executor string
	force    bool
	dryRun   bool
}

// newInitCommand initializes an empty restore point for a target
func newInitCommand(opts *common.RootOptions) *cobra.Command {
	initOpts := &initOptions{root: opts}

	cmd := &cobra.Command{
		Use:   "init <plan-name>",
		Short: "Initialize empty restore point for a target",
		Long: `Create an empty restore point for a specific target and executor.

This is useful for handling edge cases where no restore point exists for a target
but the target is part of the plan. Initializing creates a clean entry that can later
be populated with actual restore data during hibernation.`,
		Example: `# Initialize an empty restore point for a target
kubectl hibernator restore init my-plan --target eks-cluster --executor eks
# Initialize an empty restore point overwriting the existing entry
kubectl hibernator restore init my-plan --target db-prod --executor rds --force
# Initialize an empty restore point using short flags
kubectl hibernator restore init my-plan -t karpenter-target -x karpenter`,
		Args: cobra.ExactArgs(1),
		RunE: output.WrapRunE(func(ctx context.Context, args []string) error {
			return runInit(ctx, initOpts, args[0])
		}),
	}

	cmd.Flags().StringVarP(&initOpts.target, "target", "t", "", "Target name (required)")
	cmd.Flags().StringVarP(&initOpts.executor, "executor", "x", "", "Executor type (required)")
	cmd.Flags().BoolVar(&initOpts.force, "force", false, "Overwrite existing restore point entry for the target")
	cmd.Flags().BoolVar(&initOpts.dryRun, "dry-run", false, "Preview what would happen without making changes")

	lo.Must0(cmd.MarkFlagRequired("target"))
	lo.Must0(cmd.MarkFlagRequired("executor"))

	return cmd
}

func runInit(ctx context.Context, opts *initOptions, planName string) error {
	out := output.FromContext(ctx)

	c, err := common.ClientFactory(opts.root)
	if err != nil {
		return err
	}

	ns := common.ResolveNamespace(opts.root)

	// Verify the plan exists
	var plan hibernatorv1alpha1.HibernatePlan
	if err := c.Get(ctx, types.NamespacedName{Name: planName, Namespace: ns}, &plan); err != nil {
		return fmt.Errorf("failed to get HibernatePlan %q in namespace %q: %w", planName, ns, err)
	}

	// Get or create the restore ConfigMap
	cmName := restore.GetRestoreConfigMap(planName)
	var cm corev1.ConfigMap
	err = c.Get(ctx, types.NamespacedName{Name: cmName, Namespace: ns}, &cm)
	if err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("failed to get restore ConfigMap: %w", err)
	}
	cmExists := err == nil

	targetKey := fmt.Sprintf("%s.json", opts.target)

	if opts.dryRun {
		if cmExists {
			if _, exists := cm.Data[targetKey]; exists && !opts.force {
				return fmt.Errorf("restore point entry already exists for target %q (use --force to overwrite)", opts.target)
			}
			out.Info("[DRY-RUN] Would initialize restore point entry for target %q (executor: %s) in ConfigMap %q", opts.target, opts.executor, cmName)
		} else {
			out.Info("[DRY-RUN] Would create restore ConfigMap %q with entry for target %q (executor: %s)", cmName, opts.target, opts.executor)
		}
		return nil
	}

	// Create new ConfigMap if it doesn't exist
	if !cmExists {
		cm = corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{
				Name:      cmName,
				Namespace: ns,
				Labels: map[string]string{
					wellknown.LabelPlan:   planName,
					wellknown.LabelPartOf: wellknown.AppName,
				},
			},
			Data: make(map[string]string),
		}
		if err := c.Create(ctx, &cm); err != nil {
			return fmt.Errorf("failed to create restore ConfigMap: %w", err)
		}
	}

	// Check if target already exists
	if _, exists := cm.Data[targetKey]; exists && !opts.force {
		return fmt.Errorf("restore point entry already exists for target %q (use --force to overwrite)", opts.target)
	}

	if opts.dryRun {
		out.Info("[DRY-RUN] Would initialize restore point entry for target %q (executor: %s)", opts.target, opts.executor)
		return nil
	}

	// Create empty restore data
	restoreData := &restore.Data{
		Target:    opts.target,
		Executor:  opts.executor,
		Version:   1,
		CreatedAt: metav1.Now(),
		IsLive:    false,
		State:     make(map[string]any),
	}

	// Marshal to JSON
	dataBytes, err := json.Marshal(restoreData)
	if err != nil {
		return fmt.Errorf("failed to marshal restore data: %w", err)
	}

	// Update ConfigMap
	cm.Data[targetKey] = string(dataBytes)

	if err := c.Update(ctx, &cm); err != nil {
		return fmt.Errorf("failed to update restore ConfigMap: %w", err)
	}

	out.Success("Initialized empty restore point for target %q (executor: %s)", opts.target, opts.executor)
	return nil
}
