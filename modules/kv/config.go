// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package kv

// ModuleConfig configures the kv module. It has no fields today; presence of a
// `[modules.kv]` section is what enables the durable key-value store.
//
// CI-test: this comment exists only to exercise CI and can be removed.
type ModuleConfig struct{}

// Validate implements modules.ModuleConfig.
func (c ModuleConfig) Validate() error { return nil }
