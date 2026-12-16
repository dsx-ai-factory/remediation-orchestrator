// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nico

import (
	"fmt"

	"go.temporal.io/sdk/workflow"
)

// Go entry points for workflow code. The Starlark bindings of the same names
// call them. The release rules stay in screentest.

// GetMachine fetches one NICo machine through the named data hall.
func (m *Module) GetMachine(ctx workflow.Context, args GetMachineArgs) (*GetMachineResult, error) {
	dataHall, err := m.routeDataHall(ctx, args.DataHall)
	if err != nil {
		return nil, err
	}
	args.DataHall = dataHall
	result, err := m.getMachineActFn(ctx, args).Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("get_machine activity failed: %w", err)
	}
	return result, nil
}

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
