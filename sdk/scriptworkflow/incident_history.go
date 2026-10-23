// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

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
