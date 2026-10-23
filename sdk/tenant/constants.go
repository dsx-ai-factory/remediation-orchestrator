// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package tenant

import "github.com/google/uuid"

// DefaultTenantUUID is the well-known UUID for the default local tenant.
// This is used when Remediation Orchestrator starts with a local_config.toml file.
var DefaultTenantUUID = uuid.MustParse("00000000-0000-0000-0000-000000000001")

// DefaultTenantID is the human-readable ID for the default local tenant.
// This is constant across all Remediation Orchestrator instances.
const DefaultTenantID = "default"

// QueryParam is the URL query parameter used to select a tenant by ID or UUID.
const QueryParam = "tenant"
