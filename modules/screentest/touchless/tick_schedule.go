// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package touchless

import (
	"time"

	"go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/client"
)

const (
	TickCheckWorkflowName = "touchless/check_ticks"

	tickCheckScheduleID = "schedule_touchless_check_ticks"
)

// DefaultTenantScheduleFallback is needed because the reconciler otherwise
// ignores a dynamically loaded module's schedules on the default tenant
func (*Module) DefaultTenantScheduleFallback() bool { return true }

// ScheduleSpecs lives on this module so only tenants that run pipelines get the check
func (*Module) ScheduleSpecs(taskQueue string) []client.ScheduleOptions {
	return []client.ScheduleOptions{{
		ID:      tickCheckScheduleID,
		Spec:    client.ScheduleSpec{Intervals: []client.ScheduleIntervalSpec{{Every: time.Minute}}},
		Overlap: enums.SCHEDULE_OVERLAP_POLICY_SKIP,
		Action: &client.ScheduleWorkflowAction{
			ID:        tickCheckScheduleID,
			Workflow:  TickCheckWorkflowName,
			TaskQueue: taskQueue,
		},
	}}
}
