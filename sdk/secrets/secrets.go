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

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/workflow"
)

// For use to create a worker interceptor and context propagator.
func NewManager(staticSecrets map[string]string, logger *slog.Logger) *manager {
	return &manager{
		staticSecrets: staticSecrets,
		logger:        logger.With("component", "secrets"),
	}
}

// For use by workflows to provide secrets for activities. Note that this does
// NOT check if the secret names are valid or available. If it were to "reject"
// invalid secret names, workflows would become susceptible to indeterminism,
// since the execution behavior could get impacted by the secrets configuration
// of the workers.
//
// If a secret name is expected to be present and utilized by an activity, but
// was not loaded by the manager, the retrieval would return an error, which the
// activity can handle as a retryable error. By falling back on the standard
// Temporal retry mechanism, this can avoid failing the workflow outright. The
// workers can be redeployed with the corrected secrets configuration, and when
// the activity is retried successfully, the workflow can proceed normally.
func Provide(ctx workflow.Context, secretNames []string) workflow.Context {
	secretNamesSet := make(map[string]struct{})
	if existingSecretNamesSet, ok := ctx.Value(contextKey{}).(map[string]struct{}); ok {
		maps.Copy(secretNamesSet, existingSecretNamesSet)
	}
	for _, secretName := range secretNames {
		secretNamesSet[secretName] = struct{}{}
	}
	return workflow.WithValue(ctx, contextKey{}, secretNamesSet)
}

// WithActivityValues replaces the values available for secrets already
// authorized by Provide. The supplied values are authoritative: an authorized
// secret missing from values remains unavailable and does not fall back to the
// manager's startup secrets.
func WithActivityValues(ctx context.Context, values map[string]string) context.Context {
	availableSecrets, ok := ctx.Value(contextKey{}).(*activityAvailableSecrets)
	if !ok {
		return ctx
	}

	getters := make(map[string]getSecretFn, len(availableSecrets.getters))
	for secretName := range availableSecrets.getters {
		getters[secretName] = getterForValues(values, secretName)
	}
	return context.WithValue(ctx, contextKey{}, &activityAvailableSecrets{
		getters: getters,
		logger:  availableSecrets.logger,
	})
}

// For use by activities to get secret values.
func Get(ctx context.Context, secretName string) (string, error) {
	if secretName == "" {
		return "", fmt.Errorf("secret name cannot be empty")
	}
	if !activity.IsActivity(ctx) {
		return "", fmt.Errorf("secrets may only be retrieved from activity context")
	}
	contextValue := ctx.Value(contextKey{})
	if contextValue == nil {
		return "", fmt.Errorf("no secrets in context")
	}
	availableSecrets, ok := contextValue.(*activityAvailableSecrets)
	if !ok {
		return "", fmt.Errorf("malformed secrets in context")
	}
	getter, ok := availableSecrets.getters[secretName]
	if !ok {
		availableSecrets.logger.Error("secret is not available or loaded", "secret_name", secretName)
		return "", fmt.Errorf("secret %s not available or loaded", secretName)
	}
	secretValue, err := getter(ctx)
	if err != nil {
		availableSecrets.logger.Error("failed to get secret", "secret_name", secretName, "error", err)
		return "", fmt.Errorf("failed to get secret: %w", err)
	}
	availableSecrets.logger.Info("secret successfully provided", "secret_name", secretName)
	return secretValue, nil
}
