// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import (
	"fmt"
	"strings"
	"time"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/enroot"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	report "github.com/dsx-ai-factory/remediation-orchestrator/sdk/testreport"
)

const (
	SnstTestNcclLoopback  = "single_node_nccl_loopback"
	SnstTestNccl          = "single_node_nccl"
	SnstTestNemotron      = "single_node_nemotron"
	BucketEnvVars         = "WFRUN_AWS_ACCESS_KEY_ID,WFRUN_AWS_SECRET_ACCESS_KEY,WFRUN_AWS_S3_ENDPOINT,WFRUN_BUCKET_REGION"
	snstEnrootChangeID    = "runbooks-snst-enroot"
	snstEnrootFeatureFlag = "snst_via_enroot"
)

// SnstTestArgs represents arguments for executing a single SNST test
type SnstTestArgs struct {
	config      *ClusterConfig
	nodeID      NodeID
	testName    string
	timeout     time.Duration
	imageConfig *ImageConfig // Specific image for this test (required)
}

// SnstTestResult represents the result of a single SNST test execution
type SnstTestResult struct {
	Results       *Results
	ResultsReport *report.Report
}

// Attrs implements Starlark conversion for SnstTestResult
func (r *SnstTestResult) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"results":        scriptrt.MakeStarValue("Standard Remediation Orchestrator test results.", r.Results),
		"results_report": scriptrt.MakeStarValue("Detailed results report from SNST test execution.", r.ResultsReport),
	}
}

// SnstValidationArgs represents arguments for SNST validation suite
type SnstValidationArgs struct {
	config   *ClusterConfig
	nodeID   NodeID
	failFast bool
}

// SnstValidationResult represents the result of SNST validation suite
type SnstValidationResult struct {
	Results         *Results
	Healthy         bool
	DetailedResults map[string]*report.Report
}

// Attrs implements Starlark conversion for SnstValidationResult
func (r *SnstValidationResult) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"results":          scriptrt.MakeStarValue("Standard Remediation Orchestrator test results.", r.Results),
		"healthy":          scriptrt.MakeStarValue("Whether all enabled SNST tests passed successfully.", r.Healthy),
		"detailed_results": scriptrt.MakeStarValue("Individual SNST test results for detailed analysis.", r.DetailedResults),
	}
}

// snstTestAfterHostValidationImpl executes a leaf whose caller has already
// established the host-presence precondition.
func snstTestAfterHostValidationImpl(ctx workflow.Context, m *Module, args *SnstTestArgs) (*SnstTestResult, error) {
	version := workflow.GetVersion(ctx, snstEnrootChangeID, workflow.DefaultVersion, 1)
	switch version {
	case workflow.DefaultVersion:
		return snstTestLegacyImpl(ctx, m, args)
	case 1:
		enabled, err := m.featureFlags.IsEnabled(ctx, snstEnrootFeatureFlag)
		if err != nil {
			// Falling back on an unknown flag state would bypass the Enroot execution contract.
			return nil, fmt.Errorf("checking SNST Enroot feature flag: %w", err)
		}
		if !enabled {
			return snstTestLegacyImpl(ctx, m, args)
		}
		if m.enroot == nil {
			return nil, fmt.Errorf("enroot module is required for SNST Enroot execution")
		}
		config, err := m.getScreenTestContainerConfig(ctx)
		if err != nil {
			return nil, err
		}
		return snstTestEnrootAfterHostValidation(ctx, m, args, config.executionConfig())
	default:
		return nil, fmt.Errorf("unsupported SNST execution version %d", version)
	}
}

func snstTestLegacyImpl(ctx workflow.Context, m *Module, args *SnstTestArgs) (*SnstTestResult, error) {
	if args.imageConfig == nil {
		return nil, fmt.Errorf("SNST test failed: image configuration is required for test %s", args.testName)
	}

	imagePath, err := args.imageConfig.GetFullImagePath()
	if err != nil {
		return nil, fmt.Errorf("failed to get image path for test %s: %w", args.testName, err)
	}
	// Create unique temporary directory to work around NFS root squash issues
	// This directory is bind-mounted to /wfrun_tmp in the container for writable HOME
	tmpDir := fmt.Sprintf("/tmp/wfrun_snst_%s", workflow.GetInfo(ctx).WorkflowExecution.RunID)

	_, err = m.createDirectoryImpl(ctx, m, &CreateDirectoryArgs{
		nodeID:  args.nodeID,
		dirPath: tmpDir,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to create temporary directory %s: %w", tmpDir, err)
	}

	wfrunMounts := []string{fmt.Sprintf("%s:/wfrun_tmp", tmpDir)}

	mellanoxDevices := args.config.MellanoxVisibleDevices
	if mellanoxDevices == "" {
		mellanoxDevices = "none"
	}

	// Environment variables passed to wfrun process for hooks (e.g., 99-mellanox.sh)
	// Must be in envVars map to be visible during enroot create phase
	envVars := map[string]string{
		"CLUSTER_ID":               args.config.ClusterID,
		"MELLANOX_VISIBLE_DEVICES": mellanoxDevices,
	}

	// Override HOME and TRITON_CACHE_DIR to use writable tmpDir instead of NFS-mounted /root
	testCommand := fmt.Sprintf(
		"export HOME=/wfrun_tmp && export TRITON_CACHE_DIR=/wfrun_tmp/.triton && /opt/screen_test/screen.py snst --test %s --config /opt/screen_test_framework/%s",
		args.testName,
		args.config.SnstConfigFile,
	)

	wfrunOptions := &WfrunOptions{
		SkipSSHMount:    args.config.IsFeatureEnabled(FeatureFlagWfrunSkipSSHMount),
		Image:           fmt.Sprintf("docker://%s", imagePath),
		Command:         testCommand,
		Name:            fmt.Sprintf("SNST_%s", args.testName),
		Timeout:         args.timeout,
		EnvironmentVars: envVars,
		WithSudo:        true,
		Mounts:          wfrunMounts,
		AdditionalArgs:  []string{"-use-env-vars", BucketEnvVars},
	}

	wfrunResult, err := m.wfrunExecImpl(ctx, m, &wfrunExecArgs{
		config:  args.config,
		nodeID:  args.nodeID,
		options: *wfrunOptions,
	})

	// Clean up temporary directory (best-effort, requires sudo for root-owned files)
	if tmpDir != "" {
		_, cleanupErr := m.command.ExecuteCommand(ctx, command.ExecuteCommandArgs{
			NodeID:  string(args.nodeID),
			Command: "sudo",
			Args:    []string{"rm", "-rf", tmpDir},
		})
		if cleanupErr != nil {
			workflow.GetLogger(ctx).Warn("Failed to clean up temporary directory",
				"directory", tmpDir,
				"error", cleanupErr)
		}
	}

	testID, _ := getTestID(ctx)

	if err != nil {
		if strings.Contains(err.Error(), "TEST_FAILURE (code 1)") {
			return &SnstTestResult{
				Results: &Results{Success: false, TestID: testID},
				ResultsReport: report.NewReport(report.Report{
					Result:    "FAIL",
					Category:  "test",
					Message:   "Test failed",
					ExitCode:  1,
					Retryable: false,
				}),
			}, nil
		}
		return nil, fmt.Errorf("wfrun execution failed: %w", err)
	}

	success := wfrunResult.resultsReport != nil && wfrunResult.resultsReport.Result == "PASS"

	return &SnstTestResult{
		Results:       &Results{Success: success, TestID: testID},
		ResultsReport: wfrunResult.resultsReport,
	}, nil
}

func snstTestEnrootAfterHostValidation(ctx workflow.Context, m *Module, args *SnstTestArgs, containerConfig screenTestContainerExecutionConfig) (*SnstTestResult, error) {
	if args == nil || args.imageConfig == nil {
		return nil, fmt.Errorf("SNST test failed: image configuration is required")
	}
	if args.config == nil {
		return nil, fmt.Errorf("SNST test failed: cluster configuration is required for test %s", args.testName)
	}

	imagePath, err := args.imageConfig.GetFullImagePath()
	if err != nil {
		return nil, fmt.Errorf("failed to get image path for test %s: %w", args.testName, err)
	}

	tmpDir := fmt.Sprintf("/tmp/wfrun_snst_%s", workflow.GetInfo(ctx).WorkflowExecution.RunID)
	_, err = m.createDirectoryImpl(ctx, m, &CreateDirectoryArgs{
		nodeID:  args.nodeID,
		dirPath: tmpDir,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to create temporary directory %s: %w", tmpDir, err)
	}

	defer func() {
		_, cleanupErr := m.command.ExecuteCommand(ctx, command.ExecuteCommandArgs{
			NodeID:  string(args.nodeID),
			Command: "sudo",
			Args:    []string{"rm", "-rf", tmpDir},
		})
		if cleanupErr != nil {
			workflow.GetLogger(ctx).Warn("Failed to clean up temporary directory",
				"directory", tmpDir,
				"error", cleanupErr)
		}
	}()

	mellanoxDevices := args.config.MellanoxVisibleDevices
	if mellanoxDevices == "" {
		mellanoxDevices = "none"
	}

	environment := map[string]string{
		"MELLANOX_VISIBLE_DEVICES": mellanoxDevices,
	}
	if containerConfig.overrideMode != "" {
		environment["SCREEN_TEST_OVERRIDE_MODE"] = containerConfig.overrideMode
	}
	resultsReport, err := runSingleNodeContainerAfterHostValidationImpl(ctx, m, &singleNodeContainerArgs{
		config:   args.config,
		nodeID:   args.nodeID,
		imageRef: "docker://" + imagePath,
		command: []string{
			// Enroot's home hook can replace environment inputs before launch.
			"/usr/bin/env", "HOME=/wfrun_tmp", "TRITON_CACHE_DIR=/wfrun_tmp/.triton",
			"/opt/screen_test/screen.py", "snst", "--test", args.testName,
			"--config", "/opt/screen_test_framework/" + args.config.SnstConfigFile,
		},
		timeout:           args.timeout,
		environment:       environment,
		secretEnvironment: containerConfig.secretEnvironment,
		mounts: []enroot.Mount{{
			Source: tmpDir,
			Target: "/wfrun_tmp",
		}},
		registryCredentials: containerConfig.registryCredentials,
		runAsRoot:           true,
	})
	if err != nil {
		return nil, fmt.Errorf("enroot execution failed: %w", err)
	}

	testID, _ := getTestID(ctx)
	success := resultsReport != nil && resultsReport.Result == "PASS"
	return &SnstTestResult{
		Results:       &Results{Success: success, TestID: testID},
		ResultsReport: resultsReport,
	}, nil
}

// getSnstImageForTest determines which image to use for a specific SNST test
// Priority: test-specific image > ScreenTestImage (fallback)
func getSnstImageForTest(config *ClusterConfig, testName string) (*ImageConfig, error) {
	var testImage *ImageConfig

	switch testName {
	case "single_node_nccl_loopback":
		if config.SnstNcclLoopbackImage != nil {
			testImage = config.SnstNcclLoopbackImage
		} else {
			testImage = config.ScreenTestImage
		}
	case "single_node_nccl":
		if config.SnstNcclImage != nil {
			testImage = config.SnstNcclImage
		} else {
			testImage = config.ScreenTestImage
		}
	case "single_node_nemotron":
		if config.SnstNemotronImage != nil {
			testImage = config.SnstNemotronImage
		} else {
			testImage = config.ScreenTestImage
		}
	default:
		return nil, fmt.Errorf("unknown SNST test name: %s", testName)
	}

	if testImage == nil {
		return nil, fmt.Errorf("no image configured for SNST test %s (neither test-specific nor screen_test_image)", testName)
	}

	return testImage, nil
}

// setSnstValidationFailure marks result as failed and records an error for the given test.
func setSnstValidationFailure(result *SnstValidationResult, testName, message string, exitCode int) {
	result.Healthy = false
	result.Results.Success = false
	result.DetailedResults[testName] = report.NewReport(report.Report{
		Result: "FAIL", Category: "error", Message: message, ExitCode: exitCode, Retryable: false,
	})
}

// snstValidationAfterHostValidationImpl orchestrates SNST validation after its
// caller has established the host-presence precondition.
func snstValidationAfterHostValidationImpl(ctx workflow.Context, m *Module, args *SnstValidationArgs) (*SnstValidationResult, error) {
	ctx = withScreenTestContainerConfigScope(ctx)
	// withTestID is not used here to prevent wfrun context contamination that causes IMPORT_ERROR

	result := &SnstValidationResult{
		Results:         &Results{TestID: ""},
		Healthy:         true,
		DetailedResults: make(map[string]*report.Report),
	}

	if !args.config.IsFeatureEnabled(FeatureFlagSnstEnabled) {
		return result, nil
	}

	// prepareTestRunnerImpl is NOT called here because wfrunExecImpl calls it automatically
	var failedTests []string
	hadFailures := false

	testConfigs := []struct {
		featureFlag string
		testName    string
		timeout     time.Duration
	}{
		{FeatureFlagSnstNcclLoopback, SnstTestNcclLoopback, 75 * time.Minute},
		{FeatureFlagSnstNccl, SnstTestNccl, 75 * time.Minute},
		{FeatureFlagSnstNemotron, SnstTestNemotron, 75 * time.Minute},
	}

	// Execute tests based on feature flags
	for _, testConfig := range testConfigs {
		if !args.config.IsFeatureEnabled(testConfig.featureFlag) {
			continue
		}
		if m == nil || m.snstTestAfterHostValidationImpl == nil {
			return nil, fmt.Errorf("SNST post-host-validation test implementation is required")
		}

		// Run Slurm prolog IMEX check on the host only before Nemotron so node state is validated (e.g. nvidia-imex).
		if testConfig.testName == SnstTestNemotron {
			if m.snstPrologScript == "" {
				setSnstValidationFailure(result, testConfig.testName, "SNST prolog script is not configured", 1)
				return result, nil
			}
			prologResult, prologErr := m.command.ExecuteCommand(ctx, command.ExecuteCommandArgs{
				NodeID:  string(args.nodeID),
				Command: "bash",
				Args:    []string{"-c", m.snstPrologScript},
				Timeout: 2 * time.Minute,
			})
			if prologErr != nil {
				workflow.GetLogger(ctx).Error("SNST prolog failed", "error", prologErr)
				setSnstValidationFailure(result, testConfig.testName, fmt.Sprintf("prolog failed: %v", prologErr), 1)
				return result, nil
			}
			if prologResult.ExitCode != 0 {
				workflow.GetLogger(ctx).Error("SNST prolog exited non-zero", "exitCode", prologResult.ExitCode, "stderr", prologResult.Stderr)
				setSnstValidationFailure(result, testConfig.testName, fmt.Sprintf("prolog exited %d: %s", prologResult.ExitCode, prologResult.Stderr), prologResult.ExitCode)
				return result, nil
			}
		}

		// Determine which image to use for this test
		imageToUse, err := getSnstImageForTest(args.config, testConfig.testName)
		if err != nil {
			workflow.GetLogger(ctx).Error("SNST image config failed", "test", testConfig.testName, "error", err)
			setSnstValidationFailure(result, testConfig.testName, fmt.Sprintf("failed to determine image: %v", err), 1)
			return result, nil
		}

		testResult, testErr := m.snstTestAfterHostValidationImpl(ctx, m, &SnstTestArgs{
			config:      args.config,
			nodeID:      args.nodeID,
			testName:    testConfig.testName,
			timeout:     testConfig.timeout,
			imageConfig: imageToUse, // Pass the selected image
		})

		// Store result for detailed analysis
		if testResult != nil && testResult.ResultsReport != nil {
			result.DetailedResults[testConfig.testName] = testResult.ResultsReport
		} else if testErr != nil {
			// Create a failure result when the test errors out
			result.DetailedResults[testConfig.testName] = report.NewReport(report.Report{
				Result:    "FAIL",
				Category:  "error",
				Message:   fmt.Sprintf("Test failed with error: %v", testErr),
				ExitCode:  1,
				Retryable: false,
			})
		}

		// Combined failure handling with fail-fast support
		testFailed := testErr != nil || (testResult != nil && !testResult.Results.Success)
		if testFailed {
			if testErr != nil {
				workflow.GetLogger(ctx).Error("SNST test failed with error", "test", testConfig.testName, "error", testErr)
			} else {
				workflow.GetLogger(ctx).Warn("SNST test failed", "test", testConfig.testName, "reason", "performance_threshold")
			}

			failedTests = append(failedTests, testConfig.testName)
			hadFailures = true
			result.Healthy = false

			if args.failFast {
				result.Results.Success = false
				return result, nil
			}
		}
	}

	workflow.GetLogger(ctx).Info("SNST validation completed", "hadFailures", hadFailures, "failedTests", failedTests)

	// Set final result based on whether any tests failed
	result.Results.Success = !hadFailures
	result.Healthy = !hadFailures

	if hadFailures {
		workflow.GetLogger(ctx).Error("SNST validation failed", "failedTests", failedTests, "testID", "")
	}

	return result, nil
}
