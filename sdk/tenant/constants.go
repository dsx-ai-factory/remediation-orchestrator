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

import "github.com/google/uuid"

// DefaultTenantUUID is the well-known UUID for the default local tenant.
// This is used when Remediation Orchestrator starts with a local_config.toml file.
var DefaultTenantUUID = uuid.MustParse("00000000-0000-0000-0000-000000000001")

// DefaultTenantID is the human-readable ID for the default local tenant.
// This is constant across all Remediation Orchestrator instances.
const DefaultTenantID = "default"

// QueryParam is the URL query parameter used to select a tenant by ID or UUID.
const QueryParam = "tenant"
