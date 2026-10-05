// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package secrets

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"slices"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/workflow"
)

type (
	contextKey struct{}

	contextPropagator struct {
		manager *manager
	}

	activityAvailableSecrets struct {
		getters map[string]getSecretFn
		logger  *slog.Logger
	}
)

const contextHeaderKey = "provided-secret-names"

func (cp *contextPropagator) InjectFromWorkflow(ctx workflow.Context, writer workflow.HeaderWriter) error {
	secretNamesSet, ok := ctx.Value(contextKey{}).(map[string]struct{})
	if !ok || len(secretNamesSet) == 0 {
		return nil
	}
	secretNames := slices.Collect(maps.Keys(secretNamesSet))
	slices.Sort(secretNames)
	payload, err := converter.GetDefaultDataConverter().ToPayload(secretNames)
	if err != nil {
		return fmt.Errorf("failed to convert secret names to payload: %w", err)
	}
	writer.Set(contextHeaderKey, payload)
	return nil
}

func (cp *contextPropagator) Extract(ctx context.Context, reader workflow.HeaderReader) (context.Context, error) {
	if payload, ok := reader.Get(contextHeaderKey); ok {
		if !activity.IsActivity(ctx) {
			cp.manager.logger.Warn("secrets may only be extracted from activity context")
			return ctx, nil
		}

		activityInfo := activity.GetInfo(ctx)
		logger := cp.manager.logger.With("workflow_id", activityInfo.WorkflowExecution.ID, "run_id", activityInfo.WorkflowExecution.RunID, "activity_id", activityInfo.ActivityID)
		logger.Info("extracting secrets to activity context")

		var secretNames []string
		if err := converter.GetDefaultDataConverter().FromPayload(payload, &secretNames); err != nil {
			logger.Error("failed to extract secret names from payload", "error", err)
			return ctx, nil
		}

		availableSecrets := activityAvailableSecrets{
			getters: map[string]getSecretFn{},
			logger:  logger,
		}
		for _, secretName := range secretNames {
			availableSecrets.getters[secretName] = cp.manager.makeGetter(secretName)
		}
		ctx = context.WithValue(ctx, contextKey{}, &availableSecrets)
		logger.Info("secrets successfully added to activity context", "secret_names", secretNames)
		return ctx, nil
	}
	return ctx, nil
}

func (cp *contextPropagator) Inject(ctx context.Context, writer workflow.HeaderWriter) error {
	// We don't need to pass anything from the activity to the workflow.
	return nil
}

func (cp *contextPropagator) ExtractToWorkflow(ctx workflow.Context, reader workflow.HeaderReader) (workflow.Context, error) {
	// We don't need to pass anything from the activity to the workflow.
	return ctx, nil
}

var _ workflow.ContextPropagator = (*contextPropagator)(nil)
