// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package render

import (
	"fmt"
	"strings"

	"github.com/dsx-ai-factory/remediation-orchestrator/rocs"
)

func serviceCommand(ctx rocs.RenderContext) (rocs.CommandResponse, bool, error) {
	lower := strings.ToLower(ctx.Event.Command)
	if strings.Contains(lower, "status") || strings.Contains(lower, "is-active") {
		if strings.Count(lower, "systemctl is-active") > 1 {
			return rocs.CommandResponse{Stdout: strings.Repeat("active\n", strings.Count(lower, "systemctl is-active"))}, true, nil
		}
		if serviceFaulted(ctx.Node, ctx.Event.Service) {
			return rocs.CommandResponse{Stdout: "inactive\n", ExitCode: 3}, true, nil
		}
		if strings.Contains(lower, "is-active") {
			return rocs.CommandResponse{Stdout: "active\n"}, true, nil
		}
		return rocs.CommandResponse{Stdout: fmt.Sprintf("%s.service - simulated service\n   Active: active (running)\n", ctx.Event.Service)}, true, nil
	}
	return rocs.CommandResponse{}, true, nil
}

func serviceFaulted(node rocs.NodeState, service string) bool {
	for _, fault := range node.Faults {
		if fault.Kind == "service" && (fault.Component == service || strings.Contains(fault.ID, service)) {
			return true
		}
	}
	return false
}
