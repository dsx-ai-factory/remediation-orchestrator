// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import (
	"fmt"
	"path"
	"time"

	"github.com/google/uuid"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/enroot"
	report "github.com/dsx-ai-factory/remediation-orchestrator/sdk/testreport"
)

const (
	singleNodeExecutionMaximumAttempts = 4
	singleNodeExecutionRetryInterval   = 30 * time.Second
)

type enrootRunner interface {
	Run(workflow.Context, enroot.RunRequest) (enroot.RunResult, error)
}

type singleNodeContainerArgs struct {
	config              *ClusterConfig
	nodeID              NodeID
	imageRef            string
	command             []string
	timeout             time.Duration
	environment         map[string]string
	secretEnvironment   map[string]enroot.SecretReference
	mounts              []enroot.Mount
	registryCredentials *enroot.RegistryCredentials
	runAsRoot           bool
}

func validateSingleNodeContainerArgs(m *Module, args *singleNodeContainerArgs) error {
	if m == nil || m.enroot == nil {
		return fmt.Errorf("enroot module is required")
	}
	if args == nil || args.config == nil {
		return fmt.Errorf("single-node container config is required")
	}
	return nil
}

func runSingleNodeContainerAfterHostValidationImpl(ctx workflow.Context, m *Module, args *singleNodeContainerArgs) (*report.Report, error) {
	if err := validateSingleNodeContainerArgs(m, args); err != nil {
		return nil, err
	}
	retryPolicy, err := singleNodeContainerRetryPolicy(ctx, args.config, args.timeout)
	if err != nil {
		return nil, fmt.Errorf("load single-node container retry policy: %w", err)
	}

	// Multiple leaves share a validation ID; record a distinct suffix so they
	// cannot overwrite each other's logs, including when replaying a workflow.
	var invocationID string
	if err = workflow.SideEffect(ctx, func(workflow.Context) any {
		return uuid.NewString()
	}).Get(&invocationID); err != nil {
		return nil, fmt.Errorf("record single-node container log identifier: %w", err)
	}
	testID, _ := getTestID(ctx)
	if testID == "" {
		testID = TestID(workflow.GetInfo(ctx).WorkflowExecution.RunID)
	}

	result, err := m.enroot.Run(ctx, enroot.RunRequest{
		NodeID:              string(args.nodeID),
		ImageRef:            args.imageRef,
		Command:             append([]string(nil), args.command...),
		Timeout:             args.timeout,
		Environment:         args.environment,
		SecretEnvironment:   args.secretEnvironment,
		Mounts:              append([]enroot.Mount(nil), args.mounts...),
		RegistryCredentials: args.registryCredentials,
		RunAsRoot:           args.runAsRoot,
		RetryPolicy:         retryPolicy,
		LogUploadPrefix:     path.Join("artifacts", "runs", string(testID), "enroot-"+invocationID),
	})
	if err != nil {
		return nil, fmt.Errorf("executing single-node container: %w", err)
	}
	if result.Source != enroot.ResultSourceProducer {
		if result.Message != "" {
			return nil, fmt.Errorf("single-node container runtime failed: %s", result.Message)
		}
		return nil, fmt.Errorf("single-node container returned no producer report")
	}

	finalGroup := uint(0)
	for _, attempt := range result.Attempts {
		if attempt.Group > finalGroup {
			finalGroup = attempt.Group
		}
	}
	attempts := make([]report.Attempt, 0, len(result.Attempts))
	for _, attempt := range result.Attempts {
		if attempt.Group != finalGroup || attempt.Source != enroot.ResultSourceProducer {
			continue
		}
		attemptNumber := len(attempts)
		attempts = append(attempts, report.Attempt{
			Attempt:   attemptNumber,
			Result:    attempt.Result,
			Category:  attempt.Category,
			Message:   attempt.Message,
			Retryable: attempt.Retryable,
		})
	}

	return report.NewReport(report.Report{
		Result:    result.Result,
		Category:  result.Category,
		Message:   result.Message,
		ExitCode:  result.ExitCode,
		Retryable: result.Retryable,
		Attempts:  attempts,
		Schema:    ResultsSchemaVersion,
	}), nil
}

func singleNodeContainerRetryPolicy(ctx workflow.Context, config *ClusterConfig, timeout time.Duration) (enroot.RetryPolicy, error) {
	var policy enroot.RetryPolicy
	encoded := workflow.SideEffect(ctx, func(workflow.Context) any {
		return enroot.RetryPolicy{
			MaximumAttempts:     uint(config.GetWfrunRetryMaxAttempts()),
			InitialInterval:     config.GetWfrunRetryInitialDelay(),
			BackoffFactor:       config.GetWfrunRetryBackoffFactor(),
			RetryableCategories: []string{"INFRA_*"},
			Execution: enroot.ExecutionRetryPolicy{
				MaximumAttempts: singleNodeExecutionMaximumAttempts,
				Interval:        singleNodeExecutionRetryInterval,
				GroupTimeout:    timeout,
			},
		}
	})
	if err := encoded.Get(&policy); err != nil {
		return enroot.RetryPolicy{}, fmt.Errorf("snapshot retry policy: %w", err)
	}
	return policy, nil
}
