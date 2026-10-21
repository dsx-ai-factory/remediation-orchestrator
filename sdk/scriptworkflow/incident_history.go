// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package scriptworkflow

import (
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
)

func incidentHistoryGuard(_ string, thread *starlark.Thread, _ starlark.Tuple, _ []starlark.Tuple, _ string) error {
	if ctx, ok := scriptrt.TemporalWorkflowContextFromThread(thread); ok {
		if err := temporalutil.IncidentEscalation(ctx); err != nil {
			return err
		}
		if temporalutil.HistoryBudgetReached(ctx) {
			return temporalutil.HistoryBudgetError()
		}
	}
	return nil
}
