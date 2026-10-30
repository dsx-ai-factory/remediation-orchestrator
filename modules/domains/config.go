// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package domains

// ModuleConfig is empty because the domains module has no settings of its own.
// Every module declares one, which is how the module audit finds it.
type ModuleConfig struct{}

// Validate implements modules.ModuleConfig on the value type, as every module
// config does.
func (ModuleConfig) Validate() error { return nil }

// AutoLoad offers domains to every tenant without a table. Whether it loads
// depends on a topology provider, which the constructor checks.
func (ModuleConfig) AutoLoad() bool { return true }
