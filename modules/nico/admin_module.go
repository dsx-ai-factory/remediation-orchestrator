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
	"fmt"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/worker"
)

// registerAdminActivities registers activities that are calling the
// grpc NICo backend (instead of the NICo REST API).
func (m *Module) registerAdminActivities(w worker.Worker, moduleName string) {
	m.healthOverrideAddActFn = temporalutil.RegisterActivity(
		w, moduleName, "admin_health_override_add",
		m.activities.HealthOverrideAddActivity, temporalutil.DefaultFastTimeout,
	)
	m.healthOverrideRemoveActFn = temporalutil.RegisterActivity(
		w, moduleName, "admin_health_override_remove",
		m.activities.HealthOverrideRemoveActivity, temporalutil.DefaultFastTimeout,
	)
	m.dpuReprovisionRestartFn = temporalutil.RegisterActivity(
		w, moduleName, "admin_dpu_reprovision_restart",
		m.activities.DpuReprovisionRestartActivity, temporalutil.DefaultFastTimeout,
	)
	m.bmcResetActFn = temporalutil.RegisterActivity(
		w, moduleName, "admin_bmc_reset",
		m.activities.BmcResetActivity, temporalutil.DefaultFastTimeout,
	)
	m.adminPowerActFn = temporalutil.RegisterActivity(
		w, moduleName, "admin_power",
		m.activities.AdminPowerActivity, temporalutil.DefaultFastTimeout,
	)
	m.adminListMachinesFn = temporalutil.RegisterActivity(
		w, moduleName, "admin_list_machines",
		m.activities.AdminListMachinesActivity, temporalutil.DefaultFastTimeout,
	)
}

// adminStarTypes provides the Starlark types for types defined in the
// admin-focused features.
func adminStarTypes() []scriptrt.StarType {
	return []scriptrt.StarType{
		scriptrt.MakeStarType("A NICo machine returned from the admin interface", &AdminMachine{}),
		scriptrt.MakeStarType("Describes a location in the source code of NICo", &SourceRef{}),
		scriptrt.MakeStarType("Describes the state handler outcome in NICo", &StateReason{}),
		scriptrt.MakeStarType("Describes the state service level in NICo", &StateSLA{}),
		scriptrt.MakeStarType("Describes metadata for a machine in NICo", &MachineMetadata{}),
		scriptrt.MakeStarType("Describes a (network) interface of a machine in NICo", &MachineInterface{}),
		scriptrt.MakeStarType("Describes a key-value pair used for metadata in NICo", &Label{}),
		scriptrt.MakeStarType("Result of nico.admin_list_machines()", &AdminListMachinesResult{}),
		scriptrt.MakeStarType("Result of nico.admin_power()", &AdminPowerResult{}),
		scriptrt.MakeStarType("Result of nico.health_override_add()", &HealthOverrideAddResult{}),
		scriptrt.MakeStarType("Result of nico.health_override_remove()", &HealthOverrideRemoveResult{}),
		scriptrt.MakeStarType("Result of nico.dpu_reprovision_restart()", &DpuReprovisionRestartResult{}),
		scriptrt.MakeStarType("Result of nico.bmc_reset()", &BmcResetResult{}),
	}
}

// addAdminBindings inserts the admin interface directly into the module dict.
//
// It assigns rather than returning a dict to be merged: workflow code must be
// deterministic, and ranging over a returned map trips the workflowcheck
// analyzer. Assigning also keeps the binding names in exactly one place, so a
// new binding cannot be added yet silently left out of a separate merge list.
func (m *Module) addAdminBindings(dict scriptrt.StarDict) {
	dict["admin_list_machines"] = scriptrt.MakeStarFn(
		"List the machines of one data hall using the admin gRPC interface.",
		[]scriptrt.Param{
			{Name: "data_hall", Doc: dataHallParamDoc},
			{Name: "only_unhealthy", Doc: "Only include unhealthy machines. Optional; omit to return all machines.", Optional: true, Default: false},
			{Name: "only_above_sla", Doc: "Only include machines that have exceeded their state SLA. Optional; omit to return all machines.", Optional: true, Default: false},
		}, []scriptrt.Return{
			{Name: "result", Doc: "AdminListMachinesResult with .success, .partial_failure, .error, .cluster, .machines, .count."},
		}, func(ctx workflow.Context, dataHall string, onlyUnhealthy, onlyAboveSLA bool) (*AdminListMachinesResult, error) {
			dataHall, err := m.routeDataHall(ctx, dataHall)
			if err != nil {
				return nil, err
			}
			result, err := m.adminListMachinesFn(ctx, AdminListMachinesArgs{
				DataHall:      dataHall,
				OnlyUnhealthy: onlyUnhealthy,
				OnlyAboveSLA:  onlyAboveSLA,
			}).Get(ctx)
			if err != nil {
				return nil, fmt.Errorf("admin_list_machines activity failed: %w", err)
			}
			return result, nil
		},
	)
	dict["admin_power"] = scriptrt.MakeStarFn(
		"Send a Redfish power action to a NICo machine via the admin gRPC surface. "+
			"Supported actions: On, GracefulShutdown, ForceOff, GracefulRestart, ForceRestart, ACPowercycle.",
		[]scriptrt.Param{
			{Name: "data_hall", Doc: dataHallParamDoc},
			{Name: "machine_id", Doc: "NICo machine id."},
			{Name: "action", Doc: "Power action: On, GracefulShutdown, ForceOff, GracefulRestart, ForceRestart, ACPowercycle."},
		},
		[]scriptrt.Return{
			{Name: "result", Doc: "AdminPowerResult with .success, .error, .cluster, .machine_id, .action."},
		},
		func(ctx workflow.Context, dataHall, machineID, action string) (*AdminPowerResult, error) {
			dataHall, err := m.routeDataHall(ctx, dataHall)
			if err != nil {
				return nil, err
			}
			result, err := m.adminPowerActFn(ctx, AdminPowerArgs{MachineID: machineID, Action: action, DataHall: dataHall}).Get(ctx)
			if err != nil {
				return nil, fmt.Errorf("admin_power activity failed: %w", err)
			}
			return result, nil
		},
	)
	dict["admin_health_override_add"] = scriptrt.MakeStarFn(
		"Insert a health report override on a NICo machine via the admin gRPC surface.",
		[]scriptrt.Param{
			{Name: "data_hall", Doc: dataHallParamDoc},
			{Name: "machine_id", Doc: "NICo machine id."},
			{Name: "template", Doc: "Override template name (supported: \"host-update\", \"request-repair\")."},
		},
		[]scriptrt.Return{
			{Name: "result", Doc: "HealthOverrideAddResult with .success, .error, .cluster, .machine_id, .template."},
		},
		func(ctx workflow.Context, dataHall, machineID, template string) (*HealthOverrideAddResult, error) {
			dataHall, err := m.routeDataHall(ctx, dataHall)
			if err != nil {
				return nil, err
			}
			result, err := m.healthOverrideAddActFn(ctx, HealthOverrideAddArgs{MachineID: machineID, Template: template, DataHall: dataHall}).Get(ctx)
			if err != nil {
				return nil, fmt.Errorf("health_override_add activity failed: %w", err)
			}
			return result, nil
		},
	)
	dict["admin_health_override_remove"] = scriptrt.MakeStarFn(
		"Remove a health report override from a NICo machine via the admin gRPC surface.",
		[]scriptrt.Param{
			{Name: "data_hall", Doc: dataHallParamDoc},
			{Name: "machine_id", Doc: "NICo machine id."},
			{Name: "template", Doc: "Override template name to remove (supported: \"host-update\", \"request-repair\")."},
		},
		[]scriptrt.Return{
			{Name: "result", Doc: "HealthOverrideRemoveResult with .success, .error, .cluster, .machine_id, .template."},
		},
		func(ctx workflow.Context, dataHall, machineID, template string) (*HealthOverrideRemoveResult, error) {
			dataHall, err := m.routeDataHall(ctx, dataHall)
			if err != nil {
				return nil, err
			}
			result, err := m.healthOverrideRemoveActFn(ctx, HealthOverrideRemoveArgs{MachineID: machineID, Template: template, DataHall: dataHall}).Get(ctx)
			if err != nil {
				return nil, fmt.Errorf("health_override_remove activity failed: %w", err)
			}
			return result, nil
		},
	)
	dict["admin_dpu_reprovision_restart"] = scriptrt.MakeStarFn(
		"Trigger a DPU reprovisioning restart via admin gRPC after checking NICo's current host, DPU and instance identities. Requires enable_dpu_remediation.",
		[]scriptrt.Param{
			{Name: "data_hall", Doc: dataHallParamDoc},
			{Name: "host_machine_id", Doc: "NICo host machine ID."},
			{Name: "dpu_machine_id", Doc: "NICo DPU machine ID attached to that host."},
			{Name: "site_id", Doc: "Expected site UUID; omit to use the host record's site.", Optional: true, Default: ""},
			{Name: "expected_instance_id", Doc: "Current attached instance ID, required for an assigned host.", Optional: true, Default: ""},
			{Name: "expected_tenant_id", Doc: "Current owning tenant ID, required for an assigned host.", Optional: true, Default: ""},
			{Name: "acknowledge_attached_instance", Doc: "Explicit approval to act on the expected attached instance.", Optional: true, Default: false},
		},
		[]scriptrt.Return{
			{Name: "result", Doc: "DpuReprovisionRestartResult with .success, .error, .cluster, .machine_id."},
		},
		func(ctx workflow.Context, dataHall, hostMachineID, dpuMachineID, siteID, expectedInstanceID, expectedTenantID string, acknowledgeAttachedInstance bool) (*DpuReprovisionRestartResult, error) {
			dataHall, err := m.routeDataHall(ctx, dataHall)
			if err != nil {
				return nil, err
			}
			result, err := m.dpuReprovisionRestartFn(ctx, DpuReprovisionRestartArgs{
				MachineID: hostMachineID, DpuMachineID: dpuMachineID, SiteID: siteID,
				ExpectedInstanceID: expectedInstanceID, ExpectedTenantID: expectedTenantID,
				AcknowledgeAttachedInstance: acknowledgeAttachedInstance, DataHall: dataHall,
			}).Get(ctx)
			if err != nil {
				return nil, fmt.Errorf("dpu_reprovision_restart activity failed: %w", err)
			}
			return result, nil
		},
	)
	dict["admin_bmc_reset"] = scriptrt.MakeStarFn(
		"Reset the BMC (Baseboard Management Controller) on a NICo machine via the admin gRPC surface.",
		[]scriptrt.Param{
			{Name: "data_hall", Doc: dataHallParamDoc},
			{Name: "machine_id", Doc: "NICo machine id."},
		},
		[]scriptrt.Return{
			{Name: "result", Doc: "BmcResetResult with .success, .error, .cluster, .machine_id."},
		},
		func(ctx workflow.Context, dataHall, machineID string) (*BmcResetResult, error) {
			dataHall, err := m.routeDataHall(ctx, dataHall)
			if err != nil {
				return nil, err
			}
			result, err := m.bmcResetActFn(ctx, BmcResetArgs{MachineID: machineID, DataHall: dataHall}).Get(ctx)
			if err != nil {
				return nil, fmt.Errorf("bmc_reset activity failed: %w", err)
			}
			return result, nil
		},
	)
}
