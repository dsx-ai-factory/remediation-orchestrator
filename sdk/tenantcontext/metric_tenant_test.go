// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package tenantcontext

import (
	"context"
	"slices"
	"testing"

	"go.opentelemetry.io/otel/attribute"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/identity"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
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

func TestMetricAttributesFromContext(t *testing.T) {
	t.Cleanup(func() { ConfigureMetricTenant("", "", "") })
	ConfigureMetricTenant("configured-default", "", "")

	tests := []struct {
		name string
		ctx  context.Context
		want []attribute.KeyValue
	}{
		{
			name: "no tenant adds no attribute",
			ctx:  context.Background(),
			want: nil,
		},
		{
			name: "tenant ID names the tenant",
			ctx:  WithTenantIDInContext(context.Background(), "tenant-one"),
			want: []attribute.KeyValue{attribute.String("tenant", "tenant-one")},
		},
		{
			name: "default tenant uses the configured label",
			ctx:  WithTenantUUIDInContext(context.Background(), tenant.DefaultTenantUUID.String()),
			want: []attribute.KeyValue{attribute.String("tenant", "configured-default")},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := MetricAttributesFromContext(tt.ctx); !slices.Equal(got, tt.want) {
				t.Fatalf("MetricAttributesFromContext() = %v, want %v", got, tt.want)
			}
		})
	}
}
