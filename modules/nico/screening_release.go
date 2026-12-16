// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nico

import (
	"fmt"

	"go.temporal.io/sdk/workflow"
)

// These are the Go entry points the screentest release workflow calls from
// workflow code. Each one routes the data hall and runs the same registered
// activity as its Starlark binding. The release rules stay in screentest.

// GetInstance fetches one NICo instance through the named data hall. A
// missing instance comes back as a result with Success false, not an error.
func (m *Module) GetInstance(ctx workflow.Context, args GetInstanceArgs) (*GetInstanceResult, error) {
	dataHall, err := m.routeDataHall(ctx, args.DataHall)
	if err != nil {
		return nil, err
	}
	args.DataHall = dataHall
	result, err := m.getInstanceActFn(ctx, args).Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("get_instance activity failed: %w", err)
	}
	return result, nil
}

// ReleaseRepairInstance deletes one NICo instance through the named data
// hall. An instance that is already gone counts as released.
func (m *Module) ReleaseRepairInstance(ctx workflow.Context, args ReleaseRepairInstanceArgs) (*ReleaseRepairInstanceResult, error) {
	dataHall, err := m.routeDataHall(ctx, args.DataHall)
	if err != nil {
		return nil, err
	}
	args.DataHall = dataHall
	result, err := m.releaseRepairInstanceActFn(ctx, args).Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("release_repair_instance activity failed: %w", err)
	}
	return result, nil
}

// HealthOverrideAdd puts a health report override on one NICo machine through
// the named data hall. Adding an override that is already there replaces it,
// so a repeated call is safe.
func (m *Module) HealthOverrideAdd(ctx workflow.Context, args HealthOverrideAddArgs) (*HealthOverrideAddResult, error) {
	dataHall, err := m.routeDataHall(ctx, args.DataHall)
	if err != nil {
		return nil, err
	}
	args.DataHall = dataHall
	result, err := m.healthOverrideAddRESTActFn(ctx, args).Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("health_override_add_rest activity failed: %w", err)
	}
	return result, nil
}
