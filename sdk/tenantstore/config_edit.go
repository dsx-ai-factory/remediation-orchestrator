// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package tenantstore

import (
	"fmt"
	"strings"

	"github.com/BurntSushi/toml"
)

type configTenantMetadata struct {
	Datacenter string `toml:"datacenter"`
	CSP        string `toml:"csp"`
}

func validateConfigTenantMetadata(configTOML string, tenant *Tenant) error {
	if tenant == nil {
		return fmt.Errorf("tenant is required")
	}
	var metadata configTenantMetadata
	if _, err := toml.Decode(configTOML, &metadata); err != nil {
		return fmt.Errorf("decode config metadata: %w", err)
	}
	if strings.TrimSpace(pointerString(tenant.ClusterName)) != strings.TrimSpace(metadata.Datacenter) ||
		strings.TrimSpace(pointerString(tenant.CSP)) != strings.TrimSpace(metadata.CSP) {
		return ErrConfigMetadataMismatch
	}
	return nil
}

func pointerString(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}
