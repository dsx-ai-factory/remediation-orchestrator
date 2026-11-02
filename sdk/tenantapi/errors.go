// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package tenantapi holds the HTTP pieces that the tenant-scoped APIs, such as
// script bundles and tenant configuration, share: the JSON error envelope,
// request decoding, If-Match handling, and path tenant resolution.
package tenantapi

import (
	"encoding/json"
	"net/http"
)

// MediaType is the content type of every request and response body.
const MediaType = "application/json"

// ErrorCode identifies an API error.
type ErrorCode string

// Error codes that every tenant-scoped API can return.
const (
	ErrorCodeInvalidJSON          ErrorCode = "invalid_json"
	ErrorCodeRequestTooLarge      ErrorCode = "request_too_large"
	ErrorCodeUnsupportedMediaType ErrorCode = "unsupported_media_type"
	ErrorCodeInternal             ErrorCode = "internal_error"
	ErrorCodePreconditionRequired ErrorCode = "precondition_required"
	ErrorCodeInvalidIfMatch       ErrorCode = "invalid_if_match"
	ErrorCodeTenantNotFound       ErrorCode = "tenant_not_found"
	ErrorCodeRequestTimeout       ErrorCode = "request_timeout"
)

// APIError is the public error returned by tenant-scoped endpoints.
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

// TenantNotFoundError reports a path tenant that does not exist or is not active.
func TenantNotFoundError() *APIError {
	return &APIError{
		Status:  http.StatusNotFound,
		Code:    ErrorCodeTenantNotFound,
		Message: "tenant was not found",
	}
}

// RequestTimeoutError reports a request that ran past its deadline.
func RequestTimeoutError() *APIError {
	return &APIError{
		Status:  http.StatusGatewayTimeout,
		Code:    ErrorCodeRequestTimeout,
		Message: "the request timed out",
	}
}

// InternalError reports a failure the caller cannot fix. Details belong in the
// server log, not the response.
func InternalError() *APIError {
	return &APIError{
		Status:  http.StatusInternalServerError,
		Code:    ErrorCodeInternal,
		Message: "the request could not be completed",
	}
}
