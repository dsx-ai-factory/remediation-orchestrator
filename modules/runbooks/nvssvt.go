// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import (
	"fmt"
	"time"

	"go.temporal.io/sdk/workflow"

	report "github.com/dsx-ai-factory/remediation-orchestrator/sdk/testreport"
)

const (
	nvssvtEnrootChangeID    = "runbooks-nvssvt-enroot"
	nvssvtEnrootFeatureFlag = "nvssvt_via_enroot"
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
	return nvssvtTestWithEnroot(ctx, m, args, nvssvtTestEnroot)
}

// nvssvtTestAfterHostValidation reuses the enclosing host check so an Enroot
// test does not schedule a duplicate validation activity. Legacy routing stays
// unchanged to preserve recorded activity sequences during replay.
func nvssvtTestAfterHostValidation(ctx workflow.Context, m *Module, args *NvssvtTestArgs) (*NvssvtTestResult, error) {
	return nvssvtTestWithEnroot(ctx, m, args, nvssvtTestEnrootAfterHostValidation)
}

func nvssvtTestWithEnroot(
	ctx workflow.Context,
	m *Module,
	args *NvssvtTestArgs,
	runEnrootTest func(workflow.Context, *Module, *NvssvtTestArgs, screenTestContainerExecutionConfig) (*NvssvtTestResult, error),
) (*NvssvtTestResult, error) {
	version := workflow.GetVersion(ctx, nvssvtEnrootChangeID, workflow.DefaultVersion, 1)
	switch version {
	case workflow.DefaultVersion:
		return nvssvtTestLegacyImpl(ctx, m, args)
	case 1:
		enabled, err := m.featureFlags.IsEnabled(ctx, nvssvtEnrootFeatureFlag)
		if err != nil {
			// Falling back on an unknown flag state would bypass the Enroot execution contract.
			return nil, fmt.Errorf("checking NVSSVT Enroot feature flag: %w", err)
		}
		if !enabled {
			return nvssvtTestLegacyImpl(ctx, m, args)
		}
		if m.enroot == nil {
			return nil, fmt.Errorf("enroot module is required for NVSSVT Enroot execution")
		}
		config, err := m.getScreenTestContainerConfig(ctx)
		if err != nil {
			return nil, err
		}
		return runEnrootTest(ctx, m, args, config.executionConfig())
	default:
		return nil, fmt.Errorf("unsupported NVSSVT execution version %d", version)
	}
}

func nvssvtTestLegacyImpl(ctx workflow.Context, m *Module, args *NvssvtTestArgs) (*NvssvtTestResult, error) {
	if args.config == nil {
		return nil, fmt.Errorf("config is nil")
	}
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

func nvssvtTestEnroot(ctx workflow.Context, m *Module, args *NvssvtTestArgs, containerConfig screenTestContainerExecutionConfig) (*NvssvtTestResult, error) {
	if args == nil || args.config == nil {
		return nil, fmt.Errorf("config is nil")
	}
	if !args.config.IsFeatureEnabled(FeatureFlagNvssvt) {
		return nil, fmt.Errorf("NVSSVT is not enabled")
	}
	if args.config.ScreenTestImage == nil {
		return nil, fmt.Errorf("screen test image is required for NVSSVT tests but not configured")
	}
	if _, err := args.config.ScreenTestImage.GetFullImagePath(); err != nil {
		return nil, fmt.Errorf("failed to get full image path: %w", err)
	}
	if _, err := m.validateHostPresentImpl(ctx, m, &validateHostPresentArgs{
		config: args.config,
		nodeID: args.nodeID,
	}); err != nil {
		return nil, fmt.Errorf("node was not present for NVSSVT Enroot execution: %w", err)
	}

	return nvssvtTestEnrootAfterHostValidation(ctx, m, args, containerConfig)
}

func nvssvtTestEnrootAfterHostValidation(ctx workflow.Context, m *Module, args *NvssvtTestArgs, containerConfig screenTestContainerExecutionConfig) (*NvssvtTestResult, error) {
	if args == nil || args.config == nil {
		return nil, fmt.Errorf("config is nil")
	}
	if !args.config.IsFeatureEnabled(FeatureFlagNvssvt) {
		return nil, fmt.Errorf("NVSSVT is not enabled")
	}
	if args.config.ScreenTestImage == nil {
		return nil, fmt.Errorf("screen test image is required for NVSSVT tests but not configured")
	}

	profile := args.config.NvssvtProfile
	if profile == "" {
		profile = m.nvssvtProfile
		if profile == "" {
			return nil, fmt.Errorf("NVSSVT profile is not configured")
		}
	}
	imagePath, err := args.config.ScreenTestImage.GetFullImagePath()
	if err != nil {
		return nil, fmt.Errorf("failed to get full image path: %w", err)
	}

	environment := map[string]string(nil)
	if args.config.MellanoxVisibleDevices != "" {
		environment = map[string]string{
			"MELLANOX_VISIBLE_DEVICES": args.config.MellanoxVisibleDevices,
		}
	}
	if containerConfig.overrideMode != "" {
		if environment == nil {
			environment = make(map[string]string)
		}
		environment["SCREEN_TEST_OVERRIDE_MODE"] = containerConfig.overrideMode
	}
	resultsReport, err := runSingleNodeContainerAfterHostValidationImpl(ctx, m, &singleNodeContainerArgs{
		config:   args.config,
		nodeID:   args.nodeID,
		imageRef: "docker://" + imagePath,
		command: []string{
			"/opt/screen_test/screen.py", "--debug", "nvssvt", "--test", args.test, "--profile", profile,
		},
		timeout:             20 * time.Minute,
		environment:         environment,
		secretEnvironment:   containerConfig.secretEnvironment,
		registryCredentials: containerConfig.registryCredentials,
		runAsRoot:           true,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to execute NVSSVT test %s with profile %s using Enroot: %w", args.test, profile, err)
	}
	if resultsReport == nil {
		return nil, fmt.Errorf("NVSSVT test failed - no results report")
	}

	return &NvssvtTestResult{ResultsReport: resultsReport}, nil
}
