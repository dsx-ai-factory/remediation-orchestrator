// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package orchestration

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.temporal.io/api/enums/v1"
	"go.temporal.io/api/serviceerror"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
)

func (c *Controller) reconcileRuns(ctx context.Context) error {
	runs, err := c.config.Runtime.Runs.ListPending(ctx, c.orchestrationType)
	if err != nil {
		return err
	}
	var errs []error
	for _, run := range runs {
		if err := c.reconcileRun(ctx, run); err != nil {
			errs = append(errs, fmt.Errorf("reconcile orchestration run %s: %w", run.WorkflowID, err))
		}
	}
	return errors.Join(errs...)
}

func (c *Controller) reconcileRun(ctx context.Context, run *Run) error {
	runtime := c.config.Runtime
	tc := temporalutil.ClientFromContext(ctx)
	if tc == nil {
		return fmt.Errorf("orchestration reconciliation requires a Temporal client in context")
	}
	description, err := tc.DescribeWorkflowExecution(ctx, run.WorkflowID, "")
	var notFound *serviceerror.NotFound
	if err != nil && !errors.As(err, &notFound) {
		if run.IngestionState == Ingesting && !time.Now().Before(run.IngestionDeadline) {
			err = errors.Join(err, c.expireIngestion(ctx, run))
		}
		return err
	}
	if errors.As(err, &notFound) {
		if run.IngestionState == Ingesting && !time.Now().Before(run.IngestionDeadline) {
			return c.transitionPending(ctx, run, IngestionTimeout, "ingestion decision deadline exceeded before a confirmed start")
		}
		return nil
	}
	if description == nil || description.WorkflowExecutionInfo == nil || description.WorkflowExecutionInfo.Execution == nil {
		return fmt.Errorf("Temporal returned an incomplete workflow description")
	}
	info := description.WorkflowExecutionInfo
	if info.Execution.WorkflowId != run.WorkflowID || info.Execution.RunId == "" {
		return fmt.Errorf("Temporal returned a different workflow identity")
	}
	if run.TemporalRunID == nil {
		stored, storeErr := runtime.Runs.SetTemporalRunID(ctx, c.orchestrationType, run.WorkflowID, info.Execution.RunId)
		if storeErr != nil {
			return storeErr
		}
		run = stored
	}
	if run.IngestionState != Ingesting {
		return nil
	}
	status := info.Status
	if status == enums.WORKFLOW_EXECUTION_STATUS_TIMED_OUT {
		return c.transitionPending(ctx, run, IngestionTimeout, "Temporal execution timed out during ingestion")
	}
	if status != enums.WORKFLOW_EXECUTION_STATUS_RUNNING && status != enums.WORKFLOW_EXECUTION_STATUS_CONTINUED_AS_NEW {
		return c.transitionPending(ctx, run, IngestionFailed,
			fmt.Sprintf("Temporal execution ended without an admission decision: %s", status))
	}
	if !time.Now().Before(run.IngestionDeadline) {
		return c.expireIngestion(ctx, run)
	}
	return nil
}

func (c *Controller) expireIngestion(ctx context.Context, run *Run) error {
	return c.transitionPending(ctx, run, IngestionTimeout, "ingestion decision deadline exceeded")
}

func (c *Controller) transitionPending(ctx context.Context, run *Run, state IngestionState, reason string) error {
	_, _, err := c.config.Runtime.Runs.TransitionIngestion(ctx, c.orchestrationType, run.WorkflowID, state, reason)
	// A committed acceptance or skip wins a race with the reconciler.
	if errors.Is(err, ErrRunConflict) {
		return nil
	}
	return err
}
