// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

// Package scriptruntimedigest computes the digest of the tenant runtime configuration
package scriptruntimedigest

import (
	"bytes"
	"crypto/sha256"
	"fmt"

	"github.com/BurntSushi/toml"
)

const domain = "maestro:script-runtime-digest:v1\x00"

// Size is the number of bytes in a script runtime digest.
const Size = sha256.Size

// Compute returns a domain-separated digest of canonical TOML after removing
// the top-level secrets table.
// Placeholders are deliberately left unresolved so environment and file secret
// values never enter the digest.
func Compute(configTOML string) ([]byte, error) {
	var config map[string]any
	if _, err := toml.Decode(configTOML, &config); err != nil {
		return nil, fmt.Errorf("decode tenant runtime configuration: %w", err)
	}
	delete(config, "secrets")

	var canonical bytes.Buffer
	// Sort map keys and preserve decoded scalar types,
	if err := toml.NewEncoder(&canonical).Encode(config); err != nil {
		return nil, fmt.Errorf("encode canonical tenant runtime configuration: %w", err)
	}

	hash := sha256.New()
	_, _ = hash.Write([]byte(domain))
	_, _ = hash.Write(canonical.Bytes())
	return hash.Sum(nil), nil
}
