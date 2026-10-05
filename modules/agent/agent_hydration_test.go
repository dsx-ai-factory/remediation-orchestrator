// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package agent

import (
	"testing"

	"github.com/google/uuid"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
)

func TestAgentHydrationVisibilityQuery(t *testing.T) {
	tenantUUID := uuid.MustParse("11111111-1111-1111-1111-111111111111")
	for _, tc := range []struct {
		name       string
		tenantUUID uuid.UUID
		want       string
	}{
		{
			name:       "default tenant includes legacy workflows",
			tenantUUID: tenant.DefaultTenantUUID,
			want:       "(WorkflowType = 'agent-workflow' OR WorkflowType = 'agent/agent-workflow')",
		},
		{
			name:       "non-default tenant requires explicit ownership",
			tenantUUID: tenantUUID,
			want:       `(WorkflowType = 'agent-workflow' OR WorkflowType = 'agent/agent-workflow') AND TenantUUID = "11111111-1111-1111-1111-111111111111"`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := agentHydrationVisibilityQuery(tc.tenantUUID); got != tc.want {
				t.Fatalf("agentHydrationVisibilityQuery() = %q, want %q", got, tc.want)
			}
		})
	}
}
