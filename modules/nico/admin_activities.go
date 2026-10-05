// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package nico

import (
	"context"
	"fmt"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
)

// AdminClient returns the NICo gRPC client or raises an error if not defined
func (dh *dataHallEntry) AdminClient() (*adminClient, error) {
	if dh.admin == nil {
		return nil, temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("nico admin gRPC client not configured for data hall %q", dh.cluster),
			"nico_admin_unavailable", nil,
		)
	}
	return dh.admin, nil
}

// AdminListMachinesActivity lists the machines of exactly one named data hall
// through its admin gRPC client.
func (a *activities) AdminListMachinesActivity(ctx context.Context, args AdminListMachinesArgs) (*AdminListMachinesResult, error) {
	entry, err := a.routeEntry(args.DataHall)
	if err != nil {
		return nil, err
	}
	return a.adminListMachinesFromEntry(ctx, entry, args.OnlyUnhealthy, args.OnlyAboveSLA)
}

func (a *activities) adminListMachinesFromEntry(ctx context.Context, entry *dataHallEntry, onlyUnhealthy, onlyAboveSLA bool) (*AdminListMachinesResult, error) {
	log := activity.GetLogger(ctx)
	adminClient, err := entry.AdminClient()
	if err != nil {
		return nil, err
	}

	machines, err := adminClient.ListMachines(ctx, onlyUnhealthy, onlyAboveSLA)
	if err != nil {
		log.Info("nico.admin_list_machines: error", "cluster", entry.cluster, "error", err.Error())
		return &AdminListMachinesResult{
			Success: false,
			Error:   err.Error(),
			Cluster: entry.cluster,
		}, err
	}

	// set the data hall for each machine
	for _, m := range machines {
		m.DataHall = entry.cluster
	}
	log.Info("nico.admin_list_machines: ok", "cluster", entry.cluster, "count", len(machines))
	return &AdminListMachinesResult{
		Success:  true,
		Cluster:  entry.cluster,
		Machines: machines,
		Count:    len(machines),
	}, nil
}

func (a *activities) HealthOverrideAddActivity(ctx context.Context, args HealthOverrideAddArgs) (*HealthOverrideAddResult, error) {
	log := activity.GetLogger(ctx)
	entry, err := a.routeEntry(args.DataHall)
	if err != nil {
		return nil, err
	}
	adminClient, err := entry.AdminClient()
	if err != nil {
		return nil, err
	}
	if err := adminClient.HealthOverrideAdd(ctx, args.MachineID, args.Template); err != nil {
		log.Info("nico.health_override_add: error", "cluster", entry.cluster, "machine_id", args.MachineID, "template", args.Template, "error", err.Error())
		return &HealthOverrideAddResult{
			Success:   false,
			Error:     err.Error(),
			Cluster:   entry.cluster,
			MachineID: args.MachineID,
			Template:  args.Template,
		}, err
	}
	log.Info("nico.health_override_add: ok", "cluster", entry.cluster, "machine_id", args.MachineID, "template", args.Template)
	return &HealthOverrideAddResult{
		Success:   true,
		Cluster:   entry.cluster,
		MachineID: args.MachineID,
		Template:  args.Template,
	}, nil
}

func (a *activities) HealthOverrideRemoveActivity(ctx context.Context, args HealthOverrideRemoveArgs) (*HealthOverrideRemoveResult, error) {
	log := activity.GetLogger(ctx)
	entry, err := a.routeEntry(args.DataHall)
	if err != nil {
		return nil, err
	}
	adminClient, err := entry.AdminClient()
	if err != nil {
		return nil, err
	}
	if err := adminClient.HealthOverrideRemove(ctx, args.MachineID, args.Template); err != nil {
		log.Info("nico.health_override_remove: error", "cluster", entry.cluster, "machine_id", args.MachineID, "template", args.Template, "error", err.Error())
		return &HealthOverrideRemoveResult{
			Success:   false,
			Error:     err.Error(),
			Cluster:   entry.cluster,
			MachineID: args.MachineID,
			Template:  args.Template,
		}, err
	}
	log.Info("nico.health_override_remove: ok", "cluster", entry.cluster, "machine_id", args.MachineID, "template", args.Template)
	return &HealthOverrideRemoveResult{
		Success:   true,
		Cluster:   entry.cluster,
		MachineID: args.MachineID,
		Template:  args.Template,
	}, nil
}

func (a *activities) DpuReprovisionRestartActivity(ctx context.Context, args DpuReprovisionRestartArgs) (*DpuReprovisionRestartResult, error) {
	log := activity.GetLogger(ctx)
	if !a.dpuRemediationEnabled {
		return nil, dpuSafetyError("DPU remediation is disabled")
	}
	entry, err := a.routeEntry(args.DataHall)
	if err != nil {
		return nil, err
	}
	adminClient, err := entry.AdminClient()
	if err != nil {
		return nil, err
	}
	if entry.client != nil {
		if _, err = a.validateDpuTarget(ctx, entry.client, args.dpuTargetRequest()); err != nil {
			return nil, err
		}
	} else if err = adminClient.ValidateDpuTarget(ctx, entry.siteID, args.dpuTargetRequest()); err != nil {
		return nil, err
	}
	if err := adminClient.DpuReprovisionRestart(ctx, args.MachineID); err != nil {
		log.Info("nico.dpu_reprovision_restart: error", "cluster", entry.cluster, "machine_id", args.MachineID, "error", err.Error())
		return &DpuReprovisionRestartResult{
			Success:   false,
			Error:     err.Error(),
			Cluster:   entry.cluster,
			MachineID: args.MachineID,
		}, err
	}
	log.Info("nico.dpu_reprovision_restart: ok", "cluster", entry.cluster, "machine_id", args.MachineID)
	return &DpuReprovisionRestartResult{
		Success:   true,
		Cluster:   entry.cluster,
		MachineID: args.MachineID,
	}, nil
}

func (a *activities) AdminPowerActivity(ctx context.Context, args AdminPowerArgs) (*AdminPowerResult, error) {
	log := activity.GetLogger(ctx)
	entry, err := a.routeEntry(args.DataHall)
	if err != nil {
		return nil, err
	}
	adminClient, err := entry.AdminClient()
	if err != nil {
		return nil, err
	}
	if err := adminClient.AdminPower(ctx, args.MachineID, args.Action); err != nil {
		log.Info("nico.admin_power: error", "cluster", entry.cluster, "machine_id", args.MachineID, "action", args.Action, "error", err.Error())
		return &AdminPowerResult{
			Success:   false,
			Error:     err.Error(),
			Cluster:   entry.cluster,
			MachineID: args.MachineID,
			Action:    args.Action,
		}, err
	}
	log.Info("nico.admin_power: ok", "cluster", entry.cluster, "machine_id", args.MachineID, "action", args.Action)
	return &AdminPowerResult{
		Success:   true,
		Cluster:   entry.cluster,
		MachineID: args.MachineID,
		Action:    args.Action,
	}, nil
}

func (a *activities) BmcResetActivity(ctx context.Context, args BmcResetArgs) (*BmcResetResult, error) {
	log := activity.GetLogger(ctx)
	entry, err := a.routeEntry(args.DataHall)
	if err != nil {
		return nil, err
	}
	adminClient, err := entry.AdminClient()
	if err != nil {
		return nil, err
	}
	if err := adminClient.BmcReset(ctx, args.MachineID); err != nil {
		log.Info("nico.bmc_reset: error", "cluster", entry.cluster, "machine_id", args.MachineID, "error", err.Error())
		return &BmcResetResult{
			Success:   false,
			Error:     err.Error(),
			Cluster:   entry.cluster,
			MachineID: args.MachineID,
		}, err
	}
	log.Info("nico.bmc_reset: ok", "cluster", entry.cluster, "machine_id", args.MachineID)
	return &BmcResetResult{
		Success:   true,
		Cluster:   entry.cluster,
		MachineID: args.MachineID,
	}, nil
}
