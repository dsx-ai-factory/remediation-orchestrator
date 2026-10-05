// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package scriptbundleapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"
	"unicode/utf8"
)

// DecodeJSONBody reads one size-limited UTF-8 JSON value and rejects unknown fields.
func DecodeJSONBody(w http.ResponseWriter, r *http.Request, maxBytes int64, destination any) *APIError {
	if maxBytes <= 0 {
		return &APIError{
			Status:  http.StatusInternalServerError,
			Code:    ErrorCodeInternal,
			Message: "the request body limit is not configured",
		}
	}
	if apiErr := requireMediaType(r); apiErr != nil {
		return apiErr
	}

	contents, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBytes))
	if err != nil {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			return requestTooLargeError()
		}
		return invalidJSONError()
	}
	if !utf8.Valid(contents) {
		return invalidJSONError()
	}

	decoder := json.NewDecoder(bytes.NewReader(contents))
	decoder.DisallowUnknownFields()
	if err = decoder.Decode(destination); err != nil {
		return invalidJSONError()
	}

	var extra any
	err = decoder.Decode(&extra)
	if err == nil {
		return invalidJSONError()
	}
	if !errors.Is(err, io.EOF) {
		return invalidJSONError()
	}
	return nil
}

func requireMediaType(r *http.Request) *APIError {
	values := r.Header.Values("Content-Type")
	if len(values) != 1 {
		return unsupportedMediaTypeError()
	}
	mediaType, parameters, err := mime.ParseMediaType(values[0])
	if err != nil || mediaType != MediaType {
		return unsupportedMediaTypeError()
	}
	if charset, ok := parameters["charset"]; ok && !strings.EqualFold(charset, "utf-8") {
		return unsupportedMediaTypeError()
	}
	return nil
}

func unsupportedMediaTypeError() *APIError {
	return &APIError{
		Status:  http.StatusUnsupportedMediaType,
		Code:    ErrorCodeUnsupportedMediaType,
		Message: "Content-Type must be " + MediaType + " with UTF-8 encoding",
	}
}

func requestTooLargeError() *APIError {
	return &APIError{
		Status:  http.StatusRequestEntityTooLarge,
		Code:    ErrorCodeRequestTooLarge,
		Message: "the request body exceeds the configured limit",
	}
}

func invalidJSONError() *APIError {
	return &APIError{
		Status:  http.StatusBadRequest,
		Code:    ErrorCodeInvalidJSON,
		Message: "the request body must contain exactly one valid JSON value",
	}
}
