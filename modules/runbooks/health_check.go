// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
)

type HealthCheckArgs struct {
	config    *ClusterConfig
	nodeID    NodeID
	directSSH bool
}

type HealthCheckResult struct {
	Results *ResultsReport
}

type healthcheckOutput struct {
	ChecksCount  int            `json:"checks_count"`
	FailCount    int            `json:"fail_count"`
	Summary      string         `json:"summary"`
	PassedChecks []string       `json:"passed_checks"`
	FailedDetail []failedDetail `json:"failed_detail"`
}

type failedDetail struct {
	Name  string `json:"name"`
	Error any    `json:"error"` // can be `string` or `[]string`
}

func healthCheckProdRunbook(ctx workflow.Context, runbookModule *Module, args *HealthCheckArgs) (*HealthCheckResult, error) {
	// Determine whether to run healthcheck directly with ssh
	version := workflow.GetVersion(ctx, "healthcheck-via-ssh", workflow.DefaultVersion, 2)

	var healthcheckViaSSH bool
	if version == 2 { // new version: always run healthcheck via SSH
		healthcheckViaSSH = true
	} else { // previous version: read from script direct_ssh parameter and override when feature flag is set
		healthcheckViaSSH = args.directSSH
		if !healthcheckViaSSH && runbookModule.featureFlags != nil {
			featureFlagResult, featureFlagErr := runbookModule.featureFlags.IsEnabled(ctx, "healthcheck_via_ssh")
			if featureFlagErr != nil {
				// fallback to wfrun if failed to get feature flag
				healthcheckViaSSH = false
			} else {
				healthcheckViaSSH = featureFlagResult
			}
		}
	}

	// If healthcheck via ssh is enabled, run healthcheck directly with ssh
	if healthcheckViaSSH {
		scriptPath := args.config.HealthCheckScriptPath
		if scriptPath == "" {
			scriptPath = runbookModule.healthCheckScriptPath
		}
		if scriptPath == "" {
			return nil, fmt.Errorf("failed to execute healthcheck via ssh: health check script path is not configured")
		}
		// Run healthcheck directly with ssh
		sshResult, sshErr := runbookModule.command.ExecuteCommand(ctx, command.ExecuteCommandArgs{
			NodeID:  string(args.nodeID),
			Command: "sudo",
			Args:    []string{scriptPath, "-v", "--no-slurm"},
			Timeout: 20 * time.Minute,
		})
		if sshErr != nil {
			return nil, fmt.Errorf("failed to execute healthcheck via ssh: %w", sshErr)
		}

		resultReport := &ResultsReport{
			Result: func() string {
				if sshResult.ExitCode == 0 {
					return "PASS"
				}
				return "FAIL"
			}(),
			Category:  "HEALTH",
			Message:   strings.TrimSpace(sshResult.Stderr),
			ExitCode:  sshResult.ExitCode,
			Retryable: false,
		}

		if sshResult.ExitCode != 0 {
			return &HealthCheckResult{
				Results: resultReport,
			}, nil
		}

		// Parse structured output while retaining its original bytes.
		dec := json.NewDecoder(strings.NewReader(sshResult.Stdout))
		out := &healthcheckOutput{}
		if err := dec.Decode(out); err != nil {
			errMsg := err.Error()
			if err == io.EOF {
				errMsg = "Healthcheck output is incomplete or empty"
			}
			resultReport.Result = "FAIL"
			resultReport.Message = fmt.Sprintf("Decoding healthcheck output json: %s", errMsg)
			return &HealthCheckResult{
				Results: resultReport,
			}, nil
		}

		resultReport.TestOutput = &TestOutput{
			ResultType: HealthCheck,
			Result:     json.RawMessage(sshResult.Stdout),
		}

		if out.FailCount > 0 {
			resultReport.Result = "FAIL"
			resultReport.Message = out.Summary
		} else if out.ChecksCount == 0 {
			resultReport.Result = "FAIL"
			resultReport.Message = "Healthcheck had zero configured checks"
		} else {
			resultReport.Result = "PASS"
			resultReport.Message = "Healthcheck Passed"
		}

		return &HealthCheckResult{
			Results: resultReport,
		}, nil
	}

	return nil, fmt.Errorf("wfrun-based health check is no longer supported")
}
