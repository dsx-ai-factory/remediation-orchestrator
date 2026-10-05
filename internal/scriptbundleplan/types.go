// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

// Package scriptbundleplan compares a script bundle with one tenant's active scripts.
package scriptbundleplan

import (
	"context"
	"errors"

	"github.com/google/uuid"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptbundle"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
)

// ErrInvalidBundle marks an operator-supplied bundle that cannot be planned.
var ErrInvalidBundle = errors.New("invalid script bundle")

// ErrInvalidRuntime marks a tenant runtime that cannot be constructed.
var ErrInvalidRuntime = errors.New("invalid tenant runtime")

// Target identifies the tenant selected by the API path.
type Target struct {
	TenantUUID uuid.UUID
	TenantID   string
}

// Diagnostic explains why a syntactically valid bundle cannot be activated.
type Diagnostic struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// Plan is a read-only source comparison with the tenant's active script view.
// Unchanged means the desired source and visible dependency content match; it
// does not promise that a legacy script pins the same historical version IDs.
type Plan struct {
	Valid           bool                         `json:"valid"`
	TenantID        string                       `json:"tenant_id"`
	BaseGeneration  int64                        `json:"base_generation"`
	ReleaseIdentity scriptbundle.ReleaseIdentity `json:"release_identity"`
	Create          []string                     `json:"create"`
	Update          []string                     `json:"update"`
	Unchanged       []string                     `json:"unchanged"`
	Remove          []string                     `json:"remove"`
	Diagnostics     []Diagnostic                 `json:"diagnostics"`
}

// StateReader returns one consistent, read-only tenant snapshot.
type StateReader interface {
	ReadBundleSnapshot(context.Context, uuid.UUID) (scriptbundle.Snapshot, error)
}

// RuntimeBuilder returns the selected tenant's validation runtime for ConfigTOML.
type RuntimeBuilder func(context.Context, uuid.UUID, string) (*scriptrt.Runtime, error)
