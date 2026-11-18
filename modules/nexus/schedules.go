// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nexus

import (
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/nexuslifecycle"
	"go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/client"
)

// ScheduleSpecs lets the ordinary loader maintain one reconciliation schedule
// for each tenant applying Nexus, including modules with an empty service list.
func (m *Module) ScheduleSpecs(taskQueue string) []client.ScheduleOptions {
	return []client.ScheduleOptions{{
		ID:                 nexuslifecycle.ScheduleID,
		Spec:               client.ScheduleSpec{Intervals: []client.ScheduleIntervalSpec{{Every: time.Minute}}},
		Action:             &client.ScheduleWorkflowAction{ID: nexuslifecycle.ScheduleID, Workflow: nexuslifecycle.ReconcileWorkflow, TaskQueue: taskQueue},
		Overlap:            enums.SCHEDULE_OVERLAP_POLICY_SKIP,
		TriggerImmediately: true,
	}}
}
