// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package atlassian

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"

	"github.com/ctreminiom/go-atlassian/v2/pkg/infra/models"
	"go.temporal.io/sdk/temporal"
)

// ResponseError https://docs.atlassian.com/jira/REST/cloud/#error-responses
type ResponseError struct {
	Err           error
	ErrorMessage  string            `json:"errorMessage"`
	ErrorMessages []string          `json:"errorMessages"`
	Errors        map[string]string `json:"errors"`
}

func ErrorFromResponse(resp *models.ResponseScheme, errIn error) error {
	// errors from jira can be a little hard to debug, so we check both the
	// return error (this is usually from the httpclient)
	// and then get additional information from the response body.
	if resp == nil {
		return errIn
	}
	if resp.StatusCode >= 200 && resp.StatusCode <= 299 {
		return errIn
	}
	var resperr ResponseError
	if err := json.Unmarshal(resp.Bytes.Bytes(), &resperr); err != nil {
		// Check if this is a common authentication/permission error based on status code
		errorMsg := fmt.Errorf("failed to deserialize error messages (%d) %q: %w", resp.StatusCode, resp.Bytes.String(), err).Error()
		switch resp.StatusCode {
		case 401:
			errorMsg = "Authentication failed - invalid or expired token (HTTP 401)"
		case 403:
			errorMsg = "Permission denied - token lacks required permissions (HTTP 403)"
		}
		return &ResponseError{
			Err: errIn,
			ErrorMessages: []string{
				errorMsg,
			},
		}
	}
	resperr.Err = errIn
	if slices.Contains([]int{
		http.StatusBadRequest,
		http.StatusUnauthorized,
		http.StatusForbidden,
		http.StatusNotFound,
		http.StatusMethodNotAllowed,
		http.StatusConflict,
		http.StatusUnprocessableEntity,
	}, resp.StatusCode) {
		// NOTE: you cannot wrap this error or temporal will ignore the non-retryability.
		return temporal.NewNonRetryableApplicationError("non-retryable Jira error", resp.Status, &resperr)
	}
	return &resperr
}

func ErrorFromResponseWithValue[T any](t T, resp *models.ResponseScheme, errIn error) (T, error) {
	return t, ErrorFromResponse(resp, errIn)
}

func (e *ResponseError) Unwrap() error { return e.Err }

// Error is a short string representing the error
func (e *ResponseError) Error() string {
	if e.ErrorMessage != "" {
		return fmt.Sprintf("%s: %v", e.ErrorMessage, e.Err)
	}
	if len(e.ErrorMessages) > 0 {
		return fmt.Sprintf("%s: %v", e.ErrorMessages[0], e.Err)
	}
	if len(e.Errors) > 0 {
		for key, value := range e.Errors {
			return fmt.Sprintf("%s - %s: %v", key, value, e.Err)
		}
	}
	return e.Err.Error()
}

// LongError is a full representation of the error as a string
func (e *ResponseError) LongError() string {
	var msg bytes.Buffer
	if e.Err != nil {
		msg.WriteString("Original:\n")
		msg.WriteString(e.Err.Error())
		msg.WriteString("\n")
	}
	if len(e.ErrorMessages) > 0 {
		msg.WriteString("Messages:\n")
		for _, v := range e.ErrorMessages {
			msg.WriteString(" - ")
			msg.WriteString(v)
			msg.WriteString("\n")
		}
	}
	if len(e.Errors) > 0 {
		for key, value := range e.Errors {
			msg.WriteString(" - ")
			msg.WriteString(key)
			msg.WriteString(" - ")
			msg.WriteString(value)
			msg.WriteString("\n")
		}
	}
	return msg.String()
}

func (e *ResponseError) JSON() string {
	b, err := json.Marshal(e)
	if err != nil {
		// we shouldn't really see an marshalling errors,
		// but if we do, return the quoted string, since that's valid
		// JSON.
		return fmt.Sprintf("%q", e.Error())
	}
	return string(b)
}
