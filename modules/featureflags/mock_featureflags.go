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

	"go.temporal.io/sdk/workflow"
)

// MockFeatureFlags implements FeatureFlagGetter for testing
type MockFeatureFlags struct {
	flags map[string]bool
}

// NewMockFeatureFlags creates a new MockFeatureFlags with the given flags
func NewMockFeatureFlags(flags map[string]bool) *MockFeatureFlags {
	if flags == nil {
		flags = make(map[string]bool)
	}
	return &MockFeatureFlags{
		flags: flags,
	}
}

// SetFlag sets the value of a feature flag
func (m *MockFeatureFlags) SetFlag(flagName string, enabled bool) {
	m.flags[flagName] = enabled
}

// IsEnabled returns whether the given feature flag is enabled
func (m *MockFeatureFlags) IsEnabled(ctx workflow.Context, flagName string) (bool, error) {
	enabled, exists := m.flags[flagName]
	return exists && enabled, nil
}

func (m *MockFeatureFlags) isEnabledInStore(ctx context.Context, args isEnabledInStoreArgs) (*isEnabledInStoreResult, error) {
	enabled, exists := m.flags[args.FlagName]
	return &isEnabledInStoreResult{Enabled: exists && enabled}, nil
}

func (m *MockFeatureFlags) PollUntilFlagDisabled(ctx workflow.Context, flagName string) error {
	return nil
}

// IsEnabledGlobally returns whether the given feature flag is enabled (non-workflow context).
func (m *MockFeatureFlags) IsEnabledGlobally(ctx context.Context, flagName string) (bool, error) {
	return m.flags[flagName], nil
}
