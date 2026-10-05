// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package featureflags

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"
)

func TestMockFeatureFlags(t *testing.T) {
	t.Run("NewMockFeatureFlags", func(t *testing.T) {
		// Test with nil flags
		mock := NewMockFeatureFlags(nil)
		require.NotNil(t, mock)
		require.NotNil(t, mock.flags)
		require.Empty(t, mock.flags)

		// Test with provided flags
		flags := map[string]bool{
			"test-flag": true,
		}
		mock = NewMockFeatureFlags(flags)
		require.NotNil(t, mock)
		require.Equal(t, flags, mock.flags)
	})

	t.Run("SetFlag", func(t *testing.T) {
		mock := NewMockFeatureFlags(nil)

		// Set a flag
		mock.SetFlag("test-flag", true)
		require.True(t, mock.flags["test-flag"])

		// Update existing flag
		mock.SetFlag("test-flag", false)
		require.False(t, mock.flags["test-flag"])
	})
	testSuite := &testsuite.WorkflowTestSuite{}
	env := testSuite.NewTestWorkflowEnvironment()

	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		t.Run("IsEnabled", func(t *testing.T) {
			mock := NewMockFeatureFlags(map[string]bool{
				"enabled-flag":  true,
				"disabled-flag": false,
			})

			testCases := []struct {
				name     string
				flagName string
				want     bool
			}{
				{
					name:     "enabled flag returns true",
					flagName: "enabled-flag",
					want:     true,
				},
				{
					name:     "disabled flag returns false",
					flagName: "disabled-flag",
					want:     false,
				},
				{
					name:     "non-existent flag returns false",
					flagName: "missing-flag",
					want:     false,
				},
			}

			for _, tc := range testCases {
				t.Run(tc.name, func(t *testing.T) {
					enabled, err := mock.IsEnabled(ctx, tc.flagName)
					require.NoError(t, err)
					require.Equal(t, tc.want, enabled)
				})
			}
		})
		return nil
	})

	t.Run("isEnabledInStore", func(t *testing.T) {
		mock := NewMockFeatureFlags(map[string]bool{
			"enabled-flag":  true,
			"disabled-flag": false,
		})

		testCases := []struct {
			name     string
			flagName string
			want     bool
		}{
			{
				name:     "enabled flag returns true",
				flagName: "enabled-flag",
				want:     true,
			},
			{
				name:     "disabled flag returns false",
				flagName: "disabled-flag",
				want:     false,
			},
			{
				name:     "non-existent flag returns false",
				flagName: "missing-flag",
				want:     false,
			},
		}

		for _, tc := range testCases {
			t.Run(tc.name, func(t *testing.T) {
				result, err := mock.isEnabledInStore(context.Background(), isEnabledInStoreArgs{FlagName: tc.flagName})
				require.NoError(t, err)
				require.NotNil(t, result)
				require.Equal(t, tc.want, result.Enabled)
			})
		}
	})
}
