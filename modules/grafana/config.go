// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package grafana

import "fmt"

const (
	DefaultWebhookPath    = "/api/v1/grafana/webhook"
	DefaultMaxPayloadSize = 1024 * 1024 // 1MB
)

// ModuleConfig holds the configuration for the Grafana module.
type ModuleConfig struct {
	// WebhookPath is the HTTP path for the webhook endpoint.
	// Defaults to /api/v1/grafana/webhook
	WebhookPath string `toml:"webhook_path"`

	// MaxPayloadSize is the maximum allowed payload size in bytes.
	// Defaults to 1MB.
	MaxPayloadSize int64 `toml:"max_payload_size"`
}

// Validate validates the module configuration.
func (mc ModuleConfig) Validate() error {
	if mc.MaxPayloadSize < 0 {
		return fmt.Errorf("max_payload_size must be non-negative")
	}
	return nil
}

// GetWebhookPath returns the webhook path, using the default if not set.
func (mc *ModuleConfig) GetWebhookPath() string {
	if mc.WebhookPath == "" {
		return DefaultWebhookPath
	}
	return mc.WebhookPath
}

// GetMaxPayloadSize returns the max payload size, using the default if not set.
func (mc *ModuleConfig) GetMaxPayloadSize() int64 {
	if mc.MaxPayloadSize == 0 {
		return DefaultMaxPayloadSize
	}
	return mc.MaxPayloadSize
}
