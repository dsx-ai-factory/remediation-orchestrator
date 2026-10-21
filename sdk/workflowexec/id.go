// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package workflowexec

import (
	"context"
	"fmt"
	"strings"

	"go.temporal.io/sdk/workflow"
)

// IDPolicy requires callers to choose logical tenant scoping or Temporal-generated IDs.
type IDPolicy struct {
	logical string
	auto    bool
}

// LogicalID requests a deterministic tenant-scoped physical workflow ID.
func LogicalID(id string) IDPolicy {
	return IDPolicy{logical: id}
}

// AutoID delegates physical workflow ID generation to Temporal.
func AutoID() IDPolicy {
	return IDPolicy{auto: true}
}

func (p IDPolicy) validate() error {
	if p.auto {
		if p.logical != "" {
			return fmt.Errorf("auto workflow ID cannot include a logical ID")
		}
		return nil
	}
	if strings.TrimSpace(p.logical) == "" {
		return fmt.Errorf("logical workflow ID is required")
	}
	return nil
}

// ResolveID returns the physical ID for validation and execution from a
// standard context. Executors remain idempotent when handed the
// resolved ID.
func (e *TenantExecutor) ResolveID(ctx context.Context, policy IDPolicy) (string, error) {
	tenantIdentity, err := e.ResolveIdentity(ctx)
	if err != nil {
		return "", err
	}
	return physicalID(e.mode, tenantIdentity, policy)
}

// ResolveIDInWorkflow returns the physical ID for validation and execution
// from a workflow context.
func (e *TenantExecutor) ResolveIDInWorkflow(ctx workflow.Context, policy IDPolicy) (string, error) {
	tenantIdentity, err := e.ResolveIdentityInWorkflow(ctx)
	if err != nil {
		return "", err
	}
	return physicalID(e.mode, tenantIdentity, policy)
}
