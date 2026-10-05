// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package analysis

import (
	"context"
	"fmt"
	"strings"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/llm"
)

func (mod *Module) analyzeLogsActivity(ctx context.Context, args analyzeLogsArgs) (*analyzeLogsResult, error) {
	if strings.TrimSpace(args.Recommendations) == "" {
		return nil, fmt.Errorf("recommendations cannot be empty")
	}

	drainReason := args.DrainReason
	if strings.TrimSpace(drainReason) == "" {
		drainReason = "(no drain reason provided)"
	}

	var ownershipBullet, actionSteps string
	owner := strings.TrimSpace(args.KnownIssueOwner)
	if owner == "" {
		ownershipBullet = "   - The responsible party is not specified; identify the appropriate owner for further investigation"
		actionSteps = "List specific, actionable steps for the responsible party"
	} else {
		ownershipBullet = fmt.Sprintf("   - This is a confirmed %s issue", owner)
		actionSteps = fmt.Sprintf("List specific, actionable steps for the %s", owner)
	}

	prompt := fmt.Sprintf(mod.config.LogsPromptTemplate, ownershipBullet, actionSteps, drainReason, args.Recommendations)

	if mod.llm == nil {
		return nil, fmt.Errorf("llm module is not configured")
	}

	response, err := mod.llm.Chat(ctx, llm.ChatArgs{
		Messages: []llm.Message{
			{Role: "user", Content: prompt},
		},
		CallerName: "analysis.analyzeLogs",
		Capability: mod.config.DefaultCapability,
		Model:      mod.config.DefaultModel,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to analyze logs: %w", err)
	}

	return &analyzeLogsResult{Analysis: response.Response}, nil
}
