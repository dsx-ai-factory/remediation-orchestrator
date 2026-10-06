// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

// Package scriptbundleapi contains shared HTTP helpers for script bundle endpoints.
package scriptbundleapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptbundleplan"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptbundlerelease"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/store"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantstore"
)

// MediaType is the content type used by script bundle endpoints.
const MediaType = "application/json"

// ErrorCode identifies an API error.
type ErrorCode string

const (
	ErrorCodeInvalidJSON           ErrorCode = "invalid_json"
	ErrorCodeRequestTooLarge       ErrorCode = "request_too_large"
	ErrorCodeUnsupportedMediaType  ErrorCode = "unsupported_media_type"
	ErrorCodeInternal              ErrorCode = "internal_error"
	ErrorCodePreconditionRequired  ErrorCode = "precondition_required"
	ErrorCodeInvalidIfMatch        ErrorCode = "invalid_if_match"
	ErrorCodeTenantNotFound        ErrorCode = "tenant_not_found"
	ErrorCodeInvalidBundle         ErrorCode = "invalid_bundle"
	ErrorCodeInvalidRuntime        ErrorCode = "invalid_runtime"
	ErrorCodeStaleGeneration       ErrorCode = "stale_generation"
	ErrorCodeTrafficPolicyConflict ErrorCode = "traffic_policy_conflict"
	ErrorCodeRequestTimeout        ErrorCode = "request_timeout"
)

// APIError is the public error returned by script bundle endpoints.
// Message must not contain credentials or upstream errors.
type APIError struct {
	Status  int       `json:"-"`
	Code    ErrorCode `json:"code"`
	Message string    `json:"message"`
}

func (e *APIError) Error() string {
	if e == nil {
		return ""
	}
	return string(e.Code)
}

type errorEnvelope struct {
	Error APIError `json:"error"`
}

// WriteError writes an API error as JSON.
func WriteError(w http.ResponseWriter, apiErr *APIError) {
	_ = WriteJSON(w, apiErr.Status, errorEnvelope{Error: *apiErr})
}

// WriteJSON encodes the complete response before writing its status.
func WriteJSON(w http.ResponseWriter, status int, value any) error {
	body, err := json.Marshal(value)
	if err != nil {
		return err
	}
	body = append(body, '\n')
	w.Header().Set("Content-Type", MediaType)
	w.WriteHeader(status)
	_, err = w.Write(body)
	return err
}

// writeServiceError reports whether the caller should log an internal failure.
func writeServiceError(w http.ResponseWriter, err error) bool {
	switch {
	case errors.Is(err, context.Canceled):
		// The client is gone, so there is no response left to write.
		return false
	case errors.Is(err, context.DeadlineExceeded):
		WriteError(w, &APIError{
			Status:  http.StatusGatewayTimeout,
			Code:    ErrorCodeRequestTimeout,
			Message: "the request timed out",
		})
	case errors.Is(err, tenantstore.ErrTenantNotFound):
		WriteError(w, tenantNotFoundError())
	case errors.Is(err, scriptbundleplan.ErrInvalidBundle),
		errors.Is(err, scriptbundlerelease.ErrInvalidBundle):
		WriteError(w, &APIError{
			Status:  http.StatusUnprocessableEntity,
			Code:    ErrorCodeInvalidBundle,
			Message: err.Error(),
		})
	case errors.Is(err, scriptbundleplan.ErrInvalidRuntime),
		errors.Is(err, scriptbundlerelease.ErrInvalidRuntime):
		WriteError(w, &APIError{
			Status:  http.StatusUnprocessableEntity,
			Code:    ErrorCodeInvalidRuntime,
			Message: "tenant runtime configuration is invalid",
		})
	case errors.Is(err, scriptbundlerelease.ErrStaleGeneration):
		WriteError(w, &APIError{
			Status:  http.StatusPreconditionFailed,
			Code:    ErrorCodeStaleGeneration,
			Message: "the tenant script bundle generation has changed",
		})
	case errors.Is(err, store.ErrTrafficPolicyConflict):
		WriteError(w, &APIError{
			Status:  http.StatusConflict,
			Code:    ErrorCodeTrafficPolicyConflict,
			Message: "the tenant script traffic policy cannot be carried forward",
		})
	default:
		WriteError(w, internalError())
		return true
	}
	return false
}
