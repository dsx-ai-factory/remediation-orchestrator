// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package jira

import "github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"

// ServiceManagementNamespace provides the jira.sm namespace for Jira Service Management functionality.
type ServiceManagementNamespace struct {
	session *scriptrt.Session
}

func (sn *ServiceManagementNamespace) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"legacy": scriptrt.MakeStarValue(
			"jirasm-compatible interface. DEPRECATED: Use jira.open() for new code. See migration guide in README.",
			&ServiceManagementLegacyNamespace{session: sn.session},
		),
	}
}
