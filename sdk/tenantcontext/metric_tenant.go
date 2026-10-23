// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package tenantcontext

import (
	"sync/atomic"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/identity"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
)

var processMetricTenant atomic.Pointer[string]

func init() {
	ConfigureMetricTenant("", "", "")
}

// ConfigureMetricTenant sets the process-wide metric label for the default
// tenant. Processes use their deployment coordinates when no explicit label
// is configured.
func ConfigureMetricTenant(configuredTenant, csp, datacenter string) {
	if configuredTenant == "" {
		switch {
		case csp == "" && datacenter == "":
			configuredTenant = tenant.DefaultTenantID
		case csp == "":
			configuredTenant = datacenter
		case datacenter == "":
			configuredTenant = csp
		default:
			configuredTenant = csp + "-" + datacenter
		}
	}
	processMetricTenant.Store(&configuredTenant)
}

// ResolveMetricTenant returns the tenant label for a metric. A tenant UUID
// takes precedence when the UUID and ID identify different tenants.
//
//workflowcheck:ignore process-wide metric configuration does not affect workflow commands
func ResolveMetricTenant(tenantIdentity identity.TenantIdentity) string {
	if IsDefaultMetricTenant(tenantIdentity) {
		return *processMetricTenant.Load()
	}
	return tenantIdentity.TenantID
}

// IsDefaultMetricTenant reports whether the identity identifies the default
// tenant. The UUID takes precedence over the tenant ID.
func IsDefaultMetricTenant(tenantIdentity identity.TenantIdentity) bool {
	if tenantIdentity.TenantUUID != "" {
		return tenantIdentity.TenantUUID == tenant.DefaultTenantUUID.String()
	}
	return tenantIdentity.TenantID == tenant.DefaultTenantID
}
