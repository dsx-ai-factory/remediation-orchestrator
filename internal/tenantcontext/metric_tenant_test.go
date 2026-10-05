// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package tenantcontext

import (
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/identity"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
)

func TestResolveMetricTenant(t *testing.T) {
	t.Cleanup(func() { ConfigureMetricTenant("", "", "") })

	tests := []struct {
		name             string
		configuredTenant string
		csp              string
		datacenter       string
		tenantUUID       string
		tenantID         string
		want             string
	}{
		{
			name:             "default UUID without ID uses override",
			configuredTenant: "configured-default",
			tenantUUID:       tenant.DefaultTenantUUID.String(),
			want:             "configured-default",
		},
		{
			name:             "explicit override wins",
			configuredTenant: "configured-default",
			csp:              "example-csp",
			datacenter:       "example-datacenter",
			tenantID:         tenant.DefaultTenantID,
			want:             "configured-default",
		},
		{
			name:             "non-default UUID keeps operational ID",
			configuredTenant: "configured-default",
			tenantUUID:       "11111111-1111-4111-8111-111111111111",
			tenantID:         "tenant-one",
			want:             "tenant-one",
		},
		{
			name:             "non-default UUID prevents ID-only override",
			configuredTenant: "configured-default",
			tenantUUID:       "11111111-1111-4111-8111-111111111111",
			tenantID:         tenant.DefaultTenantID,
			want:             tenant.DefaultTenantID,
		},
		{
			name:       "no override preserves default ID",
			tenantUUID: tenant.DefaultTenantUUID.String(),
			tenantID:   tenant.DefaultTenantID,
			want:       tenant.DefaultTenantID,
		},
		{
			name:       "no override uses deployment coordinates",
			csp:        "example-csp",
			datacenter: "example-datacenter",
			tenantID:   tenant.DefaultTenantID,
			want:       "example-csp-example-datacenter",
		},
		{
			name:     "no override uses CSP when datacenter is empty",
			csp:      "example-csp",
			tenantID: tenant.DefaultTenantID,
			want:     "example-csp",
		},
		{
			name:       "no override uses datacenter when CSP is empty",
			datacenter: "example-datacenter",
			tenantID:   tenant.DefaultTenantID,
			want:       "example-datacenter",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			ConfigureMetricTenant(test.configuredTenant, test.csp, test.datacenter)
			tenantIdentity := identity.TenantIdentity{TenantUUID: test.tenantUUID, TenantID: test.tenantID}
			if got := ResolveMetricTenant(tenantIdentity); got != test.want {
				t.Errorf("ResolveMetricTenant() = %q, want %q", got, test.want)
			}
		})
	}
}
