// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package common

import (
	"fmt"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
)

// DataHallRouter records the connection selected before an activity is scheduled.
type DataHallRouter func(workflow.Context, string) (string, error)

// The field names preserve the SideEffect payload recorded by existing REST workflows.
type dataHallDecision struct {
	Cluster string
	Error   string
}

// RecordDataHallRoute preserves the selected name or rejection across workflow replay.
// resolve must only inspect configuration; client resolution belongs inside activities.
func RecordDataHallRoute(ctx workflow.Context, dataHall string, resolve func(string) (string, error)) (string, error) {
	var decision dataHallDecision
	err := workflow.SideEffect(ctx, func(workflow.Context) any {
		cluster, err := resolve(dataHall)
		if err != nil {
			return dataHallDecision{Error: err.Error()}
		}

		return dataHallDecision{Cluster: cluster}
	}).Get(&decision)
	if err != nil {
		return "", fmt.Errorf("decode data hall route: %w", err)
	}
	if decision.Error != "" {
		// Preserve the existing Temporal error type without exposing a resource-not-found cause.
		return "", temporal.NewNonRetryableApplicationError(decision.Error, "NICoAPIError", nil)
	}

	return decision.Cluster, nil
}

// StarlarkDataHallParam keeps connection selection consistent across generated bindings.
func StarlarkDataHallParam() scriptrt.Param {
	return scriptrt.Param{
		Name:     "data_hall",
		Doc:      "Configured data hall (connection) name; optional when exactly one is configured.",
		Optional: true,
		Default:  "",
	}
}
