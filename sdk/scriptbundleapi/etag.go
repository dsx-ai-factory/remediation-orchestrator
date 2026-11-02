// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package scriptbundleapi

import (
	"net/http"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantapi"
)

const generationETagPrefix = "script-bundle-generation-"

// GenerationETag returns the strong ETag for a bundle generation.
func GenerationETag(generation int64) string {
	return tenantapi.StrongETag(generationETagPrefix, generation)
}

// SetGenerationETag writes the strong ETag for a bundle generation.
func SetGenerationETag(w http.ResponseWriter, generation int64) {
	w.Header().Set("ETag", GenerationETag(generation))
}

// IfMatchGeneration parses one non-negative bundle generation ETag.
func IfMatchGeneration(r *http.Request) (int64, *tenantapi.APIError) {
	return tenantapi.IfMatch(r, generationETagPrefix, "bundle generation")
}
