// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package render

import (
	"fmt"
	"strings"

	"github.com/dsx-ai-factory/remediation-orchestrator/mcs"
)

func serviceCommand(ctx mcs.RenderContext) (mcs.CommandResponse, bool, error) {
	lower := strings.ToLower(ctx.Event.Command)
	if strings.Contains(lower, "status") || strings.Contains(lower, "is-active") {
		if strings.Count(lower, "systemctl is-active") > 1 {
			return mcs.CommandResponse{Stdout: strings.Repeat("active\n", strings.Count(lower, "systemctl is-active"))}, true, nil
		}
		if serviceFaulted(ctx.Node, ctx.Event.Service) {
			return mcs.CommandResponse{Stdout: "inactive\n", ExitCode: 3}, true, nil
		}
		if strings.Contains(lower, "is-active") {
			return mcs.CommandResponse{Stdout: "active\n"}, true, nil
		}
		return mcs.CommandResponse{Stdout: fmt.Sprintf("%s.service - simulated service\n   Active: active (running)\n", ctx.Event.Service)}, true, nil
	}
	return mcs.CommandResponse{}, true, nil
}

func serviceFaulted(node mcs.NodeState, service string) bool {
	for _, fault := range node.Faults {
		if fault.Kind == "service" && (fault.Component == service || strings.Contains(fault.ID, service)) {
			return true
		}
	}
	return false
}
