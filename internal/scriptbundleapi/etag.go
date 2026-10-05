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
	"net/http"
	"strconv"
	"strings"
)

const generationETagPrefix = "script-bundle-generation-"

// GenerationETag returns the strong ETag for a bundle generation.
func GenerationETag(generation int64) string {
	return `"` + generationETagPrefix + strconv.FormatInt(generation, 10) + `"`
}

// SetGenerationETag writes the strong ETag for a bundle generation.
func SetGenerationETag(w http.ResponseWriter, generation int64) {
	w.Header().Set("ETag", GenerationETag(generation))
}

// IfMatchGeneration parses one non-negative bundle generation ETag.
func IfMatchGeneration(r *http.Request) (int64, *APIError) {
	values := r.Header.Values("If-Match")
	if len(values) == 0 {
		return 0, &APIError{
			Status:  http.StatusPreconditionRequired,
			Code:    ErrorCodePreconditionRequired,
			Message: "If-Match with the current bundle generation is required",
		}
	}
	if len(values) != 1 {
		return 0, invalidIfMatchError()
	}

	value := strings.TrimSpace(values[0])
	if strings.Contains(value, ",") ||
		!strings.HasPrefix(value, `"`) ||
		!strings.HasSuffix(value, `"`) {
		return 0, invalidIfMatchError()
	}
	opaque := strings.TrimSuffix(strings.TrimPrefix(value, `"`), `"`)
	if !strings.HasPrefix(opaque, generationETagPrefix) {
		return 0, invalidIfMatchError()
	}
	rawGeneration := strings.TrimPrefix(opaque, generationETagPrefix)
	generation, err := strconv.ParseInt(rawGeneration, 10, 64)
	if err != nil || generation < 0 || GenerationETag(generation) != value {
		return 0, invalidIfMatchError()
	}
	return generation, nil
}

func invalidIfMatchError() *APIError {
	return &APIError{
		Status:  http.StatusBadRequest,
		Code:    ErrorCodeInvalidIfMatch,
		Message: "If-Match must contain one strong bundle generation ETag",
	}
}
