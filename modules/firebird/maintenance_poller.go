// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package firebird

import (
	"time"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/core"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/entrypointpoller"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
)

func (m *module) newMaintenanceEntrypointPollers(
	getEntrypoints entrypointpoller.GetEntrypointsFunc,
	executeWorkflow entrypointpoller.ExecuteWorkflowFunc,
	taskQueue string,
) []*entrypointpoller.Poller {
	var pollers []*entrypointpoller.Poller
	for _, serializeByBM := range []bool{false, true} {
		pollerType := EntrypointTypeOnMaintenanceEvent
		if serializeByBM {
			pollerType += "_serialized"
		}
		// The shared poller applies one deduplication policy to its entire batch.
		// Separate polling groups preserve both Firebird modes without changing it.
		pollers = append(pollers, entrypointpoller.New(
			ModuleName,
			pollerType,
			func(ctx workflow.Context, args core.EntrypointFilterArgs) (*core.EntrypointFilterResult, error) {
				return m.onMaintenanceEventEntrypointFilter(ctx, args, serializeByBM)
			},
			5*time.Minute,
			func(ctx workflow.Context, _ scriptrt.EntrypointType) ([]*scriptrt.Entrypoint, error) {
				// Keep registration and persisted entrypoints independent of polling groups.
				return getEntrypoints(ctx, EntrypointTypeOnMaintenanceEvent)
			},
			executeWorkflow,
			taskQueue,
		))
	}
	return pollers
}
