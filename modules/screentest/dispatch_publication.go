// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/sharedresultstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
)

const sharedStoreExecutionChangeID = "screentest_shared_store_execution"

const dispatchPreflightFailureType = "DispatchPreflightFailed"

type dispatchResultPublication struct {
	Dispatch validatedDispatch
	Config   sharedresultstore.ResolvedConfig
}

func sharedStoreExecutionEnabled(ctx workflow.Context) bool {
	return workflow.GetVersion(ctx, sharedStoreExecutionChangeID, workflow.DefaultVersion, 1) != workflow.DefaultVersion
}

func newDispatchPreflightFailure(err error) error {
	if temporal.IsCanceledError(err) {
		return err
	}
	return temporal.NewNonRetryableApplicationError(fmt.Sprintf("%.1024s", err.Error()), dispatchPreflightFailureType, nil)
}

func isDispatchPreflightFailure(err error) bool {
	var applicationErr *temporal.ApplicationError
	return errors.As(err, &applicationErr) && applicationErr.Type() == dispatchPreflightFailureType
}

func (m *Module) prepareDispatchExecution(ctx workflow.Context, input PhaseRunInput, expectedFramework string) (*dispatchResultPublication, error) {
	// Other protocols stay with the validator; the shared store accepts 3.0 documents.
	// An omitted or empty schema uses the validator's 3.0 default.
	if value := input.Options.LaunchArgs["dispatch_schema"]; value != nil {
		schema, ok := value.(string)
		if !ok || (schema != "" && strings.TrimSpace(schema) != "dispatch-contract/3.0.0") {
			return nil, nil
		}
	}
	if err := ContractDispatch.validate(input.Options.effectiveNodeLockMode()); err != nil {
		return nil, err
	}
	if err := validateDispatchSingleGroupOptions(input.Options); err != nil {
		return nil, err
	}
	if len(input.Groups) != 1 {
		return nil, fmt.Errorf("dispatch execution requires exactly one node group")
	}
	if _, ok := input.Options.LaunchArgs[sharedresultstore.DispatchContractLaunchArg].(string); !ok {
		return nil, fmt.Errorf("dispatch validator requires a string dispatch_contract launch argument")
	}
	// Record validation independently so an upload timeout cannot erase it.
	dispatch, err := m.validateDispatchContractFn(ctx, validateDispatchContractArgs{
		RunID: input.ScreenTestRunID, Nodes: input.Groups[0].Nodes, ExpectedFramework: expectedFramework,
	}, temporalutil.WithActivityRetryPolicy(&temporal.RetryPolicy{
		InitialInterval: time.Second, BackoffCoefficient: 2, MaximumInterval: 2 * time.Second, MaximumAttempts: 3,
	})).Get(ctx)
	if err != nil {
		return nil, err
	}
	if dispatch == nil || !sharedresultstore.ValidDocumentID(dispatch.CorrelationID) {
		return nil, fmt.Errorf("dispatch validation returned no correlation_id")
	}
	var publication *sharedresultstore.ResolvedConfig
	if m.sharedResultStore != nil {
		publication, err = m.sharedResultStore.ConfigForExecution(ctx)
		if err != nil {
			workflow.GetLogger(ctx).Warn("failed to publish validated dispatch", "error", fmt.Sprintf("dispatch upload configuration: %.512s", err.Error()))
		}
	}
	if publication == nil {
		return nil, nil
	}
	_, err = m.publishDispatchFn(ctx, publishDispatchArgs{RunID: input.ScreenTestRunID, Publication: *publication}).Get(ctx)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		workflow.GetLogger(ctx).Warn("failed to publish validated dispatch", "error", fmt.Sprintf("dispatch upload: %.512s", err.Error()))
	}
	return &dispatchResultPublication{Dispatch: *dispatch, Config: *publication}, nil
}

func (m *Module) publishPhaseDispatchResults(ctx workflow.Context, phaseResult PhaseRunResult) error {
	publication := phaseResult.DispatchPublication
	if publication == nil {
		return nil
	}
	for _, groupID := range workflow.DeterministicKeys(phaseResult.Results) {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		result := phaseResult.Results[groupID]
		err := m.publishDispatchResult(ctx, &publication.Config, publication.Dispatch, result.ValidatorResult)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			workflow.GetLogger(ctx).Warn("failed to publish completed dispatch", "group_id", groupID, "error", fmt.Sprintf("%.512s", err.Error()))
		}
	}
	return nil
}

func (m *Module) publishDispatchResult(ctx workflow.Context, publication *sharedresultstore.ResolvedConfig, dispatch validatedDispatch, result *ValidatorResult) error {
	if publication == nil {
		return nil
	}
	if result == nil {
		return fmt.Errorf("dispatch validator returned no result")
	}
	if result.ResultRecord == nil {
		if !result.Result {
			return nil
		}
		return fmt.Errorf("dispatch validator passed but returned no result_record")
	}
	document, err := m.prepareDispatchRecordFn(ctx, prepareDispatchRecordArgs{
		Dispatch: dispatch, ResultRecord: result.ResultRecord,
	}).Get(ctx)
	if err != nil {
		return fmt.Errorf("prepare dispatch publication: %w", err)
	}
	if document == nil {
		return fmt.Errorf("prepare dispatch publication returned no record")
	}
	recordErr := m.sharedResultStore.PublishVerifiedRecordTo(ctx, *publication, document.Record, document.RecordIdentity)
	if recordErr != nil {
		return fmt.Errorf("record upload: %w", recordErr)
	}
	return nil
}
