// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package workflownames

const (
	ScreenTestOrchestration = "screen_test_orchestration"
	ScreenTestPhase         = "screen_test_phase"

	AgentModule          = "agent"
	AgentWorkflow        = "agent-workflow"
	DynamicAgentWorkflow = AgentModule + "/" + AgentWorkflow
)
