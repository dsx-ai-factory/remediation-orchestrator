// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package common_test

import (
	"errors"
	"testing"

	"github.com/neilotoole/slogt"
	temporallog "go.temporal.io/sdk/log"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/nico/common"
)

func TestRecordDataHallRoute(t *testing.T) {
	for _, test := range []struct {
		name      string
		requested string
		rejection string
	}{
		{name: "sole configured hall"},
		{name: "explicit hall", requested: "test-hall"},
		{name: "rejected hall", requested: "missing", rejection: "unknown data hall"},
	} {
		t.Run(test.name, func(t *testing.T) {
			var suite testsuite.WorkflowTestSuite
			suite.SetLogger(temporallog.NewStructuredLogger(slogt.New(t)))
			env := suite.NewTestWorkflowEnvironment()
			resolutions := 0
			env.ExecuteWorkflow(func(ctx workflow.Context) (string, error) {
				return common.RecordDataHallRoute(ctx, test.requested, func(requested string) (string, error) {
					resolutions++
					if requested != test.requested {
						t.Errorf("requested hall = %q, expected %q", requested, test.requested)
					}
					if test.rejection != "" {
						return "", errors.New(test.rejection)
					}
					return "test-hall", nil
				})
			})

			if err := env.GetWorkflowError(); test.rejection != "" {
				var applicationError *temporal.ApplicationError
				if !errors.As(err, &applicationError) || !applicationError.NonRetryable() ||
					applicationError.Type() != "NICoAPIError" || applicationError.Message() != test.rejection || applicationError.Unwrap() != nil {
					t.Fatalf("routing error = %v, expected non-retryable NICoAPIError without a cause", err)
				}
			} else {
				if err != nil {
					t.Fatalf("workflow error = %v", err)
				}
				var selected string
				if err := env.GetWorkflowResult(&selected); err != nil || selected != "test-hall" {
					t.Fatalf("selected hall = %q, %v; expected test-hall", selected, err)
				}
			}
			if resolutions != 1 {
				t.Errorf("configuration resolutions = %d, expected one", resolutions)
			}
		})
	}
}
