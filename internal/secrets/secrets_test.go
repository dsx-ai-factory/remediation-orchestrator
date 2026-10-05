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
	"strings"
	"testing"
	"time"

	"github.com/neilotoole/slogt"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"
)

func TestSecrets(t *testing.T) {
	staticSecrets := map[string]string{
		"DATABASE_PASSWORD": "a11UrD4+aRBlong2Us",
		"API_TOKEN":         "in53rt2C0ntinu3",
	}

	// Imitate an external service that needs the secret value.
	verifySecretValue := func(secretName string, value string) bool {
		if correctValue, ok := staticSecrets[secretName]; ok {
			return value == correctValue
		}
		return false
	}

	logger := slogt.New(t)
	secretsManager := NewManager(staticSecrets, logger)
	testSuite := &testsuite.WorkflowTestSuite{}

	testActivity := func(ctx context.Context, secretName string) error {
		secretValue, err := Get(ctx, secretName)
		if err != nil {
			return err
		}
		if !verifySecretValue(secretName, secretValue) {
			return fmt.Errorf("incorrect secret for %s", secretName)
		}
		return nil
	}
	tryActivityFn := func(ctx workflow.Context, secretName string, expectSuccessful bool) error {
		ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
			ScheduleToCloseTimeout: 1 * time.Second,
		})
		err := workflow.ExecuteActivity(ctx, testActivity, secretName).Get(ctx, nil)
		if expectSuccessful && err != nil {
			return fmt.Errorf("expected successful, got error: %v", err)
		}
		if !expectSuccessful && err == nil {
			return fmt.Errorf("expected unsuccessful, got no error")
		}
		return nil
	}

	testCases := []struct {
		name     string
		workflow func(ctx workflow.Context) error
	}{
		{
			name: "No secrets",
			workflow: func(ctx workflow.Context) error {
				if err := tryActivityFn(ctx, "DATABASE_PASSWORD", false); err != nil {
					return err
				}
				if err := tryActivityFn(ctx, "API_TOKEN", false); err != nil {
					return err
				}
				return nil
			},
		},
		{
			name: "Provide a secret",
			workflow: func(ctx workflow.Context) error {
				if err := tryActivityFn(ctx, "DATABASE_PASSWORD", false); err != nil {
					return err
				}
				ctx = Provide(ctx, []string{"DATABASE_PASSWORD"})
				if err := tryActivityFn(ctx, "DATABASE_PASSWORD", true); err != nil {
					return err
				}
				return nil
			},
		},
		{
			name: "Provide more secrets",
			workflow: func(ctx workflow.Context) error {
				ctx = Provide(ctx, []string{"DATABASE_PASSWORD"})
				if err := tryActivityFn(ctx, "DATABASE_PASSWORD", true); err != nil {
					return err
				}
				if err := tryActivityFn(ctx, "API_TOKEN", false); err != nil {
					return err
				}
				ctx = Provide(ctx, []string{"API_TOKEN"})
				if err := tryActivityFn(ctx, "DATABASE_PASSWORD", true); err != nil {
					return err
				}
				if err := tryActivityFn(ctx, "API_TOKEN", true); err != nil {
					return err
				}
				return nil
			},
		},
		{
			name: "Provide secret names that may not yet exist",
			workflow: func(ctx workflow.Context) error {
				ctx = Provide(ctx, []string{"DATABASE_PASSWORD", "API_TOKEN", "FUTURE_SECRET"})
				if err := tryActivityFn(ctx, "DATABASE_PASSWORD", true); err != nil {
					return err
				}
				if err := tryActivityFn(ctx, "API_TOKEN", true); err != nil {
					return err
				}
				if err := tryActivityFn(ctx, "FUTURE_SECRET", false); err != nil {
					return err
				}
				return nil
			},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			env := testSuite.NewTestWorkflowEnvironment()
			env.SetContextPropagators([]workflow.ContextPropagator{
				secretsManager.NewContextPropagator(),
			})
			env.RegisterActivity(testActivity)
			env.RegisterWorkflow(testCase.workflow)
			env.ExecuteWorkflow(testCase.workflow)
			if err := env.GetWorkflowError(); err != nil {
				t.Fatalf("workflow failed: %v", err)
			}
		})
	}
}

func TestActivityValues(t *testing.T) {
	testCases := []struct {
		name          string
		providedNames []string
		values        map[string]string
		requestedName string
		want          string
		wantErr       string
	}{
		{
			name:          "tenant value overrides startup value",
			providedNames: []string{"SHARED_SECRET"},
			values:        map[string]string{"SHARED_SECRET": "tenant-value"},
			requestedName: "SHARED_SECRET",
			want:          "tenant-value",
		},
		{
			name:          "missing tenant value does not fall back",
			providedNames: []string{"SHARED_SECRET"},
			values:        nil,
			requestedName: "SHARED_SECRET",
			wantErr:       "failed to get secret: secret SHARED_SECRET not found",
		},
		{
			name:          "unprovided tenant value is inaccessible",
			providedNames: []string{"OTHER_SECRET"},
			values:        map[string]string{"SHARED_SECRET": "tenant-value"},
			requestedName: "SHARED_SECRET",
			wantErr:       "secret SHARED_SECRET not available or loaded",
		},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			manager := NewManager(map[string]string{
				"SHARED_SECRET": "startup-value",
			}, slogt.New(t))
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			env.SetContextPropagators([]workflow.ContextPropagator{
				manager.NewContextPropagator(),
			})

			activityFn := func(ctx context.Context) error {
				ctx = WithActivityValues(ctx, testCase.values)
				got, err := Get(ctx, testCase.requestedName)
				if err != nil {
					return err
				}
				if got != testCase.want {
					return fmt.Errorf("unexpected secret value")
				}
				return nil
			}
			workflowFn := func(ctx workflow.Context) error {
				ctx = Provide(ctx, testCase.providedNames)
				ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
					ScheduleToCloseTimeout: time.Second,
				})

				err := workflow.ExecuteActivity(ctx, activityFn).Get(ctx, nil)
				if testCase.wantErr != "" {
					if err == nil {
						return fmt.Errorf("activity error = nil, want substring %q", testCase.wantErr)
					}
					if !strings.Contains(err.Error(), testCase.wantErr) {
						return fmt.Errorf("activity error = %q, want substring %q", err.Error(), testCase.wantErr)
					}
					return nil
				}
				if err != nil {
					return fmt.Errorf("activity failed: %w", err)
				}
				return nil
			}

			env.RegisterActivity(activityFn)
			env.RegisterWorkflow(workflowFn)
			env.ExecuteWorkflow(workflowFn)
			if err := env.GetWorkflowError(); err != nil {
				t.Fatalf("workflow failed: %v", err)
			}
		})
	}
}
