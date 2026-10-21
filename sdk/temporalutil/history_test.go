// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package temporalutil

import (
	"testing"

	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"
)

func TestHistoryBudgetHeadroom(t *testing.T) {
	for _, tc := range []struct {
		name            string
		events, bytes   int
		suggested, want bool
	}{
		{"below both budgets", HistoryEventBudget - HistoryEventReserve - 1, HistoryByteBudget - HistoryByteReserve - 1, false, false},
		{"event boundary", HistoryEventBudget - HistoryEventReserve, 0, false, true},
		{"byte boundary", 0, HistoryByteBudget - HistoryByteReserve, false, true},
		{"earlier server recommendation", 20, 1024, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			env.SetCurrentHistoryLength(tc.events)
			env.SetCurrentHistorySize(tc.bytes)
			env.SetContinueAsNewSuggested(tc.suggested)
			env.ExecuteWorkflow(func(ctx workflow.Context) (bool, error) { return HistoryBudgetReached(ctx), nil })
			if err := env.GetWorkflowError(); err != nil {
				t.Fatal(err)
			}
			var got bool
			if err := env.GetWorkflowResult(&got); err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Fatalf("history budget reached=%v want %v", got, tc.want)
			}
		})
	}
}
