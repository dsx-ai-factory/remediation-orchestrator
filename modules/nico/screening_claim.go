// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nico

import (
	"errors"
	"fmt"

	"go.temporal.io/sdk/workflow"
)

// Workflow-side Go entry points for the screentest claim workflow. The nico
// module stays a raw instance source: each method routes the hall and runs the
// already-registered activity, exactly like its Starlark binding, so claim
// semantics stay with the caller.

// CreateRepairInstance allocates an instance on a machine through the named
// data hall; see CreateRepairInstanceActivity for the idempotent-adoption
// contract.
func (m *Module) CreateRepairInstance(ctx workflow.Context, args CreateRepairInstanceArgs) (*CreateRepairInstanceResult, error) {
	dataHall, err := m.routeDataHall(ctx, args.DataHall)
	if err != nil {
		return nil, err
	}
	args.DataHall = dataHall
	result, err := m.createRepairInstanceActFn(ctx, args).Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("create_repair_instance activity failed: %w", err)
	}
	return result, nil
}

// GetInstance fetches one NICo instance through the named data hall.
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

// FindMachine finds the data hall whose NICo knows the machine and returns
// the machine from that hall. Each data hall runs its own NICo, so a caller
// that holds only a machine ID cannot know which hall to ask. A machine that
// no hall knows comes back as a result with Success false, not an error.
func (m *Module) FindMachine(ctx workflow.Context, machineID string) (*GetMachineResult, error) {
	result, err := m.findMachineActFn(ctx, FindMachineArgs{MachineID: machineID}).Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("find_machine activity failed: %w", err)
	}
	return result, nil
}

// GetVPC fetches one NICo VPC through the named data hall. The VPC carries
// the NICo tenant ID, which is not in module config.
func (m *Module) GetVPC(ctx workflow.Context, args GetVPCArgs) (*GetVPCResult, error) {
	dataHall, err := m.routeDataHall(ctx, args.DataHall)
	if err != nil {
		return nil, err
	}
	args.DataHall = dataHall
	result, err := m.getVPCActFn(ctx, args).Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("get_vpc activity failed: %w", err)
	}
	return result, nil
}

// ResolveScreeningOperatingSystem returns the hall's current screening
// operating system definition. Old image generations stay registered and
// active beside the current one, so a prefix match cannot pick a winner; the
// current definition is the one whose content-addressed name the current
// manifest and SSH CA key hash to, derived by the reconciler's own helper,
// then looked up in the hall and gated on Ready+active. After a CA key
// rotation the lookup misses until the reconciler runs again. Config is snapshotted through a
// side effect so a replay keeps the inputs the original run resolved.
func (m *Module) ResolveScreeningOperatingSystem(ctx workflow.Context, dataHall string) (*OperatingSystem, error) {
	var image ScreeningImageConfig
	if err := workflow.SideEffect(ctx, func(workflow.Context) interface{} {
		return m.config.ScreeningImage
	}).Get(&image); err != nil {
		return nil, fmt.Errorf("decode screening image config: %w", err)
	}
	if !image.configured() {
		return nil, errors.New("no screening image is configured ([modules.nico.screening_image])")
	}
	dataHall, err := m.routeDataHall(ctx, dataHall)
	if err != nil {
		return nil, err
	}
	target, err := m.deriveScreeningOSTarget(ctx, image.osNamePrefix(), image.ManifestURL)
	if err != nil {
		return nil, err
	}
	definition, err := m.lookupScreeningOS(ctx, dataHall, target.name)
	if err != nil {
		return nil, err
	}
	if definition == nil {
		return nil, fmt.Errorf("data hall %q has no screening operating system %q; the reconciler has not registered the current image and CA key there yet", dataHall, target.name)
	}
	if err := screeningDefinitionUsable(target.name, definition); err != nil {
		return nil, err
	}
	return definition, nil
}
