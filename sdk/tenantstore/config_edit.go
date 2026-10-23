// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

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
