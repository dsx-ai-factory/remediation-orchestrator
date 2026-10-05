// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package tenant

import (
	"errors"
	"strings"
	"unicode"
)

// ValidateID ensures a tenant ID is safe to embed in colon-delimited IDs and
// follows the tenant slug convention used throughout the repository.
func ValidateID(id string) error {
	if id == "" {
		return errors.New("id is required")
	}
	if strings.ContainsRune(id, ':') {
		return errors.New("id must not contain ':'")
	}
	if strings.IndexFunc(id, unicode.IsSpace) >= 0 {
		return errors.New("id must not contain whitespace")
	}
	for _, r := range id {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' {
			return errors.New("id must contain only lowercase letters, digits, and hyphens")
		}
	}
	return nil
}
