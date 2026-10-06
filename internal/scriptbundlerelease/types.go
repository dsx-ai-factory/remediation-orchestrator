// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

// Package scriptbundlerelease atomically activates complete script bundles.
package scriptbundlerelease

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptbundle"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
)

var (
	// ErrInvalidBundle marks an operator bundle that cannot be deployed.
	ErrInvalidBundle = errors.New("invalid script bundle")
	// ErrInvalidRuntime marks tenant runtime configuration that cannot run a bundle.
	ErrInvalidRuntime = errors.New("invalid tenant runtime")
	// ErrRuntimeNotConfigured marks a tenant without an active runtime configuration.
	ErrRuntimeNotConfigured = fmt.Errorf("%w: tenant has no active configuration", ErrInvalidRuntime)
	// ErrStaleGeneration marks a deploy based on superseded tenant script state.
	ErrStaleGeneration = errors.New("stale script bundle generation")
)

// WriteSource is assigned by the server entry point, never by bundle provenance.
type WriteSource int

const (
	SourceUpload WriteSource = iota
	SourceEdit
)

// Outcome describes whether an activation request changed active state.
type Outcome string

const (
	OutcomeActivated     Outcome = "activated"
	OutcomeAlreadyActive Outcome = "already_active"
)

// Actor is the server-derived identity recorded on a release.
type Actor struct {
	Issuer  string
	Subject string
}

// Deployment is the result of an activation request.
type Deployment struct {
	Outcome    Outcome `json:"outcome"`
	Generation int64   `json:"generation"`
}

// ScriptWrite is one complete release-owned script copy.
type ScriptWrite struct {
	ID           uuid.UUID
	Name         string
	Contents     string
	Dependencies []string
}

// EntrypointWrite is one marker derived by loading a release script.
type EntrypointWrite struct {
	ScriptID uuid.UUID
	Type     scriptrt.EntrypointType
}

// WorkflowWrite is workflow metadata derived from one release script.
type WorkflowWrite struct {
	ScriptName     string
	WorkflowName   string
	MaxConcurrency int
}

// ReleaseWrite contains all rows atomically stored for one activation.
type ReleaseWrite struct {
	Source             WriteSource
	TenantUUID         uuid.UUID
	BaseGeneration     int64
	PreparedGeneration int64
	RuntimeConfigID    int64
	Identity           scriptbundle.ReleaseIdentity
	Manifest           json.RawMessage
	Actor              Actor
	Scripts            []ScriptWrite
	Entrypoints        []EntrypointWrite
	Workflows          []WorkflowWrite
}
