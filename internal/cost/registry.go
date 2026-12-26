/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package cost

import (
	"github.com/ardikabs/hibernator/internal/executor"
	"github.com/ardikabs/hibernator/internal/executor/ec2"
	"github.com/ardikabs/hibernator/internal/executor/eks"
	"github.com/ardikabs/hibernator/internal/executor/karpenter"
	"github.com/ardikabs/hibernator/internal/executor/noop"
	"github.com/ardikabs/hibernator/internal/executor/rds"
	"github.com/ardikabs/hibernator/internal/executor/workloadscaler"
)

// DefaultExecutorRegistry returns an executor registry populated with all
// built-in executors for cost projection footprint extraction.
func DefaultExecutorRegistry() *executor.Registry {
	reg := executor.NewRegistry()
	reg.Register(ec2.New())
	reg.Register(rds.New())
	reg.Register(eks.New())
	reg.Register(karpenter.New())
	reg.Register(workloadscaler.New())
	reg.Register(noop.New())
	return reg
}
