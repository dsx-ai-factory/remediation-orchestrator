// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package tenantcontext

import (
	"context"
	"sync/atomic"

	"go.opentelemetry.io/otel/attribute"
	"go.temporal.io/sdk/workflow"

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

// IsDefaultMetricTenantAlias reports whether identifier matches the process-wide
// metric label for the default tenant.
func IsDefaultMetricTenantAlias(identifier string) bool {
	return identifier == *processMetricTenant.Load()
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

// MetricAttributesFromContext returns the tenant attribute derived from ctx,
// or nil when ctx carries no tenant.
func MetricAttributesFromContext(ctx context.Context) []attribute.KeyValue {
	return metricAttributes(ExecutionTenantIdentityFromContext(ctx))
}

// MetricAttributesFromWorkflowContext returns the tenant attribute derived from
// a workflow context, or nil when it carries no tenant.
func MetricAttributesFromWorkflowContext(ctx workflow.Context) []attribute.KeyValue {
	return metricAttributes(ExecutionTenantIdentityFromWorkflowContext(ctx))
}

func metricAttributes(tenantIdentity identity.TenantIdentity) []attribute.KeyValue {
	label := ResolveMetricTenant(tenantIdentity)
	if label == "" {
		return nil
	}
	return []attribute.KeyValue{attribute.String("tenant", label)}
}

// IsDefaultMetricTenant reports whether the identity identifies the default
// tenant. The UUID takes precedence over the tenant ID.
func IsDefaultMetricTenant(tenantIdentity identity.TenantIdentity) bool {
	if tenantIdentity.TenantUUID != "" {
		return tenantIdentity.TenantUUID == tenant.DefaultTenantUUID.String()
	}
	return tenantIdentity.TenantID == tenant.DefaultTenantID
}
