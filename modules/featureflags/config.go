// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package featureflags

import (
	"fmt"

	"go.temporal.io/sdk/workflow"
)

type ModuleConfig struct {
	UseAmbientFeatureFlags bool `toml:"use_ambient_featureflags" json:"use_ambient_featureflags,omitempty"`
}

func (mc ModuleConfig) Validate() error {
	return nil
}

func (mc *ModuleConfig) GetUseAmbientFeatureFlags(ctx workflow.Context) (bool, error) {
	var useAmbientFeatureFlags bool
	encoded := workflow.SideEffect(ctx, func(ctx workflow.Context) interface{} {
		return mc.UseAmbientFeatureFlags
	})
	err := encoded.Get(&useAmbientFeatureFlags)
	if err != nil {
		return false, fmt.Errorf("failed to get useAmbientFeatureFlags from SideEffect: %w", err)
	}
	return useAmbientFeatureFlags, nil
}
