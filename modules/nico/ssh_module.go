// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package nico

import (
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/worker"
)

// registerSSHActivities registers the SSH activities. They are deliberately
// not exposed as Starlark bindings: the screening operating system reconciler
// calls them, and a script has no use for the CA public key on its own.
//
// The retry policy stays the uncapped default: classifySSHError ends a run
// that no retry can fix, so transient Vault failures keep the full
// schedule-to-close budget.
func (m *Module) registerSSHActivities(w worker.Worker, moduleName string) {
	m.fetchSSHUserCAPublicKeyActFn = temporalutil.RegisterActivity(
		w, moduleName, "fetch_ssh_user_ca_public_key",
		m.activities.FetchSSHUserCAPublicKeyActivity, temporalutil.DefaultFastTimeout,
	)
}
