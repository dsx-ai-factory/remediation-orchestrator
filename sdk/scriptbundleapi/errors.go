// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package scriptbundleapi serves script bundle planning, deployment, and editing.
package scriptbundleapi

import (
	"context"
	"errors"
	"net/http"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptbundleplan"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptbundlerelease"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/store"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantapi"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantstore"
)

// MediaType is the content type used by script bundle endpoints.
const MediaType = tenantapi.MediaType

// Error codes specific to script bundle endpoints. The codes every
// tenant-scoped API shares live in tenantapi.
const (
	ErrorCodeInvalidBundle         tenantapi.ErrorCode = "invalid_bundle"
	ErrorCodeInvalidRuntime        tenantapi.ErrorCode = "invalid_runtime"
	ErrorCodeStaleGeneration       tenantapi.ErrorCode = "stale_generation"
	ErrorCodeTrafficPolicyConflict tenantapi.ErrorCode = "traffic_policy_conflict"
)

// writeServiceError reports whether the caller should log an internal failure.
func writeServiceError(w http.ResponseWriter, err error) bool {
	switch {
	case errors.Is(err, context.Canceled):
		// The client is gone, so there is no response left to write.
		return false
	case errors.Is(err, context.DeadlineExceeded):
		tenantapi.WriteError(w, tenantapi.RequestTimeoutError())
	case errors.Is(err, tenantstore.ErrTenantNotFound):
		tenantapi.WriteError(w, tenantapi.TenantNotFoundError())
	case errors.Is(err, scriptbundleplan.ErrInvalidBundle),
		errors.Is(err, scriptbundlerelease.ErrInvalidBundle):
		tenantapi.WriteError(w, &tenantapi.APIError{
			Status:  http.StatusUnprocessableEntity,
			Code:    ErrorCodeInvalidBundle,
			Message: err.Error(),
		})
	case errors.Is(err, scriptbundleplan.ErrInvalidRuntime),
		errors.Is(err, scriptbundlerelease.ErrInvalidRuntime):
		tenantapi.WriteError(w, &tenantapi.APIError{
			Status:  http.StatusUnprocessableEntity,
			Code:    ErrorCodeInvalidRuntime,
			Message: "tenant runtime configuration is invalid",
		})
	case errors.Is(err, scriptbundlerelease.ErrStaleGeneration):
		tenantapi.WriteError(w, &tenantapi.APIError{
			Status:  http.StatusPreconditionFailed,
			Code:    ErrorCodeStaleGeneration,
			Message: "the tenant script bundle generation has changed",
		})
	case errors.Is(err, store.ErrTrafficPolicyConflict):
		tenantapi.WriteError(w, &tenantapi.APIError{
			Status:  http.StatusConflict,
			Code:    ErrorCodeTrafficPolicyConflict,
			Message: "the tenant script traffic policy cannot be carried forward",
		})
	default:
		tenantapi.WriteError(w, tenantapi.InternalError())
		return true
	}
	return false
}
