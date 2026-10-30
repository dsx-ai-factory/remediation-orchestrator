// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package healthmonitor

import (
	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/identity"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

func init() {
	modules.RegisterConstruct("healthmonitor", func(_ *ModuleConfig, _ *modules.Loader, infra modules.Infra, w worker.Worker) (scriptrt.Module, error) {
		// SingleTenantOnly keeps this constructor to the static loader, which
		// always sets Core.
		m := infra.Core
		return NewModule(
			w,
			m.Client,
			infra.Store,
			m.GetEntrypoints,
			m.ExecuteChildWorkflow,
			m.QueryWorkflowResult,
			infra.Logger,
			infra.Config.TemporalUIBaseURL,
			infra.TenantWorkflowExecutor,
			identity.TenantIdentity{
				TenantUUID: tenant.DefaultTenantUUID.String(),
				TenantID:   tenant.DefaultTenantID,
			},
		)
	})
}
