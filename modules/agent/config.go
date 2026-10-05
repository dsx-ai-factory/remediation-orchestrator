// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package agent

import (
	"fmt"
	"time"

	"go.temporal.io/sdk/workflow"
)

type ModuleConfig struct {
	DefaultCapability string `toml:"default_capability"`
	DefaultModel      string `toml:"default_model"`

	MaxIterations int `toml:"max_iterations"`

	RequireApproval bool `toml:"require_approval"`

	WorkflowTimeout time.Duration `toml:"workflow_timeout"`
}

const (
	defaultMaxIterations = 20
	maxIterationsLimit   = 50
)

func (c ModuleConfig) Validate() error {
	return nil
}

func (c ModuleConfig) WithDefaults() ModuleConfig {
	if c.DefaultCapability == "" {
		c.DefaultCapability = "standard"
	}

	if c.MaxIterations <= 0 {
		c.MaxIterations = defaultMaxIterations
	}

	if c.MaxIterations > maxIterationsLimit {
		c.MaxIterations = maxIterationsLimit
	}

	if c.WorkflowTimeout <= 0 {
		c.WorkflowTimeout = 4 * time.Hour
	}

	return c
}

func (c *ModuleConfig) GetMaxIterations(ctx workflow.Context) (int, error) {
	var maxIterations int
	encoded := workflow.SideEffect(ctx, func(ctx workflow.Context) interface{} {
		return c.MaxIterations
	})
	err := encoded.Get(&maxIterations)
	if err != nil {
		return 0, fmt.Errorf("failed to get maxIterations from SideEffect: %w", err)
	}

	return maxIterations, nil
}

func (c *ModuleConfig) GetRequireApproval(ctx workflow.Context) (bool, error) {
	var requireApproval bool
	encoded := workflow.SideEffect(ctx, func(ctx workflow.Context) interface{} {
		return c.RequireApproval
	})
	err := encoded.Get(&requireApproval)
	if err != nil {
		return false, fmt.Errorf("failed to get requireApproval from SideEffect: %w", err)
	}

	return requireApproval, nil
}

func (c *ModuleConfig) GetWorkflowTimeout(ctx workflow.Context) time.Duration {
	var workflowTimeout time.Duration
	encoded := workflow.SideEffect(ctx, func(ctx workflow.Context) any {
		return c.WorkflowTimeout
	})
	_ = encoded.Get(&workflowTimeout)
	return workflowTimeout
}
