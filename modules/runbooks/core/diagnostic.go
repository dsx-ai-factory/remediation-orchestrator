// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package core

import (
	"fmt"
	"strings"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
)

// RunDiagnostic preserves evidence until check has consumed it. Upload still
// runs when interpretation fails, and that error takes precedence over an
// upload error. A caller that permits incomplete uploads handles their errors
// inside upload. Acquisition, command and cleanup policy belong to run.
func RunDiagnostic[T any](ctx workflow.Context, run func(workflow.Context) error,
	check func(workflow.Context) (T, error), upload func(workflow.Context) error,
) (T, error) {
	var zero T
	if err := run(ctx); err != nil {
		return zero, err
	}
	result, checkErr := check(ctx)
	uploadErr := upload(ctx)
	if checkErr != nil {
		return zero, checkErr
	}
	if uploadErr != nil {
		return zero, uploadErr
	}
	return result, nil
}

// RunDiagnosticStages resets before each ordered stage and aggregates health.
// A failed stage can stop remaining stages; a completed last stage always runs
// finish, even when unhealthy. Callers retain reset recovery, error context and
// any versioned final reset in the callbacks. An execution error stops at once.
func RunDiagnosticStages(ctx workflow.Context, stages []func(workflow.Context) (bool, error), failFast bool,
	reset func(workflow.Context, int) error, finish func(workflow.Context) error,
) (bool, error) {
	healthy := true
	for i, stage := range stages {
		if err := reset(ctx, i); err != nil {
			return false, err
		}
		passed, err := stage(ctx)
		if err != nil {
			return false, err
		}
		healthy = healthy && passed
		if failFast && !passed && i+1 < len(stages) {
			return false, nil
		}
	}
	if err := finish(ctx); err != nil {
		return false, err
	}
	return healthy, nil
}

// ReadPostCode executes an operator-supplied query and normalizes its output.
// The caller supplies the complete invocation, including transport identity and
// secret placeholders; no vendor command or deployment topology is implied.
func ReadPostCode(ctx workflow.Context, executor command.CommandExecutor, invocation command.ExecuteCommandArgs) (string, error) {
	result, err := executor.ExecuteCommand(ctx, invocation)
	if err != nil {
		return "", fmt.Errorf("failed to execute POST code query: %w", err)
	}
	if result == nil {
		return "", fmt.Errorf("POST code query returned nil result")
	}
	if result.ExitCode != 0 {
		return "", fmt.Errorf("POST code query failed with exit code %d: %s", result.ExitCode, result.Stderr)
	}
	return strings.ToLower(strings.TrimSpace(result.Stdout)), nil
}
