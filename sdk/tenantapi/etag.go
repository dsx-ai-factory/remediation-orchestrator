// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package tenantapi

import (
	"net/http"
	"strconv"
	"strings"
)

// StrongETag returns the strong ETag for counter n under prefix, such as
// "script-bundle-generation-7".
func StrongETag(prefix string, n int64) string {
	return `"` + prefix + strconv.FormatInt(n, 10) + `"`
}

// IfMatch parses the one non-negative counter that a strong ETag with prefix
// carries in If-Match. subject names the counter in error messages, such as
// "bundle generation". A write without If-Match gets 428, so a client cannot
// overwrite a newer write by leaving the header out.
func IfMatch(r *http.Request, prefix, subject string) (int64, *APIError) {
	values := r.Header.Values("If-Match")
	if len(values) == 0 {
		return 0, &APIError{
			Status:  http.StatusPreconditionRequired,
			Code:    ErrorCodePreconditionRequired,
			Message: "If-Match with the current " + subject + " is required",
		}
	}
	if len(values) != 1 {
		return 0, invalidIfMatchError(subject)
	}

	value := strings.TrimSpace(values[0])
	if strings.Contains(value, ",") ||
		!strings.HasPrefix(value, `"`) ||
		!strings.HasSuffix(value, `"`) {
		return 0, invalidIfMatchError(subject)
	}
	opaque := strings.TrimSuffix(strings.TrimPrefix(value, `"`), `"`)
	if !strings.HasPrefix(opaque, prefix) {
		return 0, invalidIfMatchError(subject)
	}
	// Require canonical spelling so one counter has only one accepted ETag.
	n, err := strconv.ParseInt(strings.TrimPrefix(opaque, prefix), 10, 64)
	if err != nil || n < 0 || StrongETag(prefix, n) != value {
		return 0, invalidIfMatchError(subject)
	}
	return n, nil
}

func invalidIfMatchError(subject string) *APIError {
	return &APIError{
		Status:  http.StatusBadRequest,
		Code:    ErrorCodeInvalidIfMatch,
		Message: "If-Match must contain one strong " + subject + " ETag",
	}
}
