// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package recidivism

import (
	"fmt"
	"time"

	"go.temporal.io/sdk/workflow"
)

// ModuleConfig holds the configuration for the recidivism module.
type ModuleConfig struct {
	// Time window for recidivism detection (e.g., "48h", "30d", "2w")
	TimeWindow string `toml:"time_window"`

	// Number of failures required to be considered recidivist
	RepeatFailures int `toml:"repeat_failures"`

	// Stable ID field to use. If empty, we'll use hostname column
	// A hardware may change its serial number under the hood, while we are still assigning the same hostname to it.
	// This field allows us to use a different field to identify the hardware.
	StableIDField string `toml:"stable_id_field"`

	// Excluded triage classes to not consider for recidivism detection
	ExcludedClasses []string `toml:"excluded_classes"`

	// Number of failures required to be considered recidivist in the same class
	SameClassFailureThreshold int `toml:"same_class_failure_threshold"`
}

// GetModuleConfig returns the module config from the workflow SideEffect.
func (mc *ModuleConfig) GetModuleConfig(ctx workflow.Context) (ModuleConfig, error) {
	var moduleConfig ModuleConfig
	encoded := workflow.SideEffect(ctx, func(ctx workflow.Context) interface{} {
		return ModuleConfig{
			TimeWindow:                mc.TimeWindow,
			RepeatFailures:            mc.RepeatFailures,
			StableIDField:             mc.StableIDField,
			ExcludedClasses:           mc.ExcludedClasses,
			SameClassFailureThreshold: mc.SameClassFailureThreshold,
		}
	})
	err := encoded.Get(&moduleConfig)
	if err != nil {
		return ModuleConfig{}, fmt.Errorf("failed to get moduleConfig from SideEffect: %w", err)
	}
	return moduleConfig, nil
}

// InitDefaults sets default values for the configuration.
func (mc *ModuleConfig) InitDefaults() {
	if mc.TimeWindow == "" {
		mc.TimeWindow = "48h" // Default to 48 hours
	}
	if mc.RepeatFailures == 0 {
		mc.RepeatFailures = 3 // Default to 3 failures
	}
	// stableIDField remains empty by default (fallback to hostname)
}

// Validate validates the configuration.
func (mc ModuleConfig) Validate() error {
	if mc.TimeWindow != "" {
		duration, err := time.ParseDuration(mc.TimeWindow)
		if err != nil {
			return fmt.Errorf("invalid time_window format %q: %w", mc.TimeWindow, err)
		}
		if duration <= 0 {
			return fmt.Errorf("time_window must be positive, got %v", duration)
		}
	}
	if mc.RepeatFailures <= 0 {
		return fmt.Errorf("repeat_failures must be positive, got %d", mc.RepeatFailures)
	}
	if len(mc.ExcludedClasses) > 0 {
		for _, excludedClass := range mc.ExcludedClasses {
			if excludedClass == "" {
				return fmt.Errorf("excluded_classes must not contain empty strings")
			}
		}
	}
	if mc.SameClassFailureThreshold < 0 {
		return fmt.Errorf("same_class_failure_threshold must be positive or 0, got %d", mc.SameClassFailureThreshold)
	}
	return nil
}
