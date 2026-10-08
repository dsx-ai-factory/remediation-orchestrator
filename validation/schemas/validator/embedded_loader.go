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

// EmbeddedSchemaLoader loads schemas from Go embed.FS compiled into the binary. One
// loader serves one contract: the screen test results schemas, or the dispatch message
// schemas.
type EmbeddedSchemaLoader struct {
	// prefix selects the contract's bundles, which are embedded as
	// <prefix><version>_bundled.json.
	prefix string
}

// NewEmbeddedSchemaLoader creates a loader for the screen test results schemas.
func NewEmbeddedSchemaLoader() *EmbeddedSchemaLoader {
	return &EmbeddedSchemaLoader{}
}

// NewEmbeddedDispatchSchemaLoader creates a loader for the dispatch message schemas.
func NewEmbeddedDispatchSchemaLoader() *EmbeddedSchemaLoader {
	return &EmbeddedSchemaLoader{prefix: "dispatch_"}
}

// LoadSchema loads the bundled single-document schema for a version (built at build time). Returns (schema, nil, nil); definitions are always nil.
func (l *EmbeddedSchemaLoader) LoadSchema(version string) ([]byte, map[string][]byte, error) {
	b, err := schemas.FS.ReadFile(l.prefix + version + "_bundled.json")
	if err != nil {
		return nil, nil, fmt.Errorf("unsupported schema version %s: %w", version, err)
	}
	return b, nil, nil
}
