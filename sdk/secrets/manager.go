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
