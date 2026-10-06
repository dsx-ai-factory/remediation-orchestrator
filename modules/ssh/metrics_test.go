// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package ssh

import (
	"context"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantcontext"
)

func TestBaseAttrsCarriesTenantFromActivityContext(t *testing.T) {
	tenantcontext.ConfigureMetricTenant("configured-default", "", "")
	t.Cleanup(func() { tenantcontext.ConfigureMetricTenant("", "", "") })
	m := NewMetrics("test-datacenter")
	defaultCtx := tenantcontext.WithTenantUUIDInContext(context.Background(), tenant.DefaultTenantUUID.String())
	defaultCtx = tenantcontext.WithTenantIDInContext(defaultCtx, tenant.DefaultTenantID)

	tests := []struct {
		name       string
		ctx        context.Context
		wantTenant string
	}{
		{
			name:       "tenant propagated to the activity",
			ctx:        tenantcontext.WithTenantIDInContext(context.Background(), "tenant-friendly-name"),
			wantTenant: "tenant-friendly-name",
		},
		{
			name:       "default tenant uses process override",
			ctx:        defaultCtx,
			wantTenant: "configured-default",
		},
		{
			name:       "no tenant in context is not attributed to default",
			ctx:        context.Background(),
			wantTenant: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			attrs := map[string]string{}
			for _, attr := range m.baseAttrs(tt.ctx, 0) {
				attrs[string(attr.Key)] = attr.Value.AsString()
			}

			if got := attrs["tenant"]; got != tt.wantTenant {
				t.Errorf("tenant = %q, want %q", got, tt.wantTenant)
			}
			// datacenter_name must keep working; the tenant label is additive.
			if got := attrs["datacenter_name"]; got != "test-datacenter" {
				t.Errorf("datacenter_name = %q, want %q", got, "test-datacenter")
			}
		})
	}
}

// Connection closes are recorded on a detached context after the activity
// context is cancelled. The tenant has to survive that, otherwise the close
// lands on a different time series than its open and the currently-open
// up/down counter never returns to zero for the tenant.
func TestDetachedTenantContextOutlivesCancellation(t *testing.T) {
	activityCtx := tenantcontext.WithTenantUUIDInContext(context.Background(), tenant.DefaultTenantUUID.String())
	activityCtx = tenantcontext.WithTenantIDInContext(activityCtx, tenant.DefaultTenantID)
	activityCtx, cancel := context.WithCancel(activityCtx)
	detached := detachedTenantContext(activityCtx)
	cancel()

	if err := detached.Err(); err != nil {
		t.Fatalf("detached context error = %v, want nil", err)
	}
	if got := tenantcontext.TenantIDFromActivityContext(detached); got != tenant.DefaultTenantID {
		t.Fatalf("tenant ID = %q, want %q", got, tenant.DefaultTenantID)
	}
	if got := tenantcontext.FromActivityContext(detached); got != tenant.DefaultTenantUUID.String() {
		t.Fatalf("tenant UUID = %q, want %q", got, tenant.DefaultTenantUUID.String())
	}
}
