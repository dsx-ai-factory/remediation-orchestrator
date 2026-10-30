// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package healthmonitor

// ModuleConfig is empty because the healthmonitor module has no settings of its
// own. Every module declares one, which is how the module audit finds it.
type ModuleConfig struct{}

// Validate implements modules.ModuleConfig on the value type, as every module
// config does.
func (ModuleConfig) Validate() error { return nil }

// AutoLoad builds healthmonitor without a table, since it has no settings.
func (ModuleConfig) AutoLoad() bool { return true }

// SingleTenantOnly keeps healthmonitor out of tenant runtimes: it needs the
// process Temporal client and a schedule tenant identity, and its schedule
// registration reads the worker task queue, which the capturing worker
// leaves empty.
func (ModuleConfig) SingleTenantOnly() bool { return true }
