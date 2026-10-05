// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package command

import (
	"fmt"
	"time"
)

type ModuleConfig struct {
	DefaultTimeout  string `toml:"default_timeout" json:"default_timeout,omitempty"`
	ExecutionMethod string `toml:"execution_method" json:"execution_method,omitempty"`
}

func (mc ModuleConfig) Validate() error {
	if mc.DefaultTimeout == "" {
		return fmt.Errorf("default_timeout is required")
	}

	timeoutDuration, err := time.ParseDuration(mc.DefaultTimeout)
	if err != nil {
		return fmt.Errorf("invalid timeout format: %w", err)
	}

	if timeoutDuration < 1*time.Second {
		return fmt.Errorf("default_timeout must be at least 1 second")
	}

	if mc.ExecutionMethod != "ssh" {
		return fmt.Errorf("the only supported execution method is 'ssh'")
	}
	return nil
}
