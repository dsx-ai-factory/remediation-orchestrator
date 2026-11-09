// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nico

import (
	"fmt"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

// registerAdminActivities registers activities that are calling the
// grpc NICo backend (instead of the NICo REST API).
func (m *Module) registerAdminActivities(w worker.Worker, moduleName string) {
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
		scriptrt.MakeStarType("Result of nico.power()", &AdminPowerResult{}),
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
}
