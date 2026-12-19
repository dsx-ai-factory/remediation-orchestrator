// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nico

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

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

// FindMachineArgs names the machine to find.
type FindMachineArgs struct {
	MachineID string `json:"machine_id"`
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

// FindMachineActivity asks every data hall with a REST client for the
// machine and returns the first hall, in config order, that has it.
func (a *activities) FindMachineActivity(ctx context.Context, args FindMachineArgs) (*GetMachineResult, error) {
	if args.MachineID == "" {
		return nil, nonRetryableNICoError(errors.New("machine_id is required"))
	}
	entry, machine, asked, err := findInHalls(ctx, a, "machine", args.MachineID, (*client).GetMachine)
	if err != nil {
		return nil, err
	}
	if machine == nil {
		return &GetMachineResult{
			Error: fmt.Sprintf("no configured data hall has machine %q (asked %s)", args.MachineID, strings.Join(asked, ", ")),
		}, nil
	}
	machine.DataHall = entry.cluster
	return &GetMachineResult{Success: true, Cluster: entry.cluster, Machine: machine}, nil
}

// FindInstanceArgs names the instance to find.
type FindInstanceArgs struct {
	InstanceID string `json:"instance_id"`
}

// FindInstance finds the data hall whose NICo has the instance. An instance
// that no hall has comes back with Success false, not an error.
func (m *Module) FindInstance(ctx workflow.Context, instanceID string) (*GetInstanceResult, error) {
	result, err := m.findInstanceActFn(ctx, FindInstanceArgs{InstanceID: instanceID}).Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("find_instance activity failed: %w", err)
	}
	return result, nil
}

// FindInstanceActivity asks every data hall with a REST client for the
// instance and returns the first hall, in config order, that has it.
func (a *activities) FindInstanceActivity(ctx context.Context, args FindInstanceArgs) (*GetInstanceResult, error) {
	if args.InstanceID == "" {
		return nil, nonRetryableNICoError(errors.New("instance_id is required"))
	}
	entry, instance, asked, err := findInHalls(ctx, a, "instance", args.InstanceID, (*client).GetInstance)
	if err != nil {
		return nil, err
	}
	if instance == nil {
		return &GetInstanceResult{
			Error: fmt.Sprintf("no configured data hall has instance %q (asked %s)", args.InstanceID, strings.Join(asked, ", ")),
		}, nil
	}
	return &GetInstanceResult{Success: true, Cluster: entry.cluster, Instance: instance}, nil
}

// findInHalls asks every data hall with a REST client for one resource. kind
// names the resource in errors, for example "machine". The
// halls are asked at the same time, so a slow hall does not use up the time
// of the others. A hall that answers "not found" is a miss. If no hall has
// the resource and a hall failed in another way, it returns an error, because
// the failed hall may be the one that has it. A nil resource with no error
// means every hall answered "not found".
func findInHalls[T any](ctx context.Context, a *activities, kind, resourceID string, get resourceGetter[T]) (*dataHallEntry, *T, []string, error) {
	resources := make([]*T, len(a.halls))
	errs := make([]error, len(a.halls))
	var wg sync.WaitGroup
	for i := range a.halls {
		if a.halls[i].client == nil {
			continue
		}
		wg.Go(func() {
			resources[i], errs[i] = get(a.halls[i].client, ctx, resourceID)
		})
	}
	wg.Wait()

	var asked []string
	var failed error
	// retryable stays false when every failure is a 403.
	retryable := false
	for i := range a.halls {
		entry := &a.halls[i]
		if entry.client == nil {
			continue
		}
		asked = append(asked, entry.cluster)
		if errs[i] == nil {
			return entry, resources[i], asked, nil
		}
		if errors.As(errs[i], new(*notFoundError)) {
			continue
		}
		failed = errors.Join(failed, fmt.Errorf("data hall %q: %w", entry.cluster, errs[i]))
		if !errors.As(errs[i], new(*forbiddenError)) {
			retryable = true
		}
	}
	if failed != nil {
		err := fmt.Errorf("find %s %q: %w", kind, resourceID, failed)
		if retryable {
			return nil, nil, asked, err
		}
		return nil, nil, asked, nonRetryableIfForbidden(err)
	}
	if len(asked) == 0 {
		return nil, nil, nil, nonRetryableNICoError(errors.New("the nico module has no data hall with the REST API enabled"))
	}
	return nil, nil, asked, nil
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
