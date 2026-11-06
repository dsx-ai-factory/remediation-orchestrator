// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import (
	"fmt"
	"time"

	"go.temporal.io/sdk/workflow"

	report "github.com/dsx-ai-factory/remediation-orchestrator/sdk/testreport"
)

type NvssvtTestArgs struct {
	config *ClusterConfig
	nodeID NodeID
	test   string
}

type NvssvtTestResult struct {
	ResultsReport *report.Report
}

func nvssvtTest(ctx workflow.Context, m *Module, args *NvssvtTestArgs) (*NvssvtTestResult, error) {
	if args.config == nil {
		return nil, fmt.Errorf("config is nil")
	}
	// Check if NVSSVT is enabled
	if !args.config.IsFeatureEnabled("nvssvt") {
		return nil, fmt.Errorf("NVSSVT is not enabled")
	}
	// Preserve the caller profile, falling back to the operator-supplied profile.
	profile := args.config.NvssvtProfile
	if profile == "" {
		profile = m.nvssvtProfile
		if profile == "" {
			return nil, fmt.Errorf("NVSSVT profile is not configured")
		}
	}

	// Validate required image configuration
	if args.config.ScreenTestImage == nil {
		return nil, fmt.Errorf("screen test image is required for NVSSVT tests but not configured")
	}

	imagePath, err := args.config.ScreenTestImage.GetFullImagePath()
	if err != nil {
		return nil, fmt.Errorf("failed to get full image path: %w", err)
	}
	wfrunOptions := WfrunOptions{
		SkipSSHMount:   args.config.IsFeatureEnabled(FeatureFlagWfrunSkipSSHMount),
		Name:           fmt.Sprintf("nvssvt_%s", args.test),
		Command:        fmt.Sprintf("/opt/screen_test/screen.py --debug nvssvt --test %s --profile %s", args.test, profile),
		Image:          fmt.Sprintf("docker://%s", imagePath),
		WithSudo:       true,
		Timeout:        20 * time.Minute,
		AdditionalArgs: []string{"-use-env-vars", BucketEnvVars},
	}
	if args.config.MellanoxVisibleDevices != "" {
		wfrunOptions.EnvironmentVars = map[string]string{
			"MELLANOX_VISIBLE_DEVICES": args.config.MellanoxVisibleDevices,
		}
	}

	// Run NVSSVT test
	result, err := m.wfrunExecImpl(ctx, m, &wfrunExecArgs{
		nodeID:  args.nodeID,
		config:  args.config,
		options: wfrunOptions,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to execute NVSSVT test %s with profile %s: %w", args.test, profile, err)
	}

	if result.resultsReport == nil {
		return nil, fmt.Errorf("NVSSVT test failed - no results report")
	}

	return &NvssvtTestResult{
		ResultsReport: result.resultsReport,
	}, nil
}
