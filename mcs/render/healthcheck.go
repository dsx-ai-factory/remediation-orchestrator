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
	"encoding/json"
	"fmt"
	"sort"

	"github.com/dsx-ai-factory/remediation-orchestrator/mcs"
)

func healthcheckJSON(ctx mcs.RenderContext) (mcs.CommandResponse, bool, error) {
	failing := sortedChecks(ctx.Node.FailingChecks)
	totalChecks := len(failing) + 1
	if ctx.Scenario != nil && ctx.Scenario.TotalChecks > 0 {
		totalChecks = ctx.Scenario.TotalChecks
	}
	if totalChecks < len(failing) {
		totalChecks = len(failing)
	}
	if totalChecks == 0 {
		totalChecks = 1
	}
	status := "PASS"
	exitCode := 0
	summary := "Healthcheck Passed"
	if len(failing) > 0 {
		status = "FAIL"
		summary = fmt.Sprintf("%d/%d checks failed", len(failing), totalChecks)
	}
	payload := map[string]any{
		"checks_count":  totalChecks,
		"fail_count":    len(failing),
		"failed_detail": failedDetail(ctx.Node, failing),
		"node":          ctx.Node.ID,
		"passed_checks": passedChecks(failing, totalChecks),
		"status":        status,
		"summary":       summary,
	}
	stdout, err := json.Marshal(payload)
	if err != nil {
		return mcs.CommandResponse{}, true, err
	}
	return mcs.CommandResponse{Stdout: string(stdout) + "\n", ExitCode: exitCode}, true, nil
}

func passedChecks(failing []string, totalChecks int) []string {
	passCount := totalChecks - len(failing)
	if passCount < 0 {
		passCount = 0
	}
	checks := make([]string, 0, passCount)
	for i := 0; i < passCount; i++ {
		checks = append(checks, fmt.Sprintf("simulated_pass_%03d", i+1))
	}
	return checks
}

func failedDetail(node mcs.NodeState, failing []string) []map[string]any {
	details := make([]map[string]any, 0, len(failing))
	for _, check := range failing {
		configured := node.FailedDetails[check]
		detail := map[string]any{
			"name":  check,
			"error": healthcheckError(configured, check),
		}
		if configured.Action != "" {
			detail["action"] = configured.Action
		}
		details = append(details, detail)
	}
	return details
}

func healthcheckError(detail mcs.HealthcheckFailure, check string) any {
	if len(detail.Errors) > 0 {
		return detail.Errors
	}
	if detail.Error != "" {
		return detail.Error
	}
	return fmt.Sprintf("simulated failure for %s", check)
}

func sortedChecks(checks map[string]bool) []string {
	values := make([]string, 0, len(checks))
	for check := range checks {
		values = append(values, check)
	}
	sort.Strings(values)
	return values
}
