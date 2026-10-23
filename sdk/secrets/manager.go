// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package secrets

import (
	"context"
	"fmt"
	"log/slog"

	"go.temporal.io/sdk/workflow"
)

type (
	manager struct {
		staticSecrets map[string]string
		logger        *slog.Logger
	}

	getSecretFn func(ctx context.Context) (string, error)
)

func (m *manager) NewContextPropagator() workflow.ContextPropagator {
	return &contextPropagator{
		manager: m,
	}
}

func (m *manager) makeGetter(secretName string) getSecretFn {
	m.logger.Info("making getter for secret", "secret_name", secretName)
	return getterForValues(m.staticSecrets, secretName)
}

func getterForValues(values map[string]string, secretName string) getSecretFn {
	if secretValue, ok := values[secretName]; ok {
		return func(ctx context.Context) (string, error) {
			return secretValue, nil
		}
	}
	return func(ctx context.Context) (string, error) {
		return "", fmt.Errorf("secret %s not found", secretName)
	}
}
