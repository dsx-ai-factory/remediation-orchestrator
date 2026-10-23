// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package workflowserver

import (
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantfetchtest"
)

func TestTemplatesUseTenantAwareFetch(t *testing.T) {
	tenantfetchtest.AssertFS(t, templateFS)
}
