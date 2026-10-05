// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package validator

import (
	"fmt"

	schemas "github.com/dsx-ai-factory/remediation-orchestrator/validation/schemas"
)

// EmbeddedSchemaLoader loads schemas from Go embed.FS compiled into the binary.
type EmbeddedSchemaLoader struct{}

// NewEmbeddedSchemaLoader creates a loader backed by embedded schema files.
func NewEmbeddedSchemaLoader() *EmbeddedSchemaLoader {
	return &EmbeddedSchemaLoader{}
}

// LoadSchema loads the bundled single-document schema for a version (built at build time). Returns (schema, nil, nil); definitions are always nil.
func (l *EmbeddedSchemaLoader) LoadSchema(version string) ([]byte, map[string][]byte, error) {
	// Embedded filenames are version_bundled.json (e.g. 1.0.1_bundled.json) produced by genrules.
	b, err := schemas.FS.ReadFile(version + "_bundled.json")
	if err != nil {
		return nil, nil, fmt.Errorf("unsupported schema version %s: %w", version, err)
	}
	return b, nil, nil
}
