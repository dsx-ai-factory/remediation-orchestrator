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
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"
	commonpb "go.temporal.io/api/common/v1"
	"go.temporal.io/sdk/converter"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalcodec"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
)

func TestUUIDFromActivityContext(t *testing.T) {
	validUUID := "550e8400-e29b-41d4-a716-446655440000"
	parsedValidUUID := uuid.MustParse(validUUID)

	testCases := []struct {
		name      string
		setupFunc func() context.Context
		want      *uuid.UUID
	}{
		{
			name: "context without tenant UUID returns nil",
			setupFunc: func() context.Context {
				return context.Background()
			},
			want: nil,
		},
		{
			name: "context with valid UUID returns parsed UUID",
			setupFunc: func() context.Context {
				return context.WithValue(context.Background(), tenantUUIDContextKey, validUUID)
			},
			want: &parsedValidUUID,
		},
		{
			name: "context with invalid UUID returns nil",
			setupFunc: func() context.Context {
				return context.WithValue(context.Background(), tenantUUIDContextKey, "not-a-uuid")
			},
			want: nil,
		},
		{
			name: "context with empty string returns nil",
			setupFunc: func() context.Context {
				return context.WithValue(context.Background(), tenantUUIDContextKey, "")
			},
			want: nil,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := tc.setupFunc()
			got := UUIDFromActivityContext(ctx)

			if tc.want == nil {
				if got != nil {
					t.Errorf("UUIDFromActivityContext() = %v, want nil", got)
				}
				return
			}

			if got == nil {
				t.Errorf("UUIDFromActivityContext() = nil, want %v", tc.want)
				return
			}

			if *got != *tc.want {
				t.Errorf("UUIDFromActivityContext() = %v, want %v", *got, *tc.want)
			}
		})
	}
}

func TestUUIDFromActivityContextWithDefault(t *testing.T) {
	validUUID := "550e8400-e29b-41d4-a716-446655440000"
	parsedValidUUID := uuid.MustParse(validUUID)
	defaultUUID := uuid.MustParse("00000000-0000-0000-0000-000000000001")

	testCases := []struct {
		name      string
		setupFunc func() context.Context
		want      uuid.UUID
	}{
		{
			name: "context without tenant UUID returns default",
			setupFunc: func() context.Context {
				return context.Background()
			},
			want: defaultUUID,
		},
		{
			name: "context with valid UUID returns parsed UUID",
			setupFunc: func() context.Context {
				return context.WithValue(context.Background(), tenantUUIDContextKey, validUUID)
			},
			want: parsedValidUUID,
		},
		{
			name: "context with invalid UUID returns default",
			setupFunc: func() context.Context {
				return context.WithValue(context.Background(), tenantUUIDContextKey, "not-a-uuid")
			},
			want: defaultUUID,
		},
		{
			name: "context with empty string returns default",
			setupFunc: func() context.Context {
				return context.WithValue(context.Background(), tenantUUIDContextKey, "")
			},
			want: defaultUUID,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := tc.setupFunc()
			got := UUIDFromActivityContextWithDefault(ctx, defaultUUID)

			if got == nil {
				t.Errorf("UUIDFromActivityContextWithDefault() = nil, want %v", tc.want)
				return
			}

			if *got != tc.want {
				t.Errorf("UUIDFromActivityContextWithDefault() = %v, want %v", *got, tc.want)
			}
		})
	}
}

func TestResolveUUIDFromContext(t *testing.T) {
	httpUUID := uuid.MustParse("aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa")
	temporalUUID := uuid.MustParse("bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb")

	t.Run("neither set returns nil", func(t *testing.T) {
		got := ResolveUUIDFromContext(context.Background())
		if got != nil {
			t.Errorf("expected nil, got %v", got)
		}
	})

	t.Run("only HTTP context set", func(t *testing.T) {
		ctx := tenant.NewContext(context.Background(), &tenant.TenantContext{
			SelectedTenants: []uuid.UUID{httpUUID},
		})
		got := ResolveUUIDFromContext(ctx)
		if got == nil || *got != httpUUID {
			t.Errorf("expected %v, got %v", httpUUID, got)
		}
	})

	t.Run("only Temporal context set", func(t *testing.T) {
		ctx := context.WithValue(context.Background(), tenantUUIDContextKey, temporalUUID.String())
		got := ResolveUUIDFromContext(ctx)
		if got == nil || *got != temporalUUID {
			t.Errorf("expected %v, got %v", temporalUUID, got)
		}
	})

	t.Run("both set HTTP wins", func(t *testing.T) {
		ctx := context.WithValue(context.Background(), tenantUUIDContextKey, temporalUUID.String())
		ctx = tenant.NewContext(ctx, &tenant.TenantContext{
			SelectedTenants: []uuid.UUID{httpUUID},
		})
		got := ResolveUUIDFromContext(ctx)
		if got == nil || *got != httpUUID {
			t.Errorf("expected HTTP UUID %v, got %v", httpUUID, got)
		}
	})
}

func TestResolveUUIDFromContextWithDefault(t *testing.T) {
	httpUUID := uuid.MustParse("aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa")
	temporalUUID := uuid.MustParse("bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb")
	defaultUUID := tenant.DefaultTenantUUID

	t.Run("returns default when neither context path provides a tenant", func(t *testing.T) {
		got := ResolveUUIDFromContextWithDefault(context.Background(), defaultUUID)
		if got != defaultUUID {
			t.Errorf("expected default UUID %v, got %v", defaultUUID, got)
		}
	})

	t.Run("uses HTTP tenant when present", func(t *testing.T) {
		ctx := tenant.NewContext(context.Background(), &tenant.TenantContext{
			SelectedTenants: []uuid.UUID{httpUUID},
		})
		got := ResolveUUIDFromContextWithDefault(ctx, defaultUUID)
		if got != httpUUID {
			t.Errorf("expected HTTP UUID %v, got %v", httpUUID, got)
		}
	})

	t.Run("uses Temporal tenant when HTTP tenant is absent", func(t *testing.T) {
		ctx := context.WithValue(context.Background(), tenantUUIDContextKey, temporalUUID.String())
		got := ResolveUUIDFromContextWithDefault(ctx, defaultUUID)
		if got != temporalUUID {
			t.Errorf("expected Temporal UUID %v, got %v", temporalUUID, got)
		}
	})

	t.Run("HTTP tenant wins over Temporal tenant", func(t *testing.T) {
		ctx := context.WithValue(context.Background(), tenantUUIDContextKey, temporalUUID.String())
		ctx = tenant.NewContext(ctx, &tenant.TenantContext{
			SelectedTenants: []uuid.UUID{httpUUID},
		})
		got := ResolveUUIDFromContextWithDefault(ctx, defaultUUID)
		if got != httpUUID {
			t.Errorf("expected HTTP UUID %v, got %v", httpUUID, got)
		}
	})
}

func TestTenantUUIDFromWorkflowMemo(t *testing.T) {
	t.Run("nil memo returns empty", func(t *testing.T) {
		if got := TenantUUIDFromWorkflowMemo(nil); got != "" {
			t.Fatalf("TenantUUIDFromWorkflowMemo(nil) = %q, want empty", got)
		}
	})

	t.Run("missing key returns empty", func(t *testing.T) {
		memo := &commonpb.Memo{Fields: map[string]*commonpb.Payload{}}
		if got := TenantUUIDFromWorkflowMemo(memo); got != "" {
			t.Fatalf("TenantUUIDFromWorkflowMemo(missing) = %q, want empty", got)
		}
	})

	t.Run("invalid payload returns empty", func(t *testing.T) {
		memo := &commonpb.Memo{Fields: map[string]*commonpb.Payload{
			WorkflowMemoKeyTenantUUID: {},
		}}
		if got := TenantUUIDFromWorkflowMemo(memo); got != "" {
			t.Fatalf("TenantUUIDFromWorkflowMemo(invalid) = %q, want empty", got)
		}
	})

	t.Run("valid payload returns tenant uuid", func(t *testing.T) {
		want := "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"
		payload, err := converter.GetDefaultDataConverter().ToPayload(want)
		if err != nil {
			t.Fatalf("ToPayload() error = %v", err)
		}

		memo := &commonpb.Memo{Fields: map[string]*commonpb.Payload{
			WorkflowMemoKeyTenantUUID: payload,
		}}
		if got := TenantUUIDFromWorkflowMemo(memo); got != want {
			t.Fatalf("TenantUUIDFromWorkflowMemo(valid) = %q, want %q", got, want)
		}
	})
}

func TestTenantIDFromWorkflowMemo(t *testing.T) {
	t.Run("nil memo returns empty", func(t *testing.T) {
		if got := TenantIDFromWorkflowMemo(nil); got != "" {
			t.Fatalf("TenantIDFromWorkflowMemo(nil) = %q, want empty", got)
		}
	})

	t.Run("missing key returns empty", func(t *testing.T) {
		memo := &commonpb.Memo{Fields: map[string]*commonpb.Payload{}}
		if got := TenantIDFromWorkflowMemo(memo); got != "" {
			t.Fatalf("TenantIDFromWorkflowMemo(missing) = %q, want empty", got)
		}
	})

	t.Run("invalid payload returns empty", func(t *testing.T) {
		memo := &commonpb.Memo{Fields: map[string]*commonpb.Payload{
			WorkflowMemoKeyTenantID: {},
		}}
		if got := TenantIDFromWorkflowMemo(memo); got != "" {
			t.Fatalf("TenantIDFromWorkflowMemo(invalid) = %q, want empty", got)
		}
	})

	t.Run("valid payload returns tenant ID", func(t *testing.T) {
		want := "pdx-prod"
		payload, err := converter.GetDefaultDataConverter().ToPayload(want)
		if err != nil {
			t.Fatalf("ToPayload() error = %v", err)
		}

		memo := &commonpb.Memo{Fields: map[string]*commonpb.Payload{
			WorkflowMemoKeyTenantID: payload,
		}}
		if got := TenantIDFromWorkflowMemo(memo); got != want {
			t.Fatalf("TenantIDFromWorkflowMemo(valid) = %q, want %q", got, want)
		}
	})
}

// Tenant routing depends on memo identity remaining readable after compression is enabled.
func TestCompressedTenantMemo(t *testing.T) {
	want := strings.Repeat("tenant", 100)
	payload, err := temporalcodec.NewDataConverter(true).ToPayload(want)
	if err != nil {
		t.Fatal(err)
	}
	memo := &commonpb.Memo{Fields: map[string]*commonpb.Payload{
		WorkflowMemoKeyTenantUUID: payload,
		WorkflowMemoKeyTenantID:   payload,
	}}
	if got := TenantUUIDFromWorkflowMemo(memo); got != want {
		t.Fatal("compressed tenant UUID differs")
	}
	if got := TenantIDFromWorkflowMemo(memo); got != want {
		t.Fatal("compressed tenant ID differs")
	}
}
