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

	"github.com/google/uuid"
	commonpb "go.temporal.io/api/common/v1"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalcodec"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
)

const (
	WorkflowMemoKeyTenantUUID = "tenant_uuid"
	WorkflowMemoKeyTenantID   = "tenant_id"
)

// UUIDFromActivityContext extracts the tenant UUID from a Temporal activity context and parses it.
// Returns the parsed UUID, or nil if the context doesn't have a tenant UUID
// or if parsing fails. Callers should handle the nil case, typically by
// using tenant.DefaultTenantUUID as a fallback.
func UUIDFromActivityContext(ctx context.Context) *uuid.UUID {
	tenantStr := FromActivityContext(ctx)
	if tenantStr == "" {
		return nil
	}
	parsed, err := uuid.Parse(tenantStr)
	if err != nil {
		return nil
	}
	return &parsed
}

// UUIDFromActivityContextWithDefault extracts the tenant UUID from a Temporal activity context and parses it.
// Returns the parsed UUID, or the provided default if the context doesn't have
// a tenant UUID or if parsing fails.
func UUIDFromActivityContextWithDefault(ctx context.Context, defaultUUID uuid.UUID) *uuid.UUID {
	if result := UUIDFromActivityContext(ctx); result != nil {
		return result
	}
	return &defaultUUID
}

// ResolveUUIDFromContext extracts the tenant UUID from context, checking
// the HTTP path (tenant.FromContext) first, then the Temporal propagator path
// (UUIDFromActivityContext). Returns nil when neither is present, which causes
// tenant filter clauses to pass all rows and COALESCE to use the default tenant UUID.
func ResolveUUIDFromContext(ctx context.Context) *uuid.UUID {
	if tc := tenant.FromContext(ctx); tc != nil {
		if u := tc.PrimaryTenantUUID(); u != nil {
			return u
		}
	}
	return UUIDFromActivityContext(ctx)
}

// ResolveUUIDFromContextWithDefault extracts the tenant UUID from context using
// ResolveUUIDFromContext and returns the provided default when neither the HTTP
// nor Temporal activity paths provide a tenant.
func ResolveUUIDFromContextWithDefault(ctx context.Context, defaultUUID uuid.UUID) uuid.UUID {
	if tenantUUID := ResolveUUIDFromContext(ctx); tenantUUID != nil {
		return *tenantUUID
	}
	return defaultUUID
}

// TenantUUIDFromWorkflowMemo extracts the tenant UUID string from workflow memo.
// Returns the empty string when the memo is missing, the key is absent, or the payload is invalid.
func TenantUUIDFromWorkflowMemo(memo *commonpb.Memo) string {
	return stringFromWorkflowMemo(memo, WorkflowMemoKeyTenantUUID)
}

// TenantIDFromWorkflowMemo extracts the tenant ID string from workflow memo.
// Returns the empty string when the memo is missing, the key is absent, or the payload is invalid.
func TenantIDFromWorkflowMemo(memo *commonpb.Memo) string {
	return stringFromWorkflowMemo(memo, WorkflowMemoKeyTenantID)
}

func stringFromWorkflowMemo(memo *commonpb.Memo, key string) string {
	if memo == nil || memo.Fields == nil {
		return ""
	}

	payload, ok := memo.Fields[key]
	if !ok || payload == nil {
		return ""
	}

	var value string
	if err := temporalcodec.FromPayload(payload, &value); err != nil {
		return ""
	}

	return value
}
